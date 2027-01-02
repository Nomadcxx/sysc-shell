package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

var weatherSurfaces = []struct {
	name    string
	id      PanelID
	section string
}{
	{"panel", PanelWeather, ""},
	{"page", PanelControlCenter, "weather"},
	{"home", PanelControlCenter, "home"},
}

// weatherCase is a reading that stretches the words or the figures.
type weatherCase struct {
	name    string
	reading services.Reading
	placed  bool
}

func weatherCases() []weatherCase {
	shift := func(code int, by float64, unit services.Unit) services.Reading {
		r := assetWeather()
		r.Code, r.Unit = code, unit
		r.Temperature += by
		r.Apparent = ptrF(*r.Apparent + by)
		for i := range r.Hourly {
			r.Hourly[i].Temperature += by
		}
		for i := range r.Daily {
			r.Daily[i].High += by
			r.Daily[i].Low += by
		}
		return r
	}
	stale := assetWeather()
	stale.FetchedAt, stale.FailedSince = time.Now().Add(-3*time.Hour), time.Now()
	return []weatherCase{
		{"fair", assetWeather(), true},
		{"cold", shift(95, -29, services.UnitCelsius), true},
		{"hot", shift(45, 87, services.UnitFahrenheit), true},
		{"stale", stale, true},
		{"loading", services.Reading{}, true},
		{"failed", services.Reading{FailedSince: time.Now()}, true},
		{"no place", services.Reading{}, false},
	}
}

type weatherSurface struct {
	reg   *Registry
	h     *PanelHost
	panel *wayland.AuxSpec
	scale int
}

func openWeatherSurface(t *testing.T, id PanelID, section, font string, textScale, scale int) *weatherSurface {
	t.Helper()
	reg := newPanelRegistry(t)
	reg.cfg.Bar.FontSize = reg.cfg.Bar.FontSize * textScale / 100
	reg.cfg.Theme.Composition.FontScale = textScale
	reg.weatherClock = func() time.Time { return assetNow }
	reg.cfg.Bar.FontFamily = font
	if err := reg.OpenPanel(id, 7, Trigger{BarEdge: "top", BarZone: 40, OutW: 1920, OutH: 1080}); err != nil {
		t.Fatal(err)
	}
	s := &weatherSurface{reg: reg, panel: drainAux(t, reg, 2)[1].Open, h: reg.panelHosts[id], scale: scale}
	settleHostAnimation(reg, s.h)
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if section != "" {
		s.h.section = section
	}
	return s
}

func (s *weatherSurface) show(t *testing.T, c weatherCase) {
	t.Helper()
	s.reg.mu.Lock()
	s.reg.reading, s.reg.cfg.Weather.Configured = c.reading, c.placed
	s.reg.rebuildPanel(s.h)
	s.reg.mu.Unlock()
	if err := s.panel.Callbacks.Configure(int(s.panel.Width), int(s.panel.Height), s.scale); err != nil {
		t.Fatal(err)
	}
}

// cutText lists the text the painter would end with an ellipsis.
func (s *weatherSurface) cutText(t *testing.T, root *ui.Node) []string {
	t.Helper()
	style := s.h.theme.PanelStyle()
	style.Scale120 = ui.Scale120(s.scale)
	var out []string
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if n.Text != "" && (n.Kind == ui.KindText || n.Kind == ui.KindButton) {
			w, _, err := s.h.text.Measure(n.Text, render.SpecFor(style, ui.TextAttrsOf(n)), n.Tabular)
			if err != nil {
				t.Fatal(err)
			}
			if box := style.Scale120.PhysicalRect(n.Bounds); w > box.W {
				out = append(out, fmt.Sprintf("%q needs %d, has %d", n.Text, w, box.W))
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return out
}

func (s *weatherSurface) weatherRoot(section string) *ui.Node {
	if section != "home" {
		return s.h.root
	}
	// The rest of Home is not this test's business.
	return findWeatherNode(s.h.root, func(n *ui.Node) bool {
		return n.Kind == ui.KindCapsule && findWeatherNode(n, func(c *ui.Node) bool {
			return c.TextRole == theme.RoleDisplayLarge
		}) != nil
	})
}

func findWeatherNode(n *ui.Node, match func(*ui.Node) bool) *ui.Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if got := findWeatherNode(c, match); got != nil {
			return got
		}
	}
	if match(n) {
		return n
	}
	return nil
}

func TestWeatherTextIsNeverCutOff(t *testing.T) {
	for _, surface := range weatherSurfaces {
		for _, size := range []struct {
			font        string
			text, scale int
		}{
			{"", 100, 120}, {"", 100, 150}, {"", 150, 120},
			// A wide face, where it is installed.
			{"DejaVu Sans", 100, 150}, {"DejaVu Sans", 150, 120},
		} {
			t.Run(fmt.Sprintf("%s/%s/text%d/scale%d", surface.name, size.font, size.text, size.scale), func(t *testing.T) {
				t.Parallel()
				s := openWeatherSurface(t, surface.id, surface.section, size.font, size.text, size.scale)
				for _, lang := range []string{"en", "es", "pt", "ja", "ko", "ru"} {
					s.reg.mu.Lock()
					s.h.draft.Session.Language = lang
					s.reg.mu.Unlock()
					for _, c := range weatherCases() {
						s.show(t, c)
						root := s.weatherRoot(surface.section)
						if root == nil {
							t.Fatalf("%s/%s: the card is missing", lang, c.name)
						}
						for _, cut := range s.cutText(t, root) {
							t.Errorf("%s/%s: %s", lang, c.name, cut)
						}
					}
				}
			})
		}
	}
}

// Words and figures keep 4.5:1 on their own ground, and 7:1 in high contrast.
func TestWeatherContainersKeepTheirContrast(t *testing.T) {
	type palette struct {
		name string
		tok  theme.Tokens
		min  float64
	}
	palettes := []palette{{"default", theme.Fallback, 4.5}, {"high contrast", theme.FallbackHighContrast, 7}}
	for _, name := range theme.PaletteNames() {
		for _, mode := range []string{"dark", "light"} {
			if tok, ok := theme.NamedPalette(name, mode, false); ok {
				palettes = append(palettes, palette{name + " " + mode, tok, 4.5})
			}
			if tok, ok := theme.NamedPalette(name, mode, true); ok {
				palettes = append(palettes, palette{name + " " + mode + " high contrast", tok, 7})
			}
		}
	}
	for _, tc := range palettes {
		p := ThemeFromTokens(tc.tok, 12).Palette
		for _, pair := range []struct {
			name     string
			ink, box render.Color
		}{
			{"bright", p.OnPrimaryContainer, p.PrimaryContainer},
			{"dull", p.OnSecondaryContainer, p.SecondaryContainer},
			{"night", p.OnTertiaryContainer, p.TertiaryContainer},
		} {
			if got := theme.ContrastRatio(theme.Color(pair.ink), theme.Color(pair.box)); got < tc.min {
				t.Errorf("%s, %s: contrast %.2f, want %.1f", tc.name, pair.name, got, tc.min)
			}
		}
	}
}

func TestTheWeatherStripShowsItsPills(t *testing.T) {
	for _, tc := range []struct {
		id      PanelID
		section string
		want    int
	}{{PanelWeather, "", 7}, {PanelControlCenter, "weather", 8}} {
		s := openWeatherSurface(t, tc.id, tc.section, "", 100, 120)
		s.show(t, weatherCases()[0])
		strip := keyedScroll(s.h.root, weatherHoursKey)
		if strip == nil {
			t.Fatal("no strip")
		}
		whole := 0
		for _, p := range strip.Children {
			if p.Bounds.X >= strip.Bounds.X && p.Bounds.X+p.Bounds.W <= strip.Bounds.X+strip.Bounds.W {
				whole++
			}
		}
		if whole != tc.want {
			t.Errorf("%v shows %d whole pills, want %d", tc.id, whole, tc.want)
		}
		if first := strip.Children[0]; !strings.HasPrefix(first.Name, "Now") || first.Fill != ui.FillAccent {
			t.Errorf("first pill = %q, fill %v; want the present hour", first.Name, first.Fill)
		}
	}
}

func TestPressingADayMovesTheStripToIt(t *testing.T) {
	s := openWeatherSurface(t, PanelWeather, "", "", 100, 120)
	s.show(t, weatherCases()[0])
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	strip := keyedScroll(s.h.root, weatherHoursKey)
	day := weatherUpcoming(s.reg.reading, assetNow, weatherDays)[1].Date
	s.h.weatherAction(s.reg, weatherDayAction+day)
	if strip.ScrollOffset == 0 {
		t.Fatal("the strip stayed at the present hour")
	}
	first := findWeatherNode(strip, func(n *ui.Node) bool { return n.Key == weatherHourKey+day+"T00:00" })
	if first == nil || first.Bounds.X != strip.Bounds.X {
		t.Fatalf("the strip does not start at midnight of %s: %+v", day, first)
	}
	// An unknown date is ignored rather than sent back to the start.
	at := strip.ScrollOffset
	s.h.weatherAction(s.reg, weatherDayAction+"1999-01-01")
	if strip.ScrollOffset != at {
		t.Fatal("an unknown date moved the strip")
	}
}

func TestTheStripTakesWheelDragAndKeys(t *testing.T) {
	s := openWeatherSurface(t, PanelWeather, "", "", 100, 120)
	s.show(t, weatherCases()[0])
	send := func(e wayland.Event) { s.panel.Callbacks.Handle(e) }
	strip := func() *ui.Node { return keyedScroll(s.h.root, weatherHoursKey) }
	at := strip().Bounds
	x, y := float64(at.X+at.W/2), float64(at.Y+at.H/2)
	send(wayland.Event{Kind: wayland.EventPointerMotion, X: x, Y: y})

	send(wayland.Event{Kind: wayland.EventPointerAxis, AxisValue120: 120})
	wheeled := strip().ScrollOffset
	if wheeled <= 0 {
		t.Fatal("the wheel did not move the strip")
	}
	send(wayland.Event{Kind: wayland.EventPointerAxis, Axis: 1, AxisValue120: -120})
	if got := strip().ScrollOffset; got >= wheeled {
		t.Fatalf("a sideways wheel left the strip at %d", got)
	}

	s.reg.mu.Lock()
	s.h.scrollByOn(strip(), -10000)
	s.reg.mu.Unlock()
	send(wayland.Event{Kind: wayland.EventPointerPress, Button: btnLeft, X: x, Y: y})
	send(wayland.Event{Kind: wayland.EventPointerMotion, X: x - 90, Y: y})
	if got := strip().ScrollOffset; got != 90 {
		t.Fatalf("a 90px drag moved the strip to %d", got)
	}
	send(wayland.Event{Kind: wayland.EventPointerRelease, Button: btnLeft, X: x - 90, Y: y})
	send(wayland.Event{Kind: wayland.EventPointerMotion, X: x, Y: y})
	if got := strip().ScrollOffset; got != 90 {
		t.Fatalf("the strip followed the pointer after the release, to %d", got)
	}

	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	s.h.scrollByOn(strip(), -10000)
	s.h.setFocus(strip())
	if !s.h.stepStrip(1) || strip().ScrollOffset != stripStep(strip()) {
		t.Fatalf("Right moved the strip to %d, want one pill, %d", strip().ScrollOffset, stripStep(strip()))
	}
	s.h.stepStrip(-1)
	if s.h.stepStrip(-1) {
		t.Fatal("Left at the start was swallowed rather than passed on")
	}
}

func TestWeatherDaysAreNamedControlsInOrder(t *testing.T) {
	s := openWeatherSurface(t, PanelWeather, "", "", 100, 120)
	s.show(t, weatherCases()[0])
	var order []string
	for _, n := range ui.Focusables(s.h.root) {
		order = append(order, n.Action)
		if n.Name == "" && n.Text == "" {
			t.Errorf("%q has no name", n.Action)
		}
	}
	strip := slices.Index(order, weatherHoursAction)
	var days []int
	for i, a := range order {
		if strings.HasPrefix(a, weatherDayAction) {
			days = append(days, i)
		}
	}
	if strip < 0 || len(days) != weatherDays || days[0] < strip {
		t.Fatalf("focus order = %v; want the strip, then %d days", order, weatherDays)
	}
}

func TestWeatherStatesOfferTheRightControl(t *testing.T) {
	want := map[string]string{
		"fair": "", "loading": "", "stale": weatherRetryAction, "failed": weatherRetryAction, "no place": weatherLocateAction,
	}
	for _, surface := range weatherSurfaces[:2] {
		s := openWeatherSurface(t, surface.id, surface.section, "", 100, 120)
		for _, c := range weatherCases() {
			action, listed := want[c.name]
			if !listed {
				continue
			}
			s.show(t, c)
			got := ""
			for _, a := range treeActions(s.h.root) {
				if a == weatherRetryAction || a == weatherLocateAction {
					got = a
				}
			}
			if got != action {
				t.Errorf("%s, %s: control %q, want %q", surface.name, c.name, got, action)
			}
		}
	}
}

// Nothing on a weather surface moves by itself, so an open one costs nothing.
func TestAWeatherPanelAtRestIsSettled(t *testing.T) {
	s := openWeatherSurface(t, PanelWeather, "", "", 100, 120)
	s.show(t, weatherCases()[0])
	s.reg.mu.Lock()
	defer s.reg.mu.Unlock()
	if !s.h.anim.Settled() {
		t.Fatal("an idle weather panel keeps asking for frames")
	}
}
