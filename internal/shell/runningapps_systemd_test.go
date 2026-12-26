package shell

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/niri"
	"github.com/Nomadcxx/sysc-shell/internal/services"
)

func TestRunningAppScopeAppIDsMapsFoldedSteamGames(t *testing.T) {
	t.Parallel()
	slot := runningAppSlot{
		Key: "steam",
		Members: []niri.Window{
			{ID: 80, AppID: "steam"},
			{ID: 81, AppID: "steam_app_123"},
			{ID: 82, AppID: "steam_app_456"},
		},
		SteamGameIDs: map[uint64]struct{}{81: {}, 82: {}},
	}
	if got := runningAppScopeAppIDs(slot); len(got) != 1 || got[0] != "steam" {
		t.Fatalf("scope app IDs = %v, want [steam]", got)
	}
}

func TestAppScopeUnitMatchesExactEscapedIDAndPID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		unit string
		want bool
	}{
		{"app-niri-steam-545355.scope", true},
		{"app-steam-545355.scope", true},
		{"app-niri-steam-1.scope", true},
		{"app-niri-steam-0.scope", false},
		{"app-niri-steam-x.scope", false},
		{"app-niri-steam-545355.service", false},
		{"app-niri-steamer-545355.scope", false},
		{"app-niri-steam-545355-extra.scope", false},
	} {
		t.Run(tc.unit, func(t *testing.T) {
			if got := appScopeUnitMatchesAppID("steam", tc.unit); got != tc.want {
				t.Fatalf("match(%q) = %t, want %t", tc.unit, got, tc.want)
			}
		})
	}
	if !appScopeUnitMatchesAppID(`brave\x2dorigin\x2dnightly`, `app-niri-brave\x2dorigin\x2dnightly-4009582.scope`) {
		t.Fatal("escaped desktop app ID did not match its Niri scope")
	}
	if !appScopeUnitMatchesAppID("discord", "app-discord-3740209.scope") {
		t.Fatal("plain app scope did not match its exact app ID")
	}
}

func TestAppScopeUnitMatchesOnlyExactWindowPID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		unit string
		want bool
	}{
		{"app-niri-sh-3740209.scope", true},
		{"app-discord-3740209.scope", false},
		{"app-niri-unrelated-3740210.scope", false},
		{"app-niri-sh-03740209.scope", false},
		{"app-niri-sh-0.scope", false},
		{"app-niri-sh-3740209.service", false},
		{"user-3740209.scope", false},
	} {
		t.Run(tc.unit, func(t *testing.T) {
			if got := appScopeUnitMatchesWindowPID(3740209, tc.unit); got != tc.want {
				t.Fatalf("match(%q) = %t, want %t", tc.unit, got, tc.want)
			}
		})
	}
}

func TestRunningAppsMenuForceQuitStopsScopesByIDAndWindowPID(t *testing.T) {
	t.Parallel()
	reg, bar := steamMenuReg(t)
	reg.UpdateNiri(niri.Snapshot{Windows: []niri.Window{{
		ID: 80, AppID: "discord", Pid: 3740209, Title: "Discord",
	}}})
	if !bar.onAction("running-app:discord", buttonRight) {
		t.Fatal("Discord menu did not open")
	}
	host := reg.runningMenu
	w, height := host.size()
	if err := host.configure(w, height, 120); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan string, 2)
	reg.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return "discord\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			return strings.Join([]string{
				"app-discord-3740209.scope loaded active running app-discord-3740209.scope",
				"app-niri-sh-3740209.scope loaded active running app-niri-sh-3740209.scope",
				"app-niri-unrelated-3740210.scope loaded active running app-niri-unrelated-3740210.scope",
			}, "\n"), nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			uid := os.Getuid()
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=/user.slice/user-%d.slice/user@%d.service/app.slice/%s\n",
				unit, uid, uid, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	reg.forceQuitRunningAppScope = func(unit string) error {
		stopped <- unit
		return nil
	}

	forceQuit := findAction(host.root, "running-app-force-quit")
	if forceQuit == nil {
		t.Fatal("app-level force-quit row missing")
	}
	host.choose(host.hitRows[forceQuit.Action])
	confirm := findAction(host.root, "running-app-force-quit-confirm")
	if confirm == nil {
		t.Fatal("force-quit confirmation action missing")
	}
	host.choose(host.hitRows[confirm.Action])

	got := map[string]bool{}
	for range 2 {
		select {
		case unit := <-stopped:
			got[unit] = true
		case <-time.After(time.Second):
			t.Fatalf("killed scopes = %v, want app and launch scopes", got)
		}
	}
	for _, unit := range []string{"app-discord-3740209.scope", "app-niri-sh-3740209.scope"} {
		if !got[unit] {
			t.Errorf("scope %q was not stopped; got %v", unit, got)
		}
	}
}

func TestNiriAppScopeValidationRequiresActiveControlGroupInUserAppSlice(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	unit := "app-niri-steam-545355.scope"
	valid := niriAppScopeProperties{
		ID: unit, LoadState: "loaded", ActiveState: "active", KillMode: "control-group",
		ControlGroup: fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/%s", uid, uid, unit),
	}
	if err := validateNiriAppScopeProperties(uid, unit, valid); err != nil {
		t.Fatalf("valid scope rejected: %v", err)
	}
	for _, mutate := range []struct {
		name string
		edit func(*niriAppScopeProperties)
	}{
		{"wrong ID", func(p *niriAppScopeProperties) { p.ID = "app-niri-steamer-545355.scope" }},
		{"not loaded", func(p *niriAppScopeProperties) { p.LoadState = "not-found" }},
		{"inactive", func(p *niriAppScopeProperties) { p.ActiveState = "inactive" }},
		{"mixed kill mode", func(p *niriAppScopeProperties) { p.KillMode = "mixed" }},
		{"outside app slice", func(p *niriAppScopeProperties) {
			p.ControlGroup = "/user.slice/user-1000.slice/user@1000.service/session.slice/other.scope"
		}},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			props := valid
			mutate.edit(&props)
			if err := validateNiriAppScopeProperties(uid, unit, props); err == nil {
				t.Fatal("unsafe scope properties were accepted")
			}
		})
	}
}

func TestForceQuitRunningAppScopesValidatesAllExactTargetsBeforeKilling(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	reg.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return "steam\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			return strings.Join([]string{
				"app-niri-steam-545355.scope loaded active running app-niri-steam-545355.scope",
				"app-niri-steam-545356.scope loaded active running app-niri-steam-545356.scope",
				"app-niri-steamer-545357.scope loaded active running app-niri-steamer-545357.scope",
				"app-niri-steam-545358.service loaded active running app-niri-steam-545358.service",
			}, "\n"), nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			killMode := "control-group"
			if strings.Contains(unit, "545356") {
				killMode = "mixed"
			}
			uid := os.Getuid()
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=%s\nControlGroup=/user.slice/user-%d.slice/user@%d.service/app.slice/%s\n",
				unit, killMode, uid, uid, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	var stopped []string
	reg.forceQuitRunningAppScope = func(unit string) error {
		stopped = append(stopped, unit)
		return nil
	}
	if err := reg.forceQuitRunningAppScopes([]string{"steam"}, nil); err == nil {
		t.Fatal("mixed KillMode scope did not reject the whole operation")
	}
	if len(stopped) != 0 {
		t.Fatalf("killed scopes = %v, want none when any target is unsafe", stopped)
	}
}

func TestForceQuitRunningAppScopesTargetsOnlyValidatedExactScope(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	reg.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return "steam\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			return "app-niri-steam-545355.scope loaded active running app-niri-steam-545355.scope\napp-niri-steamer-545356.scope loaded active running app-niri-steamer-545356.scope\n", nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			uid := os.Getuid()
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=/user.slice/user-%d.slice/user@%d.service/app.slice/%s\n",
				unit, uid, uid, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	var stopped []string
	reg.forceQuitRunningAppScope = func(unit string) error {
		stopped = append(stopped, unit)
		return nil
	}
	if err := reg.forceQuitRunningAppScopes([]string{"steam"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "app-niri-steam-545355.scope" {
		t.Fatalf("killed scopes = %v, want only exact Steam app scope", stopped)
	}
}

func installRunningAppScopeTestCommands(r *Registry, stop func(string) error) {
	r.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return argv[len(argv)-1] + "\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			unit := "app-niri-steam-545355.scope"
			return unit + " loaded active running " + unit + "\n", nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			uid := os.Getuid()
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=/user.slice/user-%d.slice/user@%d.service/app.slice/%s\n",
				unit, uid, uid, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	r.forceQuitRunningAppScope = stop
}

func TestAppScopeUnitFromProcCgroup(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	appSlice := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/", uid, uid)
	for _, tc := range []struct {
		name string
		line string
		want string
	}{
		{"Steam launcher scope", "0::" + appSlice + "app-niri-steam-3743000.scope", "app-niri-steam-3743000.scope"},
		{"legacy app scope", "0::" + appSlice + "app-discord-3431535.scope", "app-discord-3431535.scope"},
		{"wrong slice", fmt.Sprintf("0::/user.slice/user-%d.slice/user@%d.service/session.slice/app-niri-steam-3743000.scope", uid+1, uid+1), ""},
		{"nested cgroup", "0::" + appSlice + "app-niri-steam-3743000.scope/child.scope", ""},
		{"non-app scope", "0::" + appSlice + "session-1.scope", ""},
		{"malformed PID suffix", "0::" + appSlice + "app-niri-steam-x.scope", ""},
		{"zero PID suffix", "0::" + appSlice + "app-niri-steam-0.scope", ""},
		{"service unit", "0::" + appSlice + "app-niri-steam-3743000.service", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := appScopeUnitFromProcCgroup(uid, tc.line+"\n")
			if tc.want == "" {
				if ok {
					t.Fatalf("unit = %q, want no scope", got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("unit = %q, ok = %t, want %q", got, ok, tc.want)
			}
		})
	}
}

func TestForceQuitRunningAppScopesFindsContainingProcessCgroup(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	uid := os.Getuid()
	reg.readProcessCgroup = func(pid int) (string, error) {
		if pid != 3746511 {
			t.Fatalf("read cgroup for PID %d, want Steam client PID 3746511", pid)
		}
		return fmt.Sprintf("0::/user.slice/user-%d.slice/user@%d.service/app.slice/app-niri-steam-3743000.scope\n", uid, uid), nil
	}
	reg.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return "xwayland-mismatched-app-id\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			return "app-niri-steam-3743000.scope loaded active running app-niri-steam-3743000.scope\n", nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=/user.slice/user-%d.slice/user@%d.service/app.slice/%s\n",
				unit, uid, uid, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	var stopped []string
	reg.forceQuitRunningAppScope = func(unit string) error {
		stopped = append(stopped, unit)
		return nil
	}

	if err := reg.forceQuitRunningAppScopes([]string{"xwayland-mismatched-app-id"}, []int{3746511}); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "app-niri-steam-3743000.scope" {
		t.Fatalf("killed scopes = %v, want containing Steam scope only", stopped)
	}
}

// x11SteamFixture is the live process tree of Steam started from the
// launcher, with Enlisted running inside it. Niri reports xwayland-satellite
// (5715) as the PID of every X11 window, and the launcher's activation-token
// wrapper names the scope after env rather than steam.
func x11SteamFixture(t *testing.T, reg *Registry) (stopped *[]string, signalled *[]services.ProcessIdentity) {
	t.Helper()
	uid := os.Getuid()
	appSlice := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/", uid, uid)
	steamScope := "app-niri-env-308887.scope"
	browserScope := "app-org.chromium.Chromium-1761596.scope"
	type proc struct {
		pid, ppid  int
		name, exe  string
		cgroupPath string
	}
	procs := []proc{
		{5715, 5262, "xwayland-satell", "/usr/bin/xwayland-satellite",
			fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/session.slice/niri.service", uid, uid)},
		{308887, 1121, "bash", "/usr/bin/bash", appSlice + steamScope},
		{308906, 1121, "srt-logger", "/home/u/.local/share/Steam/srt-logger", appSlice + steamScope},
		{308921, 308887, "steam", "/home/u/.local/share/Steam/steamrt64/steam", appSlice + steamScope},
		{309064, 308921, "pv-adverb", "/usr/lib/pressure-vessel/pv-adverb", appSlice + steamScope},
		{309090, 309064, "steam", "/home/u/.local/share/Steam/steamrt64/steam", appSlice + steamScope},
		{309123, 309090, "steamwebhelper", "/home/u/.local/share/Steam/steamrt64/steamwebhelper", appSlice + steamScope},
		{410000, 309090, "reaper", "/home/u/.local/share/Steam/ubuntu12_32/reaper", appSlice + steamScope},
		{410010, 410000, "pv-adverb", "/usr/lib/pressure-vessel/pv-adverb", appSlice + steamScope},
		{410020, 410010, "enlisted", "/mnt/SteamLibrary/steamapps/common/Enlisted/linux64/enlisted", appSlice + steamScope},
		{410030, 410020, "crashpad_handle", "/mnt/SteamLibrary/steamapps/common/Enlisted/linux64/crashpad_handler", appSlice + steamScope},
		{410040, 410020, "chromium", "/usr/lib/chromium/chromium", appSlice + browserScope},
	}
	cgroups := make(map[int]string, len(procs))
	processes := make([]services.Process, 0, len(procs))
	for _, p := range procs {
		cgroups[p.pid] = "0::" + p.cgroupPath + "\n"
		processes = append(processes, services.Process{
			Identity: services.ProcessIdentity{PID: p.pid, StartTimeTicks: uint64(p.pid) * 10},
			Name:     p.name, ParentPID: p.ppid, UID: uint32(uid), UIDValid: true,
			Executable: p.exe, ExecutableValid: true,
		})
	}
	reg.readProcessCgroup = func(pid int) (string, error) {
		if contents, ok := cgroups[pid]; ok {
			return contents, nil
		}
		return "", fmt.Errorf("process %d: %w", pid, os.ErrNotExist)
	}
	reg.readAppProcesses = func() ([]services.Process, error) { return processes, nil }
	reg.runArgvOutput = func(argv []string) (string, error) {
		switch {
		case argv[0] == "systemd-escape":
			return argv[len(argv)-1] + "\n", nil
		case argv[0] == "systemctl" && argv[2] == "list-units":
			return steamScope + " loaded active running " + steamScope + "\n" +
				browserScope + " loaded active running " + browserScope + "\n", nil
		case argv[0] == "systemctl" && argv[2] == "show":
			unit := argv[len(argv)-1]
			return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=%s%s\n",
				unit, appSlice, unit), nil
		default:
			return "", fmt.Errorf("unexpected command: %v", argv)
		}
	}
	stopped, signalled = new([]string), new([]services.ProcessIdentity)
	reg.forceQuitRunningAppScope = func(unit string) error {
		*stopped = append(*stopped, unit)
		return nil
	}
	reg.forceQuitAppProcess = func(identity services.ProcessIdentity) error {
		*signalled = append(*signalled, identity)
		return nil
	}
	return stopped, signalled
}

func TestForceQuitRunningAppScopesFindsX11AppScopeByExecutable(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	stopped, signalled := x11SteamFixture(t, reg)

	if err := reg.forceQuitRunningAppScopes([]string{"steam"}, []int{5715}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*stopped, []string{"app-niri-env-308887.scope"}) {
		t.Fatalf("killed scopes = %v, want the scope Steam was launched in", *stopped)
	}
	if len(*signalled) != 0 {
		t.Fatalf("signalled processes = %v, want the scope kill alone", *signalled)
	}
}

func TestForceQuitRunningAppScopesKillsOnlyGameTreeInsideLauncherScope(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	stopped, signalled := x11SteamFixture(t, reg)

	if err := reg.forceQuitRunningAppScopes([]string{"enlisted"}, []int{5715}); err != nil {
		t.Fatal(err)
	}
	if len(*stopped) != 0 {
		t.Fatalf("killed scopes = %v, want Steam's scope left running", *stopped)
	}
	want := []services.ProcessIdentity{{PID: 410020, StartTimeTicks: 4100200}, {PID: 410030, StartTimeTicks: 4100300}}
	if !slices.Equal(*signalled, want) {
		t.Fatalf("signalled processes = %v, want the game and its child in Steam's scope", *signalled)
	}
}

func TestAppProcessTargetsSparesTheTerminalAnAppWasRunFrom(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	const terminal = "app-ghostty-surface-transient-1332462.scope"
	process := func(pid, ppid int, name string) services.Process {
		return services.Process{
			Identity: services.ProcessIdentity{PID: pid, StartTimeTicks: uint64(pid) * 10},
			Name:     name, ParentPID: ppid, UID: uint32(uid), UIDValid: true,
		}
	}
	processes := []services.Process{
		process(1332462, 1332434, "zsh"),
		process(1500000, 1332462, "xeyes"),
		process(1500001, 1500000, "xeyes-helper"),
	}
	scopes, trees := appProcessTargets(uid, []string{"xeyes"}, nil, processes,
		func(int) string { return terminal }, func(int) bool { return true })
	if len(scopes) != 0 {
		t.Fatalf("killed scopes = %v, want the terminal tab left running", scopes)
	}
	want := []services.ProcessIdentity{{PID: 1500000, StartTimeTicks: 15000000}, {PID: 1500001, StartTimeTicks: 15000010}}
	if len(trees) != 1 || !slices.Equal(trees[0], want) {
		t.Fatalf("process trees = %v, want only the app run from the shell", trees)
	}
}

// sysc-compositor and Steam put an app's scope in a slice of its own. The
// shell took only scopes directly in app.slice, so nothing it launched on
// sysc-compositor could be force quit.
func TestAppScopeInItsOwnSliceIsRecognised(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	path := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/app.slice/app-env.slice/app-sysc-env-528485.scope", uid, uid)
	unit, ok := appScopeUnitFromProcCgroup(uid, "1:net_cls:/\n0::"+path+"\n")
	if !ok || unit != "app-sysc-env-528485.scope" {
		t.Fatalf("unit = %q, %t", unit, ok)
	}
	if err := validateNiriAppScopeProperties(uid, unit, niriAppScopeProperties{
		ID: unit, LoadState: "loaded", ActiveState: "active", KillMode: "control-group", ControlGroup: path,
	}); err != nil {
		t.Fatal(err)
	}
	if !appScopeUnitMatchesWindowPID(528485, unit) || !appScopeUnitMatchesAppID("halloy", "app-sysc-halloy-7.scope") {
		t.Fatal("a sysc-compositor scope does not match its app")
	}
}

// forceQuitTable runs a force quit over a process table and reports what it
// would kill.
func forceQuitTable(t *testing.T, appID string, windowPID int, table []tableProcess) (scopes []string, killed []int) {
	t.Helper()
	uid := os.Getuid()
	reg := NewRegistry(config.Default())
	t.Cleanup(reg.Close)
	root := fmt.Sprintf("/user.slice/user-%d.slice/user@%d.service/", uid, uid)
	cgroups := map[int]string{}
	units := map[string]string{}
	var processes []services.Process
	for _, p := range table {
		cgroups[p.pid] = root + p.cgroup
		if name := p.cgroup[strings.LastIndex(p.cgroup, "/")+1:]; strings.HasSuffix(name, ".scope") {
			units[name] = root + p.cgroup
		}
		processes = append(processes, services.Process{
			Identity: services.ProcessIdentity{PID: p.pid, StartTimeTicks: 1}, Name: p.name,
			ParentPID: p.ppid, UID: uint32(uid), UIDValid: true,
		})
	}
	reg.readAppProcesses = func() ([]services.Process, error) { return processes, nil }
	reg.readProcessCgroup = func(pid int) (string, error) {
		if path, ok := cgroups[pid]; ok {
			return "0::" + path + "\n", nil
		}
		return "", os.ErrNotExist
	}
	reg.runArgvOutput = func(argv []string) (string, error) {
		unit := argv[len(argv)-1]
		switch {
		case argv[0] == "systemd-escape":
			return unit, nil
		case argv[2] == "list-units":
			var b strings.Builder
			for name := range units {
				b.WriteString(name + " loaded active running\n")
			}
			return b.String(), nil
		}
		return fmt.Sprintf("Id=%s\nLoadState=loaded\nActiveState=active\nKillMode=control-group\nControlGroup=%s\n", unit, units[unit]), nil
	}
	reg.forceQuitRunningAppScope = func(unit string) error { scopes = append(scopes, unit); return nil }
	reg.forceQuitAppProcess = func(id services.ProcessIdentity) error { killed = append(killed, id.PID); return nil }
	if err := reg.forceQuitRunningAppScopes([]string{appID}, []int{windowPID}); err != nil {
		t.Fatal(err)
	}
	return scopes, killed
}

type tableProcess struct {
	pid, ppid int
	name      string
	cgroup    string
}

func TestForceQuitFindsAppsOnSyscCompositor(t *testing.T) {
	const (
		compositor = "session.slice/sysc-compositor.service"
		steam      = "app.slice/app-env.slice/app-sysc-env-200.scope"
		game       = "app.slice/app-steam.slice/app-steam-app2051620-300.scope"
		terminal   = "app.slice/app-ghostty.slice/app-ghostty-surface-transient-400.scope"
		prompter   = "app.slice/app-dbus.slice/dbus-prompter@0.service"
	)
	table := []tableProcess{
		{100, 1, "sysc-compositor", compositor},
		{110, 100, "xwayland-satell", compositor},
		{120, 100, "viewer", compositor},
		{121, 120, "viewer-helper", compositor},
		{200, 100, "bash", steam},
		{210, 200, "steam", steam},
		{300, 210, "reaper", game},
		{310, 300, "enlisted", game},
		{311, 310, "crashpad", game},
		{400, 1, "zsh", terminal},
		{410, 400, "foot", terminal},
		{411, 410, "bash", terminal},
		{500, 1, "gcr-prompter", prompter},
		// Same name as an app, in an unrelated service.
		{600, 1, "viewer", "app.slice/other.service"},
	}
	for _, tc := range []struct {
		name, appID string
		pid         int
		scopes      []string
		killed      []int
	}{
		{"X11 app in its own scope", "steam", 110, []string{"app-sysc-env-200.scope"}, nil},
		{"game Steam started", "enlisted", 110, nil, []int{310, 311}},
		{"X11 app the compositor left in its own service", "viewer", 110, nil, []int{120, 121}},
		{"Wayland app run from a terminal tab spares the tab", "foot", 410, nil, []int{410, 411}},
		{"D-Bus activated prompt", "gcr-prompter", 500, nil, []int{500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scopes, killed := forceQuitTable(t, tc.appID, tc.pid, table)
			if !slices.Equal(scopes, tc.scopes) || !slices.Equal(killed, tc.killed) {
				t.Fatalf("killed scopes %v and processes %v, want %v and %v", scopes, killed, tc.scopes, tc.killed)
			}
		})
	}
}

// A bridge started as an app has a scope that matches every X11 window's PID.
func TestForceQuitSparesAnX11BridgeInItsOwnScope(t *testing.T) {
	scopes, killed := forceQuitTable(t, "xeyes", 110, []tableProcess{
		{110, 1, "xwayland-satell", "app.slice/app-niri-xwayland-110.scope"},
		{200, 1, "xeyes", "app.slice/app-niri-env-200.scope"},
	})
	if !slices.Equal(scopes, []string{"app-niri-env-200.scope"}) || len(killed) != 0 {
		t.Fatalf("killed scopes %v and processes %v, want only the app's scope", scopes, killed)
	}
}

// A nested compositor's window shares its name with the session's own, which
// may also be its parent. Killing that one would end the session.
func TestAppProcessTargetsNeverReachesTheSessionCompositor(t *testing.T) {
	t.Parallel()
	uid := os.Getuid()
	process := func(pid, ppid int, name string) services.Process {
		return services.Process{
			Identity: services.ProcessIdentity{PID: pid, StartTimeTicks: 1},
			Name:     name, ParentPID: ppid, UID: uint32(uid), UIDValid: true,
		}
	}
	for _, name := range []string{"sysc-compositor", "niri"} {
		processes := []services.Process{
			process(100, 50, name), process(101, 100, "xwayland-satell"),
			process(102, 101, "Xwayland"), process(200, 100, name),
		}
		for _, tc := range []struct {
			windows []int
			want    []int
		}{{nil, nil}, {[]int{200}, []int{200}}} {
			scopes, trees := appProcessTargets(uid, []string{name, "Xwayland"}, tc.windows, processes,
				func(int) string { return "/session.slice/" + name + ".service" }, func(int) bool { return true })
			var got []int
			for _, tree := range trees {
				for _, id := range tree {
					got = append(got, id.PID)
				}
			}
			if len(scopes) != 0 || !slices.Equal(got, tc.want) {
				t.Errorf("%s windows %v: scopes %v processes %v, want %v", name, tc.windows, scopes, got, tc.want)
			}
		}
	}
}
