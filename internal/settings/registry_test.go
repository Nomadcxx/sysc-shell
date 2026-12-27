package settings

import (
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/theming"
)

func TestRegistryCoversAllSections(t *testing.T) {
	t.Parallel()
	r := Default()
	sections := []string{"Bar", "Widgets", "Appearance", "Panels", "Session", "Accessibility", "Tray"}
	for _, s := range sections {
		if len(r.Section(s)) == 0 {
			t.Fatalf("section %s empty", s)
		}
	}
}

func TestShowPassiveTraySettingIsDiscoverable(t *testing.T) {
	e := Default().ByPath("tray.show-passive")
	if e == nil {
		t.Fatal("tray.show-passive is not registered")
	}
	if e.Section != "Tray" {
		t.Fatalf("section = %q, want Tray", e.Section)
	}
	cfg := config.Default()
	if got := e.Get(cfg); got != "false" {
		t.Fatalf("default = %q, want false", got)
	}
	if err := e.Set(&cfg, "true"); err != nil {
		t.Fatal(err)
	}
	if got := e.Get(cfg); got != "true" {
		t.Fatalf("after setting true = %q", got)
	}
}

func TestNightLightSettingsValidateAndUseHundredKelvinSteps(t *testing.T) {
	r := Default()
	for _, path := range []string{"night-light.night-kelvin", "night-light.day-kelvin"} {
		e := r.ByPath(path)
		if e == nil || e.Step != 100 || e.Kind != KindInt || e.Present != PresentSlider {
			t.Fatalf("%s entry = %+v, want a 100 K slider", path, e)
		}
	}
	if e := r.ByPath("night-light.mode"); e == nil || e.Section != "Night Light" || e.Present != PresentAuto || !slices.Equal(e.Options,
		[]string{config.NightLightModeOff, config.NightLightModeSunset, config.NightLightModeCustom, config.NightLightModeAlways}) {
		t.Fatalf("night-light.mode entry = %+v", e)
	}
	cfg := config.Default()
	if err := r.ByPath("night-light.night-kelvin").Set(&cfg, "3501"); err == nil {
		t.Fatal("night temperature accepted a value outside the 100 K steps")
	}
	cfg.NightLight.DayKelvin = 4500
	if err := r.ByPath("night-light.night-kelvin").Set(&cfg, "5000"); err == nil {
		t.Fatal("night temperature exceeded the configured day temperature")
	}
}

func TestEntryGetSetRoundTrip(t *testing.T) {
	t.Parallel()
	r := Default()
	e := r.ByPath("bar.height")
	if e == nil || e.Kind != KindInt {
		t.Fatal("bar.height must be KindInt")
	}
	cfg := config.Default()
	if err := e.Set(&cfg, "48"); err != nil {
		t.Fatal(err)
	}
	if got := e.Get(cfg); got != "48" {
		t.Fatalf("got %q, want 48", got)
	}
}

func TestSetRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	e := Default().ByPath("bar.edge")
	if e == nil {
		t.Fatal("missing bar.edge")
	}
	if err := e.Set(&cfg, "diagonal"); err == nil {
		t.Fatal("enum must reject")
	}
	e2 := Default().ByPath("bar.height")
	if err := e2.Set(&cfg, "not-a-number"); err == nil {
		t.Fatal("int must reject")
	}
}

func TestPolkitAgentSettingRoundTrips(t *testing.T) {
	t.Parallel()
	entry := Default().ByPath("session.polkit_agent")
	if entry == nil || entry.Kind != KindEnum {
		t.Fatal("missing session.polkit_agent enum")
	}
	want := []string{"auto", "on", "off"}
	if !slices.Equal(entry.Options, want) {
		t.Fatalf("polkit agent options = %v, want %v", entry.Options, want)
	}
	cfg := config.Default()
	if err := entry.Set(&cfg, "off"); err != nil {
		t.Fatal(err)
	}
	if got := entry.Get(cfg); got != "off" || cfg.Session.PolkitAgent != "off" {
		t.Fatalf("polkit agent setting = %q / %q, want off", got, cfg.Session.PolkitAgent)
	}
}

func TestBarEdgeSettingCanSelectEveryEdge(t *testing.T) {
	t.Parallel()
	entry := Default().ByPath("bar.edge")
	if entry == nil {
		t.Fatal("missing bar.edge")
	}
	want := []string{"top", "bottom", "left", "right"}
	if !slices.Equal(entry.Options, want) {
		t.Fatalf("bar.edge options = %v, want %v", entry.Options, want)
	}
	for _, edge := range want {
		cfg := config.Default()
		if err := entry.Set(&cfg, edge); err != nil {
			t.Errorf("select %s: %v", edge, err)
			continue
		}
		if got := entry.Get(cfg); got != edge || cfg.Bar.Edge != edge {
			t.Errorf("select %s = getter %q config %q", edge, got, cfg.Bar.Edge)
		}
	}
}

func TestSearchMatchesLabels(t *testing.T) {
	t.Parallel()
	// Motion is three settings now: the composition axis, its speed, and the
	// accessibility switch. The search has to reach each of them, so this
	// asserts membership rather than which one sorts first.
	want := map[string]bool{
		"appearance.motion":            false,
		"appearance.motion-speed":      false,
		"accessibility.reduced-motion": false,
	}
	for _, e := range Default().Search("motion") {
		if _, ok := want[e.Path]; ok {
			want[e.Path] = true
		}
	}
	for path, found := range want {
		if !found {
			t.Errorf("search motion did not reach %s", path)
		}
	}
}

func TestRegistryWidgetsFollowConfiguredBar(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Bar.Left = []config.Item{{ID: "window-title", MaxWidth: 200}}
	cfg.Bar.Center = nil
	cfg.Bar.Right = nil
	// Entries address one item rather than a widget type (D4), so the path
	// carries the position: "widgets.left.0.max-width", not
	// "widgets.window-title.max-width".
	r := DefaultFor(cfg)
	if r.ByPath("widgets.left.0.max-width") == nil {
		t.Fatal("title option missing for configured bar")
	}
	for _, e := range r.Section("Widgets") {
		if strings.Contains(e.Path, "format") {
			t.Fatalf("clock option %q present though no clock is on the bar", e.Path)
		}
	}
}

// TestAppearanceAxesRoundTrip covers every D3 axis through the registry: it is
// discoverable, it reports the configured value, and setting it lands back on
// the composition. An axis that resolves into the theme but cannot be reached
// from settings is not exposed, however well it paints.
func TestAppearanceAxesRoundTrip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		set  string
		get  func(config.Config) string
	}{
		{"appearance.density", "comfortable", func(c config.Config) string { return string(c.Theme.Density) }},
		{"appearance.font-family", "Iosevka", func(c config.Config) string { return c.Theme.FontFamily }},
		{"appearance.mono-font-family", "Iosevka Term", func(c config.Config) string { return c.Theme.MonoFontFamily }},
		{"appearance.font-scale", "125", func(c config.Config) string { return strconv.Itoa(c.Theme.FontScale) }},
		{"appearance.font-weight", "500", func(c config.Config) string { return strconv.Itoa(c.Theme.FontWeight) }},
		{"appearance.radius", "20", func(c config.Config) string { return strconv.Itoa(c.Theme.Radius) }},
		{"appearance.motion", "expressive", func(c config.Config) string { return string(c.Theme.Motion) }},
		{"appearance.motion-speed", "200", func(c config.Config) string { return strconv.Itoa(c.Theme.MotionSpeed) }},
		{"appearance.bar-opacity", "90", func(c config.Config) string { return strconv.Itoa(c.Theme.BarOpacity) }},
		{"appearance.panel-opacity", "85", func(c config.Config) string { return strconv.Itoa(c.Theme.PanelOpacity) }},
		{"appearance.overlay-opacity", "80", func(c config.Config) string { return strconv.Itoa(c.Theme.OverlayOpacity) }},
		{"appearance.elevation", "standard", func(c config.Config) string { return string(c.Theme.Elevation) }},
		{"appearance.glass", "auto", func(c config.Config) string { return string(c.Theme.Glass) }},
		{"appearance.glass-intensity", "80", func(c config.Config) string { return strconv.Itoa(c.Theme.GlassIntensity) }},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			e := Default().ByPath(tc.path)
			if e.Path == "" {
				t.Fatalf("%s is not registered", tc.path)
			}
			if e.Section != "Appearance" {
				t.Errorf("section = %q, want Appearance", e.Section)
			}
			cfg := config.Default()
			if err := e.Set(&cfg, tc.set); err != nil {
				t.Fatalf("set: %v", err)
			}
			if got := tc.get(cfg); got != tc.set {
				t.Errorf("config holds %q, want %q", got, tc.set)
			}
			if got := e.Get(cfg); got != tc.set {
				t.Errorf("Get = %q, want %q", got, tc.set)
			}
		})
	}
}

// TestAppearanceIntegerAxesAreBounded keeps the percent and weight fields on
// the integer control with the bounds the theme package defines, rather than a
// second copy of the range that can drift from it.
func TestAppearanceIntegerAxesAreBounded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path     string
		min, max int
	}{
		{"appearance.font-scale", theme.FontScaleMin, theme.FontScaleMax},
		{"appearance.font-weight", theme.FontWeightMin, theme.FontWeightMax},
		{"appearance.radius", theme.RadiusFloor, theme.RadiusMax},
		{"appearance.motion-speed", theme.SpeedMin, theme.SpeedMax},
		{"appearance.bar-opacity", theme.OpacityMin, theme.OpacityMax},
		{"appearance.glass-intensity", theme.GlassIntensityMin, theme.GlassIntensityMax},
	} {
		e := Default().ByPath(tc.path)
		if e.Min != tc.min || e.Max != tc.max {
			t.Errorf("%s bounds = %d..%d, want %d..%d", tc.path, e.Min, e.Max, tc.min, tc.max)
		}
		cfg := config.Default()
		if err := e.Set(&cfg, strconv.Itoa(tc.max+1)); err == nil {
			t.Errorf("%s accepted %d, above its maximum", tc.path, tc.max+1)
		}
	}
}

// TestAppearancePresetRebasesTheAxes checks a preset reseeds the axes still
// sitting on the old preset's value while keeping one the user changed. That
// is the whole point of the rebase helper: switching preset must not silently
// discard a deliberate choice.
func TestAppearancePresetRebasesTheAxes(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	if err := Default().ByPath("appearance.density").Set(&cfg, "comfortable"); err != nil {
		t.Fatal(err)
	}
	before := cfg.Theme.Radius
	if err := Default().ByPath("appearance.preset").Set(&cfg, "compact"); err != nil {
		t.Fatal(err)
	}
	if cfg.Theme.Preset != theme.PresetCompact {
		t.Errorf("preset = %q, want compact", cfg.Theme.Preset)
	}
	if cfg.Theme.Density != "comfortable" {
		t.Errorf("density = %q; a deliberate choice was discarded by the preset", cfg.Theme.Density)
	}
	if cfg.Theme.Radius == before {
		t.Errorf("radius stayed %d; an axis still on the old preset was not reseeded", before)
	}
}

func TestDensitySettingDoesNotPersistAStaleDerivedBar(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		explicit   bool
		wantHeight int
	}{
		// The default row's 31 px band and the 4 px gap on each side.
		{name: "derived", wantHeight: 39},
		{name: "explicit bar override", explicit: true, wantHeight: 52},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			if tc.explicit {
				cfg.Bar.Height = 52
			}
			if err := Default().ByPath("appearance.density").Set(&cfg, string(theme.DensityDefault)); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := config.Write(path, cfg); err != nil {
				t.Fatal(err)
			}
			back, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if back.Bar.Height != tc.wantHeight {
				t.Fatalf("reloaded bar height = %d, want %d", back.Bar.Height, tc.wantHeight)
			}
		})
	}
}

func TestWallpaperCycleSettingsExposeAndValidatePolicy(t *testing.T) {
	cfg := config.Default()
	settings := DefaultFor(cfg)
	for _, tc := range []struct {
		path  string
		value string
		want  string
	}{
		{"wallpaper.cycle-enabled", "true", "true"},
		{"wallpaper.cycle-mode", "time", "time"},
		{"wallpaper.cycle-interval", "30m", "30m0s"},
		{"wallpaper.cycle-time", "08:30", "08:30"},
	} {
		e := settings.ByPath(tc.path)
		if e == nil {
			t.Fatalf("missing setting %q", tc.path)
		}
		if err := e.Set(&cfg, tc.value); err != nil {
			t.Fatalf("set %s: %v", tc.path, err)
		}
		if got := e.Get(cfg); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.path, got, tc.want)
		}
	}

	for _, tc := range []struct{ path, value string }{
		{"wallpaper.cycle-mode", "random"},
		{"wallpaper.cycle-interval", "30s"},
		{"wallpaper.cycle-time", "25:00"},
		{"wallpaper.cycle-time", "8:30"},
	} {
		e := settings.ByPath(tc.path)
		if e == nil {
			t.Fatalf("missing setting %q", tc.path)
		}
		if err := e.Set(&cfg, tc.value); err == nil {
			t.Errorf("setting %s accepted %q", tc.path, tc.value)
		}
	}
}

// TestEntryUsesItsOwnAccessors is the whole point of D1: an entry carries the
// code that reads and writes its field, so a new setting cannot be declared
// without one and no switch can fall through to an empty string.
func TestEntryUsesItsOwnAccessors(t *testing.T) {
	t.Parallel()
	e := Entry{
		Path: "test.flag", Label: "Flag", Section: "Bar", Kind: KindBool,
		Get: func(c config.Config) string { return strconv.FormatBool(c.Bar.Enabled) },
		Set: func(c *config.Config, v string) error {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return err
			}
			c.Bar.Enabled = b
			return nil
		},
	}
	cfg := config.Default()
	cfg.Bar.Enabled = false
	if got := e.Get(cfg); got != "false" {
		t.Fatalf("Get = %q, want false", got)
	}
	if err := e.Set(&cfg, "true"); err != nil {
		t.Fatal(err)
	}
	if !cfg.Bar.Enabled {
		t.Fatal("Set did not reach the field")
	}
}

// TestEveryConfigDomainHasAnEntry is the guard against the five-of-twelve gap
// reopening. Weather, Wallpaper, Tray, Outputs and Plugins were modelled in
// configuration and unreachable from every surface, and that happened quietly
// because nothing ever asserted otherwise.
//
// It runs against a configuration that exercises each domain rather than
// config.Default(), because D9 exposes three of them as a row per discovered
// item: a tray token, an output override and a plugin have no rows until one
// exists to carry them. Asserting against an empty default would force a
// placeholder entry per domain, which is what this guard exists to prevent.
func TestEveryConfigDomainHasAnEntry(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Hidden = []string{"steam"}
	cfg.Outputs = []config.OutputOverride{{Connector: "DP-1", Bar: cfg.Bar}}
	cfg.Plugins.Enabled = []string{"com.example.widget"}
	r := DefaultFor(cfg)

	for _, prefix := range []string{
		"bar.", "appearance.", "theme.templates.", "panels.", "session.",
		"accessibility.", "weather.", "wallpaper.", "tray.", "outputs.",
		"terminal-art.", "sounds.",
	} {
		found := false
		for _, section := range SectionNames() {
			for _, e := range r.Section(section) {
				if strings.HasPrefix(e.Path, prefix) {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("no settings entry reaches the %q domain", prefix)
		}
	}
}

// TestEverySectionIsOneOfTheNamedSections closes the other half of the same
// hole: the pane walks SectionNames, so an entry filed under a section the
// rail does not list is as unreachable as one that was never written.
func TestEverySectionIsOneOfTheNamedSections(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Pinned = []string{"steam"}
	cfg.Outputs = []config.OutputOverride{{Connector: "DP-1", Bar: cfg.Bar}}
	cfg.Plugins.Enabled = []string{"com.example.widget"}

	names := SectionNames()
	// Night Light adds one section to the Look cluster, Sounds, Display
	// Settings and Network one each to System, and Applications one to Shell.
	if len(names) != 21 {
		t.Fatalf("SectionNames = %d sections, want 21", len(names))
	}
	for _, e := range DefaultFor(cfg).entries {
		if !slices.Contains(names, e.Section) {
			t.Errorf("%s is filed under %q, which no section lists", e.Path, e.Section)
		}
		if pages := SectionPages(e.Section); len(pages) > 0 && !slices.Contains(pages, e.Page) {
			t.Errorf("%s is on page %q, which %s does not list", e.Path, e.Page, e.Section)
		}
	}
}

// TestEveryEnumOptionSurvivesTheLoader is the drift guard for the vocabularies
// this package restates. An option the loader refuses produces a setting that
// writes a file the shell then declines to start from, and the user sees the
// shell fail rather than the setting fail.
func TestEveryEnumOptionSurvivesTheLoader(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Tray.Hidden = []string{"steam"}
	base.Outputs = []config.OutputOverride{{Connector: "DP-1", Bar: base.Bar}}
	base.Plugins.Enabled = []string{"com.example.widget"}

	for _, e := range DefaultFor(base).entries {
		if e.Kind != KindEnum {
			continue
		}
		for _, option := range e.Options {
			t.Run(e.Path+"="+option, func(t *testing.T) {
				cfg := base
				if err := e.Set(&cfg, option); err != nil {
					t.Fatalf("set: %v", err)
				}
				path := filepath.Join(t.TempDir(), "config.json")
				if err := config.Write(path, cfg); err != nil {
					t.Fatalf("write: %v", err)
				}
				if _, err := config.Load(path); err != nil {
					t.Fatalf("the shell refuses what this option wrote: %v", err)
				}
			})
		}
	}
}

// TestWeatherPlaceIsOneWayOrTheOther holds the loader's exclusive rule at the
// setting: coordinates and a city name cannot both reach the file, and the
// writer prefers the city, so coordinates set beside a stale city would be
// silently discarded.
func TestWeatherPlaceIsOneWayOrTheOther(t *testing.T) {
	t.Parallel()
	r := Default()
	cfg := config.Default()

	if err := r.ByPath("weather.city").Set(&cfg, "Bristol"); err != nil {
		t.Fatal(err)
	}
	if err := r.ByPath("weather.latitude").Set(&cfg, "51.45"); err != nil {
		t.Fatal(err)
	}
	if err := r.ByPath("weather.longitude").Set(&cfg, "-2.58"); err != nil {
		t.Fatal(err)
	}
	if cfg.Weather.City != "" {
		t.Errorf("city = %q; coordinates did not displace it", cfg.Weather.City)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	back, err := config.Load(path)
	if err != nil {
		t.Fatalf("the shell refuses what the weather settings wrote: %v", err)
	}
	if back.Weather.Latitude != 51.45 || back.Weather.Longitude != -2.58 {
		t.Errorf("coordinates came back as %v,%v", back.Weather.Latitude, back.Weather.Longitude)
	}
}

func TestClearingWeatherCityUnsetsCityLocation(t *testing.T) {
	t.Parallel()
	r := Default()
	cfg := config.Default()
	city := r.ByPath("weather.city")
	if err := city.Set(&cfg, "Bristol"); err != nil {
		t.Fatal(err)
	}
	if err := city.Set(&cfg, ""); err != nil {
		t.Fatal(err)
	}
	if cfg.Weather.Configured {
		t.Fatal("cleared city left the weather location configured")
	}
	if cfg.Weather.City != "" || cfg.Weather.Latitude != 0 || cfg.Weather.Longitude != 0 {
		t.Fatalf("cleared city left place data: %+v", cfg.Weather)
	}
}

func TestClearingEmptyWeatherCityPreservesCoordinateLocation(t *testing.T) {
	t.Parallel()
	r := Default()
	cfg := config.Default()
	cfg.Weather.Configured = true
	cfg.Weather.Latitude = 51.45
	cfg.Weather.Longitude = -2.58

	if err := r.ByPath("weather.city").Set(&cfg, ""); err != nil {
		t.Fatal(err)
	}
	if !cfg.Weather.Configured {
		t.Fatal("clearing an empty city unset the coordinate location")
	}
	if cfg.Weather.Latitude != 51.45 || cfg.Weather.Longitude != -2.58 {
		t.Fatalf("coordinates changed to %v,%v", cfg.Weather.Latitude, cfg.Weather.Longitude)
	}
}

func TestWeatherPreferencesPersistBeforeAPlaceIsSet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, value, wantUnit string
		wantInterval                time.Duration
	}{
		{"unit", "weather.unit", "fahrenheit", "fahrenheit", 15 * time.Minute},
		{"interval", "weather.interval", "30m", "celsius", 30 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := Default()
			cfg := config.Default()
			if err := r.ByPath(tc.path).Set(&cfg, tc.value); err != nil {
				t.Fatalf("set %s: %v", tc.path, err)
			}

			path := filepath.Join(t.TempDir(), "config.json")
			if err := config.Write(path, cfg); err != nil {
				t.Fatalf("write: %v", err)
			}
			back, err := config.Load(path)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if back.Weather.Unit != tc.wantUnit || back.Weather.Interval != tc.wantInterval {
				t.Fatalf("weather preferences = %q/%v, want %q/%v", back.Weather.Unit, back.Weather.Interval, tc.wantUnit, tc.wantInterval)
			}
			if back.Weather.Configured || back.Weather.City != "" || back.Weather.Latitude != 0 || back.Weather.Longitude != 0 {
				t.Fatalf("preferences configured a place: %+v", back.Weather)
			}
		})
	}
}

// TestBoundsRejectWhatTheLoaderWouldReject keeps the numeric entries from
// writing a file that cannot be read back.
func TestBoundsRejectWhatTheLoaderWouldReject(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, tc := range []struct{ path, value string }{
		{"weather.latitude", "91"},
		{"weather.longitude", "-181"},
		{"weather.interval", "0s"},
		{"weather.interval", "fortnightly"},
		{"wallpaper.fade-duration", "-1"},
		{"wallpaper.image-directory", "  "},
		{"weather.city", strings.Repeat("x", 81)},
		{"weather.location", "two\nlines"},
	} {
		cfg := config.Default()
		if err := r.ByPath(tc.path).Set(&cfg, tc.value); err == nil {
			t.Errorf("%s accepted %q", tc.path, tc.value)
		}
	}
}

// TestResetUsesThePresetForThemeAxes holds D5: "default" is not one thing.
// config.Write bases every appearance axis against the selected preset and
// everything else against Default(), so reset has to resolve an entry through
// the same rule the writer uses, or resetting an axis writes a value the
// writer then records as a deviation.
func TestResetUsesThePresetForThemeAxes(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Theme.Preset = theme.PresetCompact
	comp, ok := theme.PresetComposition(theme.PresetCompact)
	if !ok {
		t.Fatal("compact preset is missing")
	}
	cfg.Theme.Composition = comp

	r := DefaultFor(cfg)
	e := r.ByPath("appearance.radius")
	if e == nil {
		t.Fatal("appearance.radius is missing")
	}
	if !e.IsDefault(cfg) {
		t.Fatal("an axis sitting on its preset value must read as default")
	}
	if got := e.Default(cfg); got != strconv.Itoa(comp.Radius) {
		t.Fatalf("Default = %q, want the preset's %d", got, comp.Radius)
	}

	cfg.Theme.Radius = comp.Radius + 3
	if e.IsDefault(cfg) {
		t.Fatal("a changed axis must not read as default, or its row hides its reset")
	}

	acc := r.ByPath("accessibility.reduced-motion")
	if got := acc.Default(cfg); got != "false" {
		t.Fatalf("a non-theme entry defaults against config.Default(), got %q", got)
	}
}

// TestEveryEntryResolvesADefault stops a new entry shipping without one: a nil
// Default reads as always-default, so the row silently loses its reset rather
// than failing anywhere visible.
func TestEveryEntryResolvesADefault(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Hidden = []string{"steam"}
	cfg.Outputs = []config.OutputOverride{{Connector: "DP-1", Bar: cfg.Bar}}
	cfg.Plugins.Enabled = []string{"com.example.widget"}
	for _, e := range DefaultFor(cfg).entries {
		if e.Default == nil {
			t.Errorf("%s resolves no default", e.Path)
		}
	}
}

// TestPresetAxesTrackTheirPreset is the guard on the axis set itself. Every
// composition axis has to follow the preset, and an axis left out of that set
// would resolve against config.Default() instead, quietly disagreeing with the
// writer for exactly the entries D5 is about.
func TestPresetAxesTrackTheirPreset(t *testing.T) {
	t.Parallel()
	standard := config.Default()
	compact := standard
	comp, ok := theme.PresetComposition(theme.PresetCompact)
	if !ok {
		t.Fatal("compact preset is missing")
	}
	compact.Theme.Preset = theme.PresetCompact
	compact.Theme.Composition = comp

	moved := 0
	for _, path := range presetAxisPaths() {
		e := DefaultFor(standard).ByPath(path)
		if e == nil {
			t.Errorf("%s is named as a preset axis but is not registered", path)
			continue
		}
		if e.Default(standard) != e.Default(compact) {
			moved++
		}
	}
	if moved == 0 {
		t.Fatal("no named axis resolved differently under another preset")
	}
}

// TestSeedOffersStockNamesWhenSourceIsStock is half of sysc-107: with the
// source on stock the seed names one of a closed set, so it is a picker.
func TestSeedOffersStockNamesWhenSourceIsStock(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.ThemeGen.Source = "stock"
	e := DefaultFor(cfg).ByPath("appearance.seed")
	if e == nil {
		t.Fatal("appearance.seed is missing")
	}
	if e.Kind != KindEnum {
		t.Fatalf("Kind = %v, want an enum when the source is stock", e.Kind)
	}
	if len(e.Options) != len(theme.StockNames()) {
		t.Fatalf("Options = %d, want the %d stock names", len(e.Options), len(theme.StockNames()))
	}
}

// TestSourceCarriesASeedItsOwnSourceCanRead is the other half. The source and
// the seed are one choice spread over two fields: the loader reads the seed
// through the source, so changing the source alone left a seed it refused and
// the shell stopped loading its own configuration. Picking a stock theme was
// impossible for that reason, not because the picker was missing.
func TestSourceCarriesASeedItsOwnSourceCanRead(t *testing.T) {
	t.Parallel()
	for _, source := range themeSources {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			cfg := config.Default()
			if err := Default().ByPath("appearance.source").Set(&cfg, source); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := config.Write(path, cfg); err != nil {
				t.Fatal(err)
			}
			back, err := config.Load(path)
			if err != nil {
				t.Fatalf("selecting %q wrote a configuration the shell refuses: %v", source, err)
			}
			if back.ThemeGen.Source != source {
				t.Errorf("source came back as %q", back.ThemeGen.Source)
			}
		})
	}
}

// TestEveryEntryCarriesADescriptionAndAGroup keeps the row anatomy whole. A
// row without a caption is the legibility gap this milestone exists to close,
// and an entry with no group falls outside every heading the pane renders.
func TestEveryEntryCarriesADescriptionAndAGroup(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Hidden = []string{"steam"}
	cfg.Outputs = []config.OutputOverride{{Connector: "DP-1", Bar: cfg.Bar}}
	cfg.Plugins.Enabled = []string{"com.example.widget"}
	for _, e := range DefaultFor(cfg).entries {
		if e.Describe == "" {
			t.Errorf("%s carries no description", e.Path)
		}
		if e.Group == "" {
			t.Errorf("%s belongs to no group", e.Path)
		}
	}
}

// TestSearchMatchesDescriptionsAsWellAsLabels makes search double as
// discovery: the word a user knows is often in the explanation rather than in
// the label, and matching only labels hides the setting that would have
// answered them.
func TestSearchMatchesDescriptionsAsWellAsLabels(t *testing.T) {
	t.Parallel()
	hits := Default().Search("replaces any coordinates")
	if len(hits) == 0 {
		t.Fatal("a term appearing only in a description found nothing")
	}
	for _, e := range hits {
		if e.Path == "weather.city" {
			return
		}
	}
	t.Fatalf("search did not reach weather.city, got %d other matches", len(hits))
}

// Task 7 and D4. eachItem applied an option change to every widget of a type,
// so a user with a time widget and a date widget could not give them different
// formats from any interface. This is a live defect independent of the editor,
// and it is the case that names it.
func TestTwoClocksTakeDifferentFormats(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Bar.Left = []config.Item{
		{ID: "clock", Format: "15:04"},
		{ID: "clock", Format: "15:04"},
	}
	cfg.Bar.Center, cfg.Bar.Right = nil, nil

	r := DefaultFor(cfg)
	var paths []string
	for _, e := range r.Section("Widgets") {
		if strings.Contains(e.Path, "format") {
			paths = append(paths, e.Path)
		}
	}
	if len(paths) != 2 {
		t.Fatalf("two clocks produced %d format entries (%v), want one each", len(paths), paths)
	}

	first := r.ByPath(paths[0])
	if err := first.Set(&cfg, "Mon 2 Jan"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := cfg.Bar.Left[0].Format; got != "Mon 2 Jan" {
		t.Errorf("first clock format = %q, want the new one", got)
	}
	if got := cfg.Bar.Left[1].Format; got != "15:04" {
		t.Errorf("second clock format = %q; the write reached a widget it did not address", got)
	}
}

// Two clocks inside one bar group share the group's lane position, so the
// group title has to carry the member too or the pane shows one card with two
// identical "Format" rows and no way to tell which clock each one sets.
func TestGroupedClocksGetTheirOwnGroups(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Bar.Left, cfg.Bar.Right = nil, nil
	cfg.Bar.Center = []config.Item{{ID: "group", Items: []config.Item{
		{ID: "clock", Format: "15:04"},
		{ID: "clock", Format: "Mon 2 Jan"},
	}}}

	var groups []string
	for _, e := range DefaultFor(cfg).Section("Widgets") {
		if strings.HasSuffix(e.Path, ".format") {
			groups = append(groups, e.Group)
		}
	}
	want := []string{"Clock (centre 1, item 1)", "Clock (centre 1, item 2)"}
	if !slices.Equal(groups, want) {
		t.Errorf("grouped clock groups = %q, want %q", groups, want)
	}
}

// D3: addressing a widget is what mints its id, and an option write is one of
// the three things the design names as addressing it.
func TestAnOptionWriteMintsTheWidgetsId(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Bar.Left = []config.Item{{ID: "clock", Format: "15:04"}}
	cfg.Bar.Center, cfg.Bar.Right = nil, nil

	r := DefaultFor(cfg)
	var entry *Entry
	for _, e := range r.Section("Widgets") {
		if strings.Contains(e.Path, "format") {
			entry = r.ByPath(e.Path)
			break
		}
	}
	if entry == nil {
		t.Fatal("no clock format entry")
	}
	if cfg.Bar.Left[0].Instance != "" {
		t.Fatal("the clock already had an id; this test no longer covers minting")
	}
	if err := entry.Set(&cfg, "Mon 2 Jan"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if cfg.Bar.Left[0].Instance == "" {
		t.Error("an option write left the widget anonymous, so nothing can address it later")
	}
}

func TestWidgetScrollActionEntryIsScopedAndBounded(t *testing.T) {
	t.Parallel()
	cfg, err := config.Parse([]byte(`{"bar":{"items":{"left":[{"id":"group","items":["clock","volume"]}]}}}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := DefaultFor(cfg)
	clock := r.ByPath("widgets.left.0.0.scroll")
	volume := r.ByPath("widgets.left.0.1.scroll")
	if clock == nil || volume == nil {
		t.Fatalf("scroll entries = clock:%v volume:%v, want one row per bar item", clock != nil, volume != nil)
	}
	if clock.Kind != KindEnum || len(clock.Options) != 3 {
		t.Fatalf("scroll entry kind/options = %d/%v, want a three-action enum", clock.Kind, clock.Options)
	}
	if got := clock.Get(cfg); got != "none" {
		t.Fatalf("clock scroll action = %q, want none", got)
	}
	if got := volume.Get(cfg); got != "volume" {
		t.Fatalf("volume scroll action = %q, want the existing volume default", got)
	}
	if err := clock.Set(&cfg, "brightness"); err != nil {
		t.Fatalf("Set brightness: %v", err)
	}
	if got := clock.Get(cfg); got != "brightness" {
		t.Fatalf("clock scroll action after edit = %q, want brightness", got)
	}
	if got := volume.Get(cfg); got != "volume" {
		t.Fatalf("editing the clock changed volume scroll action to %q", got)
	}
	if err := clock.Set(&cfg, "command"); err == nil {
		t.Fatal("accepted a scroll action outside the bounded enum")
	}
}

// Task 14 and D9. The three comma-separated string entries are gone, replaced
// by the lane editor. They were the only way to reach lane arrangement before
// it existed, which is why their retirement came last rather than first.
func TestTheCommaSeparatedItemEntriesAreRetired(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, path := range []string{"bar.items.left", "bar.items.center", "bar.items.right"} {
		if e := r.ByPath(path); e != nil {
			t.Errorf("%s is still registered; the lane editor replaces it", path)
		}
	}
	// The Bar section still exists and still carries its geometry rows: the
	// retirement must not have taken the section with it.
	if len(r.Section("Bar")) == 0 {
		t.Error("the Bar section is empty")
	}
}

// KindFont is the enumerating control: the surface offers the families it
// scanned. It was declared on weather.city, weather.latitude and
// weather.longitude, and the three settings that actually name a font were
// left as plain strings, so the Place group offered a list of typefaces to
// answer "which city" and a font had to be typed from memory. Kind is a
// presentation choice, which is exactly why nothing else caught it: every
// setter still validated, so both halves round-tripped while the surface was
// unusable.
func TestFontKindIsDeclaredOnTheSettingsThatNameAFont(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, path := range []string{
		"bar.font-family", "appearance.font-family", "appearance.mono-font-family",
	} {
		e := r.ByPath(path)
		if e == nil {
			t.Errorf("%s is not registered", path)
			continue
		}
		if e.Kind != KindFont {
			t.Errorf("%s has kind %d, want KindFont so the surface can enumerate families", path, e.Kind)
		}
	}
	for _, path := range []string{
		"weather.city", "weather.latitude", "weather.longitude",
	} {
		e := r.ByPath(path)
		if e == nil {
			t.Errorf("%s is not registered", path)
			continue
		}
		if e.Kind == KindFont {
			t.Errorf("%s has kind KindFont, so the surface offers font families for a place", path)
		}
	}
}

// An entry that declares an empty row is promising the surface that empty is
// a state the setting can hold. The appearance font families cannot hold it —
// the loader refuses an empty family — so a picker offering the row there
// would write a configuration the shell then declines to start from. This is
// the same round trip the enum options go through, for the same reason.
func TestEveryDeclaredEmptyValueSurvivesTheLoader(t *testing.T) {
	t.Parallel()
	base := config.Default()
	declared := 0
	for _, e := range DefaultFor(base).entries {
		if e.EmptyLabel == "" {
			continue
		}
		declared++
		t.Run(e.Path, func(t *testing.T) {
			cfg := base
			if err := e.Set(&cfg, ""); err != nil {
				t.Fatalf("set empty: %v", err)
			}
			path := filepath.Join(t.TempDir(), "config.json")
			if err := config.Write(path, cfg); err != nil {
				t.Fatalf("write: %v", err)
			}
			back, err := config.Load(path)
			if err != nil {
				t.Fatalf("the shell refuses the empty this entry offers: %v", err)
			}
			if got := e.Get(back); got != "" {
				t.Errorf("empty round-tripped as %q; the row would not stay selected", got)
			}
		})
	}
	if declared == 0 {
		t.Skip("no registry entry declares an empty row, so there is nothing to round-trip")
	}
}

// The input radius axis is reachable from the pane. It existed in the theme
// and in every preset, but with no catalogue entry the only way to set it was
// to hand-edit a document, which is the gap sub-project A was about closing.
func TestInputRadiusHasAnEntryThatWritesTheAxis(t *testing.T) {
	t.Parallel()
	r := DefaultFor(config.Default())
	entry := r.ByPath("appearance.input-radius")
	if entry == nil {
		t.Fatal("no settings entry reaches the input radius axis")
	}
	if entry.Kind != KindInt || entry.Min != theme.RadiusFloor || entry.Max != theme.RadiusMax {
		t.Fatalf("entry = %+v, want an int bounded like its sibling", entry)
	}
	cfg := config.Default()
	if err := entry.Set(&cfg, "18"); err != nil {
		t.Fatal(err)
	}
	if cfg.Theme.InputRadius != 18 {
		t.Fatalf("input radius = %d, want 18", cfg.Theme.InputRadius)
	}
	if got := entry.Get(cfg); got != "18" {
		t.Fatalf("entry reads back %q, want \"18\"", got)
	}
}

// The radius sliders start at the floor: below it the theme lifts the value
// anyway, and zero once turned every card into a pill.
func TestRadiusSlidersStartAtTheFloor(t *testing.T) {
	t.Parallel()
	r := DefaultFor(config.Default())
	for _, path := range []string{"appearance.radius", "appearance.input-radius"} {
		entry := r.ByPath(path)
		if entry == nil || entry.Min != theme.RadiusFloor {
			t.Fatalf("%s = %+v, want min %d", path, entry, theme.RadiusFloor)
		}
		cfg := config.Default()
		if err := entry.Set(&cfg, "2"); err == nil {
			t.Fatalf("%s accepted 2, below the floor", path)
		}
	}
}

func TestBarSurfaceEntries(t *testing.T) {
	t.Parallel()
	r := Default()
	def := config.Default()
	for _, tc := range []struct {
		path, group, bad, good string
		get                    func(config.Config) string
	}{
		{"bar.style", "Surface", "glass", "islands", func(c config.Config) string { return c.Bar.Style }},
		{"bar.shape", "Surface", "hanging", "floating", func(c config.Config) string { return c.Bar.Shape }},
		{"bar.frost-opacity", "Frost", "39", "50", func(c config.Config) string { return strconv.Itoa(c.Bar.FrostOpacity) }},
		{"bar.pill-opacity", "Frost", "101", "40", func(c config.Config) string { return strconv.Itoa(c.Bar.PillOpacity) }},
	} {
		e := r.ByPath(tc.path)
		if e == nil {
			t.Errorf("missing %s", tc.path)
			continue
		}
		if e.Section != "Bar" || e.Group != tc.group {
			t.Errorf("%s is in %s › %s, want Bar › %s", tc.path, e.Section, e.Group, tc.group)
		}
		cfg := config.Default()
		if err := e.Set(&cfg, tc.bad); err == nil {
			t.Errorf("%s accepted %q", tc.path, tc.bad)
		}
		if err := e.Set(&cfg, tc.good); err != nil {
			t.Errorf("%s rejected %q: %v", tc.path, tc.good, err)
		}
		if got := e.Get(cfg); got != tc.good || got != tc.get(cfg) {
			t.Errorf("%s reads %q after setting %q", tc.path, got, tc.good)
		}
		if got := e.Default(cfg); got != tc.get(def) {
			t.Errorf("%s default = %q, want %q", tc.path, got, tc.get(def))
		}
	}
	if d := r.ByPath("bar.style").Describe; !strings.Contains(d, "Niri 26.04") {
		t.Errorf("style description %q does not name Niri 26.04", d)
	}
	if l := r.ByPath("appearance.bar-opacity").Label; l != "Solid bar opacity" {
		t.Errorf("appearance.bar-opacity label = %q", l)
	}
}

func TestMonitorSectionEntries(t *testing.T) {
	r := Default()
	got := map[string]Kind{}
	for _, e := range r.Section("Monitor") {
		got[e.Path] = e.Kind
	}
	want := map[string]Kind{
		"monitor.refresh": KindInt, "monitor.sort-column-background": KindEnum,
		"monitor.sort-column-color": KindEnum, "monitor.hover-background": KindEnum,
		"monitor.hover-color": KindEnum, "monitor.show-apps": KindBool, "monitor.show-processes": KindBool,
	}
	if len(got) != len(want) {
		t.Fatalf("Monitor entries = %v", got)
	}
	for path, kind := range want {
		if got[path] != kind {
			t.Errorf("%s kind = %v, want %v", path, got[path], kind)
		}
	}
	found := false
	for _, s := range SectionNames() {
		found = found || s == "Monitor"
	}
	if !found {
		t.Fatal("Monitor is not in the settings rail")
	}
	c := config.Default()
	for _, e := range r.Section("Monitor") {
		if e.Path == "monitor.hover-color" {
			if err := e.Set(&c, "magenta"); err == nil {
				t.Fatal("hover-color accepted magenta")
			}
			if err := e.Set(&c, "primary"); err != nil || c.Monitor.HoverColor != "primary" {
				t.Fatalf("set primary: %v, %q", err, c.Monitor.HoverColor)
			}
		}
	}
}

// GH #7: only verified templates may take a toggle; the stubs would write
// non-functional content onto live app config paths.
func TestOnlyCompleteTemplatesGetToggles(t *testing.T) {
	t.Parallel()
	r := Default()
	seen := map[string]bool{}
	for _, section := range SectionNames() {
		for _, e := range r.Section(section) {
			if rest, ok := strings.CutPrefix(e.Path, "theme.templates."); ok {
				seen[rest] = true
			}
		}
	}
	for name := range seen {
		if !theming.Complete(name) {
			t.Errorf("toggle exposed for incomplete template %q", name)
		}
	}
	if !seen["niri"] {
		t.Errorf("complete template niri has no toggle: %v", seen)
	}
	for _, name := range []string{"gtk3", "gtk4"} {
		if !seen[name] {
			t.Errorf("GTK template %s has no opt-in toggle", name)
		}
		if (config.Config{}).TemplateEnabled(name) {
			t.Errorf("GTK template %s is enabled by default", name)
		}
	}
}

func TestConciseDurationDropsZeroUnits(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		15 * time.Minute:            "15m",
		time.Hour:                   "1h",
		time.Hour + 30*time.Minute:  "1h30m",
		90 * time.Second:            "1m30s",
		45 * time.Second:            "45s",
		2*time.Hour + 5*time.Second: "2h0m5s",
		500 * time.Millisecond:      "500ms",
	} {
		if got := conciseDuration(d); got != want {
			t.Errorf("conciseDuration(%v) = %q, want %q", d, got, want)
		}
		if parsed, err := time.ParseDuration(conciseDuration(d)); err != nil || parsed != d {
			t.Errorf("conciseDuration(%v) does not parse back: %v, %v", d, parsed, err)
		}
	}
}

func customs() []CustomPalette {
	return []CustomPalette{{Slug: "my-nord", Name: "My Nord"}, {Slug: "work", Name: "Work"}}
}

func TestSourceOffersCustomOnlyWithSavedPalettes(t *testing.T) {
	cfg := config.Default()
	without, _ := DefaultFor(cfg).Lookup("appearance.source")
	if slices.Contains(without.Options, "custom") {
		t.Fatal("custom offered with no saved palettes")
	}
	with, _ := DefaultFor(cfg, WithCustomPalettes(customs())).Lookup("appearance.source")
	if !slices.Contains(with.Options, "custom") {
		t.Fatal("custom missing although palettes exist")
	}
	if _, ok := DefaultFor(cfg).Lookup("appearance.custom"); ok {
		t.Fatal("appearance.custom exists with no saved palettes")
	}
}

func TestSelectingCustomWithNoPalettesIsRefused(t *testing.T) {
	cfg := config.Default()
	e, _ := DefaultFor(cfg).Lookup("appearance.source")
	if err := e.Set(&cfg, "custom"); err == nil {
		t.Fatal("custom accepted with nothing saved")
	}
}

func TestCustomSeedIsAPickerOfSavedIDs(t *testing.T) {
	cfg := config.Default()
	cfg.ThemeGen.Source, cfg.ThemeGen.Seed = "custom", "my-nord"
	e, _ := DefaultFor(cfg, WithCustomPalettes(customs())).Lookup("appearance.seed")
	if e.Kind != KindEnum || !slices.Equal(e.Options, []string{"my-nord", "work"}) {
		t.Fatalf("seed entry = kind %v options %v", e.Kind, e.Options)
	}
	if err := e.Set(&cfg, "ghost"); err == nil {
		t.Fatal("an unsaved id was accepted")
	}
	if err := e.Set(&cfg, "work"); err != nil || cfg.ThemeGen.Seed != "work" {
		t.Fatalf("Set work: %v, seed %q", err, cfg.ThemeGen.Seed)
	}
}

func TestAppearanceCustomSetsSourceAndSeed(t *testing.T) {
	cfg := config.Default()
	e, ok := DefaultFor(cfg, WithCustomPalettes(customs())).Lookup("appearance.custom")
	if !ok {
		t.Fatal("no appearance.custom entry")
	}
	if err := e.Set(&cfg, "work"); err != nil {
		t.Fatal(err)
	}
	if cfg.ThemeGen.Source != "custom" || cfg.ThemeGen.Seed != "work" {
		t.Fatalf("theme = %q/%q", cfg.ThemeGen.Source, cfg.ThemeGen.Seed)
	}
	if got := e.Get(cfg); got != "work" {
		t.Fatalf("Get = %q", got)
	}
}

func TestChangingSourceKeepsTheSeedReadable(t *testing.T) {
	cfg := config.Default()
	reg := DefaultFor(cfg, WithCustomPalettes(customs()))
	src, _ := reg.Lookup("appearance.source")
	if err := src.Set(&cfg, "custom"); err != nil || cfg.ThemeGen.Seed != "my-nord" {
		t.Fatalf("to custom: %v seed %q, want the first saved id", err, cfg.ThemeGen.Seed)
	}
	if err := src.Set(&cfg, "wallpaper"); err != nil || cfg.ThemeGen.Seed != "" {
		t.Fatalf("back to wallpaper: %v seed %q, want it cleared", err, cfg.ThemeGen.Seed)
	}
}

func TestPalettesSectionSitsAfterAppearance(t *testing.T) {
	names := SectionNames()
	i := slices.Index(names, "Appearance")
	if i < 0 || names[i+1] != "Palettes" {
		t.Fatalf("sections = %v, want Palettes right after Appearance", names)
	}
}

func TestCustomPaletteOptionsCarryDisplayNames(t *testing.T) {
	cfg := config.Default()
	cfg.ThemeGen.Source, cfg.ThemeGen.Seed = "custom", "my-nord"
	reg := DefaultFor(cfg, WithCustomPalettes(customs()))
	for _, path := range []string{"appearance.custom", "appearance.seed"} {
		e, ok := reg.Lookup(path)
		if !ok || !slices.Equal(e.OptionLabels, []string{"My Nord", "Work"}) {
			t.Errorf("%s labels = %v, want the display names", path, e.OptionLabels)
		}
	}
}

func TestTerminalArtPaletteSetterRejectsJunk(t *testing.T) {
	t.Parallel()
	e := Default().ByPath("terminal-art.palette")
	if e == nil || e.Section != "Terminal Art" {
		t.Fatalf("entry = %+v, want one in Terminal Art", e)
	}
	for _, ok := range []string{"dracula", "tokyo-night"} {
		cfg := config.Default()
		if err := e.Set(&cfg, ok); err != nil || cfg.TerminalArt.Palette != ok {
			t.Errorf("%q: err %v, palette %q", ok, err, cfg.TerminalArt.Palette)
		}
	}
	for _, bad := range []string{"", "a b", "../x", "x\n"} {
		cfg := config.Default()
		if err := e.Set(&cfg, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestIdleAfterEntries(t *testing.T) {
	cfg := config.Default()
	r := DefaultFor(cfg)

	after, ok := r.Lookup("idle.after")
	if !ok {
		t.Fatal("Lookup idle.after: false")
	}
	if after.Kind != KindEnum {
		t.Fatalf("idle.after Kind = %v, want KindEnum", after.Kind)
	}
	if !slices.Equal(after.Options, []string{"nothing", "screensaver", "lock"}) {
		t.Fatalf("idle.after options = %v, want nothing/screensaver/lock", after.Options)
	}
	if after.Section != "Session" || after.Group != "When idle" {
		t.Fatalf("idle.after is in %s › %s, want Session › When idle", after.Section, after.Group)
	}

	delay, ok := r.Lookup("idle.delay")
	if !ok {
		t.Fatal("Lookup idle.delay: false")
	}
	if delay.Section != "Session" || delay.Group != "When idle" {
		t.Fatalf("idle.delay is in %s › %s, want Session › When idle", delay.Section, delay.Group)
	}

	for _, path := range []string{"idle.blank_ac", "idle.blank_battery", "idle.suspend_ac", "idle.suspend_battery"} {
		e, ok := r.Lookup(path)
		if !ok {
			t.Fatalf("Lookup %s: false", path)
		}
		if e.Section != "Session" || e.Group != "Display Power" {
			t.Fatalf("%s is in %s › %s, want Session › Display Power", path, e.Section, e.Group)
		}
	}

	cfg.Idle.Lock = 10 * time.Minute
	if got := after.Get(cfg); got != "lock" {
		t.Fatalf("idle.after Get with Lock=10m = %q, want lock", got)
	}
	cfg.Idle.Lock = 0
	if got := after.Get(cfg); got != "nothing" {
		t.Fatalf("idle.after Get with Lock=0 = %q, want nothing", got)
	}

	if err := delay.Set(&cfg, "10m"); err != nil {
		t.Fatalf("idle.delay Set 10m: %v", err)
	}
	if cfg.Idle.Lock != 10*time.Minute {
		t.Fatalf("idle.delay Set 10m wrote %v", cfg.Idle.Lock)
	}
	for _, z := range []string{"", "0", "0s"} {
		if err := delay.Set(&cfg, z); err != nil {
			t.Fatalf("idle.delay Set %q: %v", z, err)
		}
		if cfg.Idle.Lock != 0 {
			t.Fatalf("idle.delay Set %q left Lock=%v", z, cfg.Idle.Lock)
		}
	}
	if err := delay.Set(&cfg, "-1s"); err == nil {
		t.Fatal("setNonNegDuration accepted a negative duration")
	}

	interval, ok := r.Lookup("weather.interval")
	if !ok {
		t.Fatal("Lookup weather.interval: false")
	}
	if err := interval.Set(&cfg, "0s"); err == nil {
		t.Fatal("setDuration accepted 0s")
	}
}

func TestBarThicknessAllowsReadableSideText(t *testing.T) {
	cfg := config.Default()
	cfg.Bar.Edge = "left"
	cfg.Outputs = []config.OutputOverride{{Connector: "eDP-1", Bar: cfg.Bar}}
	r := DefaultFor(cfg)
	for _, path := range []string{"bar.height", "outputs.eDP-1.height"} {
		e, ok := r.Lookup(path)
		if !ok {
			t.Fatalf("missing %s", path)
		}
		if e.Label != "Thickness" {
			t.Errorf("%s label = %q, want Thickness", path, e.Label)
		}
		if err := e.Set(&cfg, "96"); err != nil {
			t.Fatalf("%s cannot set a readable side thickness: %v", path, err)
		}
	}
	if cfg.Bar.Height != 96 || cfg.ForConnector("eDP-1").Height != 96 {
		t.Fatalf("thickness was not retained: shared=%d output=%d", cfg.Bar.Height, cfg.ForConnector("eDP-1").Height)
	}
}

func TestTerminalOpacityEntry(t *testing.T) {
	e := Default().ByPath("theme.terminal-opacity")
	if e == nil {
		t.Fatal("no theme.terminal-opacity entry")
	}
	if e.Section != "Templates" || e.Group != "Terminals" || e.Min != 50 || e.Max != 100 {
		t.Fatalf("entry = section %q group %q range %d..%d", e.Section, e.Group, e.Min, e.Max)
	}
	cfg := config.Default()
	if err := e.Set(&cfg, "85"); err != nil || cfg.TerminalOpacity != 85 {
		t.Fatalf("set 85 = %v, value %d", err, cfg.TerminalOpacity)
	}
	if err := e.Set(&cfg, "40"); err == nil {
		t.Fatal("40 is below the floor and must be refused")
	}
}

func TestTerminalArtBlurEntry(t *testing.T) {
	e := Default().ByPath("terminal-art.blur")
	if e == nil || e.Min != 0 || e.Max != 64 || e.Present != PresentSlider {
		t.Fatalf("entry = %+v", e)
	}
	cfg := config.Default()
	if err := e.Set(&cfg, "16"); err != nil || cfg.TerminalArt.Blur != 16 {
		t.Fatalf("blur = %d %v", cfg.TerminalArt.Blur, err)
	}
	for _, v := range []string{"-1", "65", "bad"} {
		if err := e.Set(&cfg, v); err == nil {
			t.Fatalf("%q accepted", v)
		}
	}
}

func TestFrameCapSettingsContract(t *testing.T) {
	t.Parallel()
	e := Default().ByPath("appearance.frame-cap")
	if e == nil || e.Kind != KindEnum || e.Section != "Appearance" || e.Group != "Animation" {
		t.Fatal("missing Appearance/Animation frame-cap enum")
	}
	if e.Label != "Maximum repaint rate" {
		t.Fatalf("label = %q", e.Label)
	}
	cfg := config.Default()
	for _, value := range []string{"display", "60", "90", "120"} {
		if err := e.Set(&cfg, value); err != nil {
			t.Fatal(err)
		}
		if e.Get(cfg) != value {
			t.Fatalf("set %s did not roundtrip", value)
		}
	}
	before := e.Get(cfg)
	if err := e.Set(&cfg, "30"); err == nil || e.Get(cfg) != before {
		t.Fatal("bad cap accepted or mutated config")
	}
	if e.Default(cfg) != "display" {
		t.Fatal("reset must use display")
	}
	paths := []string{}
	for _, entry := range Default().All() {
		paths = append(paths, entry.Path)
	}
	speed := slices.Index(paths, "appearance.motion-speed")
	if speed < 0 || speed+1 >= len(paths) || paths[speed+1] != "appearance.frame-cap" {
		t.Fatal("frame cap must follow Animation speed")
	}
	if !slices.Contains(presetAxisPaths(), "appearance.frame-cap") {
		t.Fatal("frame cap is not a preset axis")
	}
}

// TestIdentifierGroupsAreMarkedLiteral is sysc-872 at the registry: a
// connector name and a tray token are identifiers, so the pane must not
// lowercase the card title it builds from them. Prose groups keep the
// lowercase display the section rail sets.
func TestIdentifierGroupsAreMarkedLiteral(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Tray.Hidden = []string{"id:proton.vpn.app.gtk"}
	cfg.Outputs = []config.OutputOverride{{Connector: "eDP-1", Bar: cfg.Bar}}
	r := DefaultFor(cfg)

	for _, path := range []string{
		"outputs.eDP-1.enabled", "outputs.eDP-1.height", "outputs.eDP-1.font-size",
		"tray.id:proton.vpn.app.gtk.hidden", "tray.id:proton.vpn.app.gtk.pinned",
	} {
		e, ok := r.Lookup(path)
		if !ok {
			t.Fatalf("missing %s", path)
		}
		if !e.GroupLiteral {
			t.Errorf("%s group %q is not marked literal", path, e.Group)
		}
		if e.Group != "eDP-1" && e.Group != "id:proton.vpn.app.gtk" {
			t.Errorf("%s group = %q, want the identifier as written", path, e.Group)
		}
	}

	for _, path := range []string{"bar.enabled", "bar.frost-opacity", "tray.show-passive", "appearance.motion"} {
		e, ok := r.Lookup(path)
		if !ok {
			t.Fatalf("missing %s", path)
		}
		if e.GroupLiteral {
			t.Errorf("%s prose group %q is marked literal", path, e.Group)
		}
	}
}

// Editing the gap carries a derived height with it, so the band the density
// row names survives and the writer does not pin a stale height.
func TestGapSettingKeepsTheDerivedBand(t *testing.T) {
	cfg := config.Default()
	if err := Default().ByPath("appearance.density").Set(&cfg, string(theme.DensityMini)); err != nil {
		t.Fatal(err)
	}
	if err := Default().ByPath("bar.gap").Set(&cfg, "10"); err != nil {
		t.Fatal(err)
	}
	if cfg.Bar.Body() != 24 {
		t.Fatalf("body after a gap edit = %d, want the 24 px mini band", cfg.Bar.Body())
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Write(path, cfg); err != nil {
		t.Fatal(err)
	}
	back, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Bar.Height != cfg.Bar.Height || back.Bar.Body() != 24 {
		t.Fatalf("reloaded bar = height %d body %d, want %d with the 24 px band", back.Bar.Height, back.Bar.Body(), cfg.Bar.Height)
	}
	if err := Default().ByPath("appearance.density").Set(&back, string(theme.DensitySpacious)); err != nil {
		t.Fatal(err)
	}
	if back.Bar.Body() != 47 {
		t.Fatalf("body after a later density change = %d, want the 47 px spacious band", back.Bar.Body())
	}
}

// A clock keeps a layout from the config file that the menu does not offer.
func TestClockFormatOffersSamplesAndKeepsACustomLayout(t *testing.T) {
	cfg := config.Default()
	cfg.Bar.Left = []config.Item{{ID: "clock", Format: "Jan 2 at 15h"}}
	ref := config.ItemRef{Lane: "left", Path: config.ItemPath{Index: 0, Member: -1}}
	for _, e := range WidgetEntriesFor(cfg, ref, cfg.Bar.Left[0]) {
		if e.Label != "Format" {
			continue
		}
		if e.OptionLabels[0] != "14:30" || e.OptionLabels[len(e.Options)-1] != "Oct 9 at 14h" || e.Get(cfg) != "Jan 2 at 15h" {
			t.Fatalf("options %v as %v", e.Options, e.OptionLabels)
		}
		return
	}
	t.Fatal("no Format entry")
}
