package wallpaper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Process is one engine we started. It is an interface so the whole apply path
// is testable without exec.
type Process interface {
	// Wait blocks until the process exits.
	Wait() error
	// Stop ends the process. It is only ever called on a handle we own.
	Stop() error
}

type processPIDer interface{ PID() int }
type processHardStopper interface{ ForceStop() error }

type activeWallpaper struct {
	assignment Assignment
	state      State
	engine     string
}

// restoreAfterStopError marks a failure after the owned animated engine
// stopped, allowing the service to persist the requested still.
type restoreAfterStopError struct{ cause error }

func (e restoreAfterStopError) Error() string { return e.cause.Error() }
func (e restoreAfterStopError) Unwrap() error { return e.cause }
func (restoreAfterStopError) restoreStopped() {}

// processWatch owns the one Wait call for a process. The engine needs to reap
// children during shutdown, while waitForQuery also needs to notice a child
// that exits before its socket becomes ready.
type processWatch struct {
	Process
	done chan error
}

func (w *processWatch) PID() int {
	if p, ok := w.Process.(processPIDer); ok {
		return p.PID()
	}
	return 0
}

func (w *processWatch) ForceStop() error {
	if p, ok := w.Process.(processHardStopper); ok {
		return p.ForceStop()
	}
	return w.Process.Stop()
}

func watchProcess(proc Process) *processWatch {
	w := &processWatch{Process: proc, done: make(chan error)}
	go func() {
		// Close-only signal. Nobody reads the Wait error, and sending one
		// before closing created two events on the channel: a blocking
		// waitProcess could drain the value in the window before close,
		// leaving the non-blocking processExited probe blind — the flaky
		// "current exited process was missed". A closed channel is sticky.
		_ = proc.Wait()
		close(w.done)
	}()
	return w
}

func waitProcess(proc Process, timeout time.Duration) bool {
	w, ok := proc.(*processWatch)
	if !ok {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-w.done:
		return true
	case <-timer.C:
		return false
	}
}

func processExited(proc Process) bool {
	w, ok := proc.(*processWatch)
	if !ok {
		return false
	}
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

const (
	// defaultReadyWait bounds the wait for a freshly launched gSlapper to
	// answer. The socket file appearing is not readiness: sysc-greet proved
	// that the file can exist well before the server behind it will answer.
	//
	// It is generous because it has to cover the work, not just the start-up:
	// a real wallpaper is a 4K still of twenty megabytes or more, and gSlapper
	// decodes and uploads it before it will answer anything. Three seconds was
	// sized against small test files and rejected genuine wallpapers. A child
	// that dies still fails immediately, so a wrong path costs nothing.
	defaultReadyWait = 20 * time.Second
	defaultPoll      = 50 * time.Millisecond
	// stopWait bounds the wait for a stopped instance to release its socket.
	// Shutdown does no decoding, so it stays short.
	stopWait = 3 * time.Second
	// closeWait keeps service shutdown below the systemd stop budget while the
	// process watcher reaps a child after its process group is stopped.
	closeWait = time.Second
)

// gslapperEngine drives one gSlapper per output over sockets we own, with awww
// or swaybg as the static fallback.
//
// Every process this holds is one we started, and the only handles it will
// ever stop are in owned and fallbacks. Nothing here matches a process by
// name: a gSlapper the user started, or the shell that is running these
// tests, must never be a candidate (D17/D18).
type gslapperEngine struct {
	dir       string
	lookup    func(string) bool
	caps      Capabilities
	readyWait time.Duration
	poll      time.Duration

	spawn        func(argv []string) (Process, error)
	request      func(socket, command string, timeout time.Duration) (string, error)
	requestOwned func(context.Context, string, string, time.Duration, int) (string, error)
	extract      func(context.Context, string, string) error
	ctx          context.Context
	cancel       context.CancelFunc

	mu             sync.Mutex
	owned          map[string]Process
	socketFiles    map[string]os.FileInfo
	sockets        map[string]string
	active         map[string]activeWallpaper
	generations    map[string]uint64
	fallbacks      map[string]Process
	locks          map[string]*sync.Mutex
	fpsUnsupported map[string]int
	closed         bool
	awww           Process
	awwwMu         sync.Mutex
}

// NewEngine builds the real engine: exec for spawn, unix sockets for IPC.
func NewEngine(dir string, lookup func(string) bool) *gslapperEngine {
	ctx, cancel := context.WithCancel(context.Background())
	return &gslapperEngine{
		dir:            dir,
		lookup:         lookup,
		caps:           probeCapabilities(lookup),
		readyWait:      defaultReadyWait,
		poll:           defaultPoll,
		spawn:          spawnDetached,
		request:        Request,
		requestOwned:   requestWithPeer,
		ctx:            ctx,
		cancel:         cancel,
		owned:          map[string]Process{},
		socketFiles:    map[string]os.FileInfo{},
		sockets:        map[string]string{},
		active:         map[string]activeWallpaper{},
		generations:    map[string]uint64{},
		fallbacks:      map[string]Process{},
		locks:          map[string]*sync.Mutex{},
		fpsUnsupported: map[string]int{},
	}
}

// probeCapabilities decides what is installed. gSlapper is probed by running
// its help rather than by trusting the name on PATH, because a pre-1.5 build
// has the binary but not the IPC contract this slice depends on (D12).
//
// A probe resolves through resolveTool, not LookPath alone, so a per-user
// install that the service PATH omits is still found (sysc-925).
func probeCapabilities(lookup func(string) bool) Capabilities {
	if lookup == nil {
		lookup = func(name string) bool { _, err := resolveTool(name); return err == nil }
	}
	var caps Capabilities
	if lookup("gslapper") {
		ctx, cancel := context.WithTimeout(context.Background(), gslapperProbeTimeout)
		defer cancel()
		if help, err := exec.CommandContext(ctx, probePath("gslapper"), "--help").CombinedOutput(); err == nil {
			caps.GSlapper = helpSupports(help)
		}
	}
	caps.Terminal, caps.Catalog, _ = probeTerminalCatalog(lookup)
	caps.Statics = installedFallbacks(lookup)
	return caps
}

const (
	// gslapperProbeTimeout bounds the gslapper capability probe. The probe
	// runs while the shell holds the registry lock, and a build that does
	// not answer --help would otherwise hold that lock for the life of the
	// process (sysc-2007).
	gslapperProbeTimeout = 2 * time.Second

	terminalCatalogTimeout = 2 * time.Second
)

// probeTerminalCatalog reports whether an installed sysc-terminal provides a
// usable catalog. A failed probe is distinct from an absent binary so refresh
// can preserve the last good catalog during a transient launch failure.
func probeTerminalCatalog(lookup func(string) bool) (bool, Catalog, bool) {
	if lookup == nil {
		lookup = func(name string) bool { _, err := resolveTool(name); return err == nil }
	}
	if !lookup("sysc-terminal") {
		return false, Catalog{}, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalCatalogTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, probePath("sysc-terminal"), "--list").CombinedOutput()
	if err != nil {
		return false, Catalog{}, false
	}
	cat := ParseList(string(out))
	if len(cat.Effects) == 0 {
		return false, Catalog{}, false
	}
	return true, cat, true
}

func (e *gslapperEngine) RefreshTerminalCatalog() Capabilities {
	terminal, catalog, ok := probeTerminalCatalog(e.lookup)
	e.mu.Lock()
	if ok {
		e.caps.Terminal = terminal
		e.caps.Catalog = catalog
	}
	caps := e.caps
	e.mu.Unlock()
	return caps
}

func (e *gslapperEngine) Capabilities() Capabilities {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caps
}

func (e *gslapperEngine) ownedProcess(connector string) Process {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.owned[connector]
}

// OwnedExited checks only the process belonging to the requested generation.
// Replacement, restore and disconnect invalidate older observations.
func (e *gslapperEngine) OwnedExited(connector string, generation uint64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closed && e.generations[connector] == generation && processExited(e.owned[connector])
}

func (e *gslapperEngine) lockConnector(connector string) func() {
	e.mu.Lock()
	if e.locks == nil {
		e.locks = map[string]*sync.Mutex{}
	}
	lock := e.locks[connector]
	if lock == nil {
		lock = &sync.Mutex{}
		e.locks[connector] = lock
	}
	e.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func (e *gslapperEngine) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

func (e *gslapperEngine) AdvanceGeneration(connector string, generation uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.generations == nil {
		e.generations = map[string]uint64{}
	}
	if generation > e.generations[connector] {
		e.generations[connector] = generation
	}
}

func (e *gslapperEngine) generationCurrent(job Job) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.generations[job.Connector] == job.Gen
}

func processPID(proc Process) int {
	if proc == nil {
		return 0
	}
	if p, ok := proc.(processPIDer); ok {
		return p.PID()
	}
	return 0
}

func forceStop(proc Process) error {
	if p, ok := proc.(processHardStopper); ok {
		return p.ForceStop()
	}
	return proc.Stop()
}

func (e *gslapperEngine) requestSocket(proc Process, socket, command string, timeout time.Duration) (string, error) {
	if e.requestOwned != nil {
		ctx := e.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		return e.requestOwned(ctx, socket, command, timeout, processPID(proc))
	}
	if e.request == nil {
		return "", errors.New("wallpaper: no IPC requester")
	}
	return e.request(socket, command, timeout)
}

// socketFileIfOwned reports the identity of the socket at path when the
// process we started is the one serving it.
//
// It carries no wallpaper: prefix: the helper knows nothing about the caller,
// and a prefix added here would be doubled by the engine layer that reports
// the failure to the user.
func socketFileIfOwned(path string, proc Process) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("socket path %s is a symlink", path)
	}
	if pid := processPID(proc); pid > 0 {
		peer, err := socketPeerPID(path)
		if err != nil {
			return nil, err
		}
		if peer != pid {
			return nil, fmt.Errorf("socket %s is served by pid %d, want %d", path, peer, pid)
		}
	}
	return info, nil
}

// deadSocketFile reports whether path is a socket file with nothing listening
// behind it, returning the identity observed before the probe. Such a file is
// garbage left by a killed run: connecting is refused, so no process owns it
// and removing it cannot disturb anyone. Any probe that cannot prove the file
// dead counts as live.
func deadSocketFile(path string) (os.FileInfo, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return nil, false
	}
	if _, err := socketPeerPID(path); !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, false
	}
	return info, true
}

func clearDeadSocketIfPresent(connector, path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("wallpaper: stat %s: %w", path, err)
	}
	info, dead := deadSocketFile(path)
	if !dead {
		return fmt.Errorf("wallpaper: %s socket is not owned by this shell", connector)
	}
	if err := removeSocketIfSame(path, info); err != nil {
		return fmt.Errorf("wallpaper: clear stale %s socket: %w", connector, err)
	}
	return nil
}

// removeSocketIfSame removes path only when it is still the file we probed.
//
// Like socketFileIfOwned it reports the failure without a wallpaper: prefix;
// the caller that knows the operation adds it once.
func removeSocketIfSame(path string, expected os.FileInfo) error {
	return removeSocketIfSameWithPeerProbe(path, expected, socketPeerPID)
}

func removeSocketIfSameWithPeerProbe(path string, expected os.FileInfo, peerProbe func(string) (int, error)) error {
	current, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if expected == nil {
		return fmt.Errorf("cannot verify ownership of socket %s", path)
	}
	if !os.SameFile(expected, current) {
		return fmt.Errorf("socket path %s changed while it was stopped", path)
	}
	if expected.Mode()&os.ModeSocket != 0 && current.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("socket path %s changed type while it was stopped", path)
	}
	if current.Mode()&os.ModeSocket != 0 {
		if _, err := peerProbe(path); err == nil {
			return fmt.Errorf("socket path %s changed while it was stopped: still live", path)
		} else if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("cannot verify socket %s is stopped: %w", path, err)
		}
	}
	current, err = os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(expected, current) {
		return fmt.Errorf("socket path %s changed while it was stopped", path)
	}
	if expected.Mode()&os.ModeSocket != 0 && current.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("socket path %s changed type while it was stopped", path)
	}
	return os.Remove(path)
}

func (e *gslapperEngine) socketFile(connector string) os.FileInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.socketFiles[connector]
}

func (e *gslapperEngine) rememberSocket(connector string, proc Process, path string) error {
	info, err := socketFileIfOwned(path, proc)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.owned[connector] != proc {
		return errors.New("process ownership changed while it became ready")
	}
	if e.socketFiles == nil {
		e.socketFiles = map[string]os.FileInfo{}
	}
	if e.sockets == nil {
		e.sockets = map[string]string{}
	}
	e.socketFiles[connector] = info
	e.sockets[connector] = path
	return nil
}

func (e *gslapperEngine) currentSocket(connector string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p := e.sockets[connector]; p != "" {
		return p
	}
	return socketPath(e.dir, connector)
}

func (e *gslapperEngine) actualPrevious(job Job) Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	if active, ok := e.active[job.Connector]; ok {
		job.Previous = active.assignment
		job.HasPrevious = true
		job.PreviousState = active.state
		job.PreviousEngine = active.engine
	}
	return job
}

func (e *gslapperEngine) setActive(connector string, assignment Assignment, state State, engine string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active == nil {
		e.active = map[string]activeWallpaper{}
	}
	e.active[connector] = activeWallpaper{assignment: assignment, state: state, engine: engine}
}

func (e *gslapperEngine) clearActive(connector string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.active, connector)
}

func (e *gslapperEngine) rememberApply(job Job, preview, engine string, state State) {
	assignment := Assignment{
		Kind: job.Kind, Path: job.Path, Effect: job.Effect, Theme: job.Theme, Blur: job.Blur,
		PreviewPath: preview, DesiredPlayback: state,
	}
	if job.Kind == KindEffect {
		assignment.PreviewPath = stillFor(job.Previous)
	}
	e.setActive(job.Connector, assignment, state, engine)
}

var errEngineClosed = errors.New("wallpaper: engine is closed")

// Apply puts one path on one output.
func (e *gslapperEngine) Apply(job Job, set Settings) (string, error) {
	e.AdvanceGeneration(job.Connector, job.Gen)
	if !e.generationCurrent(job) {
		return "", nil
	}
	if job.Kind == KindEffect {
		return e.applyEffect(job, set)
	}
	if err := checkPath(job.Path); err != nil {
		return "", err
	}
	if _, err := os.Stat(job.Path); err != nil {
		return "", fmt.Errorf("wallpaper: %w", err)
	}
	unlock := e.lockConnector(job.Connector)
	defer unlock()
	if !e.generationCurrent(job) {
		return "", nil
	}
	job = e.actualPrevious(job)
	if e.isClosed() {
		return "", errEngineClosed
	}

	caps := e.Capabilities()
	if caps.EngineFor(job.Kind) != EngineGSlapper {
		if job.Kind == KindVideo {
			return "", errors.New("wallpaper: gslapper is not installed, so video cannot play")
		}
		if err := e.stopOwned(job.Connector, e.currentSocket(job.Connector)); err != nil {
			return "", err
		}
		e.clearActive(job.Connector)
		if err := e.startFallback(job.Connector, job.Path); err != nil {
			return "", e.restorePreviousAfterApplyFailure(job, set, err)
		}
		e.rememberApply(job, "", caps.Static(), StateStatic)
		return "", nil
	}

	// A fallback we started is stopped before gSlapper takes the output, so
	// the two never fight over the same surface (D15).
	if err := e.stopFallback(job.Connector); err != nil {
		return "", err
	}

	socket := socketPath(e.dir, job.Connector)
	if owned := e.ownedProcess(job.Connector); owned != nil {
		if cur := e.currentSocket(job.Connector); cur != socket {
			if err := e.stopOwned(job.Connector, cur); err != nil {
				return "", err
			}
		}
	}
	owned := e.ownedProcess(job.Connector)
	_, socketErr := os.Stat(socket)
	switch {
	case socketErr == nil && owned != nil:
		// gSlapper needs --auto-stop to change a video path, so at any other
		// hidden setting the change is known to fail and is not attempted.
		// ponytail: gSlapper 1.5.1 can acknowledge non-fading image
		// changes without repainting. Relaunch until upstream fixes invalidation.
		if e.liveSocket(owned, socket) {
			attemptChange := (job.Kind == KindImage && set.Fade) || (job.Kind == KindVideo && !videoChangeNeedsRestart(set.Hidden))
			if attemptChange {
				reply, err := e.requestSocket(owned, socket, "change "+job.Path, ipcTimeout)
				if err == nil {
					err = checkOK(reply)
					if err == nil {
						preview := e.stillFor(job)
						state := StatePlaying
						if job.Kind == KindImage {
							state = StateStatic
						}
						e.rememberApply(job, preview, EngineGSlapper, state)
						return preview, nil
					}
				}
				if classifyChangeError(err.Error()) == changeKeep {
					return "", fmt.Errorf("wallpaper: change refused: %w", err)
				}
			}
		}
		if err := e.stopOwned(job.Connector, socket); err != nil {
			return "", err
		}
	case socketErr == nil:
		// A socket file with no listener is garbage from a killed run: no
		// process owns it, so unlinking disturbs nobody. A live socket we do
		// not own is still refused (D17/D18).
		// ponytail: a noncooperating binder can still race the final identity-
		// check-to-unlink window; eliminating it needs a protocol shared by every
		// socket creator. Launch re-checks before binding.
		if err := clearDeadSocketIfPresent(job.Connector, socket); err != nil {
			return "", err
		}
	case !os.IsNotExist(socketErr):
		return "", fmt.Errorf("wallpaper: stat %s: %w", socket, socketErr)
	case owned != nil:
		if err := e.stopOwned(job.Connector, socket); err != nil {
			return "", err
		}
	}
	e.clearActive(job.Connector)
	if err := e.launch(job.Connector, socket, launchArgs(set, socket, job.Connector, job.Path)); err != nil {
		return "", e.restorePreviousAfterApplyFailure(job, set, err)
	}
	preview := e.stillFor(job)
	state := StatePlaying
	if job.Kind == KindImage {
		state = StateStatic
	}
	e.rememberApply(job, preview, EngineGSlapper, state)
	return preview, nil
}

// stillFor is the preview a video apply reports back. A still the picker has
// already cached is used as-is; otherwise one frame is extracted on demand so
// a video apply seeds the theme (GH #10). With no extractor, or a failed one,
// the seed is left alone, which is what the design asks for (D15).
func (e *gslapperEngine) stillFor(job Job) string {
	if job.Kind != KindVideo {
		return ""
	}
	still := CachedStillPath(job.Path)
	if still == "" {
		return ""
	}
	if _, err := os.Stat(still); err == nil {
		return still
	}
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := os.MkdirAll(filepath.Dir(still), 0o700); err != nil {
		return ""
	}
	extract := e.extract
	if extract == nil {
		extract = extractVideoStill
	}
	if err := extract(ctx, job.Path, still); err != nil {
		return ""
	}
	return still
}

// launch starts one owned process and waits until it actually answers.
func (e *gslapperEngine) launch(connector, socket string, argv []string) error {
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return fmt.Errorf("wallpaper: mkdir socket dir: %w", err)
	}
	if _, err := os.Lstat(socket); err == nil {
		return fmt.Errorf("wallpaper: %s socket already exists and is not ours", connector)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("wallpaper: stat %s: %w", socket, err)
	}

	name := "process"
	if len(argv) > 0 {
		name = argv[0]
	}
	proc, err := e.spawn(argv)
	if err != nil {
		return fmt.Errorf("wallpaper: launch %s: %w", name, err)
	}
	tracked := watchProcess(proc)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		info, _ := socketFileIfOwned(socket, tracked)
		_ = forceStop(tracked)
		_ = waitProcess(tracked, stopWait)
		_ = removeSocketIfSame(socket, info)
		return errEngineClosed
	}
	e.owned[connector] = tracked
	if e.sockets == nil {
		e.sockets = map[string]string{}
	}
	// Record the intended socket before readiness so Close can remove the
	// correct path even if shutdown interrupts the launch handshake.
	e.sockets[connector] = socket
	e.mu.Unlock()

	if err := e.waitForQuery(tracked, socket, name); err != nil {
		e.abortLaunch(connector, tracked, socket)
		return err
	}
	if err := e.rememberSocket(connector, tracked, socket); err != nil {
		e.abortLaunch(connector, tracked, socket)
		return fmt.Errorf("wallpaper: record %s socket: %w", name, err)
	}
	return nil
}

func (e *gslapperEngine) abortLaunch(connector string, proc Process, socket string) {
	info := e.socketFile(connector)
	if info == nil {
		info, _ = socketFileIfOwned(socket, proc)
	}
	_ = forceStop(proc)
	_ = waitProcess(proc, stopWait)
	_ = removeSocketIfSame(socket, info)
	e.clearOwned(connector, proc)
}

// waitForQuery polls until the new instance answers, the child dies, or the
// budget runs out. The socket file existing is not readiness.
func (e *gslapperEngine) waitForQuery(proc Process, socket, processName string) error {
	var exited <-chan error
	if tracked, ok := proc.(*processWatch); ok {
		exited = tracked.done
	}
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.After(e.readyWait)
	for {
		if ctx.Err() != nil {
			return errEngineClosed
		}
		if reply, err := e.requestSocket(proc, socket, "query", ipcTimeout); err == nil && checkQuery(reply) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errEngineClosed
		case <-exited:
			if said := processSaid(proc); said != "" {
				return fmt.Errorf("wallpaper: %s exited before it was ready: %s", processName, said)
			}
			return fmt.Errorf("wallpaper: %s exited before it was ready", processName)
		case <-deadline:
			return fmt.Errorf("wallpaper: %s did not answer within %s", processName, e.readyWait)
		case <-time.After(e.poll):
		}
	}
}

// liveSocket reports whether our socket for this output answers.
func (e *gslapperEngine) liveSocket(proc Process, socket string) bool {
	if _, err := os.Stat(socket); err != nil {
		return false
	}
	reply, err := e.requestSocket(proc, socket, "query", ipcTimeout)
	return err == nil && checkQuery(reply) == nil
}

// stopOwned ends the wallpaper process on one output: IPC first, then the
// handle we hold, then a bounded wait for the owned process to exit.
//
// There is deliberately no match-by-name step. If the socket outlives both and
// we hold no handle for it, that is reported rather than resolved by killing
// something that merely looks like ours. A socket file with no listener is the
// one exception: no process is behind it, so it is cleared as garbage.
func (e *gslapperEngine) stopOwned(connector, socket string) error {
	e.mu.Lock()
	proc := e.owned[connector]
	e.mu.Unlock()
	if proc == nil {
		if _, err := os.Stat(socket); os.IsNotExist(err) {
			return nil
		}
		if info, dead := deadSocketFile(socket); dead {
			if err := removeSocketIfSame(socket, info); err != nil {
				return fmt.Errorf("wallpaper: %w", err)
			}
			return nil
		}
		return fmt.Errorf("wallpaper: %s still holds %s and is not ours to stop", connector, socket)
	}
	if _, err := os.Stat(socket); err == nil {
		// A socket path can be replaced after the original process starts. Only
		// send lifecycle traffic to the identity we recorded for that process.
		info := e.socketFile(connector)
		current, statErr := os.Lstat(socket)
		if info == nil || (statErr == nil && os.SameFile(info, current)) {
			_, _ = e.requestSocket(proc, socket, "stop", ipcTimeout)
		}
	}

	if !waitProcess(proc, 100*time.Millisecond) {
		if err := forceStop(proc); err != nil {
			return fmt.Errorf("wallpaper: stop process on %s: %w", connector, err)
		}
		if !waitProcess(proc, stopWait) {
			return fmt.Errorf("wallpaper: process on %s did not exit", connector)
		}
	}
	if err := removeSocketIfSame(socket, e.socketFile(connector)); err != nil {
		e.clearOwned(connector, proc)
		return restoreAfterStopError{cause: fmt.Errorf("wallpaper: %w", err)}
	}
	e.clearOwned(connector, proc)
	return nil
}

func (e *gslapperEngine) clearOwned(connector string, proc Process) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.owned[connector] == proc {
		delete(e.owned, connector)
		delete(e.socketFiles, connector)
		delete(e.sockets, connector)
		delete(e.fpsUnsupported, connector)
	}
}

// SetPaused holds or releases playback through IPC.
func (e *gslapperEngine) SetPaused(connector string, paused bool) error {
	unlock := e.lockConnector(connector)
	defer unlock()
	if e.isClosed() {
		return errEngineClosed
	}
	return e.setPausedLocked(connector, paused)
}

// setPausedLocked changes playback while the caller owns the output lock.
func (e *gslapperEngine) setPausedLocked(connector string, paused bool) error {
	if e.ownedProcess(connector) == nil {
		return fmt.Errorf("wallpaper: %s socket is not owned by this shell", connector)
	}
	command := "resume"
	if paused {
		command = "pause"
	}
	socket := e.currentSocket(connector)
	proc := e.ownedProcess(connector)
	reply, err := e.requestSocket(proc, socket, command, ipcPlaybackTimeout)
	if err != nil {
		return err
	}
	if err := checkOK(reply); err != nil {
		return err
	}
	e.mu.Lock()
	active, ok := e.active[connector]
	if ok {
		active.state = StatePlaying
		active.assignment.DesiredPlayback = StatePlaying
		if paused {
			active.state = StatePaused
			active.assignment.DesiredPlayback = StatePaused
		}
		e.active[connector] = active
	}
	e.mu.Unlock()
	return nil
}

// ErrFPSUnsupported reports an engine or engine build that cannot change its
// playback rate. The service falls back to pausing on battery.
var ErrFPSUnsupported = errors.New("wallpaper: this engine cannot change playback rate")

// SetFPS bounds playback rate on an owned sysc-terminal. It only applies to an
// active terminal effect: gSlapper has no live rate control. A build that does
// not know the fps command answers ERR unknown, which is remembered for the
// life of that owned process.
func (e *gslapperEngine) SetFPS(connector string, fps int) error {
	unlock := e.lockConnector(connector)
	defer unlock()
	if e.isClosed() {
		return errEngineClosed
	}
	e.mu.Lock()
	active, ok := e.active[connector]
	e.mu.Unlock()
	if !ok || active.engine != EngineTerminal {
		return ErrFPSUnsupported
	}
	proc := e.ownedProcess(connector)
	if proc == nil {
		return fmt.Errorf("wallpaper: %s socket is not owned by this shell", connector)
	}
	pid := processPID(proc)
	e.mu.Lock()
	cached, cachedKnown := e.fpsUnsupported[connector]
	e.mu.Unlock()
	if cachedKnown && cached == pid {
		return ErrFPSUnsupported
	}
	reply, err := e.requestSocket(proc, e.currentSocket(connector), fmt.Sprintf("fps %d", fps), ipcPlaybackTimeout)
	if err != nil {
		return err
	}
	if err := checkOK(reply); err != nil {
		if strings.Contains(reply, "unknown") {
			e.mu.Lock()
			if e.fpsUnsupported == nil {
				e.fpsUnsupported = map[string]int{}
			}
			e.fpsUnsupported[connector] = pid
			e.mu.Unlock()
			return ErrFPSUnsupported
		}
		return err
	}
	return nil
}

// Restore stops our wallpaper process on one output and puts the last still on
// the static fallback. This is the one place gSlapper-first is deliberately
// given up (D16); with no still the output is simply left empty.
func (e *gslapperEngine) Restore(connector, still string) error {
	unlock := e.lockConnector(connector)
	defer unlock()
	if e.isClosed() {
		return errEngineClosed
	}
	socket := e.currentSocket(connector)
	if err := e.stopOwned(connector, socket); err != nil {
		var stopped stoppedRestoreFailure
		if errors.As(err, &stopped) {
			e.clearActive(connector)
		}
		return err
	}
	e.clearActive(connector)
	if err := e.stopFallback(connector); err != nil {
		return restoreAfterStopError{cause: err}
	}
	if still == "" {
		return nil
	}
	if err := e.startFallback(connector, still); err != nil {
		return restoreAfterStopError{cause: err}
	}
	return nil
}

// startFallback puts one still on one output through awww or swaybg.
//
// The two engines are shaped differently. swaybg owns the surface, so its
// process is recorded and stopped later. awww is a client for awww-daemon: it
// exits at once, so there is no pid worth keeping, its exit status is the only
// evidence the wallpaper was set, and the daemon has to be up first (D16).
func (e *gslapperEngine) startFallback(connector, path string) error {
	caps := e.Capabilities()
	static := caps.Static()
	if static == "" {
		return ErrNoStaticEngine
	}
	argv, err := fallbackArgs(static, path, connector)
	if err != nil {
		return err
	}
	if err := e.stopFallback(connector); err != nil {
		return err
	}

	if fallbackIsOneShot(static) {
		if err := e.ensureAwwwDaemon(); err != nil {
			return err
		}
		return e.runToCompletion(argv)
	}

	proc, err := e.spawn(argv)
	if err != nil {
		return fmt.Errorf("wallpaper: launch %s: %w", static, err)
	}
	tracked := watchProcess(proc)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = tracked.Stop()
		_ = waitProcess(tracked, stopWait)
		return errEngineClosed
	}
	e.fallbacks[connector] = tracked
	e.mu.Unlock()
	return nil
}

// runToCompletion runs a one-shot client and reports a non-zero exit. Without
// this a missing daemon looks like a successful restore and the user is left
// staring at an unchanged desktop with nothing to explain it.
func (e *gslapperEngine) runToCompletion(argv []string) error {
	proc, err := e.spawn(argv)
	if err != nil {
		return fmt.Errorf("wallpaper: launch %s: %w", argv[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.Wait() }()
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(e.readyWait)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("wallpaper: %s: %w", argv[0], err)
		}
		return nil
	case <-ctx.Done():
		_ = proc.Stop()
		select {
		case <-done:
		case <-time.After(closeWait):
		}
		return errEngineClosed
	case <-timer.C:
		_ = proc.Stop()
		select {
		case <-done:
		case <-time.After(stopWait):
		}
		return fmt.Errorf("wallpaper: %s did not finish", argv[0])
	}
}

// ensureAwwwDaemon starts awww-daemon when it is not already answering. A
// daemon someone else started is reused rather than replaced.
func (e *gslapperEngine) ensureAwwwDaemon() error {
	e.awwwMu.Lock()
	defer e.awwwMu.Unlock()
	if e.isClosed() {
		return errEngineClosed
	}
	if e.runToCompletion(awwwQueryArgs()) == nil {
		return nil
	}
	if e.isClosed() {
		return errEngineClosed
	}
	e.mu.Lock()
	previous := e.awww
	e.awww = nil
	e.mu.Unlock()
	stopTracked(previous)
	proc, err := e.spawn(awwwDaemonArgs())
	if err != nil {
		return fmt.Errorf("wallpaper: launch %s: %w", engineAwwwDaemon, err)
	}
	tracked := watchProcess(proc)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		stopTracked(tracked)
		return errEngineClosed
	}
	e.awww = tracked
	e.mu.Unlock()
	deadline := time.Now().Add(e.readyWait)
	for time.Now().Before(deadline) {
		if e.isClosed() {
			e.clearAwww(tracked)
			stopTracked(tracked)
			return errEngineClosed
		}
		if processExited(tracked) {
			e.clearAwww(tracked)
			return errors.New("wallpaper: awww-daemon exited before it was ready")
		}
		time.Sleep(e.poll)
		if e.runToCompletion(awwwQueryArgs()) == nil {
			return nil
		}
	}
	e.clearAwww(tracked)
	stopTracked(tracked)
	return fmt.Errorf("wallpaper: %s did not come up", engineAwwwDaemon)
}

func stopTracked(proc Process) {
	if proc == nil {
		return
	}
	if !processExited(proc) {
		_ = proc.Stop()
	}
	_ = waitProcess(proc, stopWait)
}

func (e *gslapperEngine) clearAwww(proc Process) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.awww == proc {
		e.awww = nil
	}
}

// stopFallback ends only a fallback this process started. A swaybg or awww the
// user is running is left alone.
func (e *gslapperEngine) stopFallback(connector string) error {
	e.mu.Lock()
	proc := e.fallbacks[connector]
	e.mu.Unlock()
	if proc == nil {
		return nil
	}
	if processExited(proc) {
		e.mu.Lock()
		if e.fallbacks[connector] == proc {
			delete(e.fallbacks, connector)
		}
		e.mu.Unlock()
		return nil
	}
	if err := proc.Stop(); err != nil {
		return fmt.Errorf("wallpaper: stop fallback on %s: %w", connector, err)
	}
	if !waitProcess(proc, stopWait) {
		return fmt.Errorf("wallpaper: fallback on %s did not exit", connector)
	}
	e.mu.Lock()
	if e.fallbacks[connector] == proc {
		delete(e.fallbacks, connector)
	}
	e.mu.Unlock()
	return nil
}

// Close stops only wallpaper processes this engine started and waits for their
// Wait calls to finish. The service invokes it during shutdown before waiting
// on in-flight applies, so a readiness wait cannot keep the unit alive.
func (e *gslapperEngine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	cancel := e.cancel
	owned := make(map[string]Process, len(e.owned))
	sockets := make(map[string]os.FileInfo, len(e.socketFiles))
	socketPaths := make(map[string]string, len(e.sockets))
	for connector, proc := range e.owned {
		owned[connector] = proc
		sockets[connector] = e.socketFiles[connector]
		socketPaths[connector] = e.sockets[connector]
	}
	fallbacks := make([]Process, 0, len(e.fallbacks))
	for connector, proc := range e.fallbacks {
		fallbacks = append(fallbacks, proc)
		delete(e.fallbacks, connector)
	}
	awww := e.awww
	e.awww = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	var wg sync.WaitGroup
	for connector, proc := range owned {
		wg.Add(1)
		go func(connector string, proc Process) {
			defer wg.Done()
			socket := socketPaths[connector]
			if socket == "" {
				socket = socketPath(e.dir, connector)
			}
			info := sockets[connector]
			if info == nil {
				info, _ = socketFileIfOwned(socket, proc)
			}
			_ = forceStop(proc)
			_ = waitProcess(proc, closeWait)
			if info == nil {
				info, _ = deadSocketFile(socket)
			}
			_ = removeSocketIfSame(socket, info)
		}(connector, proc)
	}
	for _, proc := range fallbacks {
		wg.Add(1)
		go func(proc Process) {
			defer wg.Done()
			_ = proc.Stop()
			_ = waitProcess(proc, closeWait)
		}(proc)
	}
	if awww != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = awww.Stop()
			_ = waitProcess(awww, closeWait)
		}()
	}
	wg.Wait()
	e.mu.Lock()
	e.owned = map[string]Process{}
	e.mu.Unlock()
}

// osProcess adapts exec.Cmd to Process.
type osProcess struct {
	cmd *exec.Cmd
	// said holds the start of the process's error output, for engines that
	// explain their own failure.
	said *headBuffer
}

// Said is the last line of the error output kept, or empty.
func (p *osProcess) Said() string { return p.said.lastLine() }

// headBuffer keeps the first bytes written and discards the rest, so a
// process that never stops talking costs nothing.
type headBuffer struct {
	mu  sync.Mutex
	buf []byte
}

const headBufferMax = 2048

func (b *headBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p[:min(len(p), headBufferMax-len(b.buf))]...)
	return len(p), nil
}

func (b *headBuffer) lastLine() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(b.buf)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// processSaid is why a process says it stopped, when it left word.
func processSaid(proc Process) string {
	if w, ok := proc.(*processWatch); ok {
		proc = w.Process
	}
	if s, ok := proc.(interface{ Said() string }); ok {
		return s.Said()
	}
	return ""
}

func (p *osProcess) Wait() error { return p.cmd.Wait() }

func (p *osProcess) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Stop signals the process group we created, so a wallpaper engine that forked
// helpers takes them with it.
func (p *osProcess) Stop() error {
	if p.cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

// ForceStop avoids gSlapper's signal-handler cleanup, which crashed on the
// laptop during service shutdown. Assignments belong to the shell and
// gSlapper runs with --no-save-state, so there is no child state to flush.
func (p *osProcess) ForceStop() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}

// spawnDetached starts one engine in its own process group with no streams
// attached, so it neither writes into the shell's output nor dies with a
// terminal. sysc-terminal is the exception: it prints one line saying why it
// could not start, and the shell keeps that to show.
func spawnDetached(argv []string) (Process, error) {
	if len(argv) == 0 {
		return nil, errors.New("wallpaper: empty argv")
	}
	argv = spawnName(argv)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	proc := &osProcess{cmd: cmd}
	if filepath.Base(argv[0]) == "sysc-terminal" {
		proc.said = &headBuffer{}
		cmd.Stderr = proc.said
		// Wait also waits for the stream to close; a child that inherited it
		// must not keep an exit from being seen.
		cmd.WaitDelay = time.Second
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return proc, nil
}

// fallbackProcess returns the persistent fallback we started for one output,
// or nil when there is none (a one-shot client leaves no handle).
func (e *gslapperEngine) fallbackProcess(connector string) Process {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fallbacks[connector]
}
