package services

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/fakebin"
)

func readPrivacyFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/privacy-pw-dump.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParsePrivacyDumpClassifiesCaptureFromDeviceMetadata(t *testing.T) {
	t.Parallel()
	snapshot, err := parsePrivacyDump(readPrivacyFixture(t))
	if err != nil {
		t.Fatalf("parsePrivacyDump: %v", err)
	}
	if !snapshot.Known || !snapshot.MicrophoneActive || !snapshot.MicrophoneUnknown {
		t.Fatalf("audio capture = %+v, want a known mic and an unclassified active path", snapshot)
	}
	want := []PrivacyVideoPath{
		{SourceNodeID: 3, Camera: true, ApplicationName: "Cheese"},
		{SourceNodeID: 11},
	}
	if !slices.Equal(snapshot.VideoPaths, want) {
		t.Fatalf("video paths = %+v, want %+v", snapshot.VideoPaths, want)
	}
	if want := []string{"Jitsi Meet"}; !slices.Equal(snapshot.MicrophoneApps, want) {
		t.Fatalf("microphone applications = %q, want %q", snapshot.MicrophoneApps, want)
	}
}

func TestParsePrivacyDumpSortsCameraApplicationsByName(t *testing.T) {
	t.Parallel()
	input := []byte(`[
		{"id":100,"type":"PipeWire:Interface:Device","info":{"props":{"device.api":"v4l2"}}},
		{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Video/Source","device.id":100}}},
		{"id":2,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Video","application.name":"Zebra"}}},
		{"id":3,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Video","application.name":"Alpha"}}},
		{"id":4,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":2}},
		{"id":5,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":3}}
	]`)
	want := []PrivacyVideoPath{
		{SourceNodeID: 1, Camera: true, ApplicationName: "Alpha"},
		{SourceNodeID: 1, Camera: true, ApplicationName: "Zebra"},
	}
	for range 20 {
		snapshot, err := parsePrivacyDump(input)
		if err != nil {
			t.Fatalf("parsePrivacyDump: %v", err)
		}
		if !slices.Equal(snapshot.VideoPaths, want) {
			t.Fatalf("video paths = %+v, want deterministic order %+v", snapshot.VideoPaths, want)
		}
	}
}

func TestAudioSourceKindRecognizesPipeWireCanonicalFormFactors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		formFactor string
		want       audioSourceClassification
	}{
		{formFactor: "hands-free", want: privacyMicrophone},
		{formFactor: "headphone", want: privacyNotMicrophone},
	} {
		t.Run(tc.formFactor, func(t *testing.T) {
			if got := audioSourceKind(tc.formFactor, ""); got != tc.want {
				t.Fatalf("audioSourceKind(%q) = %v, want %v", tc.formFactor, got, tc.want)
			}
		})
	}
}

func TestParsePrivacyDumpSortsDeduplicatesAndSanitizesApplications(t *testing.T) {
	t.Parallel()
	input := `[
		{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source","device.form-factor":"microphone"}}},
		{"id":2,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Audio","application.name":"Zulu\nBridge"}}},
		{"id":3,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Audio","application.name":"Alpha"}}},
		{"id":4,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Audio","application.name":"Zulu\nBridge"}}},
		{"id":5,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":2}},
		{"id":6,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":3}},
		{"id":7,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":4}}
	]`
	snapshot, err := parsePrivacyDump([]byte(input))
	if err != nil {
		t.Fatalf("parsePrivacyDump: %v", err)
	}
	want := []string{"Alpha", "Zulu Bridge"}
	if !slices.Equal(snapshot.MicrophoneApps, want) {
		t.Fatalf("microphone applications = %q, want %q", snapshot.MicrophoneApps, want)
	}
}

func TestParsePrivacyDumpEmptyGraphIsKnownInactive(t *testing.T) {
	t.Parallel()
	snapshot, err := parsePrivacyDump([]byte(`[]`))
	if err != nil {
		t.Fatalf("parse empty graph: %v", err)
	}
	if !snapshot.Known || snapshot.MicrophoneActive || snapshot.MicrophoneUnknown || len(snapshot.VideoPaths) != 0 {
		t.Fatalf("empty graph = %+v, want known inactive", snapshot)
	}
}

func TestParsePrivacyDumpRejectsMalformedOrNullSnapshot(t *testing.T) {
	t.Parallel()
	for _, input := range []string{`{"not":"an array"}`, `null`} {
		if _, err := parsePrivacyDump([]byte(input)); err == nil {
			t.Errorf("parse %s succeeded, want a decode error", input)
		}
	}
}

func TestSamePrivacySnapshotTracksMissingMicrophoneDetails(t *testing.T) {
	current := PrivacySnapshot{Known: true, MicrophoneActive: true}
	updated := current
	updated.MicrophoneDetailsMissing = true
	if samePrivacySnapshot(current, updated) {
		t.Fatal("missing application details did not invalidate the snapshot")
	}
}

func TestParsePrivacyDumpUnknownConsumerClassesStayUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		props string
	}{
		{name: "missing", props: `{}`},
		{name: "unrecognized", props: `{"media.class":"Stream/Unknown"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := `[
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source","device.form-factor":"microphone"}}},
				{"id":2,"type":"PipeWire:Interface:Node","info":{"state":"running","props":` + tc.props + `}},
				{"id":3,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Video/Source","device.api":"v4l2"}}},
				{"id":4,"type":"PipeWire:Interface:Node","info":{"state":"running","props":` + tc.props + `}},
				{"id":5,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":2}},
				{"id":6,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":3,"input-node-id":4}}
			]`
			snapshot, err := parsePrivacyDump([]byte(input))
			if err != nil {
				t.Fatalf("parsePrivacyDump: %v", err)
			}
			if !snapshot.Known || snapshot.MicrophoneActive || !snapshot.MicrophoneUnknown {
				t.Fatalf("audio capture = %+v, want unknown without positive activity", snapshot)
			}
			want := []PrivacyVideoPath{{SourceNodeID: 3}}
			if !slices.Equal(snapshot.VideoPaths, want) {
				t.Fatalf("video paths = %+v, want unclassified path %+v", snapshot.VideoPaths, want)
			}
		})
	}
}

func TestParsePrivacyDumpIncompleteCaptureLinksStayUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                  string
		input                 string
		wantMicrophoneUnknown bool
		wantVideoPaths        []PrivacyVideoPath
	}{
		{
			name: "missing audio consumer",
			input: `[
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source"}}},
				{"id":2,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":99}}
			]`,
			wantMicrophoneUnknown: true,
		},
		{
			name: "known headphone source stays inactive",
			input: `[
				{"id":100,"type":"PipeWire:Interface:Device","info":{"props":{"device.form-factor":"headphone"}}},
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source","device.id":"100"}}},
				{"id":2,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":99}}
			]`,
		},
		{
			name: "suspended microphone source stays inactive",
			input: `[
				{"id":100,"type":"PipeWire:Interface:Device","info":{"props":{"device.form-factor":"microphone"}}},
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"suspended","props":{"media.class":"Audio/Source","device.id":"100"}}},
				{"id":2,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":99}}
			]`,
		},
		{
			name: "missing video consumer",
			input: `[
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Video/Source"}}},
				{"id":2,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":99}}
			]`,
			wantVideoPaths: []PrivacyVideoPath{{SourceNodeID: 1}},
		},
		{
			name: "suspended video source stays inactive",
			input: `[
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"suspended","props":{"media.class":"Video/Source","device.api":"v4l2"}}},
				{"id":2,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":99}}
			]`,
		},
		{
			name: "unknown consumers missing state",
			input: `[
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Audio/Source"}}},
				{"id":2,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Stream/Unknown"}}},
				{"id":3,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Video/Source"}}},
				{"id":4,"type":"PipeWire:Interface:Node","info":{"props":{"media.class":"Stream/Unknown"}}},
				{"id":5,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":2}},
				{"id":6,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":3,"input-node-id":4}}
			]`,
			wantMicrophoneUnknown: true,
			wantVideoPaths:        []PrivacyVideoPath{{SourceNodeID: 3}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, err := parsePrivacyDump([]byte(tc.input))
			if err != nil {
				t.Fatalf("parsePrivacyDump: %v", err)
			}
			if !snapshot.Known || snapshot.MicrophoneActive || snapshot.MicrophoneUnknown != tc.wantMicrophoneUnknown {
				t.Fatalf("audio state = %+v, want known non-active, microphone unknown=%v", snapshot, tc.wantMicrophoneUnknown)
			}
			if !slices.Equal(snapshot.VideoPaths, tc.wantVideoPaths) {
				t.Fatalf("video paths = %+v, want %+v", snapshot.VideoPaths, tc.wantVideoPaths)
			}
		})
	}
}

func TestPrivacyServiceReportsUnknownAfterCommandFailureAndRecovers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "pw-dump")
	result := filepath.Join(dir, "result")
	fail := filepath.Join(dir, "fail")
	if err := os.WriteFile(result, readPrivacyFixture(t), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ -f '" + fail + "' ]; then exit 1; fi\ncat '" + result + "'\n"
	if err := fakebin.Write(bin, script, 0o755); err != nil {
		t.Fatal(err)
	}
	p := NewPrivacy(15*time.Millisecond, bin)
	defer p.Close()

	waitPrivacy(t, p, func(snapshot PrivacySnapshot) bool { return snapshot.Known && snapshot.MicrophoneActive })
	if err := os.WriteFile(fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitPrivacy(t, p, func(snapshot PrivacySnapshot) bool { return !snapshot.Known })
	if err := os.WriteFile(result, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	waitPrivacy(t, p, func(snapshot PrivacySnapshot) bool {
		return snapshot.Known && !snapshot.MicrophoneActive && !snapshot.MicrophoneUnknown && len(snapshot.VideoPaths) == 0
	})
	p.Close()
	select {
	case <-p.done:
	default:
		t.Fatal("Close returned before the poller stopped")
	}
}

func TestPrivacyUnavailableCommandStaysUnknownAndCloses(t *testing.T) {
	t.Parallel()
	p := NewPrivacy(time.Millisecond, filepath.Join(t.TempDir(), "missing-pw-dump"))
	defer p.Close()
	if snapshot := p.Snapshot(); snapshot.Known {
		t.Fatalf("snapshot = %+v, want unknown without pw-dump", snapshot)
	}
	p.Close()
	select {
	case <-p.done:
	default:
		t.Fatal("Close returned before the poller stopped")
	}
}

func waitPrivacy(t *testing.T, p *Privacy, match func(PrivacySnapshot) bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if match(p.Snapshot()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("privacy snapshot did not reach expected state; latest=%+v", p.Snapshot())
}

func parsePrivacyDump(data []byte) (PrivacySnapshot, error) {
	var entries []pipeWireObject
	if err := json.Unmarshal(data, &entries); err != nil {
		return PrivacySnapshot{}, err
	}
	if entries == nil {
		return PrivacySnapshot{}, errors.New("expected a complete object array")
	}
	graph := make(privacyGraph)
	if _, err := graph.apply(entries, true); err != nil {
		return PrivacySnapshot{}, err
	}
	return graph.snapshot()
}

// PipeWire labels a built-in microphone "internal" and a webcam's "webcam", and
// many USB microphones carry no form factor at all. A capture from any of them
// is a microphone in use, not an unknown.
func TestParsePrivacyDumpClassifiesCaptureSources(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		source      string
		device      string
		wantActive  bool
		wantUnknown bool
	}{
		{name: "built-in", source: `"media.class":"Audio/Source"`, device: `"device.api":"alsa","device.form-factor":"internal"`, wantActive: true},
		{name: "webcam", source: `"media.class":"Audio/Source"`, device: `"device.api":"alsa","device.form-factor":"webcam"`, wantActive: true},
		{name: "usb without a form factor", source: `"media.class":"Audio/Source"`, device: `"device.api":"alsa"`, wantActive: true},
		{name: "bluetooth without a form factor", source: `"media.class":"Audio/Source"`, device: `"device.api":"bluez5"`, wantActive: true},
		{name: "line input", source: `"media.class":"Audio/Source"`, device: `"device.api":"alsa","device.form-factor":"line"`},
		{name: "virtual source", source: `"media.class":"Audio/Source"`, device: ``, wantUnknown: true},
		{name: "output monitor", source: `"media.class":"Audio/Sink"`, device: `"device.api":"alsa","device.form-factor":"internal"`},
		{name: "another application's output", source: `"media.class":"Stream/Output/Audio"`, device: ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			snapshot, err := parsePrivacyDump([]byte(`[
				{"id":100,"type":"PipeWire:Interface:Device","info":{"props":{` + tc.device + `}}},
				{"id":1,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"device.id":100,` + tc.source + `}}},
				{"id":2,"type":"PipeWire:Interface:Node","info":{"state":"running","props":{"media.class":"Stream/Input/Audio","application.name":"Recorder"}}},
				{"id":3,"type":"PipeWire:Interface:Link","info":{"state":"active","output-node-id":1,"input-node-id":2}}
			]`))
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.MicrophoneActive != tc.wantActive || snapshot.MicrophoneUnknown != tc.wantUnknown {
				t.Fatalf("active %v unknown %v, want active %v unknown %v",
					snapshot.MicrophoneActive, snapshot.MicrophoneUnknown, tc.wantActive, tc.wantUnknown)
			}
		})
	}
}
