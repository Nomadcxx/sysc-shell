package shell

import (
	"os"
	"reflect"
	"testing"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/platform/niri"
)

func TestFocusTarget(t *testing.T) {
	const app, terminal = 42, 7
	live := map[uint32]uint64{app: 100, terminal: 50}
	lookup := func(pid uint32) (uint64, bool) { s, ok := live[pid]; return s, ok }
	chain := []protocol.Process{{PID: app, StartTime: 100}, {PID: terminal, StartTime: 50}}
	appWindow, terminalWindow := niri.Window{ID: 5, Pid: app}, niri.Window{ID: 6, Pid: terminal}

	for name, tc := range map[string]struct {
		lineage []protocol.Process
		windows []niri.Window
		want    uint64
	}{
		"the sender's own window":            {chain, []niri.Window{appWindow}, 5},
		"the app wins over its terminal":     {chain, []niri.Window{terminalWindow, appWindow}, 5},
		"a command focuses its terminal":     {chain, []niri.Window{terminalWindow}, 6},
		"several windows of one process":     {chain, []niri.Window{appWindow, {ID: 8, Pid: app}}, 0},
		"a recycled pid":                     {[]protocol.Process{{PID: app, StartTime: 99}}, []niri.Window{appWindow}, 0},
		"a dead process":                     {[]protocol.Process{{PID: 900, StartTime: 1}}, []niri.Window{{ID: 5, Pid: 900}}, 0},
		"a window whose process is unknown":  {chain, []niri.Window{{ID: 5}}, 0},
		"a notification without any lineage": {nil, []niri.Window{appWindow}, 0},
	} {
		if got, ok := focusTarget(tc.lineage, tc.windows, lookup); ok != (tc.want != 0) || ok && got != tc.want {
			t.Errorf("%s: target = %d, %v, want %d", name, got, ok, tc.want)
		}
	}
}

func TestOpeningANotificationFocusesItsApp(t *testing.T) {
	pid := uint32(os.Getpid())
	start, ok := procStartTime(pid)
	if !ok {
		t.Skip("no /proc on this machine")
	}
	sent := protocol.Notification{ID: 7, SenderLineage: []protocol.Process{{PID: pid, StartTime: start}}}
	focus := []any{niri.FocusWindow{ID: 5}}
	for name, tc := range map[string]struct {
		key     string
		offline bool
		want    []any
	}{
		"opened":                   {key: "default", want: focus},
		"another action":           {key: "mark-read"},
		"the service is not there": {key: "default", offline: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := NewRegistry(config.Default())
			t.Cleanup(r.Close)
			r.notifySender = &fakeNotifySender{fail: tc.offline}
			r.notify = newNotifyState()
			r.notify.active[sent.ID] = sent
			r.running = []runningAppSlot{{Members: []niri.Window{{ID: 5, Pid: int(pid)}}}}
			var got []any
			r.niriSend = func(a any) error { got = append(got, a); return nil }
			r.withLock(func() { r.invokeNotifyAction(sent.ID, tc.key) })
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("niri actions = %v, want %v", got, tc.want)
			}
		})
	}
}
