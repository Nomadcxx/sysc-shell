package displays

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Nomadcxx/sysc-shell/internal/platform/compositor"
)

func hdrOn(white float64) *HDRPolicy { return &HDRPolicy{Mode: "on", SDRWhite: white} }

func TestSavedHDRLine(t *testing.T) {
	for _, test := range []struct {
		line string
		want *HDRPolicy
	}{
		{"", nil},
		{`hdr "off"`, &HDRPolicy{Mode: "off", SDRWhite: 203}},
		{`hdr "on" sdr-white=250`, hdrOn(250)},
		{`hdr "auto" sdr-white=80.5`, &HDRPolicy{Mode: "auto", SDRWhite: 80.5}},
		{`hdr "dazzling"`, &HDRPolicy{}},
		{`hdr "on" sdr-white=20`, &HDRPolicy{}},
		{`hdr "on" sdr-white="bright"`, &HDRPolicy{}},
		{`hdr "on" peak=400`, &HDRPolicy{}},
		{`hdr`, &HDRPolicy{}},
	} {
		root, _ := setupDir(t, "output \"DP-1\" {\n    scale 1\n    "+test.line+"\n}\n")
		graph, err := LoadGraph(root)
		if err != nil {
			t.Fatal(err)
		}
		got, unavailable, err := savedPolicy(graph, Name{Connector: "DP-1"})
		if err != nil || unavailable != "" || !reflect.DeepEqual(got.HDR, test.want) {
			t.Errorf("%q = %+v, %q, %v, want %+v", test.line, got.HDR, unavailable, err, test.want)
		}
	}
}

// A policy without HDR leaves the line alone, whether it is absent, valid or
// not one this shell can read.
func TestManagedHDRLine(t *testing.T) {
	for _, test := range []struct {
		line string
		set  *HDRPolicy
		want string
	}{
		{"", nil, ""},
		{"", &HDRPolicy{Mode: "off", SDRWhite: 203}, `hdr "off" sdr-white=203`},
		{`hdr "off"`, hdrOn(250), `hdr "on" sdr-white=250`},
		{`hdr "dazzling"`, &HDRPolicy{}, `hdr "dazzling"`},
	} {
		root, _ := setupDir(t, "output \"DP-1\" {\n    scale 1\n    "+test.line+"\n}\n")
		graph, err := LoadGraph(root)
		if err != nil {
			t.Fatal(err)
		}
		got, err := BuildManaged(graph, []string{"DP-1"}, map[string]Policy{"DP-1": {Scale: ptr(1.5), HDR: test.set}})
		if err != nil {
			t.Fatal(err)
		}
		_, body, _ := strings.Cut(string(got), "output ")
		if test.want == "" && strings.Contains(body, "hdr") || !strings.Contains(body, test.want) {
			t.Errorf("%q with %+v wrote\n%s\nwant %q", test.line, test.set, body, test.want)
		}
	}
	if err := validatePolicy(Name{Connector: "DP-1"}, Policy{HDR: hdrOn(20)}); err == nil {
		t.Error("accepted an SDR brightness of 20")
	}
}

func hdrService(t *testing.T, line string, hdr fakeHDR) (*Service, *fakeNiri, string) {
	t.Helper()
	svc, fake := serviceForAny(t)
	fake.outs["DP-1"].hdr = &hdr
	root, _ := setupDir(t, "output \"DP-1\" {\n    scale 1\n    "+line+"\n}\n")
	if _, err := Setup(root); err != nil {
		t.Fatal(err)
	}
	svc, err := New(svc.socket, root, func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return svc, fake, filepath.Join(filepath.Dir(root), ManagedFileName)
}

func (f *fakeNiri) hdr() fakeHDR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.outs["DP-1"].hdr
}

func TestHDRPreviewRevertsAndKeeps(t *testing.T) {
	svc, fake, managed := hdrService(t, "", fakeHDR{supported: true, mode: "off", white: 203})
	out := snapshotOf(t, svc).Outputs[0]
	if out.Policy.HDR != nil || out.HDRState == nil || !out.HDRState.Supported {
		t.Fatalf("output = %+v, state %+v", out.Policy, out.HDRState)
	}
	draft := out.Policy
	draft.HDR = hdrOn(250)
	ctx := context.Background()
	preview := func() {
		t.Helper()
		if err := svc.Preview(ctx, map[string]Policy{"DP-1": draft}); err != nil {
			t.Fatal(err)
		}
		if got := fake.hdr(); !got.enabled || got.white != 250 {
			t.Fatalf("previewed HDR = %+v", got)
		}
	}
	preview()
	if err := svc.Revert(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fake.hdr(); got.enabled || got.mode != "off" || got.white != 203 {
		t.Fatalf("HDR after Revert = %+v", got)
	}
	preview()
	if err := svc.Keep(ctx); err != nil {
		t.Fatal(err)
	}
	if text := readFile(t, managed); !strings.Contains(text, `hdr "on" sdr-white=250`) {
		t.Fatalf("kept file:\n%s", text)
	}
}

func TestUntouchedHDRIsNeitherSentNorSaved(t *testing.T) {
	svc, fake, managed := hdrService(t, "", fakeHDR{supported: true, mode: "off", white: 203})
	draft := snapshotOf(t, svc).Outputs[0].Policy
	draft.Scale = ptr(1.5)
	ctx := context.Background()
	if err := svc.Preview(ctx, map[string]Policy{"DP-1": draft}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Keep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fake.hdr(); got.sent != 0 {
		t.Errorf("HDR was sent %d times", got.sent)
	}
	if text := readFile(t, managed); strings.Contains(text, "hdr") {
		t.Errorf("kept file has an hdr line:\n%s", text)
	}
}

func TestRefusedHDRPreviewRevertsEverything(t *testing.T) {
	svc, fake, _ := hdrService(t, "", fakeHDR{supported: true, mode: "off", white: 203, refused: "the driver refused HDR"})
	draft := snapshotOf(t, svc).Outputs[0].Policy
	draft.Scale, draft.HDR = ptr(1.5), hdrOn(203)
	err := svc.Preview(context.Background(), map[string]Policy{"DP-1": draft})
	if err == nil || !strings.Contains(err.Error(), "the driver refused HDR") {
		t.Fatalf("Preview = %v, want the driver's refusal", err)
	}
	if got := fake.hdr(); got.mode != "off" || fake.scale("DP-1") != 1 {
		t.Fatalf("after the refusal: HDR %+v, scale %v", got, fake.scale("DP-1"))
	}
}

// HDR that is saved as On and refused, as when VRR wins, blocks nothing else.
func TestRefusedSavedHDRDoesNotBlockOtherSettings(t *testing.T) {
	svc, fake, managed := hdrService(t, `hdr "on"`, fakeHDR{supported: true, mode: "on", white: 203, refused: "the driver refused HDR"})
	draft := snapshotOf(t, svc).Outputs[0].Policy
	draft.Scale = ptr(1.5)
	ctx := context.Background()
	if err := svc.Preview(ctx, map[string]Policy{"DP-1": draft}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Keep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fake.hdr(); got.sent != 0 {
		t.Errorf("HDR was sent %d times", got.sent)
	}
	if text := readFile(t, managed); !strings.Contains(text, `hdr "on"`) {
		t.Errorf("kept file lost the hdr line:\n%s", text)
	}
}

// A failed HDR restore must not keep the scale from coming back.
func TestRecoveryGoesOnWhenHDRFails(t *testing.T) {
	svc, fake, _ := hdrService(t, "", fakeHDR{supported: true, enabled: true, mode: "on", white: 203, err: true})
	fake.outs["DP-1"].scale = 1.5
	notes, err := restore(context.Background(), svc.socket, []OutputState{{
		Name:   Name{Connector: "DP-1", Make: "Test", Model: "Screen", Serial: "0"},
		Policy: Policy{Scale: ptr(1.0), HDR: &HDRPolicy{Mode: "off", SDRWhite: 203}},
	}})
	if err != nil || fake.scale("DP-1") != 1 {
		t.Fatalf("restore = %v, scale %v", err, fake.scale("DP-1"))
	}
	if !strings.Contains(strings.Join(notes, " "), "HDR") {
		t.Errorf("notes = %q, want the failed HDR restore", notes)
	}
}

func TestHDRChangeNeedsHDRSupport(t *testing.T) {
	for name, hdr := range map[string]*fakeHDR{"unsupported": {mode: "off", white: 203, refused: "no HDR"}, "unknown": nil} {
		svc, fake, _ := hdrService(t, "", fakeHDR{})
		fake.outs["DP-1"].hdr = hdr
		draft := snapshotOf(t, svc).Outputs[0].Policy
		draft.HDR = hdrOn(203)
		if err := svc.Preview(context.Background(), map[string]Policy{"DP-1": draft}); err == nil || !strings.Contains(err.Error(), "does not support HDR") {
			t.Errorf("%s: Preview = %v, want the hardware refusal", name, err)
		}
	}
}

func TestTicketHDRFieldIsOptional(t *testing.T) {
	without, err := json.Marshal(OutputState{Policy: Policy{Scale: ptr(1.0)}})
	if err != nil || strings.Contains(string(without), "HDR") {
		t.Fatalf("ticket without HDR = %s, %v", without, err)
	}
	with, err := json.Marshal(OutputState{Policy: Policy{HDR: hdrOn(250)}})
	var got OutputState
	if err != nil || json.Unmarshal(with, &got) != nil || !reflect.DeepEqual(got.HDR, hdrOn(250)) {
		t.Fatalf("round trip = %s, %+v, %v", with, got.HDR, err)
	}
}

func TestHDRPolicyComparesAndCopies(t *testing.T) {
	p := Policy{HDR: hdrOn(203)}
	c := clonePolicy(p)
	if !p.Equal(c) || p.HDR == c.HDR {
		t.Fatal("a copy differs or shares its HDR policy")
	}
	c.HDR.SDRWhite = 250
	if p.Equal(c) || p.Equal(Policy{}) {
		t.Fatal("different HDR policies are equal")
	}
	if got := c.String(); !strings.Contains(got, "hdr on, SDR white 250") {
		t.Errorf("String = %q", got)
	}
}

// The build that runs decides which settings are valid, not the one on PATH.
func TestRunningExecutable(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	data, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sysc-compositor")
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if got := runningExecutable(cmd.Process.Pid, compositor.SyscCompositor); got != path {
		t.Errorf("running executable = %q, want %q", got, path)
	}
	if got := runningExecutable(cmd.Process.Pid, compositor.Niri); got != "" {
		t.Errorf("running executable for niri = %q, want none", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := runningExecutable(cmd.Process.Pid, compositor.SyscCompositor); got != "" {
		t.Errorf("replaced executable = %q, want none", got)
	}
}
