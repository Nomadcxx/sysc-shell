package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// The automatic-restart policy.
const (
	// MaxAutoStarts is how many starts one plugin gets inside RestartWindow.
	MaxAutoStarts = 3
	// RestartWindow is the rolling failure window.
	RestartWindow = 60 * time.Second
	// StableRun is how long a process must run before its life is taken as
	// evidence that it works. A plugin that has run this long and then dies is
	// not a crash loop.
	StableRun = 5 * time.Minute
)

// State is the lifecycle state the manager shows for one plugin.
type State string

const (
	// StateDisabled is not running, by the user's choice or before a start.
	StateDisabled State = "disabled"
	// StateStarting is between the process starting and the handshake.
	StateStarting State = "starting"
	// StateRunning is handshaken and serving views.
	StateRunning State = "running"
	// StateDegraded is running but suppressed for exceeding a budget.
	StateDegraded State = "degraded"
	// StateFailed is stopped after exhausting its restart budget, or after a
	// fault a restart could not fix.
	StateFailed State = "failed"
	// StateIncompatible is a plugin speaking a protocol this shell does not.
	// It is separate from failed because it is permanent: another start would
	// produce the same answer.
	StateIncompatible State = "incompatible"
	// StateMissingDependency is a valid plugin whose declared command is not
	// installed. It stays visible so the user can see what to install.
	StateMissingDependency State = "missing-dependency"
)

// Status is one plugin's state as the manager renders it.
type Status struct {
	State State
	PID   int
	// Failure is the last reason, empty while healthy.
	Failure string
	// Starts counts process starts in the current failure window.
	Starts int
	// Stderr is the retained tail from the most recent process.
	Stderr []byte
	// Since is when the current state began.
	Since time.Time
	// Consent is the most recent start's answer against the recorded
	// approval. Its zero value means no start has checked one.
	Consent ConsentVerdict
	// Boundary is what the most recent start runs inside.
	Boundary Boundary
}

// RuntimeOptions configures one runtime.
type RuntimeOptions struct {
	Supported        []Capability
	Limits           v1.Limits
	HandshakeTimeout time.Duration
	ShutdownGrace    time.Duration
	// SessionEnded runs once after a live helper session ends, before any
	// automatic restart. Stop invokes it when it closes a live session.
	SessionEnded func(session uint64)
	// SessionStarted runs after every successful launch, with the new
	// session live and no lock held. A started process knows nothing about
	// the views the host still holds, so on a restart the host must
	// re-announce them; on a first start there are none and the host does
	// nothing.
	SessionStarted func(session uint64)
	// Launcher is the binary that applies a plugin's boundary and executes
	// it (see LaunchFlag). Empty starts the plugin directly, unbounded.
	Launcher string
	// StateDir is the root holding every plugin's state directory, the one
	// place outside its own directory a confined plugin may always write.
	StateDir string
	// SystemPaths replaces the system directories a confined plugin may
	// reach. Nil uses the real ones; a test narrows them so its own
	// temporary files are outside the boundary it checks.
	SystemPaths []PathRule
	// Consent looks up the approval recorded for a copy. Every start
	// compares the copy's bytes with it, and a copy that changed starts with
	// no capabilities. Nil skips the check.
	Consent ConsentLookup
	// Now is the clock, injected so restart policy is testable without
	// waiting out a sixty-second window.
	Now func() time.Time
}

func (o RuntimeOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Runtime supervises one enabled plugin across restarts.
//
// It owns the answer to "should we try again", which the Supervisor
// deliberately does not: a start that failed and a plugin that should be given
// up on are different questions, and keeping them apart is what lets a
// permanent fault stop the loop immediately while a transient one gets its
// budget.
type Runtime struct {
	candidate Candidate
	opts      RuntimeOptions
	messages  chan RuntimeMessage
	// out queues host→plugin writes so callers never touch the plugin's
	// stdin pipe directly: a plugin that stops draining would otherwise
	// block whoever sent last — including the shell's main loop, which
	// freezes the whole desktop. pumpOut is the only writer, so order is
	// preserved; sendQueueDepth bounds what a stalled plugin can hold.
	out chan outItem // current session's queue; nil when none

	mu            sync.Mutex
	state         State
	since         time.Time
	failure       string
	starts        int
	sessionSeq    uint64
	stderr        []byte
	consent       ConsentVerdict
	boundary      Boundary
	paths         []PathRule // the enforced filesystem rules; nil when the plugin is not confined
	session       *Session
	sessionCancel context.CancelFunc
	disp          *Dispatcher
	early         []earlyCall
	budget        *restartBudget
	// generation rises on every deliberate stop, so a supervise goroutine
	// belonging to a previous life cannot restart a plugin the user disabled.
	generation int
	stopping   bool
}

// RuntimeMessage ties one plugin message to the process session that sent it.
// A restarted process can restart its own revision counters, so consumers use
// this host-local sequence to discard queued messages from an older session.
type RuntimeMessage struct {
	Session uint64
	Message v1.Message
}

// NewRuntime returns a stopped runtime for one discovered candidate.
func NewRuntime(c Candidate, opts RuntimeOptions) *Runtime {
	r := &Runtime{
		candidate: c,
		opts:      opts,
		messages:  make(chan RuntimeMessage, 32),
		state:     StateDisabled,
		since:     opts.now(),
		budget:    newRestartBudget(),
	}
	return r
}

// sendQueueDepth bounds queued host→plugin messages. Overflow is reported,
// never absorbed by blocking the sender; a plugin that cannot drain 256
// messages has bigger problems than a dropped view resync.
const sendQueueDepth = 256

// errSendQueueFull means a stalled plugin has not drained the queue.
var errSendQueueFull = errors.New("plugin: send queue full")

// outItem is one queued write, or, with flushed set, a barrier that Stop
// waits on.
type outItem struct {
	m       v1.Message
	flushed chan struct{}
}

// stopFlushTimeout bounds how long Stop waits for queued messages to reach
// the plugin before closing it; a stalled plugin must not hold Stop forever.
const stopFlushTimeout = time.Second

// pumpOut is a session's only writer to the plugin's standard input. It may
// block on a stalled plugin; that is the point — no caller of Send ever can.
// It ends with the session: closing the session closes stdin, which also
// wakes a blocked write.
func (r *Runtime) pumpOut(ctx context.Context, sess *Session, q <-chan outItem) {
	for {
		select {
		case <-ctx.Done():
			// Retire this queue under the same lock Send and flushOut use to
			// enqueue. That orders their last write with the final drain below.
			r.mu.Lock()
			if r.out == q {
				r.out = nil
			}
			r.mu.Unlock()
			// Close any barrier still queued: a Stop racing this exit must
			// not wait out stopFlushTimeout for a pump that is gone.
			for {
				select {
				case it := <-q:
					if it.flushed != nil {
						close(it.flushed)
					}
				default:
					return
				}
			}
		case it := <-q:
			if it.flushed != nil {
				close(it.flushed)
				continue
			}
			_ = sess.Send(it.m)
		}
	}
}

// flushOut waits, boundedly, for everything queued so far to be written.
func (r *Runtime) flushOut() {
	r.mu.Lock()
	q := r.out
	sess := r.session
	if q == nil || sess == nil {
		r.mu.Unlock()
		// A queue without its pump means the session is gone or going;
		// there is nothing to flush into.
		return
	}
	barrier := outItem{flushed: make(chan struct{})}
	select {
	case q <- barrier:
		r.mu.Unlock()
	default:
		r.mu.Unlock()
		return
	}
	select {
	case <-barrier.flushed:
	case <-time.After(stopFlushTimeout):
	}
}

// Messages carries what the plugin sends after its handshake, except host
// calls: those are answered by the dispatcher under their own session's
// context and never queued here (gh #66). The read loop has to put the rest
// somewhere, and delivering it is the only alternative to discarding a view
// the plugin meant the user to see.
func (r *Runtime) Messages() <-chan RuntimeMessage { return r.messages }

// earlyCall is a host.call that arrived before SetCalls. It keeps the session
// it belongs to, so answering it later is bound to that session's lifetime.
type earlyCall struct {
	ctx  context.Context
	sess *Session
	call *v1.HostCall
}

// maxEarlyCalls bounds the calls held between Start and SetCalls.
const maxEarlyCalls = 32

// SetCalls attaches the host-call dispatcher. Calls are answered off the
// shell's message pump so a slow notify cannot stall view updates. Calls that
// arrived since Start are answered now, under their own session's context.
func (r *Runtime) SetCalls(d *Dispatcher) {
	r.mu.Lock()
	r.disp = d
	early := r.early
	r.early = nil
	r.mu.Unlock()
	for _, e := range early {
		go r.answer(e.ctx, e.sess, d, e.call)
	}
}

// Send queues one host message for the plugin's stdin writer. It never
// blocks on the plugin: the shell's main loop sends here, and a stalled
// plugin must not be able to stall the desktop with it.
func (r *Runtime) Send(m v1.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.out
	if q == nil {
		return errors.New("plugin: not running")
	}
	select {
	case q <- outItem{m: m}:
		return nil
	default:
		return errSendQueueFull
	}
}

// Allows reports whether the live session was granted c.
func (r *Runtime) Allows(c Capability) bool {
	r.mu.Lock()
	sess := r.session
	r.mu.Unlock()
	if sess == nil {
		return false
	}
	return sess.Allows(c)
}

// Manifest is the validated declaration this runtime serves.
func (r *Runtime) Manifest() Manifest { return r.candidate.Manifest }

// Protocol reports the version the live session negotiated.
//
// It is the version the plugin's own decoder was built for, so it decides
// which host messages that plugin can read: a host answer the plugin does not
// know would fail its read instead of reaching it.
func (r *Runtime) Protocol() v1.Version {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session == nil {
		return v1.Version{}
	}
	return r.session.Protocol
}

// CanBrowse reports whether the host's file browser may show this plugin the
// resolved tree at path (rulesBrowsable). A plugin the kernel does not
// confine can already read anything the user can, so it may browse anywhere.
func (r *Runtime) CanBrowse(path string) bool {
	r.mu.Lock()
	paths := r.paths
	r.mu.Unlock()
	return paths == nil || rulesBrowsable(paths, path)
}

// Status reports the current lifecycle state.
func (r *Runtime) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{
		State:    r.state,
		Failure:  r.failure,
		Starts:   r.starts,
		Stderr:   r.stderr,
		Since:    r.since,
		Consent:  r.consent,
		Boundary: r.boundary,
	}
	if r.session != nil {
		st.PID = r.session.PID()
		if len(st.Stderr) == 0 {
			st.Stderr = r.session.Stderr()
		}
	}
	return st
}

// Start launches the plugin and supervises it.
//
// A candidate that cannot run is refused with the state that says why, rather
// than started and allowed to fail: a missing dependency and a malformed
// manifest are conditions the user has to act on, and a restart cannot change
// either.
func (r *Runtime) Start(ctx context.Context) error {
	if r.candidate.Err != nil {
		r.setState(StateFailed, r.candidate.Err.Error())
		return fmt.Errorf("plugin: %s was rejected during discovery: %w", r.candidate.Dir, r.candidate.Err)
	}
	if missing := r.candidate.MissingCommands; len(missing) > 0 {
		reason := fmt.Sprintf("needs %v, which %s not installed", missing, plural(len(missing), "is", "are"))
		r.setState(StateMissingDependency, reason)
		return fmt.Errorf("plugin: %s %s", r.candidate.Manifest.ID, reason)
	}

	r.mu.Lock()
	r.stopping = false
	r.mu.Unlock()
	return r.launch(ctx)
}

// Retry restarts a plugin after the user asked for it.
//
// An explicit decision resets the budget the automatic restarts spent. The
// budget exists to stop the shell looping on its own, not to make a user argue
// with it after they have fixed something.
func (r *Runtime) Retry(ctx context.Context) error {
	r.Stop()
	r.mu.Lock()
	r.budget = newRestartBudget()
	r.starts = 0
	r.failure = ""
	r.mu.Unlock()
	return r.Start(ctx)
}

// launch performs one start attempt and, on success, supervises the session.
func (r *Runtime) launch(ctx context.Context) error {
	now := r.opts.now()

	r.mu.Lock()
	if !r.budget.allow(now) {
		r.mu.Unlock()
		reason := fmt.Sprintf("stopped after %d starts within %v", MaxAutoStarts, RestartWindow)
		r.setState(StateFailed, reason)
		return errors.New("plugin: " + reason)
	}
	r.starts++
	generation := r.generation
	r.mu.Unlock()

	r.setState(StateStarting, "")

	supported := r.opts.Supported
	if r.opts.Consent != nil {
		verdict := VerifyConsent(r.candidate.Manifest, r.candidate.Source, r.opts.Consent)
		r.mu.Lock()
		r.consent = verdict
		r.mu.Unlock()
		if !verdict.Grants() {
			supported = nil
		}
	}
	m := r.candidate.Manifest
	boundary, confine := boundaryOf(m, r.opts.Launcher, LandlockABI())
	var paths []PathRule
	var env []string
	if confine {
		system := r.opts.SystemPaths
		if system == nil {
			system = systemPaths()
		}
		home, _ := os.UserHomeDir()
		runtimeDir := pluginRuntimeDir(os.Getenv("XDG_RUNTIME_DIR"), m.ID)
		sockets, socketEnv, unresolved := resolveSockets(m.Filesystem.Sockets, os.Getenv)
		for _, name := range unresolved {
			slog.Info("plugin socket not available this session", "plugin", m.ID, "socket", name)
		}
		paths = pathRules(m, r.opts.StateDir, runtimeDir, home, sockets, system)
		env = confinedEnvironment(pluginEnvironment(), runtimeDir, socketEnv)
	}
	r.mu.Lock()
	r.boundary = boundary
	r.paths = paths
	r.mu.Unlock()
	sup := &Supervisor{
		Manifest:         r.candidate.Manifest,
		Launcher:         r.opts.Launcher,
		Paths:            paths,
		Env:              env,
		Supported:        supported,
		Limits:           r.opts.Limits,
		HandshakeTimeout: r.opts.HandshakeTimeout,
		ShutdownGrace:    r.opts.ShutdownGrace,
	}
	// The plugin's process runs under the session's context, not the host's.
	// A host context that ends takes the plugin process down with it, and a
	// plugin killed that way never gets to stop what it owns: the recorder's
	// backend would keep recording the screen with nobody left to stop it.
	// The session context ends when the runtime stops the plugin, which
	// happens after the plugin has been asked to stop.
	sessionCtx, cancelSession := context.WithCancel(context.WithoutCancel(ctx))
	sess, err := sup.Start(sessionCtx)
	if err != nil {
		cancelSession()
		var incompatible *IncompatibleError
		if errors.As(err, &incompatible) {
			r.setState(StateIncompatible, err.Error())
			return err
		}
		r.setState(StateFailed, err.Error())
		return err
	}

	r.mu.Lock()
	if r.generation != generation || r.stopping {
		// The user disabled this plugin while it was starting.
		r.mu.Unlock()
		// The plugin is asked to stop before its context ends: a plugin
		// killed by its own context never gets to stop what it owns.
		sess.Close()
		cancelSession()
		return nil
	}
	r.sessionSeq++
	session := r.sessionSeq
	q := make(chan outItem, sendQueueDepth)
	r.session = sess
	r.sessionCancel = cancelSession
	r.out = q
	r.mu.Unlock()
	go r.pumpOut(sessionCtx, sess, q)

	r.setState(StateRunning, "")
	if r.opts.SessionStarted != nil {
		r.opts.SessionStarted(session)
	}
	go r.supervise(ctx, sessionCtx, cancelSession, sess, generation, session)
	return nil
}

// supervise drains the plugin's output and decides what a dead process means.
//
// It runs outside the runtime's mutex. A plugin's writes are its own business;
// holding the lock across them would let one slow process stall every status
// read the manager makes.
func (r *Runtime) supervise(ctx, sessionCtx context.Context, cancel context.CancelFunc, sess *Session, generation int, session uint64) {
	var readErr error
	for {
		msg, err := sess.Recv()
		if err != nil {
			readErr = err
			break
		}
		if call, ok := msg.(*v1.HostCall); ok {
			r.mu.Lock()
			d := r.disp
			overflow := false
			if d == nil {
				if len(r.early) < maxEarlyCalls {
					r.early = append(r.early, earlyCall{sessionCtx, sess, call})
				} else {
					overflow = true
				}
			}
			r.mu.Unlock()
			if d != nil {
				go r.answer(sessionCtx, sess, d, call)
			}
			if overflow {
				// Every call gets exactly one reply; a dropped one would leave
				// the plugin waiting on its id until the session ends.
				reply := failReply(call.ID, "too many host calls before the host was ready")
				r.sendReply(sess, &reply)
			}
			// A call is never a view update: it is answered under its own
			// session's context, never queued for the consumer (gh #66).
			continue
		}
		select {
		case r.messages <- RuntimeMessage{Session: session, Message: msg}:
		case <-sessionCtx.Done():
			// Stop (or a lost start race) ended this session. A consumerless
			// publish must not outlive it: parent ctx stays alive for the
			// whole host, so without this the goroutine leaks on a full
			// messages buffer (gh #58).
			return
		case <-ctx.Done():
			return
		}
	}

	reason := sess.Close()
	cancel()
	stderr := sess.Stderr()
	ended := r.opts.now()

	r.mu.Lock()
	stale := r.generation != generation || r.stopping
	if !stale {
		r.session = nil
		r.sessionCancel = nil
		// The pump exited with the session. Leaving the queue wired would
		// let Send accept messages no pump reads and make Stop wait out
		// stopFlushTimeout for a barrier no pump closes.
		r.out = nil
		r.stderr = stderr
		r.budget.ranSteadily(sess.Started(), ended)
	}
	r.mu.Unlock()
	if stale {
		return
	}
	if r.opts.SessionEnded != nil {
		r.opts.SessionEnded(session)
	}

	if errors.Is(readErr, ErrFlooding) {
		// The session is already closed. Degraded, not failed: the plugin is
		// intact and a retry can start it again, but it does not get to
		// restart itself around a budget it just ignored.
		r.setState(StateDegraded, "exceeded its update budget")
		return
	}
	if sess.stalled.Load() {
		r.setState(StateDegraded, "stopped reading the host's replies")
		return
	}
	// The exit watcher closes the standard output to unblock a read that a
	// descendant's copy of the pipe would hold forever. That is end of
	// session, not a protocol fault, and the restart budget must apply.
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, os.ErrClosed) {
		r.setState(StateFailed, fmt.Sprintf("plugin protocol error: %v", readErr))
		return
	}
	if reason.Kind == ExitOrderly {
		// The plugin chose to stop. That is not a fault to restart around.
		r.setState(StateDisabled, "")
		return
	}
	r.setState(StateFailed, reason.String())
	if ctx.Err() != nil {
		return
	}
	// launch reports its own state; a denied budget is already StateFailed.
	_ = r.launch(ctx)
}

// Stop ends the plugin. It is safe to call on a runtime that is not running.
func (r *Runtime) Stop() {
	r.flushOut()
	r.mu.Lock()
	r.stopping = true
	r.generation++
	sess := r.session
	cancelSession := r.sessionCancel
	session := r.sessionSeq
	r.session = nil
	r.sessionCancel = nil
	r.out = nil
	r.early = nil
	r.mu.Unlock()

	// The plugin is asked to stop before its context ends. A context that
	// ends first takes the plugin process down, and a plugin killed that way
	// cannot stop what it owns, so the order here is the difference between
	// a plugin that cleans up after itself and one that leaves a process
	// behind with nobody left to own it.
	if sess != nil {
		sess.Close()
		r.mu.Lock()
		r.stderr = sess.Stderr()
		r.mu.Unlock()
		if r.opts.SessionEnded != nil {
			r.opts.SessionEnded(session)
		}
	}
	if cancelSession != nil {
		cancelSession()
	}
	r.setState(StateDisabled, "")
}

func (r *Runtime) answer(ctx context.Context, sess *Session, d *Dispatcher, call *v1.HostCall) {
	reply := d.Handle(ctx, call)
	r.sendReply(sess, &reply)
}

// sendReply queues a reply for the session's writer and never blocks. A reply
// cannot be dropped the way a view update can, so a plugin that leaves the
// queue full has its session ended: it asked and is not reading the answers.
func (r *Runtime) sendReply(sess *Session, reply *v1.HostReply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session != sess || r.stopping || r.out == nil {
		return
	}
	select {
	case r.out <- outItem{m: reply}:
	default:
		if sess.stalled.CompareAndSwap(false, true) {
			go sess.Close()
		}
	}
}

// markFailed records a fault the runtime did not produce itself.
func (r *Runtime) markFailed(reason string) { r.setState(StateFailed, reason) }

func (r *Runtime) setState(s State, failure string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = s
	r.since = r.opts.now()
	// A healthy state clears the previous reason; a fault keeps whichever
	// explanation the caller had.
	if failure != "" || s == StateRunning || s == StateDisabled || s == StateStarting {
		r.failure = failure
	}
}

// restartBudget bounds automatic restarts to MaxAutoStarts inside a rolling
// RestartWindow.
//
// It records start times rather than failures because the thing to bound is
// how often the shell spawns a process, not how many ways one can fail.
type restartBudget struct {
	starts []time.Time
}

func newRestartBudget() *restartBudget { return &restartBudget{} }

// allow reports whether a start may happen now, and records it if so.
func (b *restartBudget) allow(now time.Time) bool {
	cutoff := now.Add(-RestartWindow)
	kept := b.starts[:0]
	for _, t := range b.starts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	b.starts = kept
	if len(b.starts) >= MaxAutoStarts {
		return false
	}
	b.starts = append(b.starts, now)
	return true
}

// ranSteadily clears the window when a process lived long enough to count as
// working. Without it, three quick failures at startup would hold against a
// plugin that then ran all day.
func (b *restartBudget) ranSteadily(started, ended time.Time) {
	if ended.Sub(started) >= StableRun {
		b.starts = nil
	}
}
