package services

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/fakebin"
)

// fakeMonitor is a pw-dump whose --monitor output is whatever the test appends
// to a file, and which records each launch.
type fakeMonitor struct {
	bin, stream, launches string
}

func newFakeMonitor(t *testing.T, initial string) fakeMonitor {
	t.Helper()
	dir := t.TempDir()
	f := fakeMonitor{filepath.Join(dir, "pw-dump"), filepath.Join(dir, "stream"), filepath.Join(dir, "launches")}
	if err := os.WriteFile(f.stream, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$*\" >> '" + f.launches + "'\nexec tail -c +1 -f '" + f.stream + "'\n"
	if err := fakebin.Write(f.bin, script, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f fakeMonitor) send(t *testing.T, batch string) {
	t.Helper()
	file, err := os.OpenFile(f.stream, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(batch); err != nil {
		t.Fatal(err)
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

const monitorMic = `[
 {"id":10,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source","device.form-factor":"microphone"}}},
 {"id":11,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Audio","application.name":"Recorder"}}},
 {"id":12,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":10,"input-node-id":11}}
]`

func TestPrivacyFollowsOneMonitorProcess(t *testing.T) {
	t.Parallel()
	fake := newFakeMonitor(t, `[]`)
	p := NewPrivacy(20*time.Millisecond, fake.bin)
	defer p.Close()
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return s.Known && !s.MicrophoneActive })

	fake.send(t, monitorMic)
	waitPrivacy(t, p, func(s PrivacySnapshot) bool {
		return s.MicrophoneActive && len(s.MicrophoneApps) == 1 && s.MicrophoneApps[0] == "Recorder"
	})
	// An update to one object leaves the others in place.
	fake.send(t, `[{"id":12,"type":"PipeWire:Interface:Link","info":{"state":"paused","output-node-id":10,"input-node-id":11}}]`)
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return s.Known && !s.MicrophoneActive })
	fake.send(t, `[{"id":12,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":10,"input-node-id":11}}]`)
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return s.MicrophoneActive })
	fake.send(t, `[{"id":12,"info":null},{"id":11,"info":null}]`)
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return s.Known && !s.MicrophoneActive && !s.MicrophoneUnknown })

	if n := countLines(t, fake.launches); n != 1 {
		t.Fatalf("pw-dump launched %d times, want 1", n)
	}
}

func TestPrivacyReportsUnknownWhenTheMonitorSaysNothing(t *testing.T) {
	t.Parallel()
	fake := newFakeMonitor(t, monitorMic)
	p := NewPrivacy(20*time.Millisecond, fake.bin)
	defer p.Close()
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return s.MicrophoneActive })
	// A broken stream must not leave the last state standing as fact.
	if err := os.WriteFile(fake.bin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Skip("fake is busy: ", err)
	}
	fake.send(t, `{"not":"a list"}`)
	waitPrivacy(t, p, func(s PrivacySnapshot) bool { return !s.Known })
}

func TestAudioReadsVolumeOnlyWhenPipeWireChanges(t *testing.T) {
	t.Parallel()
	monitor := newFakeMonitor(t, `[{"id":5,"type":"PipeWire:Interface:Node","info":{}},{"id":9,"type":"PipeWire:Interface:Client","info":{}}]`)
	dir := t.TempDir()
	volume, reads := filepath.Join(dir, "volume"), filepath.Join(dir, "reads")
	bin := filepath.Join(dir, "wpctl")
	if err := os.WriteFile(volume, []byte("Volume: 0.40\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fakebin.Write(bin, "#!/bin/sh\necho x >> '"+reads+"'\ncat '"+volume+"'\n", 0o755); err != nil {
		t.Fatal(err)
	}
	a := NewAudio(20*time.Millisecond, bin)
	a.watchBin = monitor.bin
	defer a.Close()
	lease, err := a.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	deadline := time.Now().Add(10 * time.Second)
	for st, _ := a.CachedState(); st.Level != 40 || !a.watching.Load(); st, _ = a.CachedState() {
		if time.Now().After(deadline) {
			t.Fatal("no baseline volume")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The first batch causes one read of its own; count from when that is done.
	before := countLines(t, reads)
	for quiet := time.Now(); time.Since(quiet) < 5*pipeWireSettle; time.Sleep(10 * time.Millisecond) {
		if n := countLines(t, reads); n != before {
			before, quiet = n, time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatal("the volume is still being read")
		}
	}
	// Clients come and go, wpctl among them: reading on those would loop.
	monitor.send(t, `[{"id":9,"info":null},{"id":14,"type":"PipeWire:Interface:Client","info":{}}][{"id":14,"info":null}]`)
	time.Sleep(200 * time.Millisecond)
	if after := countLines(t, reads); after != before {
		t.Fatalf("%d volume reads while nothing changed", after-before)
	}
	if err := os.WriteFile(volume, []byte("Volume: 0.55\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	monitor.send(t, `[{"id":5,"type":"PipeWire:Interface:Node","info":{}}]`)
	if ev := waitForAudio(t, a); ev.Level != 55 {
		t.Fatalf("level = %d, want 55", ev.Level)
	}
}
