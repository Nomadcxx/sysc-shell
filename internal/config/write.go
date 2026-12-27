package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/seam"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
)

// atomicReplace is os.Rename except in tests that force a failure after the
// temp file exists. The guard keeps a test's swap from racing a concurrent
// write: the config writer runs on whichever goroutine asked for the save.
var atomicReplace = seam.New(os.Rename)

// Write encodes c as a wire document sparse relative to its selected preset.
// The preset itself is always recorded so a current default is distinguishable
// from a selector-free legacy document. Write replaces path atomically: unique
// temp in the destination directory, mode 0600, file and directory sync, then
// rename. A deferred cleanup removes the temp on every error. Rename replaces
// a symlink at path rather than following it.
func Write(path string, c Config) error {
	if c.TerminalArt.Blur < 0 || c.TerminalArt.Blur > 64 {
		return fmt.Errorf("config: terminal-art.blur must be in 0..64")
	}
	if _, err := applyLauncher(wireLauncher{
		Providers: launcherCommandProvidersWire(c.Launcher.Providers),
		Actions:   launcherActionsWire(c.Launcher.Actions),
		Display:   launcherDisplayWire(c.Launcher.Display),
	}, "launcher"); err != nil {
		return err
	}
	if path == "" {
		return fmt.Errorf("config: empty write path")
	}
	if _, err := applyTrayPreferences(wireTrayPreferences{
		Enabled: &c.Tray.Enabled, ShowPassive: &c.Tray.ShowPassive,
		Hidden: c.Tray.Hidden, Pinned: c.Tray.Pinned, Order: c.Tray.Order,
	}); err != nil {
		return err
	}
	if _, err := applyMedia(wireMedia{Preferred: &c.Media.Preferred, Blacklist: c.Media.Blacklist}, "media"); err != nil {
		return err
	}
	applications := wireApplicationPreferences{
		Favourites: c.Applications.Favourites,
		Hidden:     c.Applications.Hidden,
	}
	if c.Applications.DefaultTerminal != "" {
		applications.DefaultTerminal = &c.Applications.DefaultTerminal
	}
	if _, err := applyApplicationPreferences(applications, "applications"); err != nil {
		return err
	}
	if _, err := applyMonitor(*monitorWire(c.Monitor), "monitor"); err != nil {
		return err
	}
	if _, err := applyDisplays(Displays{}, wireDisplays{NiriConfigPath: &c.Displays.NiriConfigPath, SyscConfigPath: &c.Displays.SyscConfigPath}, "displays"); err != nil {
		return err
	}
	if _, err := applySounds(*soundsWire(c.Sounds), "sounds"); err != nil {
		return err
	}
	if err := ValidateNightLight(c.NightLight); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: mkdir %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("config: create temp: %w", err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("config: chmod temp: %w", err)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(toWire(c)); err != nil {
		_ = f.Close()
		return fmt.Errorf("config: encode: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("config: sync: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("config: close temp: %w", err)
	}
	if err := atomicReplace.Get()(tmp, path); err != nil {
		return fmt.Errorf("config: replace %s: %w", path, err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func toWire(c Config) wireConfig {
	d := Default()
	var w wireConfig
	// The base bar is written against the bar its own resolved theme derives,
	// not against the default bar: a compact preset moves the derived height
	// to 40, and recording that as an explicit override would pin the bar
	// there for every later preset change.
	if bar := barDiff(c.Bar, deriveBar(d.Bar, c.Theme)); bar != nil {
		w.Bar = bar
	}
	if t := themeDiff(c.Theme); t != nil {
		w.Theme = t
	}
	if tg := themeGenDiff(c.ThemeGen, d.ThemeGen); tg != nil {
		w.ThemeGen = tg
	}
	if acc := accessibilityDiff(c.Accessibility, d.Accessibility); acc != nil {
		w.Accessibility = acc
	}
	if c.Session.Locker != d.Session.Locker || c.Session.Language != d.Session.Language {
		locker, language := c.Session.Locker, c.Session.Language
		w.Session = &wireSession{Locker: &locker, Language: &language}
	}
	if display := launcherDisplayWire(c.Launcher.Display); len(c.Launcher.Providers) > 0 || len(c.Launcher.Actions) > 0 || display != nil {
		w.Launcher = &wireLauncher{
			Providers: launcherCommandProvidersWire(c.Launcher.Providers),
			Actions:   launcherActionsWire(c.Launcher.Actions),
			Display:   display,
		}
	}
	if c.Session.PolkitAgent != "" && c.Session.PolkitAgent != d.Session.PolkitAgent {
		v := c.Session.PolkitAgent
		if w.Session == nil {
			w.Session = &wireSession{}
		}
		w.Session.PolkitAgent = &v
	}
	if idle := idleDiff(c.Idle, d.Idle); idle != nil {
		w.Idle = idle
	}
	if p := wallpaperDiff(c.Wallpaper, d.Wallpaper); p != nil {
		w.Wallpaper = p
	}
	if c.Displays.NiriConfigPath != "" || c.Displays.SyscConfigPath != "" {
		w.Displays = &wireDisplays{}
		if p := c.Displays.NiriConfigPath; p != "" {
			w.Displays.NiriConfigPath = &p
		}
		if p := c.Displays.SyscConfigPath; p != "" {
			w.Displays.SyscConfigPath = &p
		}
	}
	if c.TerminalArt.Palette != "" || c.TerminalArt.Blur != 0 {
		palette, blur := c.TerminalArt.Palette, c.TerminalArt.Blur
		w.TerminalArt = &wireTerminalArt{Palette: &palette, Blur: &blur}
	}
	if p := panelsDiff(c.Panels, d.Panels); p != nil {
		w.Panels = p
	}
	if c.Tray.Enabled || c.Tray.ShowPassive || len(c.Tray.Hidden) > 0 || len(c.Tray.Pinned) > 0 || len(c.Tray.Order) > 0 {
		enabled, showPassive := c.Tray.Enabled, c.Tray.ShowPassive
		w.Tray = &wireTrayPreferences{
			Enabled: &enabled, ShowPassive: &showPassive,
			Hidden: append([]string(nil), c.Tray.Hidden...),
			Pinned: append([]string(nil), c.Tray.Pinned...),
			Order:  append([]string(nil), c.Tray.Order...),
		}
	}
	if c.Weather.Configured ||
		(c.Weather.Unit != "" && c.Weather.Unit != defaultWeatherUnit) ||
		(c.Weather.Interval > 0 && c.Weather.Interval != defaultWeatherInterval) {
		w.Weather = weatherWire(c.Weather)
	}
	if n := nightLightDiff(c.NightLight, d.NightLight); n != nil {
		w.NightLight = n
	}
	if c.Network != (Network{}) {
		w.Network = &wireNetwork{}
		if c.Network.Proxy != (Proxy{}) {
			proxy := wireProxy(c.Network.Proxy)
			w.Network.Proxy = &proxy
		}
		if c.Network.VPNServices != (VPNServices{}) {
			vpn := wireVPNServices(c.Network.VPNServices)
			w.Network.VPNServices = &vpn
		}
	}
	if c.Media.Preferred != "" || len(c.Media.Blacklist) > 0 {
		w.Media = &wireMedia{Blacklist: append([]string(nil), c.Media.Blacklist...)}
		if c.Media.Preferred != "" {
			preferred := c.Media.Preferred
			w.Media.Preferred = &preferred
		}
	}
	if len(c.Applications.Favourites) > 0 || len(c.Applications.Hidden) > 0 || c.Applications.DefaultTerminal != "" {
		w.Applications = &wireApplicationPreferences{
			Favourites: append([]string(nil), c.Applications.Favourites...),
			Hidden:     append([]string(nil), c.Applications.Hidden...),
		}
		if c.Applications.DefaultTerminal != "" {
			v := c.Applications.DefaultTerminal
			w.Applications.DefaultTerminal = &v
		}
	}
	if c.Monitor != defaultMonitor() {
		w.Monitor = monitorWire(c.Monitor)
	}
	if c.Sounds != defaultSounds() {
		w.Sounds = soundsWire(c.Sounds)
	}
	for i := range c.Outputs {
		conn := c.Outputs[i].Connector
		out := wireOutput{Connector: &conn}
		var bar *wireBar
		if c.Outputs[i].Set != nil {
			stated := c.Outputs[i].wire()
			bar = &stated
		} else {
			bar = barDiff(c.Outputs[i].Bar, c.Bar)
		}
		if bar != nil {
			out.Bar = bar
		}
		w.Outputs = append(w.Outputs, out)
	}
	if len(c.Templates) > 0 {
		w.Templates = c.Templates
	}
	if c.TerminalOpacity != TerminalOpacityMax {
		v := c.TerminalOpacity
		w.TerminalOpacity = &v
	}
	w.Plugins = pluginsDiff(c.Plugins)
	return w
}

// launcherDisplayWire omits the default: an empty Display (a Config built
// without Default) and "list" both mean the list, and neither is written.
func launcherDisplayWire(display string) *string {
	if display == "" || display == LauncherDisplayList {
		return nil
	}
	return &display
}

func launcherActionsWire(actions []LauncherAction) []wireLauncherAction {
	wire := make([]wireLauncherAction, 0, len(actions))
	for _, action := range actions {
		wire = append(wire, wireLauncherAction{
			ID: action.ID, Label: action.Label, Comment: action.Comment,
			Argv: append([]string(nil), action.Argv...), Dangerous: action.Dangerous,
			AllowDangerous: action.AllowDangerous,
		})
	}
	return wire
}

func launcherCommandProvidersWire(providers []LauncherCommandProvider) []wireLauncherCommandProvider {
	wire := make([]wireLauncherCommandProvider, 0, len(providers))
	for _, provider := range providers {
		wire = append(wire, wireLauncherCommandProvider{
			Name: provider.Name, Prefix: provider.Prefix, Glyph: provider.Glyph,
			Description: provider.Description, Command: append([]string(nil), provider.Command...),
			OnSelect: append([]string(nil), provider.OnSelect...),
		})
	}
	return wire
}

func nightLightDiff(got, base NightLight) *wireNightLight {
	if got == base {
		return nil
	}
	w := &wireNightLight{}
	if got.Mode != base.Mode {
		v := got.Mode
		w.Mode = &v
	}
	if got.NightKelvin != base.NightKelvin {
		v := got.NightKelvin
		w.NightKelvin = &v
	}
	if got.DayKelvin != base.DayKelvin {
		v := got.DayKelvin
		w.DayKelvin = &v
	}
	if got.TransitionMinutes != base.TransitionMinutes {
		v := got.TransitionMinutes
		w.TransitionMinutes = &v
	}
	if got.Start != base.Start {
		v := got.Start
		w.Start = &v
	}
	if got.End != base.End {
		v := got.End
		w.End = &v
	}
	return w
}

func idleDiff(got, base Idle) *wireIdle {
	if got == base {
		return nil
	}
	var w wireIdle
	for _, f := range []struct {
		got  time.Duration
		dest **string
	}{
		{got.BlankAc, &w.BlankAc},
		{got.BlankBattery, &w.BlankBattery},
		{got.SuspendAc, &w.SuspendAc},
		{got.SuspendBattery, &w.SuspendBattery},
		{got.Lock, &w.Lock},
	} {
		if f.got == 0 {
			continue
		}
		v := f.got.String()
		*f.dest = &v
	}
	if got.MediaExempt != base.MediaExempt {
		v := got.MediaExempt
		w.MediaExempt = &v
	}
	return &w
}

func barDiff(got, base Bar) *wireBar {
	var w wireBar
	set := false
	if got.Enabled != base.Enabled {
		v := got.Enabled
		w.Enabled = &v
		set = true
	}
	if got.Edge != base.Edge {
		v := got.Edge
		w.Edge = &v
		set = true
	}
	// A height that differs only because the gap moved follows the gap, the
	// rule applyBar reads it back with, so it is not an override.
	if got.Height != base.Height-2*base.Gap+2*got.Gap {
		v := got.Height
		w.Height = &v
		set = true
	}
	if got.Gap != base.Gap {
		v := got.Gap
		w.Gap = &v
		set = true
	}
	// The reserve is a tri-state, so it compares by what is stated rather than
	// by value: an unset reserve is never written, and a stated one is written
	// even when it happens to equal the base.
	if got.Reserve != nil && (base.Reserve == nil || *got.Reserve != *base.Reserve) {
		v := *got.Reserve
		w.Reserve = &v
		set = true
	}
	if got.Padding != base.Padding {
		v := got.Padding
		w.Padding = &v
		set = true
	}
	if got.Spacing != base.Spacing {
		v := got.Spacing
		w.Spacing = &v
		set = true
	}
	if got.Style != base.Style {
		v := got.Style
		w.Style = &v
		set = true
	}
	if got.Shape != base.Shape {
		v := got.Shape
		w.Shape = &v
		set = true
	}
	if got.FrostOpacity != base.FrostOpacity {
		v := got.FrostOpacity
		w.Frost = &v
		set = true
	}
	if got.PillOpacity != base.PillOpacity {
		v := got.PillOpacity
		w.Pill = &v
		set = true
	}
	if got.FontFamily != base.FontFamily || got.FontSize != base.FontSize {
		f := wireFont{}
		if got.FontFamily != base.FontFamily {
			v := got.FontFamily
			f.Family = &v
		}
		if got.FontSize != base.FontSize {
			v := got.FontSize
			f.Size = &v
		}
		w.Font = &f
		set = true
	}
	if !itemsEqual(got.Left, base.Left) || !itemsEqual(got.Center, base.Center) || !itemsEqual(got.Right, base.Right) {
		left := encodeItems(got.Left)
		center := encodeItems(got.Center)
		right := encodeItems(got.Right)
		w.Items = &wireItems{Left: &left, Center: &center, Right: &right}
		set = true
	}
	if !set {
		return nil
	}
	return &w
}

func itemsEqual(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		x.Boundary, y.Boundary = 0, 0
		x.Scroll, y.Scroll = x.EffectiveScrollAction(), y.EffectiveScrollAction()
		// An Item carries group members, so it is no longer comparable with
		// ==. Members are compared recursively and then cleared so the
		// remaining scalar fields compare as before.
		if !itemsEqual(x.Items, y.Items) {
			return false
		}
		x.Items, y.Items = nil, nil
		if !reflect.DeepEqual(x, y) {
			return false
		}
	}
	return true
}

func encodeItems(items []Item) []wireItem {
	out := make([]wireItem, len(items))
	for i, it := range items {
		out[i] = encodeItem(it)
	}
	return out
}

func encodeItem(it Item) wireItem {
	w := wireItem{ID: it.ID}
	if scroll := it.EffectiveScrollAction(); scroll != (Item{ID: it.ID}).EffectiveScrollAction() {
		v := string(scroll)
		w.Scroll = &v
	}
	// An instance id is emitted for whatever carries one, not only for a
	// placement. Without this the editor mints an id, the write drops it, and
	// the next load hands back anonymous widgets -- the identity model inert.
	// An item nobody addressed carries none, so a file grows ids only for the
	// widgets the user actually customised (D3).
	if it.ID != "plugin" && it.Instance != "" {
		v := it.Instance
		w.Instance = &v
	}
	switch it.ID {
	case "plugin":
		plugin, entry, instance := it.Plugin, it.Entry, it.Instance
		w.Plugin, w.Entry, w.Instance = &plugin, &entry, &instance
	case "group":
		if len(it.Items) > 0 {
			nested := encodeItems(it.Items)
			w.Items = &nested
		}
	case "clock":
		if it.Format != "" {
			v := it.Format
			w.Format = &v
		}
	case "window-title", "weather":
		if it.MaxWidth > 0 {
			v := it.MaxWidth
			w.MaxWidth = &v
		}
		if it.ID == "weather" && it.ShowCondition {
			v := true
			w.ShowCondition = &v
		}
	case "battery":
		if it.Label != "" {
			v := it.Label
			w.Label = &v
		}
		if it.WarnBelow > 0 {
			v := it.WarnBelow
			w.WarnBelow = &v
		}
		if it.Interval > 0 {
			v := it.Interval.String()
			w.Interval = &v
		}
	default:
		// Guarded by the predicate the loader uses, not by a second list of
		// ids written out here: the list this replaced had fallen two ids
		// behind, and every write silently discarded what those two carried.
		if !isMetric(it.ID) {
			break
		}
		if it.Display != "" {
			v := it.Display
			w.Display = &v
		}
		if it.Interval > 0 {
			v := it.Interval.String()
			w.Interval = &v
		}
		if it.Path != "" {
			v := it.Path
			w.Path = &v
		}
		if it.Device != "" {
			v := it.Device
			w.Device = &v
		}
		if it.Interface != "" {
			v := it.Interface
			w.Interface = &v
		}
		if it.Direction != "" {
			v := it.Direction
			w.Direction = &v
		}
	}
	return w
}

// pluginsDiff emits the plugin section only when it holds something, so a
// configuration that uses no plugins is written exactly as short as before.
func pluginsDiff(got Plugins) *wirePlugins {
	if len(got.Enabled) == 0 && len(got.Settings) == 0 && len(got.Instances) == 0 && len(got.Sources) == 0 {
		return nil
	}
	c := got.clone()
	w := &wirePlugins{Enabled: c.Enabled, Settings: c.Settings, Instances: c.Instances}
	for _, s := range c.Sources {
		ws := wirePluginSource{Name: s.Name, URL: s.URL}
		if !s.Enabled {
			off := false
			ws.Enabled = &off
		}
		w.Sources = append(w.Sources, ws)
	}
	return w
}

func themeGenDiff(got, base ThemeConfig) *wireThemeGen {
	var w wireThemeGen
	set := false
	if got.Source != base.Source {
		v := got.Source
		w.Source = &v
		set = true
	}
	if got.Seed != base.Seed {
		v := got.Seed
		w.Seed = &v
		set = true
	}
	if got.Scheme != base.Scheme {
		v := got.Scheme
		w.Scheme = &v
		set = true
	}
	if got.Mode != base.Mode {
		v := got.Mode
		w.Mode = &v
		set = true
	}
	if !set {
		return nil
	}
	return &w
}

func accessibilityDiff(got, base Accessibility) *wireAccessibility {
	if got == base {
		return nil
	}
	w := wireAccessibility{}
	if got.ReducedMotion != base.ReducedMotion {
		v := got.ReducedMotion
		w.ReducedMotion = &v
	}
	if got.HighContrast != base.HighContrast {
		v := got.HighContrast
		w.HighContrast = &v
	}
	return &w
}

func wallpaperDiff(got, base Wallpaper) *wireWallpaper {
	if got == base {
		return nil
	}
	w := wireWallpaper{}
	if got.ImageDirectory != base.ImageDirectory {
		v := got.ImageDirectory
		w.ImageDirectory = &v
	}
	if got.VideoDirectory != base.VideoDirectory {
		v := got.VideoDirectory
		w.VideoDirectory = &v
	}
	if got.Scale != base.Scale {
		v := got.Scale
		w.Scale = &v
	}
	if got.Loop != base.Loop {
		v := got.Loop
		w.Loop = &v
	}
	if got.FPS != base.FPS {
		v := got.FPS
		w.FPS = &v
	}
	if got.Fade != base.Fade {
		v := got.Fade
		w.Fade = &v
	}
	if got.FadeDuration != base.FadeDuration {
		v := got.FadeDuration
		w.FadeDuration = &v
	}
	if got.Hidden != base.Hidden {
		v := got.Hidden
		w.Hidden = &v
	}
	if got.CycleEnabled != base.CycleEnabled {
		v := got.CycleEnabled
		w.CycleEnabled = &v
	}
	if got.CycleMode != base.CycleMode {
		v := got.CycleMode
		w.CycleMode = &v
	}
	if got.CycleInterval != base.CycleInterval {
		v := got.CycleInterval.String()
		w.CycleInterval = &v
	}
	if got.CycleTime != base.CycleTime {
		v := got.CycleTime
		w.CycleTime = &v
	}
	if got.PauseCovered != base.PauseCovered {
		v := got.PauseCovered
		w.PauseCovered = &v
	}
	if got.PauseLocked != base.PauseLocked {
		v := got.PauseLocked
		w.PauseLocked = &v
	}
	if got.OnBattery != base.OnBattery {
		v := got.OnBattery
		w.OnBattery = &v
	}
	if got.LowBatteryPause != base.LowBatteryPause {
		v := got.LowBatteryPause
		w.LowBatteryPause = &v
	}
	return &w
}

func panelsDiff(got, base Panels) *wirePanels {
	if got == base {
		return nil
	}
	w := wirePanels{}
	if got.Gap != base.Gap {
		v := got.Gap
		w.Gap = &v
	}
	if got.Padding != base.Padding {
		v := got.Padding
		w.Padding = &v
	}
	if got.OSD != base.OSD {
		v := got.OSD
		w.OSD = &v
	}
	if got.OSDLockKeys != base.OSDLockKeys {
		v := got.OSDLockKeys
		w.OSDLockKeys = &v
	}
	return &w
}

func weatherWire(w Weather) *wireWeather {
	out := &wireWeather{}
	if w.Configured {
		if w.City != "" {
			v := w.City
			out.City = &v
		} else {
			lat, lon := w.Latitude, w.Longitude
			out.Latitude, out.Longitude = &lat, &lon
		}
		if w.Location != "" {
			v := w.Location
			out.Location = &v
		}
	}
	if w.Unit != "" {
		v := w.Unit
		out.Unit = &v
	}
	if w.Interval > 0 {
		v := w.Interval.String()
		out.Interval = &v
	}
	return out
}

// themeDiff records the selected preset and only the axes that deviate from
// it, so a preset change moves everything the user never touched. The preset
// is generation provenance for the selector-free legacy migration.
func themeDiff(got Theme) *wireTheme {
	base, ok := theme.PresetComposition(got.Preset)
	if !ok {
		base = standardComposition()
	}
	v := string(got.Preset)
	w := wireTheme{Preset: &v}
	if got.Density != base.Density {
		v := string(got.Density)
		w.Density = &v
	}
	if got.Motion != base.Motion {
		v := string(got.Motion)
		w.Motion = &v
	}
	if got.Elevation != base.Elevation {
		v := string(got.Elevation)
		w.Elevation = &v
	}
	if got.FrameCap != base.FrameCap {
		v := string(got.FrameCap)
		w.FrameCap = &v
	}
	if got.BlurBehind != base.BlurBehind {
		v := got.BlurBehind
		w.BlurBehind = &v
	}
	if got.Glass != base.Glass {
		v := string(got.Glass)
		w.Glass = &v
	}
	for _, f := range []struct {
		got, base string
		dest      **string
	}{
		{got.FontFamily, base.FontFamily, &w.FontFamily},
		{got.MonoFontFamily, base.MonoFontFamily, &w.MonoFontFamily},
	} {
		if f.got != f.base {
			v := f.got
			*f.dest = &v
		}
	}
	for _, f := range []struct {
		got, base int
		dest      **int
	}{
		{got.FontScale, base.FontScale, &w.FontScale},
		{got.FontWeight, base.FontWeight, &w.FontWeight},
		{got.Radius, base.Radius, &w.Radius},
		{got.InputRadius, base.InputRadius, &w.InputRadius},
		{got.MotionSpeed, base.MotionSpeed, &w.MotionSpeed},
		{got.BarOpacity, base.BarOpacity, &w.BarOpacity},
		{got.PanelOpacity, base.PanelOpacity, &w.PanelOpacity},
		{got.OverlayOpacity, base.OverlayOpacity, &w.OverlayOpacity},
		{got.BlurRadius, base.BlurRadius, &w.BlurRadius},
		{got.GlassIntensity, base.GlassIntensity, &w.GlassIntensity},
	} {
		if f.got != f.base {
			v := f.got
			*f.dest = &v
		}
	}
	return &w
}

// soundsWire emits only the sounds fields that differ from the default.
func soundsWire(s Sounds) *wireSounds {
	d := defaultSounds()
	out := &wireSounds{}
	if s.Notification != d.Notification {
		out.Notification = &s.Notification
	}
	if s.Volume != d.Volume {
		out.Volume = &s.Volume
	}
	return out
}

// monitorWire emits only the monitor fields that differ from the default.
func monitorWire(m Monitor) *wireMonitor {
	d := defaultMonitor()
	out := &wireMonitor{}
	if m.Refresh != d.Refresh {
		out.Refresh = &m.Refresh
	}
	pick := func(v, def string) *string {
		if v == def {
			return nil
		}
		return &v
	}
	out.SortBackground = pick(m.SortBackground, d.SortBackground)
	out.SortColor = pick(m.SortColor, d.SortColor)
	out.HoverBackground = pick(m.HoverBackground, d.HoverBackground)
	out.HoverColor = pick(m.HoverColor, d.HoverColor)
	if m.ShowApps != d.ShowApps {
		out.ShowApps = &m.ShowApps
	}
	if m.ShowProcesses != d.ShowProcesses {
		out.ShowProcesses = &m.ShowProcesses
	}
	return out
}
