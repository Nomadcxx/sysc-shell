package shell

import (
	"os"
	"strconv"
	"strings"

	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/platform/niri"
)

// maxLineage is the design bound: a record may carry at most 16
// {pid,start_time} lineage entries.
const maxLineage = 16

// focusTarget picks the one window an accepted action may focus: the window of
// the nearest live process in the sender's lineage that has one, so an app
// started from a terminal wins over that terminal. A recycled pid, a dead
// process, several windows of that process, or an empty lineage all refuse.
func focusTarget(lineage []protocol.Process, windows []niri.Window, procStart func(pid uint32) (uint64, bool)) (uint64, bool) {
	if len(lineage) > maxLineage {
		return 0, false
	}
	for _, p := range lineage {
		if start, ok := procStart(p.PID); !ok || start != p.StartTime {
			continue // dead or recycled
		}
		var match uint64
		found := 0
		for _, w := range windows {
			if w.Pid > 0 && uint64(w.Pid) == uint64(p.PID) {
				match = w.ID
				found++
			}
		}
		if found > 0 {
			return match, found == 1
		}
	}
	return 0, false
}

// focusSenderLocked focuses the window of the app that sent notification id.
// Caller holds r.mu.
func (r *Registry) focusSenderLocked(id uint32) {
	var windows []niri.Window
	for _, app := range r.running {
		windows = append(windows, app.Members...)
	}
	if target, ok := focusTarget(r.notify.senderLineage(id), windows, procStartTime); ok {
		r.sendNiriLocked(niri.FocusWindow{ID: target})
	}
}

// senderLineage is the process chain behind a live notification. The service
// does not keep it for history.
func (s *notifyState) senderLineage(id uint32) []protocol.Process {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[id].SenderLineage
}

// procStartTime reads a process's start time from /proc so a recycled pid
// never matches its stale lineage entry. start_time is the 22nd field of
// stat; splitting after the comm close parenthesis leaves fields 3..N, so the
// start time sits at index 19 of the remainder.
func procStartTime(pid uint32) (uint64, bool) {
	line, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/stat")
	if err != nil {
		return 0, false
	}
	end := strings.LastIndex(string(line), ")")
	if end < 0 {
		return 0, false
	}
	fields := strings.Fields(string(line)[end+1:])
	if len(fields) < 20 {
		return 0, false
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return start, true
}
