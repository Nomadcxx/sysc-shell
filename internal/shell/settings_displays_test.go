package shell

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/displays"
	"github.com/Nomadcxx/sysc-shell/internal/platform/niri"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

func TestDisplayResolutionRefreshAndVRRPolicies(t *testing.T) {
	r := &Registry{displaysDraft: map[string]map[string]string{"DP-1": {displaysFieldMode: "3440x1440@60030"}}}
	out := displaysTestOutput("DP-1")
	out.Modes = append(out.Modes, displays.Mode{Width: 3440, Height: 1440, RefreshMilliHz: 59940})
	resolution := displaysModeEntry(r, out)
	if got := resolution.Get(config.Config{}); got != "3440x1440" {
		t.Fatalf("resolution = %q", got)
	}
	refresh := displaysRefreshEntry(r, out)
	if len(refresh.Options) != 3 || refresh.Options[1] != "60030" || refresh.Options[2] != "59940" {
		t.Fatalf("rates = %v", refresh.Options)
	}
	for _, input := range []string{"false", "true", displaysVRROnDemand} {
		p, err := displaysVRRFrom(input)
		if err != nil || (p == nil) != (input == "false") {
			t.Fatalf("VRR %q = %+v, %v", input, p, err)
		}
	}
	mode, err := displaysModeFrom("3440x1440")
	if err != nil || mode.RefreshMilliHz != 0 {
		t.Fatalf("automatic refresh = %+v, %v", mode, err)
	}
}

func TestDisplayDraftDirtyComparesSavedPolicies(t *testing.T) {
	r := &Registry{displaysSnapshot: displaysTestSnapshot()}
	syncDisplaysDraftLocked(r, r.displaysSnapshot)
	if displaysDraftDirty(r) {
		t.Fatal("opening page created changes")
	}
	r.displaysDraft["DP-1"][displaysFieldScale] = "1.5"
	if !displaysDraftDirty(r) {
		t.Fatal("changed scale is clean")
	}
}

// fakeDisplays is the service the page talks to. It records every command, so
// a test can tell an edit that reached the compositor from one that did not.
type fakeDisplays struct {
	mu       sync.Mutex
	calls    []string
	updates  chan displays.Snapshot
	preview  map[string]displays.Policy
	refuse   error
	observed displays.Snapshot
	// hold, when set, keeps Preview running until it is closed.
	hold chan struct{}
}

func newFakeDisplays() *fakeDisplays {
	return &fakeDisplays{updates: make(chan displays.Snapshot, 4)}
}

func (f *fakeDisplays) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeDisplays) seen(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slicesContains(f.calls, call)
}

func (f *fakeDisplays) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func slicesContains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (f *fakeDisplays) Subscribe() <-chan displays.Snapshot { return f.updates }
func (f *fakeDisplays) Refresh()                            { f.record("refresh") }
func (f *fakeDisplays) Root() string                        { return f.observed.Note }
func (f *fakeDisplays) Close(context.Context) error         { f.record("close"); return nil }

func (f *fakeDisplays) Preview(_ context.Context, draft map[string]displays.Policy) error {
	f.mu.Lock()
	f.preview = draft
	f.mu.Unlock()
	f.record("preview")
	if f.hold != nil {
		<-f.hold
	}
	return f.refuse
}

func (f *fakeDisplays) Keep(context.Context) error   { f.record("keep"); return f.refuse }
func (f *fakeDisplays) Revert(context.Context) error { f.record("revert"); return f.refuse }

func displaysTestOutput(connector string) displays.Output {
	scale := 1.0
	return displays.Output{
		Name: displays.Name{Connector: connector, Make: "Test", Model: "Panel"},
		Policy: displays.Policy{
			Scale: &scale,
			Mode:  &displays.ModePolicy{Width: 3440, Height: 1440, RefreshMilliHz: 60030},
		},
		Logical:      &displays.Rect{Width: 3440, Height: 1440},
		Modes:        []displays.Mode{{Width: 3440, Height: 1440, RefreshMilliHz: 60030, Preferred: true}, {Width: 1920, Height: 1080, RefreshMilliHz: 60030}},
		VRRSupported: true,
	}
}

func displaysTestSnapshot() displays.Snapshot {
	return displays.Snapshot{Outputs: []displays.Output{displaysTestOutput("DP-1")}}
}

// displaysPage opens Settings on the Display section with a service attached,
// and returns the registry, the host and the fake.
func displaysPage(t *testing.T, scale int, output ui.Rect) (*Registry, *PanelHost, *fakeDisplays) {
	t.Helper()
	fake := newFakeDisplays()
	fake.observed = displays.Snapshot{Note: "/home/u/.config/niri/config.kdl"}
	reg := newPanelRegistry(t)
	reg.mu.Lock()
	reg.displaysService = fake
	reg.displaysRoot = "/home/u/.config/niri/config.kdl"
	reg.displaysSnapshot = displaysTestSnapshot()
	reg.displaysDraft = nil
	reg.displaysArmed = false
	reg.displaysBusy = false
	reg.displaysErr = ""
	reg.displaysDiscovery = &displays.Discovery{Root: "/home/u/.config/niri/config.kdl", Source: "the compositor's command line", Confirm: true}
	reg.mu.Unlock()
	if err := reg.OpenPanel(PanelSettings, 7, Trigger{OutW: output.W, OutH: output.H}); err != nil {
		t.Fatal(err)
	}
	reqs := drainAux(t, reg, 2)
	panel := reqs[1].Open
	width, height := int(panel.Width), int(panel.Height)
	if err := panel.Callbacks.Configure(width, height, scale); err != nil {
		t.Fatal(err)
	}
	reg.mu.Lock()
	host := reg.panelHosts[PanelSettings]
	host.section = displaysSection
	syncDisplaysDraftLocked(reg, reg.displaysSnapshot)
	reg.rebuildPanel(host)
	reg.mu.Unlock()
	return reg, host, fake
}

func displaysWaitFor(t *testing.T, fake *fakeDisplays, call string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if fake.seen(call) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the %s command never reached the service", call)
}

func displaysPageText(h *PanelHost) string {
	return renderText(h.root)
}

func displaysEntryByPath(r *Registry, path string) *settings.Entry {
	for _, e := range displaysEntries(r, r.displaysSnapshot) {
		if e.Path == path {
			found := e
			return &found
		}
	}
	return nil
}

func TestDisplaySectionIsReachable(t *testing.T) {
	t.Parallel()
	if section, page, ok := settingsAddress("Display"); !ok || section != displaysSection || page != "" {
		t.Fatalf("settingsAddress(\"Display\") = %q, %q, %v", section, page, ok)
	}
	// The old address must still mean Bar's per-output overrides: the new page
	// is a different section with a different name.
	if section, page, ok := settingsAddress("Displays"); !ok || section != "Bar" || page != "Displays" {
		t.Fatalf("settingsAddress(\"Displays\") = %q, %q, %v, want Bar/Displays", section, page, ok)
	}
	if !slicesContains(settingsSections, displaysSection) {
		t.Fatalf("the rail has no %q section: %v", displaysSection, settingsSections)
	}
}

func TestDisplayPageShowsTheLiveOutputsAndModes(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	text := displaysPageText(host)
	// The control shows the mode the output is running; every advertised mode is
	// in the entry's options, which is what the menu lists when it opens.
	// Resolution and refresh rate are separate controls; the draft keeps the
	// exact millihertz pairing between them.
	for _, want := range []string{"DP-1", "3440 × 1440 (preferred)", "60.030 Hz", "variable refresh"} {
		if !strings.Contains(text, want) {
			t.Errorf("the page does not show %q:\n%s", want, text)
		}
	}
	entry := displaysEntryByPath(reg, "displays.DP-1."+displaysFieldMode)
	if entry == nil {
		t.Fatal("no resolution entry for DP-1")
	}
	if len(entry.Options) != 3 {
		t.Errorf("resolution options = %v, want automatic plus both advertised sizes", entry.Options)
	}
	if entry.OptionLabels[1] != "3440 × 1440 (preferred)" || entry.OptionLabels[2] != "1920 × 1080" {
		t.Errorf("resolution labels = %q", entry.OptionLabels)
	}
	if got := entry.Get(config.Config{}); got != "3440x1440" {
		t.Errorf("draft resolution = %q, want the size DP-1 is running", got)
	}
	rate := displaysEntryByPath(reg, "displays.DP-1."+displaysFieldRefresh)
	if rate == nil {
		t.Fatal("no refresh entry for DP-1")
	}
	if got := rate.Get(config.Config{}); got != "60030" {
		t.Errorf("draft refresh = %q, want the exact millihertz DP-1 is running", got)
	}
	if len(rate.Options) != 2 || rate.Options[1] != "60030" || rate.OptionLabels[1] != "60.030 Hz" {
		t.Errorf("refresh options = %v %q, want automatic plus the rate advertised for 3440 × 1440", rate.Options, rate.OptionLabels)
	}
	reg.mu.Lock()
	paired := reg.displaysDraft["DP-1"][displaysFieldMode]
	reg.mu.Unlock()
	if paired != "3440x1440@60030" {
		t.Errorf("draft mode = %q, want the exact pairing", paired)
	}
}

func TestLeavingTheDisplaySectionRevertsAPreview(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	fake := reg.displaysService.(*fakeDisplays)
	reg.displaysArmed = true
	reg.displaysSnapshot = displays.Snapshot{Outputs: displaysTestSnapshot().Outputs, Preview: true, Remaining: 5 * time.Second}
	reg.mu.Unlock()

	reg.mu.Lock()
	if err := reg.selectPanelSectionLocked(PanelSettings, "Screensaver"); err != nil {
		reg.mu.Unlock()
		t.Fatal(err)
	}
	reg.mu.Unlock()
	displaysWaitFor(t, fake, "revert")
	_ = host
}

func TestClosingSettingsRevertsAPreview(t *testing.T) {
	t.Parallel()
	reg, _, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	fake := reg.displaysService.(*fakeDisplays)
	reg.displaysArmed = true
	reg.mu.Unlock()
	// ClosePanel takes the registry lock itself.
	reg.ClosePanel(PanelSettings)
	displaysWaitFor(t, fake, "revert")
}

func TestDisplaysAdoptIsOnlyOfferedBeforeARootIsConfirmed(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	reg.displaysService = nil
	reg.displaysRoot = ""
	reg.displaysSnapshot = displays.Snapshot{}
	reg.displaysDraft = map[string]map[string]string{}
	found := &displays.Discovery{Root: "/home/u/.config/niri/config.kdl", Source: "NIRI_CONFIG", Confirm: true}
	reg.displaysDiscovery = found
	reg.rebuildPanel(host)
	text := renderText(host.root)
	reg.mu.Unlock()
	if !strings.Contains(text, "Adopt this configuration") {
		t.Fatalf("no adopt control with a proposal:\n%s", text)
	}
	if !strings.Contains(text, "starts as a comment") {
		t.Errorf("adopting does not say it changes nothing yet:\n%s", text)
	}
	// A read-only proposal is a refusal, not a button.
	reg.mu.Lock()
	readOnly := &displays.Discovery{
		Root: "/etc/niri/config.kdl", Source: "the system path", ReadOnly: true,
		Note: "That configuration is not writable by this account.",
	}
	reg.displaysDiscovery = readOnly
	reg.rebuildPanel(host)
	text = renderText(host.root)
	reg.mu.Unlock()
	if strings.Contains(text, "Adopt this configuration") {
		t.Errorf("a read-only root can be adopted:\n%s", text)
	}
	if !strings.Contains(text, "not writable by this account") {
		t.Errorf("the read-only reason is missing:\n%s", text)
	}
}

func TestDisplaysSearchFindsTheLiveOutputs(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	hits := displaysSearchEntries(reg, "vrr")
	if len(hits) == 0 {
		hits = displaysSearchEntries(reg, "variable refresh")
	}
	if len(hits) == 0 {
		t.Fatal("searching for the refresh row found nothing")
	}
	reg.mu.Lock()
	host.query = "vrr"
	reg.rebuildPanel(host)
	text := renderText(host.root)
	reg.mu.Unlock()
	if !strings.Contains(text, "DP-1") {
		t.Errorf("a search for the refresh row does not show the output:\n%s", text)
	}
}

func TestDisplaysLayoutKeepsEveryControlVisible(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		out   ui.Rect
		scale int
	}{
		{ui.Rect{W: 1536, H: 864}, 120},
		{ui.Rect{W: 1536, H: 864}, 150},
		{ui.Rect{W: 3440, H: 1440}, 120},
	} {
		_, host, _ := displaysPage(t, tc.scale, tc.out)
		_, height := host.place.Panel.H, host.place.Panel.H
		buttons := []*ui.Node{}
		for _, n := range walk(host.root) {
			if strings.HasPrefix(n.Action, "displays:") {
				buttons = append(buttons, n)
			}
		}
		if len(buttons) == 0 {
			t.Fatalf("%v at scale %d: no display controls were built", tc.out, tc.scale)
		}
		_ = height
		for _, b := range buttons {
			if b.Bounds.W <= 0 || b.Bounds.H <= 0 {
				t.Errorf("%v at scale %d: %q has no size", tc.out, tc.scale, nameOf(b))
			}
			if b.Bounds.X < 0 || b.Bounds.Y < 0 {
				t.Errorf("%v at scale %d: %q is outside the panel at %v", tc.out, tc.scale, nameOf(b), b.Bounds)
			}
			if b.Bounds.X+b.Bounds.W > host.place.Panel.W+1 {
				t.Errorf("%v at scale %d: %q runs past the panel edge: %v", tc.out, tc.scale, nameOf(b), b.Bounds)
			}
		}
	}
}

// Two monitors add the row that picks one. Its dropdown was a little taller
// than the row, which stopped the layout there: the page showed nothing below
// "Display".
func TestDisplaysPageLaysOutWithTwoMonitors(t *testing.T) {
	t.Parallel()
	for _, density := range []theme.Density{theme.DensityMini, theme.DensityCompact, theme.DensityDefault, theme.DensityComfortable, theme.DensitySpacious} {
		reg, host, fake := displaysPage(t, 120, ui.Rect{W: 2560, H: 1440})
		reg.mu.Lock()
		host.theme.Metrics, _ = theme.MetricsFor(density)
		reg.mu.Unlock()
		snapshot := displaysTestSnapshot()
		snapshot.Outputs = append(snapshot.Outputs, displaysTestOutput("DP-3"))
		reg.applyDisplaysSnapshot(fake, snapshot)
		reg.mu.Lock()
		if err := host.configure(host.logicalW, host.logicalH, host.scale120); err != nil {
			t.Errorf("%s: %v", density, err)
		}
		for _, n := range walk(host.root) {
			if strings.HasPrefix(n.Action, "displays:") && n.Bounds.H <= 0 {
				t.Errorf("%s: %q has no size", density, nameOf(n))
			}
		}
		reg.mu.Unlock()
	}
}

// Previewing 1.5x at 90 degrees leaves a 1080p panel 720 logical pixels
// wide. Settings must still lay out there, in every state of the actions:
// a refused layout closes the panel, and closing it reverts the preview.
func TestDisplaysPageFitsAPortraitOutput(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"idle", "armed", "unresolved"} {
		reg, host, _ := displaysPage(t, 180, ui.Rect{W: 720, H: 1280})
		reg.mu.Lock()
		switch state {
		case "armed":
			reg.displaysArmed = true
			reg.displaysSnapshot.Preview, reg.displaysSnapshot.Remaining = true, 12*time.Second
		case "unresolved":
			reg.displaysSnapshot.Unresolved = &displays.Unresolved{Token: "ab", State: "preview", Note: "injected"}
		}
		reg.rebuildPanel(host)
		problems := ui.CheckFit(host.root, ui.Rect{W: host.place.Panel.W, H: host.place.Panel.H}, host.measureText())
		reg.mu.Unlock()
		for _, p := range problems {
			t.Errorf("%s: %s %s", state, p.Path, p.Message)
		}
	}
}

// The configure sequence the laptop logged when a 1.5x, 90 degree preview
// turned eDP-1 to 720x1280: niri fitted the panel to each new output with
// the margin of the 1920-wide placement (1280-400, then 720-400) before the
// shell's new placement reached it. No configure may close Settings, and the
// narrow one must still paint.
func TestSettingsSurvivesAnOutputTurningPortrait(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1920, H: 1080})
	configure := host.configureLocking(reg)
	render := host.renderLocking(reg)
	place := func(w, h int) {
		reg.mu.Lock()
		host.place.Panel = ui.Rect{W: w, H: h}
		reg.mu.Unlock()
	}
	place(921, 633)
	for _, step := range []struct{ w, h int }{{1120, 820}, {880, 576}} {
		if err := configure(step.w, step.h, 180); err != nil {
			t.Fatalf("configure %dx%d: %v", step.w, step.h, err)
		}
	}
	place(518, 820)
	if err := configure(320, 820, 180); err != nil {
		t.Fatalf("configure 320x820: %v", err)
	}
	pw, ph := 320*3/2, 820*3/2
	if err := render(make([]byte, pw*ph*4), pw, ph, pw*4); err != nil {
		t.Fatalf("render at 320x820: %v", err)
	}
	if err := configure(518, 820, 180); err != nil {
		t.Fatalf("configure 518x820: %v", err)
	}
}

// The answer to a preview sits at the foot of the page, below the fold on a
// laptop. Starting a preview must bring Revert into view, or the countdown
// runs out with the buttons out of sight.
func TestStartingAPreviewRevealsTheAnswer(t *testing.T) {
	t.Parallel()
	reg, host, fake := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	snap := displaysTestSnapshot()
	snap.Preview, snap.Remaining = true, 20*time.Second
	reg.applyDisplaysSnapshot(fake, snap)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	body := keyedScroll(host.root, settingsBodyKey)
	revert := findActionNode(host.root, "displays:revert")
	if body == nil || revert == nil {
		t.Fatal("no settings body or Revert button")
	}
	if revert.Bounds.Y < body.Bounds.Y || revert.Bounds.Y+revert.Bounds.H > body.Bounds.Y+body.Bounds.H {
		t.Fatalf("Revert at %v is outside the visible body %v (offset %d)", revert.Bounds, body.Bounds, body.ScrollOffset)
	}
}

// Preview is pressed with the pointer, and that button is gone once the
// preview starts. The keyboard must land on Revert, not fall back to Search,
// so Enter undoes the change and one Tab reaches Keep.
func TestStartingAPreviewFocusesRevert(t *testing.T) {
	t.Parallel()
	reg, host, fake := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	for i, n := range host.focus {
		if n.Action == "displays:preview" {
			host.roving.Set(i)
		}
	}
	reg.mu.Unlock()
	snap := displaysTestSnapshot()
	snap.Preview, snap.Remaining = true, 20*time.Second
	reg.applyDisplaysSnapshot(fake, snap)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if got := nameOf(host.focused()); got != "Revert preview" {
		t.Fatalf("focus when the preview starts = %q, want Revert preview", got)
	}
	host.keyPress(reg, keyTab)
	if got := nameOf(host.focused()); got != "Keep preview" {
		t.Fatalf("focus after Tab = %q, want Keep preview", got)
	}
}

// Closing Settings while Preview is still applying must not lose the Revert:
// it runs as soon as Preview returns.
func TestClosingDuringPreviewStillReverts(t *testing.T) {
	t.Parallel()
	reg, host, fake := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	fake.hold = make(chan struct{})
	reg.mu.Lock()
	reg.displaysCommandLocked(host, "preview", func(ctx context.Context) error { return fake.Preview(ctx, nil) })
	reg.mu.Unlock()
	displaysWaitFor(t, fake, "preview")
	reg.ClosePanel(PanelSettings)
	if fake.seen("revert") {
		t.Fatal("revert ran while preview still held the service")
	}
	close(fake.hold)
	displaysWaitFor(t, fake, "revert")
}

func (f *fakeDisplays) Resolve(context.Context) error { f.record("resolve"); return f.refuse }

// sysc-2300: a record the shell is not driving must not leave the page with a
// refused Preview and nothing to press.
func TestDisplaysUnresolvedRecordOffersAWayOut(t *testing.T) {
	t.Parallel()
	reg, host, fake := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	reg.displaysSnapshot.Unresolved = &displays.Unresolved{Token: "ab", State: displays.StatePreview, Note: "niri: error parsing request"}
	reg.rebuildPanel(host)
	text := renderText(host.root)
	resolve := findActionNode(host.root, "displays:resolve")
	preview := findActionNode(host.root, "displays:preview")
	reg.mu.Unlock()
	for _, want := range []string{"Restore previous settings", "niri: error parsing request"} {
		if !strings.Contains(text, want) {
			t.Errorf("the page does not show %q:\n%s", want, text)
		}
	}
	if resolve == nil || resolve.State&ui.StateDisabled != 0 {
		t.Fatalf("no usable resolve control:\n%s", text)
	}
	if preview != nil && preview.State&ui.StateDisabled == 0 {
		t.Error("Preview is offered while the record refuses it")
	}
	reg.mu.Lock()
	activateDisplaysAction(reg, host, resolve)
	reg.mu.Unlock()
	displaysWaitFor(t, fake, "resolve")

	// A record that does not load is moved aside, not restored.
	reg.mu.Lock()
	reg.displaysSnapshot.Unresolved = &displays.Unresolved{Token: "ab", Note: "displays: ticket is not private", Unreadable: true}
	reg.rebuildPanel(host)
	text = renderText(host.root)
	reg.mu.Unlock()
	if !strings.Contains(text, "Move the record aside") || strings.Contains(text, "Restore previous settings") {
		t.Errorf("an unreadable record offers the wrong action:\n%s", text)
	}
}

// sysc-2301: an output card is titled with its connector as written, and the
// not-set-up sentence appears once, in the adopt card.
func TestDisplaysPageTextIsNotRepeatedOrRecased(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	text := renderText(host.root)
	reg.mu.Unlock()
	if !strings.Contains(text, "DP-1") || strings.Contains(text, "dp-1") {
		t.Errorf("the output card heading is not the connector as written:\n%s", text)
	}
	reg.mu.Lock()
	reg.displaysService = nil
	reg.rebuildPanel(host)
	text = renderText(host.root)
	reg.mu.Unlock()
	if n := strings.Count(text, displaysNotSetUpNote); n != 1 {
		t.Errorf("the not-set-up sentence appears %d times, want once:\n%s", n, text)
	}
}

// sysc-2301: an action label sits inside its outline with the shared button
// padding, rather than touching or crossing the edges.
func TestDisplaysActionLabelsFitTheirButtons(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	reg.mu.Lock()
	defer reg.mu.Unlock()
	measure := host.measureText()
	pad := host.metrics().ButtonPadding
	for _, action := range []string{"displays:preview", "displays:reset", "displays:refresh"} {
		btn := findActionNode(host.root, action)
		if btn == nil {
			t.Fatalf("no %s button", action)
		}
		textW, _ := measure(btn.Text, ui.TextAttrs{})
		if btn.Bounds.W < textW+2*pad {
			t.Errorf("%s: button %d wide for a %d wide label, want %d of padding a side", action, btn.Bounds.W, textW, pad)
		}
	}
}

// sysc-2301: choosing a scale preset, or discarding the draft, shows in the
// custom-scale field. Display entries are page-local, so the config reseed
// never reached their fields.
func TestDisplaysCustomScaleFollowsThePreset(t *testing.T) {
	t.Parallel()
	reg, host, _ := displaysPage(t, 120, ui.Rect{W: 1536, H: 864})
	path := "displays.DP-1." + displaysFieldScaleCustom
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if f := host.fields[path]; f == nil || f.Text != "1" {
		t.Fatalf("custom scale field before = %+v, want 1", f)
	}
	reg.setDisplaysDraftLocked(host, "DP-1."+displaysFieldScale, "1.5")
	reg.rebuildPanel(host)
	if got := host.fields[path].Text; got != "1.5" {
		t.Errorf("custom scale field after the 1.5 preset = %q", got)
	}
	activateDisplaysAction(reg, host, &ui.Node{Action: "displays:reset"})
	if got := host.fields[path].Text; got != "1" {
		t.Errorf("custom scale field after discarding = %q, want 1", got)
	}
}

func TestDisplaysHDRRows(t *testing.T) {
	t.Parallel()
	modes := []string{"off", "on"}
	for name, test := range map[string]struct {
		state      *niri.OutputHDR
		saved      *displays.HDRPolicy
		get        string
		options    []string
		describe   string
		brightness string // empty when that row is hidden
	}{
		"no HDR in the compositor": {},
		"off":                      {&niri.OutputHDR{Supported: true, Mode: "off", Modes: modes, SDRWhite: 203}, nil, "off", modes, "HDR is off.", ""},
		"on":                       {&niri.OutputHDR{Supported: true, Enabled: true, Mode: "on", Modes: modes, SDRWhite: 203}, &displays.HDRPolicy{Mode: "on", SDRWhite: 203}, "on", modes, "HDR is on.", "203"},
		"refused":                  {&niri.OutputHDR{Supported: true, Mode: "on", Modes: modes, SDRWhite: 275, Note: "the driver refused HDR"}, &displays.HDRPolicy{Mode: "on", SDRWhite: 275}, "on", modes, "DP-1 stays in SDR: the driver refused HDR.", "275"},
		"no support":               {&niri.OutputHDR{Mode: "off", Modes: modes, SDRWhite: 203, Note: "no HDR here"}, nil, "off", []string{"off"}, "DP-1 stays in SDR: no HDR here.", ""},
		"unreadable":               {&niri.OutputHDR{Supported: true, Mode: "off", Modes: modes, SDRWhite: 203}, &displays.HDRPolicy{}, displaysHDRUnreadable, []string{displaysHDRUnreadable}, "The hdr line in the configuration is not one this shell can read. Change it there.", ""},
		"automatic":                {&niri.OutputHDR{Supported: true, Mode: "auto", Modes: []string{"off", "on", "auto"}, SDRWhite: 203}, nil, "auto", []string{"off", "on", "auto"}, "HDR is off.", "203"},
	} {
		out := displaysTestOutput("DP-1")
		out.HDRState, out.Policy.HDR = test.state, test.saved
		r := &Registry{displaysSnapshot: displays.Snapshot{Outputs: []displays.Output{out}}}
		syncDisplaysDraftLocked(r, r.displaysSnapshot)
		hdr := displaysEntryByPath(r, "displays.DP-1."+displaysFieldHDR)
		white := displaysEntryByPath(r, "displays.DP-1."+displaysFieldSDRWhite)
		if test.state == nil {
			if hdr != nil || white != nil {
				t.Errorf("%s: HDR rows are shown", name)
			}
			continue
		}
		if hdr == nil {
			t.Errorf("%s: no HDR row", name)
			continue
		}
		if got := hdr.Get(config.Config{}); got != test.get || !slices.Equal(hdr.Options, test.options) || len(hdr.OptionLabels) != len(hdr.Options) || hdr.Describe != test.describe {
			t.Errorf("%s: value %q, options %q %q, %q", name, got, hdr.Options, hdr.OptionLabels, hdr.Describe)
		}
		switch {
		case white == nil:
			if test.brightness != "" {
				t.Errorf("%s: no brightness row", name)
			}
		case white.Get(config.Config{}) != test.brightness || !slices.Contains(white.Options, test.brightness):
			t.Errorf("%s: brightness %q of %q, want %q", name, white.Get(config.Config{}), white.Options, test.brightness)
		}
		if target, err := displaysTarget(r.displaysDraft); err != nil || !target["DP-1"].Equal(out.Policy) || displaysDraftDirty(r) {
			t.Errorf("%s: opening the page changed the policy to %+v, %v", name, target["DP-1"], err)
		}
	}
}

func TestDisplaysHDRDraft(t *testing.T) {
	t.Parallel()
	out := displaysTestOutput("DP-1")
	out.HDRState = &niri.OutputHDR{Supported: true, Mode: "off", Modes: []string{"off", "on"}, SDRWhite: 203}
	r := &Registry{displaysSnapshot: displays.Snapshot{Outputs: []displays.Output{out}}}
	syncDisplaysDraftLocked(r, r.displaysSnapshot)
	for _, step := range []struct {
		field, value string
		want         displays.HDRPolicy
	}{
		{displaysFieldHDR, "off", displays.HDRPolicy{Mode: "off", SDRWhite: 203}},
		{displaysFieldHDR, "on", displays.HDRPolicy{Mode: "on", SDRWhite: 203}},
		{displaysFieldSDRWhite, "300", displays.HDRPolicy{Mode: "on", SDRWhite: 300}},
	} {
		r.setDisplaysDraftLocked(nil, "DP-1."+step.field, step.value)
		target, err := displaysTarget(r.displaysDraft)
		if err != nil || target["DP-1"].HDR == nil || *target["DP-1"].HDR != step.want {
			t.Errorf("%s=%s: %+v, %v, want %+v", step.field, step.value, target["DP-1"].HDR, err, step.want)
		}
	}
}
