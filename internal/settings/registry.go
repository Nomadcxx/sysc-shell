package settings

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/theming"
)

type Registry struct{ entries []Entry }

func Default() *Registry {
	return DefaultFor(config.Default())
}

func DefaultFor(cfg config.Config, opts ...Option) *Registry {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	slugs, names := o.slugs(), o.names()
	sources := themeSources
	if len(slugs) > 0 {
		sources = append(slices.Clone(themeSources), "custom")
	}
	r := &Registry{entries: []Entry{
		{
			Path: "bar.enabled", Label: "Enabled", Section: "Bar", Page: "Appearance", Group: "Surface",
			Describe: "Show the bar on every screen.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Bar.Enabled }),
			Set:      setBool("bar.enabled", func(c *config.Config, b bool) { c.Bar.Enabled = b }),
		},
		{
			Path: "bar.edge", Label: "Edge", Section: "Bar", Page: "Appearance", Group: "Surface", Kind: KindEnum, Present: PresentMenu,
			Describe: "Which screen edge the bar anchors to.",
			Options:  barEdges, OptionLabels: []string{"Top", "Bottom", "Left", "Right"},
			Get: func(c config.Config) string { return c.Bar.Edge },
			Set: setEnum("bar.edge", barEdges, func(c *config.Config, v string) { c.Bar.Edge = v }),
		},
		{
			Path: "bar.style", Label: "Style", Section: "Bar", Page: "Appearance", Group: "Surface", Kind: KindEnum, Present: PresentCards,
			Describe: "How the bar's ground and pills are painted. Frosted needs Niri 26.04 or later; elsewhere it looks Solid.",
			Options:  config.BarStyles,
			Get:      func(c config.Config) string { return c.Bar.Style },
			Set:      setEnum("bar.style", config.BarStyles, func(c *config.Config, v string) { c.Bar.Style = v }),
		},
		{
			Path: "bar.shape", Label: "Shape", Section: "Bar", Page: "Appearance", Group: "Surface", Kind: KindEnum, Present: PresentCards,
			Describe: "Whether the bar meets the screen edge or floats off it.",
			Options:  config.BarShapes,
			Get:      func(c config.Config) string { return c.Bar.Shape },
			Set:      setEnum("bar.shape", config.BarShapes, func(c *config.Config, v string) { c.Bar.Shape = v }),
		},
		{
			Path: "bar.frost-opacity", Present: PresentSlider, Unit: "%", Label: "Frost opacity", Section: "Bar", Page: "Appearance", Group: "Frost",
			Describe: "How opaque the frosted bar's ground is. Applies to the Frosted style.",
			Kind:     KindInt, Min: theme.OpacityMinFrost, Max: theme.OpacityMax,
			Get: getInt(func(c config.Config) int { return c.Bar.FrostOpacity }),
			Set: setInt("bar.frost-opacity", theme.OpacityMinFrost, theme.OpacityMax,
				func(c *config.Config, n int) { c.Bar.FrostOpacity = n }),
		},
		{
			Path: "bar.pill-opacity", Present: PresentSlider, Unit: "%", Label: "Pill opacity", Section: "Bar", Page: "Appearance", Group: "Frost",
			Describe: "How opaque the bar's pills are when Style is Frosted or Islands.",
			Kind:     KindInt, Min: theme.OpacityMinFrost, Max: theme.OpacityMax,
			Get: getInt(func(c config.Config) int { return c.Bar.PillOpacity }),
			Set: setInt("bar.pill-opacity", theme.OpacityMinFrost, theme.OpacityMax,
				func(c *config.Config, n int) { c.Bar.PillOpacity = n }),
		},
		{
			Path: "bar.height", Present: PresentSlider, Unit: "px", Label: "Thickness", Section: "Bar", Page: "Appearance", Group: "Geometry",
			Describe: "Bar thickness in logical pixels: height on top/bottom, width on left/right. Wider side bars leave room for text.",
			Kind:     KindInt, Min: 24, Max: 128,
			Get: getInt(func(c config.Config) int { return c.Bar.Height }),
			Set: setInt("bar.height", 24, 128, func(c *config.Config, n int) { c.Bar.Height = n }),
		},
		{
			Path: "bar.gap", Present: PresentSlider, Unit: "px", Label: "Gap", Section: "Bar", Page: "Appearance", Group: "Geometry",
			Describe: "Space between the bar and the screen edge.",
			Kind:     KindInt, Min: 0, Max: 32,
			Get: getInt(func(c config.Config) int { return c.Bar.Gap }),
			Set: setInt("bar.gap", 0, 32, func(c *config.Config, n int) { c.Bar.Gap = n }),
		},
		{
			Path: "bar.padding", Present: PresentSlider, Unit: "px", Label: "Padding", Section: "Bar", Page: "Appearance", Group: "Geometry",
			Describe: "Space inside the bar, before its first widget.",
			Kind:     KindInt, Min: 0, Max: 32,
			Get: getInt(func(c config.Config) int { return c.Bar.Padding }),
			Set: setInt("bar.padding", 0, 32, func(c *config.Config, n int) { c.Bar.Padding = n }),
		},
		{
			Path: "bar.spacing", Present: PresentSlider, Unit: "px", Label: "Spacing", Section: "Bar", Page: "Appearance", Group: "Geometry",
			Describe: "Space between neighbouring widgets.",
			Kind:     KindInt, Min: 0, Max: 32,
			Get: getInt(func(c config.Config) int { return c.Bar.Spacing }),
			Set: setInt("bar.spacing", 0, 32, func(c *config.Config, n int) { c.Bar.Spacing = n }),
		},
		{
			Path: "bar.font-family", Label: "Font family", Section: "Bar", Page: "Appearance", Group: "Typography",
			Describe:   "Font the bar's widgets use. Empty follows the appearance font.",
			Kind:       KindFont,
			EmptyLabel: "Follow the appearance font",
			Get:        func(c config.Config) string { return c.Bar.FontFamily },
			Set:        setString(func(c *config.Config, v string) { c.Bar.FontFamily = v }),
		},
		{
			Path: "bar.font-size", Label: "Font size", Section: "Bar", Page: "Appearance", Group: "Typography",
			Describe: "Text size in the bar.",
			Kind:     KindInt, Min: 8, Max: 32,
			Get: getInt(func(c config.Config) int { return c.Bar.FontSize }),
			Set: setInt("bar.font-size", 8, 32, func(c *config.Config, n int) { c.Bar.FontSize = n }),
		},
		{
			Path: "appearance.source", Label: "Theme source", Section: "Appearance", Group: "Colours & mode",
			Describe: "Where the shell's colours come from.",
			Kind:     KindEnum, Options: sources,
			Get: func(c config.Config) string { return c.ThemeGen.Source },
			Set: setEnum("appearance.source", sources, func(c *config.Config, v string) {
				c.ThemeGen.Source = v
				c.ThemeGen.Seed = seedFor(v, c.ThemeGen.Seed, slugs)
			}),
		},
		seedEntry(cfg, slugs, names),
		// The palette entry writes the same field the seed does: with source
		// set to palette the seed names a scheme, and an enum is a kinder way
		// to pick one than typing it.
		{
			Path: "appearance.palette", Label: "Colour palette", Section: "Appearance", Group: "Colours & mode",
			Describe: "Pick a built-in palette. This also switches the source to Palette.",
			Kind:     KindEnum,
			Options:  theme.PaletteNames(),
			// With another source no palette is in use, and the menu says so.
			Legacy: []string{""},
			Get: func(c config.Config) string {
				if c.ThemeGen.Source == "palette" {
					return c.ThemeGen.Seed
				}
				return ""
			},
			// Choosing a palette is choosing the source too; leaving the
			// source on wallpaper would silently ignore the choice.
			Set: setEnum("appearance.palette", theme.PaletteNames(), func(c *config.Config, v string) {
				c.ThemeGen.Source = "palette"
				c.ThemeGen.Seed = v
			}),
		},
		{
			Path: "appearance.scheme", Label: "Colour scheme", Section: "Appearance", Group: "Colours & mode",
			Describe: "How bold or muted the generated colours are.",
			Kind:     KindEnum,
			Options:  schemeOptions, OptionLabels: schemeLabels,
			Legacy: []string{cfg.ThemeGen.Scheme},
			Get:    func(c config.Config) string { return c.ThemeGen.Scheme },
			Set:    setEnum("appearance.scheme", schemeOptions, func(c *config.Config, v string) { c.ThemeGen.Scheme = v }),
		},
		{
			Path: "appearance.mode", Label: "Colour mode", Section: "Appearance", Group: "Colours & mode",
			Describe: "Use the dark or the light version of your colours.",
			Kind:     KindEnum,
			Options:  themeModes,
			Get:      func(c config.Config) string { return c.ThemeGen.Mode },
			Set:      setEnum("appearance.mode", themeModes, func(c *config.Config, v string) { c.ThemeGen.Mode = v }),
		},
		// The D3 composition axes. Percent and weight fields go through the
		// integer control, so there is no float setting kind.
		{
			Path: "appearance.preset", Label: "Visual preset", Section: "Appearance", Group: "Style & layout",
			Describe: "A starting point for the overall look. You can still change each setting below.",
			Kind:     KindEnum,
			Options:  presetNames,
			Get:      func(c config.Config) string { return string(c.Theme.Preset) },
			// A preset reseeds every axis, so it goes through the rebase
			// helper rather than being written as one more field.
			Set: setEnum("appearance.preset", presetNames, func(c *config.Config, v string) {
				next := theme.Preset(v)
				from, okFrom := theme.PresetComposition(c.Theme.Preset)
				to, okTo := theme.PresetComposition(next)
				if okFrom && okTo {
					// Rebase carries the axes the user actually changed and
					// reseeds the ones still sitting on the old preset's value.
					c.Theme.Composition = theme.Rebase(c.Theme.Composition, from, to)
				}
				c.Theme.Preset = next
			}),
		},
		{
			Path: "appearance.density", Label: "Control density", Section: "Appearance", Group: "Style & layout",
			Describe: "How roomy buttons and lists are, everywhere in the shell.",
			Kind:     KindEnum,
			Options:  densityNames,
			Legacy:   []string{string(theme.DensityStandard)},
			Get:      func(c config.Config) string { return string(c.Theme.Density) },
			Set: setEnum("appearance.density", append(slices.Clone(densityNames), string(theme.DensityStandard)),
				func(c *config.Config, v string) { c.Theme.Density = theme.Density(v) }),
		},
		{
			Path: "appearance.font-family", Label: "Interface font", Section: "Appearance", Group: "Typography & fonts",
			Describe: "Font for interface text.",
			Kind:     KindFont,
			Get:      func(c config.Config) string { return c.Theme.FontFamily },
			Set:      setString(func(c *config.Config, v string) { c.Theme.FontFamily = v }),
		},
		{
			Path: "appearance.mono-font-family", Label: "Monospace font", Section: "Appearance", Group: "Typography & fonts",
			Describe: "Font for fixed-width text.",
			Kind:     KindFont,
			Get:      func(c config.Config) string { return c.Theme.MonoFontFamily },
			Set:      setString(func(c *config.Config, v string) { c.Theme.MonoFontFamily = v }),
		},
		{
			Path: "appearance.font-scale", Label: "Text scale", Section: "Appearance", Group: "Typography & fonts",
			Describe: "Make all text larger or smaller.",
			Kind:     KindInt,
			Min:      theme.FontScaleMin, Max: theme.FontScaleMax,
			Get: getInt(func(c config.Config) int { return c.Theme.FontScale }),
			Set: setInt("appearance.font-scale", theme.FontScaleMin, theme.FontScaleMax,
				func(c *config.Config, n int) { c.Theme.FontScale = n }),
		},
		{
			Path: "appearance.font-weight", Label: "Text weight", Section: "Appearance", Group: "Typography & fonts",
			Describe: "How thick interface text is.",
			Kind:     KindInt,
			Min:      theme.FontWeightMin, Max: theme.FontWeightMax,
			Get: getInt(func(c config.Config) int { return c.Theme.FontWeight }),
			Set: setInt("appearance.font-weight", theme.FontWeightMin, theme.FontWeightMax,
				func(c *config.Config, n int) { c.Theme.FontWeight = n }),
		},
		{
			Path: "appearance.radius", Label: "Surface corner radius", Section: "Appearance", Group: "Corners & shape",
			Describe: "How rounded panels and cards are.",
			Kind:     KindInt,
			Min:      theme.RadiusFloor, Max: theme.RadiusMax,
			Get: getInt(func(c config.Config) int { return c.Theme.Radius }),
			// The bar keeps its own radius as a local override; this is the
			// composition axis every other surface derives from.
			Set: setInt("appearance.radius", theme.RadiusFloor, theme.RadiusMax,
				func(c *config.Config, n int) { c.Theme.Radius = n }),
		},
		{
			Path: "appearance.input-radius", Label: "Control corner radius", Section: "Appearance", Group: "Corners & shape",
			Describe: "How rounded buttons, fields and switches are.",
			Kind:     KindInt,
			Min:      theme.RadiusFloor, Max: theme.RadiusMax,
			Get: getInt(func(c config.Config) int { return c.Theme.InputRadius }),
			// The parallel ladder to appearance.radius. Every preset seeds it
			// with that preset's Radius, so inputs keep their shape until
			// someone moves this axis on its own.
			Set: setInt("appearance.input-radius", theme.RadiusFloor, theme.RadiusMax,
				func(c *config.Config, n int) { c.Theme.InputRadius = n }),
		},
		{
			Path: "appearance.motion", Label: "Animation style", Section: "Appearance", Group: "Animation",
			Describe: "The style of motion used in shell animations.",
			Kind:     KindEnum,
			Options:  motionNames,
			Get:      func(c config.Config) string { return string(c.Theme.Motion) },
			Set: setEnum("appearance.motion", motionNames,
				func(c *config.Config, v string) { c.Theme.Motion = theme.MotionStyle(v) }),
		},
		{
			Path: "appearance.motion-speed", Label: "Animation speed", Section: "Appearance", Group: "Animation",
			Describe: "How fast animations run.",
			Kind:     KindInt,
			Min:      theme.SpeedMin, Max: theme.SpeedMax,
			Get: getInt(func(c config.Config) int { return c.Theme.MotionSpeed }),
			Set: setInt("appearance.motion-speed", theme.SpeedMin, theme.SpeedMax,
				func(c *config.Config, n int) { c.Theme.MotionSpeed = n }),
		},
		{
			Path: "appearance.frame-cap", Label: "Maximum repaint rate", Section: "Appearance", Group: "Animation",
			Describe: "Display keeps normal compositor pacing. Other values cap animation repaints in frames per second; effects may update more slowly.",
			Kind:     KindEnum,
			Options:  repaintCapNames, OptionLabels: []string{"Display", "60 fps", "90 fps", "120 fps"},
			Get: func(c config.Config) string { return string(c.Theme.FrameCap) },
			Set: setEnum("appearance.frame-cap", repaintCapNames,
				func(c *config.Config, v string) { c.Theme.FrameCap = theme.RepaintCap(v) }),
		},
		{
			Path: "appearance.bar-opacity", Present: PresentSlider, Unit: "%", Label: "Solid bar opacity", Section: "Appearance", Group: "Transparency",
			Describe: "How opaque the bar is when Style is Solid.",
			Kind:     KindInt,
			Min:      theme.OpacityMin, Max: theme.OpacityMax,
			Get: getInt(func(c config.Config) int { return c.Theme.BarOpacity }),
			Set: setInt("appearance.bar-opacity", theme.OpacityMin, theme.OpacityMax,
				func(c *config.Config, n int) { c.Theme.BarOpacity = n }),
		},
		// Panels take the blurred floor so the axis can reach it at all; the
		// effective floor is still 80 unless a backdrop is present.
		{
			Path: "appearance.panel-opacity", Present: PresentSlider, Unit: "%", Label: "Panel opacity", Section: "Appearance", Group: "Transparency",
			Describe: "How opaque panels are. The lower floor applies only behind a blur.",
			Kind:     KindInt,
			Min:      theme.OpacityMinBlurred, Max: theme.OpacityMax,
			Get: getInt(func(c config.Config) int { return c.Theme.PanelOpacity }),
			Set: setInt("appearance.panel-opacity", theme.OpacityMinBlurred, theme.OpacityMax,
				func(c *config.Config, n int) { c.Theme.PanelOpacity = n }),
		},
		{
			Path: "appearance.overlay-opacity", Present: PresentSlider, Unit: "%", Label: "Overlay opacity", Section: "Appearance", Group: "Transparency",
			Describe: "How opaque overlays and dialogues are.",
			Kind:     KindInt,
			Min:      theme.OpacityMin, Max: theme.OpacityMax,
			Get: getInt(func(c config.Config) int { return c.Theme.OverlayOpacity }),
			Set: setInt("appearance.overlay-opacity", theme.OpacityMin, theme.OpacityMax,
				func(c *config.Config, n int) { c.Theme.OverlayOpacity = n }),
		},
		{
			Path: "appearance.blur-behind", Label: "Background blur", Section: "Appearance", Group: "Blur & elevation",
			Describe: "Blur what is behind a panel. Uses the compositor on Niri 26.04 and later.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Theme.BlurBehind }),
			Set:      setBool("appearance.blur-behind", func(c *config.Config, b bool) { c.Theme.BlurBehind = b }),
		},
		{
			Path: "appearance.blur-radius", Label: "Blur strength", Section: "Appearance", Group: "Blur & elevation",
			Inert:    func(c config.Config) bool { return !c.Theme.BlurBehind },
			Describe: "How strong that blur is.",
			Kind:     KindInt,
			Min:      theme.BlurRadiusMin, Max: theme.BlurRadiusMax,
			Get: getInt(func(c config.Config) int { return c.Theme.BlurRadius }),
			Set: setInt("appearance.blur-radius", theme.BlurRadiusMin, theme.BlurRadiusMax,
				func(c *config.Config, n int) { c.Theme.BlurRadius = n }),
		},
		{
			Path: "appearance.glass", Label: "Glass material", Section: "Appearance", Group: "Blur & elevation",
			Describe: "Smoke or milk tone, or automatic frost, over the panel backdrop.",
			Kind:     KindEnum,
			Options:  glassNames,
			Get:      func(c config.Config) string { return string(c.Theme.Glass) },
			Set: setEnum("appearance.glass", glassNames,
				func(c *config.Config, v string) { c.Theme.Glass = theme.GlassMaterial(v) }),
		},
		{
			Path: "appearance.glass-intensity", Present: PresentSlider, Unit: "%", Label: "Glass intensity", Section: "Appearance", Group: "Blur & elevation",
			Inert:    func(c config.Config) bool { return c.Theme.Glass == theme.GlassOff },
			Describe: "How strong the material is. No effect while the material is off.",
			Kind:     KindInt,
			Min:      theme.GlassIntensityMin, Max: theme.GlassIntensityMax,
			Get: getInt(func(c config.Config) int { return c.Theme.GlassIntensity }),
			Set: setInt("appearance.glass-intensity", theme.GlassIntensityMin, theme.GlassIntensityMax,
				func(c *config.Config, n int) { c.Theme.GlassIntensity = n }),
		},
		{
			Path: "appearance.elevation", Label: "Shadow depth", Section: "Appearance", Group: "Blur & elevation",
			Describe: "How much shadow separates a surface from what is under it.",
			Kind:     KindEnum,
			Options:  elevationNames,
			Get:      func(c config.Config) string { return string(c.Theme.Elevation) },
			Set: setEnum("appearance.elevation", elevationNames,
				func(c *config.Config, v string) { c.Theme.Elevation = theme.Elevation(v) }),
		},
		{
			Path: "panels.gap", Label: "Panel gap", Section: "Panels", Group: "Placement",
			Describe: "Space between the bar and an open panel.",
			Kind:     KindInt, Min: 0, Max: 64,
			Get: getInt(func(c config.Config) int { return c.Panels.Gap }),
			Set: setInt("panels.gap", 0, 64, func(c *config.Config, n int) { c.Panels.Gap = n }),
		},
		{
			Path: "panels.padding", Label: "Panel padding", Section: "Panels", Group: "Placement",
			Describe: "Space kept between a panel and the edge of the screen.",
			Kind:     KindInt, Min: 0, Max: 64,
			Get: getInt(func(c config.Config) int { return c.Panels.Padding }),
			Set: setInt("panels.padding", 0, 64, func(c *config.Config, n int) { c.Panels.Padding = n }),
		},
		{
			Path: "panels.osd", Label: "Pop-up position", Section: "Panels", Group: "Placement",
			Describe: "Where the volume and brightness pop-ups appear.",
			Kind:     KindEnum,
			Options:  osdPositions,
			Get:      func(c config.Config) string { return c.Panels.OSD },
			Set:      setEnum("panels.osd", osdPositions, func(c *config.Config, v string) { c.Panels.OSD = v }),
		},
		{
			Path: "monitor.refresh", Label: "Refresh every", Section: "Monitor", Group: "Sampling",
			Describe: "Seconds between process and metric samples while the panel is open.",
			Kind:     KindInt, Min: 1, Max: 10,
			Get: getInt(func(c config.Config) int { return c.Monitor.Refresh }),
			Set: setInt("monitor.refresh", 1, 10, func(c *config.Config, n int) { c.Monitor.Refresh = n }),
		},
		monitorRoleEntry("monitor.sort-column-background", "Sort column background", "Fill behind the sorted column.",
			func(c *config.Config) *string { return &c.Monitor.SortBackground }),
		monitorRoleEntry("monitor.sort-column-color", "Sort column text", "Text colour in the sorted column.",
			func(c *config.Config) *string { return &c.Monitor.SortColor }),
		monitorRoleEntry("monitor.hover-background", "Hover background", "Fill behind the hovered row.",
			func(c *config.Config) *string { return &c.Monitor.HoverBackground }),
		monitorRoleEntry("monitor.hover-color", "Hover text", "Text colour in the hovered row.",
			func(c *config.Config) *string { return &c.Monitor.HoverColor }),
		{
			Path: "monitor.show-apps", Label: "Show applications", Section: "Monitor", Group: "Sections",
			Describe: "Group processes under their open application windows.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Monitor.ShowApps }),
			Set:      setBool("monitor.show-apps", func(c *config.Config, v bool) { c.Monitor.ShowApps = v }),
		},
		{
			Path: "monitor.show-processes", Label: "Show processes", Section: "Monitor", Group: "Sections",
			Describe: "List every process grouped by executable.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Monitor.ShowProcesses }),
			Set:      setBool("monitor.show-processes", func(c *config.Config, v bool) { c.Monitor.ShowProcesses = v }),
		},
		{
			Path: "sounds.notification", Label: "Notification sound", Section: "Sounds", Group: "Cues",
			Describe: "Play a short tone when a notification arrives, unless do not disturb is on.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Sounds.Notification }),
			Set:      setBool("sounds.notification", func(c *config.Config, v bool) { c.Sounds.Notification = v }),
		},
		{
			Path: "sounds.volume", Present: PresentSlider, Unit: "%", Label: "Cue volume", Section: "Sounds", Group: "Cues",
			Inert:    func(c config.Config) bool { return !c.Sounds.Notification },
			Describe: "The cues' own level, under the system volume.",
			Kind:     KindInt, Min: config.SoundsVolumeMin, Max: config.SoundsVolumeMax,
			Get: getInt(func(c config.Config) int { return c.Sounds.Volume }),
			Set: setInt("sounds.volume", config.SoundsVolumeMin, config.SoundsVolumeMax, func(c *config.Config, n int) { c.Sounds.Volume = n }),
		},
		{
			Path: "session.locker", Label: "Locker", Section: "Session", Group: "Lock",
			Describe: "Command that locks the session. Empty hides the lock action.",
			Example:  "sysc-lock",
			Kind:     KindString,
			Get:      func(c config.Config) string { return c.Session.Locker },
			Set:      setString(func(c *config.Config, v string) { c.Session.Locker = v }),
		},
		{
			Path: "session.polkit_agent", Label: "Authentication agent", Section: "Session", Group: "Authentication",
			Describe: "Let the shell show the password prompt when an app needs admin rights.",
			Kind:     KindEnum, Options: []string{"auto", "on", "off"},
			Get: func(c config.Config) string { return c.Session.PolkitAgent },
			Set: setEnum("session.polkit_agent", []string{"auto", "on", "off"},
				func(c *config.Config, v string) { c.Session.PolkitAgent = v }),
		},
		{
			Path: "idle.after", Label: "After idle", Section: "Session", Group: "When idle",
			Describe: "One action after idle. Screensaver and lock cannot run from the same timer.",
			Kind:     KindEnum, Options: []string{"nothing", "screensaver", "lock"},
			Get: func(c config.Config) string { return WhenIdleMode(c.Idle.Lock, false) },
			Set: setEnum("idle.after", []string{"nothing", "screensaver", "lock"}, func(*config.Config, string) {}),
		},
		{
			Path: "idle.delay", Label: "Delay", Section: "Session", Group: "When idle",
			Describe: "How long to wait after idle. Used by screensaver or lock, not by Display Power.",
			Example:  "10m",
			Kind:     KindString,
			Get: func(c config.Config) string {
				if c.Idle.Lock > 0 {
					return ConciseDuration(c.Idle.Lock)
				}
				return ""
			},
			Set: setNonNegDuration("idle.delay", func(c *config.Config, d time.Duration) { c.Idle.Lock = d }),
		},
		{
			Path: "idle.blank_ac", Label: "Blank on AC", Section: "Session", Group: "Display Power",
			Describe: "How long after idle to blank the display on AC power. Empty or 0 disables.",
			Example:  "10m",
			Kind:     KindString,
			Get: func(c config.Config) string {
				if c.Idle.BlankAc > 0 {
					return ConciseDuration(c.Idle.BlankAc)
				}
				return ""
			},
			Set: setNonNegDuration("idle.blank_ac", func(c *config.Config, d time.Duration) { c.Idle.BlankAc = d }),
		},
		{
			Path: "idle.blank_battery", Label: "Blank on battery", Section: "Session", Group: "Display Power",
			Describe: "How long after idle to blank the display on battery. Empty or 0 disables.",
			Example:  "5m",
			Kind:     KindString,
			Get: func(c config.Config) string {
				if c.Idle.BlankBattery > 0 {
					return ConciseDuration(c.Idle.BlankBattery)
				}
				return ""
			},
			Set: setNonNegDuration("idle.blank_battery", func(c *config.Config, d time.Duration) { c.Idle.BlankBattery = d }),
		},
		{
			Path: "idle.suspend_ac", Label: "Suspend on AC", Section: "Session", Group: "Display Power",
			Describe: "How long after idle to suspend on AC power. Empty or 0 disables.",
			Example:  "1h",
			Kind:     KindString,
			Get: func(c config.Config) string {
				if c.Idle.SuspendAc > 0 {
					return ConciseDuration(c.Idle.SuspendAc)
				}
				return ""
			},
			Set: setNonNegDuration("idle.suspend_ac", func(c *config.Config, d time.Duration) { c.Idle.SuspendAc = d }),
		},
		{
			Path: "idle.suspend_battery", Label: "Suspend on battery", Section: "Session", Group: "Display Power",
			Describe: "How long after idle to suspend on battery. Empty or 0 disables.",
			Example:  "15m",
			Kind:     KindString,
			Get: func(c config.Config) string {
				if c.Idle.SuspendBattery > 0 {
					return ConciseDuration(c.Idle.SuspendBattery)
				}
				return ""
			},
			Set: setNonNegDuration("idle.suspend_battery", func(c *config.Config, d time.Duration) { c.Idle.SuspendBattery = d }),
		},
		{
			Path: "session.language", Label: "Language", Section: "Session", Group: "Language",
			Describe:     "Interface language. It never changes the keyboard layout.",
			Kind:         KindEnum,
			Options:      languageOptions,
			OptionLabels: languageLabels,
			Get:          func(c config.Config) string { return c.Session.Language },
			Set:          setEnum("session.language", languageOptions, func(c *config.Config, v string) { c.Session.Language = v }),
		},
		{
			Path: "accessibility.reduced-motion", Label: "Reduced motion", Section: "Accessibility", Group: "Assistance",
			Describe: "Shorten or remove animation.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Accessibility.ReducedMotion }),
			Set: setBool("accessibility.reduced-motion",
				func(c *config.Config, b bool) { c.Accessibility.ReducedMotion = b }),
		},
		{
			Path: "accessibility.high-contrast", Label: "High contrast", Section: "Accessibility", Group: "Assistance",
			Describe: "Raise contrast between text and its background.",
			Kind:     KindBool,
			Get:      getBool(func(c config.Config) bool { return c.Accessibility.HighContrast }),
			Set: setBool("accessibility.high-contrast",
				func(c *config.Config, b bool) { c.Accessibility.HighContrast = b }),
		},
		{
			Path: "night-light.mode", Label: "Mode", Section: "Night Light", Group: "Schedule",
			Describe: "Follow sunset, custom times, or hold one temperature all day.",
			Kind:     KindEnum, Present: PresentAuto,
			Options: []string{config.NightLightModeOff, config.NightLightModeSunset, config.NightLightModeCustom, config.NightLightModeAlways},
			Get:     func(c config.Config) string { return c.NightLight.Mode },
			Set:     setNightLight("night-light.mode", func(n *config.NightLight, v string) error { n.Mode = v; return nil }),
		},
		{
			Path: "night-light.night-kelvin", Label: "Night temperature", Section: "Night Light", Group: "Temperature",
			Inert:    func(c config.Config) bool { return c.NightLight.Mode == config.NightLightModeOff },
			Describe: "Colour temperature during the night schedule.",
			Kind:     KindInt, Present: PresentSlider, Min: 2500, Max: 6000, Step: 100, Unit: " K",
			Get: func(c config.Config) string { return strconv.Itoa(c.NightLight.NightKelvin) },
			Set: setNightLight("night-light.night-kelvin", func(n *config.NightLight, v string) error {
				value, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("%q is not an integer", v)
				}
				n.NightKelvin = value
				return nil
			}),
		},
		{
			Path: "night-light.day-kelvin", Label: "Day temperature", Section: "Night Light", Group: "Temperature",
			Inert:    func(c config.Config) bool { return !nightLightScheduled(c) },
			Describe: "Colour temperature during the day schedule.",
			Kind:     KindInt, Present: PresentSlider, Min: 4500, Max: 6500, Step: 100, Unit: " K",
			Get: func(c config.Config) string { return strconv.Itoa(c.NightLight.DayKelvin) },
			Set: setNightLight("night-light.day-kelvin", func(n *config.NightLight, v string) error {
				value, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("%q is not an integer", v)
				}
				n.DayKelvin = value
				return nil
			}),
		},
		{
			Path: "night-light.transition", Label: "Transition", Section: "Night Light", Group: "Schedule",
			Inert:    func(c config.Config) bool { return !nightLightScheduled(c) },
			Describe: "Fade duration centred on sunrise, sunset, or the custom times.",
			Kind:     KindEnum, Present: PresentMenu,
			Options: []string{"0", "15", "30", "60"}, OptionLabels: []string{"Off", "15 minutes", "30 minutes", "60 minutes"},
			Get: func(c config.Config) string { return strconv.Itoa(c.NightLight.TransitionMinutes) },
			Set: setNightLight("night-light.transition", func(n *config.NightLight, v string) error {
				value, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("%q is not an integer", v)
				}
				n.TransitionMinutes = value
				return nil
			}),
		},
		{
			Path: "night-light.start", Label: "Start", Section: "Night Light", Group: "Custom times",
			Inert:    func(c config.Config) bool { return c.NightLight.Mode != config.NightLightModeCustom },
			Describe: "Local time when the night schedule begins (HH:MM).",
			Example:  "20:00",
			Kind:     KindString,
			Get:      func(c config.Config) string { return c.NightLight.Start },
			Set:      setNightLight("night-light.start", func(n *config.NightLight, v string) error { n.Start = v; return nil }),
		},
		{
			Path: "night-light.end", Label: "End", Section: "Night Light", Group: "Custom times",
			Inert:    func(c config.Config) bool { return c.NightLight.Mode != config.NightLightModeCustom },
			Describe: "Local time when the night schedule ends (HH:MM).",
			Example:  "06:30",
			Kind:     KindString,
			Get:      func(c config.Config) string { return c.NightLight.End },
			Set:      setNightLight("night-light.end", func(n *config.NightLight, v string) error { n.End = v; return nil }),
		},
		{
			Path: "weather.city", Label: "City", Section: "Weather", Group: "Place", Kind: KindString,
			Describe: "Your town or city. This replaces any coordinates below.",
			Example:  "Paris",
			Get:      func(c config.Config) string { return c.Weather.City },
			Set: setPlaceLabel("weather.city", func(c *config.Config, v string) {
				hadCity := c.Weather.City != ""
				c.Weather.City = v
				if v != "" {
					// The writer emits a city or coordinates, never both, and
					// the loader refuses a block carrying the two. Leaving
					// stale coordinates behind would make this choice silently
					// lose to them on the next write.
					c.Weather.Latitude, c.Weather.Longitude = 0, 0
					c.Weather.Configured = true
				} else if hadCity {
					c.Weather.Latitude, c.Weather.Longitude = 0, 0
					c.Weather.Configured = false
				}
			}),
		},
		{
			Path: "weather.latitude", Label: "Latitude", Section: "Weather", Group: "Place", Kind: KindString,
			Describe: "Use instead of a city: -90 to 90, north is positive.",
			Example:  "48.85",
			Get:      getCoordinate(func(c config.Config) float64 { return c.Weather.Latitude }),
			Set: setFloat("weather.latitude", -90, 90, func(c *config.Config, f float64) {
				c.Weather.Latitude = f
				c.Weather.City = ""
				c.Weather.Configured = true
			}),
		},
		{
			Path: "weather.longitude", Label: "Longitude", Section: "Weather", Group: "Place", Kind: KindString,
			Describe: "Use instead of a city: -180 to 180, east is positive.",
			Example:  "2.35",
			Get:      getCoordinate(func(c config.Config) float64 { return c.Weather.Longitude }),
			Set: setFloat("weather.longitude", -180, 180, func(c *config.Config, f float64) {
				c.Weather.Longitude = f
				c.Weather.City = ""
				c.Weather.Configured = true
			}),
		},
		{
			Path: "weather.location", Label: "Label", Section: "Weather", Group: "Place", Kind: KindString,
			Describe: "The name to show for this place. It does not change the forecast.",
			Example:  "Paris",
			Get:      func(c config.Config) string { return c.Weather.Location },
			Set:      setPlaceLabel("weather.location", func(c *config.Config, v string) { c.Weather.Location = v }),
		},
		{
			Path: "weather.unit", Label: "Unit", Section: "Weather", Group: "Forecast", Kind: KindEnum,
			Describe: "Temperature scale.",
			Options:  weatherUnits,
			// A zero-value weather config reports the loader's default rather
			// than the empty value, which no option matches.
			Get: func(c config.Config) string {
				if c.Weather.Unit == "" {
					return defaultWeatherUnit
				}
				return c.Weather.Unit
			},
			Set: setEnum("weather.unit", weatherUnits, func(c *config.Config, v string) { c.Weather.Unit = v }),
		},
		{
			Path: "weather.interval", Label: "Refresh every", Section: "Weather", Group: "Forecast", Kind: KindEnum,
			Describe: "How often the forecast is fetched.",
			Options:  weatherIntervals, OptionLabels: weatherIntervalLabels,
			// A file may hold any duration; one the list lacks stays shown.
			Legacy: []string{ConciseDuration(cfg.Weather.Interval)},
			Get: func(c config.Config) string {
				if c.Weather.Interval <= 0 {
					return ConciseDuration(defaultWeatherInterval)
				}
				return ConciseDuration(c.Weather.Interval)
			},
			Set: setDuration("weather.interval", func(c *config.Config, d time.Duration) { c.Weather.Interval = d }),
		},
		{
			Path: "network.vpn-services.privado", Label: "PrivadoVPN", Section: "Network", Group: "VPN services", Kind: KindBool,
			Describe: "Choose a PrivadoVPN location in the Network panel. Needs a subscription.",
			Get:      getBool(func(c config.Config) bool { return c.Network.VPNServices.Privado }),
			Set:      setBool("network.vpn-services.privado", func(c *config.Config, b bool) { c.Network.VPNServices.Privado = b }),
		},
		{
			Path: "wallpaper.image-directory", Label: "Image library", Section: "Wallpaper", Group: "Library",
			Describe: "Folder your picture wallpapers are in.",
			Kind:     KindPath,
			Get:      func(c config.Config) string { return c.Wallpaper.ImageDirectory },
			Set: setFilledString("wallpaper.image-directory",
				func(c *config.Config, v string) { c.Wallpaper.ImageDirectory = v }),
		},
		{
			Path: "wallpaper.video-directory", Label: "Video library", Section: "Wallpaper", Group: "Library",
			Describe: "Folder your video wallpapers are in.",
			Kind:     KindPath,
			Get:      func(c config.Config) string { return c.Wallpaper.VideoDirectory },
			Set: setFilledString("wallpaper.video-directory",
				func(c *config.Config, v string) { c.Wallpaper.VideoDirectory = v }),
		},
		{
			Path: "wallpaper.scale", Label: "Scaling", Section: "Wallpaper", Group: "Playback", Kind: KindEnum,
			Describe: "How a wallpaper fits the screen.",
			Options:  wallpaperScales,
			Get:      func(c config.Config) string { return c.Wallpaper.Scale },
			Set:      setEnum("wallpaper.scale", wallpaperScales, func(c *config.Config, v string) { c.Wallpaper.Scale = v }),
		},
		{
			Path: "wallpaper.loop", Label: "Loop video", Section: "Wallpaper", Group: "Playback", Kind: KindBool,
			Describe: "Restart a video wallpaper when it reaches its end.",
			Get:      getBool(func(c config.Config) bool { return c.Wallpaper.Loop }),
			Set:      setBool("wallpaper.loop", func(c *config.Config, b bool) { c.Wallpaper.Loop = b }),
		},
		{
			Path: "wallpaper.fps", Label: "Frame rate limit", Section: "Wallpaper", Group: "Playback", Kind: KindEnum,
			Describe: "Most frames per second a video wallpaper may use. Lower saves power.",
			Options:  wallpaperFPS,
			Get:      getInt(func(c config.Config) int { return c.Wallpaper.FPS }),
			Set: setEnum("wallpaper.fps", wallpaperFPS, func(c *config.Config, v string) {
				n, _ := strconv.Atoi(v)
				c.Wallpaper.FPS = n
			}),
		},
		{
			Path: "wallpaper.fade", Label: "Cross-fade", Section: "Wallpaper", Group: "Transition", Kind: KindBool,
			Describe: "Fade from one wallpaper to the next.",
			Get:      getBool(func(c config.Config) bool { return c.Wallpaper.Fade }),
			Set:      setBool("wallpaper.fade", func(c *config.Config, b bool) { c.Wallpaper.Fade = b }),
		},
		{
			Path: "wallpaper.fade-duration", Label: "Fade seconds", Section: "Wallpaper", Group: "Transition",
			Inert:    func(c config.Config) bool { return !c.Wallpaper.Fade },
			Describe: "How long a cross-fade takes, in seconds.",
			Kind:     KindString,
			Get:      getFloat(func(c config.Config) float64 { return c.Wallpaper.FadeDuration }),
			Set: setFloat("wallpaper.fade-duration", 0, maxFadeSeconds,
				func(c *config.Config, f float64) { c.Wallpaper.FadeDuration = f }),
		},
		{
			Path: "wallpaper.hidden", Label: "Video when covered", Section: "Wallpaper", Group: "Playback", Kind: KindEnum,
			Describe: "What to do with a video wallpaper when windows cover it.",
			Options:  wallpaperHidden,
			Get:      func(c config.Config) string { return c.Wallpaper.Hidden },
			Set:      setEnum("wallpaper.hidden", wallpaperHidden, func(c *config.Config, v string) { c.Wallpaper.Hidden = v }),
		},
		{
			Path: "wallpaper.cycle-enabled", Label: "Automatic cycling", Section: "Wallpaper", Group: "Automatic cycling", Kind: KindBool,
			Describe: "Change the wallpaper on a schedule.",
			Get:      getBool(func(c config.Config) bool { return c.Wallpaper.CycleEnabled }),
			Set:      setBool("wallpaper.cycle-enabled", func(c *config.Config, b bool) { c.Wallpaper.CycleEnabled = b }),
		},
		{
			Path: "wallpaper.cycle-mode", Label: "Schedule", Section: "Wallpaper", Group: "Automatic cycling", Kind: KindEnum,
			Inert:    func(c config.Config) bool { return !c.Wallpaper.CycleEnabled },
			Describe: "Change wallpapers after a fixed interval or once at a local time each day.",
			Options:  wallpaperCycleModes, OptionLabels: []string{"Interval", "Daily time"},
			Get: func(c config.Config) string { return c.Wallpaper.CycleMode },
			Set: setEnum("wallpaper.cycle-mode", wallpaperCycleModes, func(c *config.Config, v string) { c.Wallpaper.CycleMode = v }),
		},
		{
			Path: "wallpaper.cycle-interval", Label: "Interval", Section: "Wallpaper", Group: "Automatic cycling", Kind: KindString,
			Inert:    func(c config.Config) bool { return !c.Wallpaper.CycleEnabled || c.Wallpaper.CycleMode != "interval" },
			Describe: "How often the wallpaper changes, such as 30m or 2h. At least 1m.",
			Example:  "30m",
			Get:      func(c config.Config) string { return ConciseDuration(c.Wallpaper.CycleInterval) },
			Set: write(func(c *config.Config, v string) error {
				d, err := time.ParseDuration(strings.TrimSpace(v))
				if err != nil || d < time.Minute {
					return fmt.Errorf("settings: wallpaper.cycle-interval: %q is not a duration of at least 1m", v)
				}
				c.Wallpaper.CycleInterval = d
				return nil
			}),
		},
		{
			Path: "wallpaper.cycle-time", Label: "Daily time", Section: "Wallpaper", Group: "Automatic cycling", Kind: KindString,
			Inert:    func(c config.Config) bool { return !c.Wallpaper.CycleEnabled || c.Wallpaper.CycleMode != "time" },
			Describe: "Time of day to change the wallpaper, such as 08:30.",
			Example:  "08:30",
			Get:      func(c config.Config) string { return c.Wallpaper.CycleTime },
			Set: write(func(c *config.Config, v string) error {
				value := strings.TrimSpace(v)
				parsed, err := time.Parse("15:04", value)
				if err != nil || parsed.Format("15:04") != value {
					return fmt.Errorf("settings: wallpaper.cycle-time: %q is not a local time in HH:MM form", v)
				}
				c.Wallpaper.CycleTime = value
				return nil
			}),
		},
		{
			Path: "wallpaper.pause-covered", Label: "When covered", Section: "Wallpaper", Group: "When covered or idle", Kind: KindBool,
			Describe: "Pause the wallpaper while a window covers this screen.",
			Get:      getBool(func(c config.Config) bool { return c.Wallpaper.PauseCovered }),
			Set:      setBool("wallpaper.pause-covered", func(c *config.Config, b bool) { c.Wallpaper.PauseCovered = b }),
		},
		{
			Path: "wallpaper.pause-locked", Label: "While locked", Section: "Wallpaper", Group: "When covered or idle", Kind: KindBool,
			Describe: "Pause the wallpaper while the session is locked.",
			Get:      getBool(func(c config.Config) bool { return c.Wallpaper.PauseLocked }),
			Set:      setBool("wallpaper.pause-locked", func(c *config.Config, b bool) { c.Wallpaper.PauseLocked = b }),
		},
		{
			Path: "wallpaper.on-battery", Label: "On battery", Section: "Wallpaper", Group: "When covered or idle", Kind: KindEnum,
			Describe: "What to do with video wallpapers when running on battery.",
			Options:  wallpaperOnBattery,
			Get:      func(c config.Config) string { return c.Wallpaper.OnBattery },
			Set:      setEnum("wallpaper.on-battery", wallpaperOnBattery, func(c *config.Config, v string) { c.Wallpaper.OnBattery = v }),
		},
		{
			Path: "wallpaper.low-battery-pause", Label: "Low battery pause", Section: "Wallpaper", Group: "When covered or idle", Kind: KindEnum,
			Describe: "Pause video wallpapers below this battery charge.",
			Options:  wallpaperLowBattery,
			Get: func(c config.Config) string {
				if c.Wallpaper.LowBatteryPause == 0 {
					return "off"
				}
				return strconv.Itoa(c.Wallpaper.LowBatteryPause)
			},
			Set: setEnum("wallpaper.low-battery-pause", wallpaperLowBattery, func(c *config.Config, v string) { n, _ := strconv.Atoi(v); c.Wallpaper.LowBatteryPause = n }),
		},

		{
			Path: "terminal-art.blur", Label: "Blur strength", Section: "Terminal Art", Group: "Effects",
			Describe: "Softens the wallpaper. 0 is off. Applies when you next select an effect.",
			Kind:     KindInt, Present: PresentSlider, Min: 0, Max: 64,
			Get: getInt(func(c config.Config) int { return c.TerminalArt.Blur }),
			Set: setInt("terminal-art.blur", 0, 64, func(c *config.Config, n int) { c.TerminalArt.Blur = n }),
		},
		{
			Path: "terminal-art.palette", Label: "Default palette", Section: "Terminal Art", Group: "Effects",
			Describe: "The sysc-Go palette Terminal Art starts on.",
			Example:  "nord",
			Kind:     KindString,
			Get:      func(c config.Config) string { return c.TerminalArt.Palette },
			Set: write(func(c *config.Config, v string) error {
				if !config.ValidPaletteName(v) {
					return fmt.Errorf("settings: terminal-art.palette: %q is not a palette name", v)
				}
				c.TerminalArt.Palette = v
				return nil
			}),
		},
	}}
	r.addWidgetEntries(cfg)
	r.addTemplateEntries()
	r.addTrayEntries(cfg)
	r.addOutputEntries(cfg, o.outputs)
	if len(slugs) > 0 {
		r.insertAfter("appearance.palette", Entry{
			Path: "appearance.custom", Label: "Custom palette", Section: "Appearance", Group: "Colours & mode",
			Describe: "A palette you saved on the Palettes page. Choosing one also sets the source to custom.",
			Kind:     KindEnum, Present: PresentMenu,
			Options: slugs, OptionLabels: names,
			Get: func(c config.Config) string {
				if c.ThemeGen.Source == "custom" {
					return c.ThemeGen.Seed
				}
				return ""
			},
			Set: setEnum("appearance.custom", slugs, func(c *config.Config, v string) {
				c.ThemeGen.Source = "custom"
				c.ThemeGen.Seed = v
			}),
		})
	}
	if o.hideBattery {
		r.entries = slices.DeleteFunc(r.entries, func(e Entry) bool {
			return e.Path == "wallpaper.on-battery" || e.Path == "wallpaper.low-battery-pause"
		})
	}
	r.resolveDefaults()
	r.nameOptions()
	return r
}

// insertAfter places e right after the entry at path, or appends it.
// nameOptions gives every fixed choice a readable name where its entry did not
// supply one, so a picker shows "Bottom centre" and never bottom-center.
func (r *Registry) nameOptions() {
	for i := range r.entries {
		e := &r.entries[i]
		if e.Kind != KindEnum || len(e.OptionLabels) > 0 || e.Present == PresentSwatch {
			continue
		}
		for _, option := range e.Options {
			e.OptionLabels = append(e.OptionLabels, OptionLabel(option))
		}
	}
}

// OptionLabel turns a stored value into a label: "auto-pause" reads
// "Auto pause".
func OptionLabel(option string) string {
	s := strings.NewReplacer("-", " ", "_", " ", "center", "centre").Replace(option)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (r *Registry) insertAfter(path string, e Entry) {
	for i := range r.entries {
		if r.entries[i].Path == path {
			r.entries = slices.Insert(r.entries, i+1, e)
			return
		}
	}
	r.entries = append(r.entries, e)
}

// presetAxisPaths names the entries that write a theme.Composition axis.
//
// They are called out because config.Write treats them differently from every
// other setting: themeDiff bases each one against the selected preset, while
// barDiff, panelsDiff, accessibilityDiff and wallpaperDiff base against
// Default(). Reset follows the writer, so an axis missing from this set would
// reset to a value the writer then records as a deviation.
func presetAxisPaths() []string {
	return []string{
		"appearance.density", "appearance.font-family", "appearance.mono-font-family",
		"appearance.font-scale", "appearance.font-weight", "appearance.radius",
		"appearance.motion", "appearance.motion-speed", "appearance.bar-opacity",
		"appearance.panel-opacity", "appearance.overlay-opacity", "appearance.blur-behind",
		"appearance.blur-radius", "appearance.glass", "appearance.glass-intensity",
		"appearance.elevation", "appearance.frame-cap",
	}
}

// resolveDefaults gives every entry the rule that resolves its default. Both
// rules read through the entry's own Get against a configuration standing in
// for "untouched", so a setting still declares its field exactly once.
func (r *Registry) resolveDefaults() {
	axis := make(map[string]bool, len(presetAxisPaths()))
	for _, path := range presetAxisPaths() {
		axis[path] = true
	}
	for i := range r.entries {
		e := &r.entries[i]
		if e.Default != nil || e.Get == nil {
			continue
		}
		get := e.Get
		if axis[e.Path] {
			e.Default = func(c config.Config) string { return get(presetBaseline(c)) }
			continue
		}
		e.Default = func(config.Config) string { return get(config.Default()) }
	}
}

// presetBaseline is the configuration an axis would hold had the user never
// touched it: the selected preset's composition, falling back to the standard
// one for a preset the theme package does not know, which is what themeDiff
// does when it decides whether to record an axis at all.
func presetBaseline(c config.Config) config.Config {
	base := config.Default()
	base.Theme.Preset = c.Theme.Preset
	comp, ok := theme.PresetComposition(c.Theme.Preset)
	if !ok {
		comp, _ = theme.PresetComposition(theme.PresetStandard)
	}
	base.Theme.Composition = comp
	return base
}

// Cluster is one captioned run of the rail (design D5).
type Cluster struct {
	Name     string
	Sections []string
}

// SectionClusters is the rail, in order. SectionNames flattens it, so the two
// cannot disagree.
func SectionClusters() []Cluster {
	return []Cluster{
		// Captions name the group, never one of its items (owner decision,
		// 2026-10-01): "Bar" over Bar and "Panels" over Panels read as
		// duplicates, and Plugins is not a panel.
		{"Look", []string{"Appearance", "Palettes", "Templates", "Wallpaper", "Terminal Art", "Screensaver", "Night Light"}},
		{"Shell", []string{"Bar", "Widgets", "Tray", "Applications"}},
		{"Surfaces", []string{"Panels", "Monitor", "Weather"}},
		{"Extensions", []string{"Plugins"}},
		{"System", []string{"Display Settings", "Network", "Session", "Lock Screen", "Shortcuts", "Accessibility", "Sounds"}},
	}
}

// SectionNames is the information architecture in rail order. The pane walks
// it, so a section absent here is a section the user cannot reach however many
// entries name it.
func SectionNames() []string {
	var out []string
	for _, c := range SectionClusters() {
		out = append(out, c.Sections...)
	}
	return out
}

// SectionPages is a section's tabs, in order; nil for a section with one page.
// Bar's Layout page carries no entries (the lane editor is the page), so pages
// are a fixed list rather than derived from entries.
func SectionPages(section string) []string {
	switch section {
	case "Bar":
		return []string{"Appearance", "Layout", "Displays"}
	}
	return nil
}

// The closed vocabularies the enum entries offer. Each is named once because
// an entry's Options and its setter's membership check must not drift apart:
// a value the surface offers and the setter rejects is unreachable, and one
// the setter accepts and the surface hides is undiscoverable.
var (
	barEdges     = []string{"top", "bottom", "left", "right"}
	themeSources = []string{"wallpaper", "hex", "stock", "palette"}
	themeModes   = []string{"dark", "light"}
	presetNames  = []string{
		string(theme.PresetStandard), string(theme.PresetCompact), string(theme.PresetExpressive),
	}
	densityNames = []string{
		string(theme.DensityMini), string(theme.DensityCompact), string(theme.DensityDefault),
		string(theme.DensityComfortable), string(theme.DensitySpacious),
	}
	motionNames     = []string{string(theme.MotionStandard), string(theme.MotionExpressive)}
	glassNames      = theme.GlassMaterialNames()
	repaintCapNames = []string{
		string(theme.RepaintDisplay), string(theme.Repaint60), string(theme.Repaint90), string(theme.Repaint120),
	}
	elevationNames = []string{
		string(theme.ElevationNone), string(theme.ElevationSubtle), string(theme.ElevationStandard),
	}
	// The Material schemes matugen generates.
	schemeOptions = []string{
		"scheme-tonal-spot", "scheme-content", "scheme-expressive", "scheme-fidelity", "scheme-fruit-salad",
		"scheme-monochrome", "scheme-neutral", "scheme-rainbow", "scheme-vibrant",
	}
	schemeLabels = []string{
		"Tonal spot (standard)", "Content", "Expressive", "Fidelity", "Fruit salad",
		"Monochrome", "Neutral", "Rainbow", "Vibrant",
	}
	weatherIntervals      = []string{"15m", "30m", "1h", "2h", "3h", "6h"}
	weatherIntervalLabels = []string{"15 minutes", "30 minutes", "1 hour", "2 hours", "3 hours", "6 hours"}
	weatherUnits          = []string{"celsius", "fahrenheit"}
	wallpaperScales       = []string{"fill", "stretch", "original", "panscan"}
	wallpaperFPS          = []string{"30", "60", "100"}
	wallpaperHidden       = []string{"none", "auto-pause", "auto-stop"}
	wallpaperCycleModes   = []string{"interval", "time"}
	wallpaperOnBattery    = []string{"keep", "pause", "limit-10"}
	wallpaperLowBattery   = []string{"off", "10", "15", "20", "25", "30"}
	osdPositions          = []string{
		"top-left", "top-center", "top-right",
		"center-left", "center", "center-right",
		"bottom-left", "bottom-center", "bottom-right",
	}
)

const (
	// These mirror rules the loader owns and does not export. A copy that
	// drifts writes a file the shell then refuses to load, which is why
	// TestSettingsWriteBackThroughTheLoader round-trips every one of them.
	maxPlaceLabelBytes     = 80
	defaultWeatherUnit     = "celsius"
	defaultWeatherInterval = 15 * time.Minute
	// maxFadeSeconds is this package's own ceiling. The loader refuses only a
	// negative fade, but an unbounded field on a slider has no travel and a
	// minute-long cross-fade is not a setting anyone wants by accident.
	maxFadeSeconds = 10
)

// validHex asks the loader's own rule rather than restating it. A setter that
// writes a colour and the field that marks one valid as it is typed must agree
// with what config.Load will accept, or a value marks itself good and is then
// refused by the very write it was typed for.
func validHex(v string) bool { return config.ValidColor(v) }

// seedFor keeps the seed readable by the source about to read it.
//
// The loader validates the seed through the source, so changing one without
// the other wrote a file the shell then refused to load. That is why a stock
// theme could not be chosen from settings at all: the picker was not missing,
// the choice it made was unloadable.
func seedFor(source, seed string, custom []string) string {
	switch source {
	case "custom":
		if slices.Contains(custom, seed) {
			return seed
		}
		if len(custom) > 0 {
			return custom[0]
		}
	case "stock":
		if _, ok := theme.StockSeed(seed); ok {
			return seed
		}
		if names := theme.StockNames(); len(names) > 0 {
			return names[0]
		}
	case "hex":
		if validHex(seed) {
			return seed
		}
		// A stock name stands for a hex, so coming from a stock theme keeps
		// the colour the user was already looking at.
		if hex, ok := theme.StockSeed(seed); ok {
			return hex
		}
		if names := theme.StockNames(); len(names) > 0 {
			if hex, ok := theme.StockSeed(names[0]); ok {
				return hex
			}
		}
	case "palette":
		if slices.Contains(theme.PaletteNames(), seed) {
			return seed
		}
		if names := theme.PaletteNames(); len(names) > 0 {
			return names[0]
		}
	case "wallpaper":
		// The seed is an image path here, which configuration does not
		// validate, and an empty one means the wallpaper in use. A leftover
		// stock name, palette name or colour would be read as a filename.
		if _, ok := theme.StockSeed(seed); ok {
			return ""
		}
		if slices.Contains(theme.PaletteNames(), seed) || slices.Contains(custom, seed) || validHex(seed) {
			return ""
		}
	}
	return seed
}

// seedEntry is built from the supplied configuration because what the seed
// means follows the source: under "stock" it names one of a closed set of
// bundled themes, so it is a picker rather than a free-text field.
func seedEntry(cfg config.Config, custom, names []string) Entry {
	e := Entry{
		Path: "appearance.seed", Label: "Source value", Section: "Appearance", Group: "Colours & mode",
		Describe: "The picture, colour, stock theme or palette name to use, depending on the source above.",
		Kind:     KindString,
		Get:      func(c config.Config) string { return c.ThemeGen.Seed },
		Set:      setString(func(c *config.Config, v string) { c.ThemeGen.Seed = v }),
	}
	if cfg.ThemeGen.Source == "hex" {
		e.Kind = KindHex
		e.Set = write(func(c *config.Config, v string) error {
			if !validHex(strings.TrimSpace(v)) {
				return fmt.Errorf("settings: appearance.seed: %q is not #RRGGBB or #RRGGBBAA", v)
			}
			c.ThemeGen.Seed = strings.TrimSpace(v)
			return nil
		})
		return e
	}
	if cfg.ThemeGen.Source == "stock" {
		names := theme.StockNames()
		e.Kind = KindEnum
		e.Options = names
		e.Set = setEnum("appearance.seed", names, func(c *config.Config, v string) { c.ThemeGen.Seed = v })
	}
	if cfg.ThemeGen.Source == "custom" {
		if len(custom) > 0 {
			// Saved palettes are user-named: a menu, labelled with the
			// names, storing the slugs (P5, R13).
			e.Kind, e.Present = KindEnum, PresentMenu
			e.Options, e.OptionLabels = custom, names
			e.Set = setEnum("appearance.seed", custom, func(c *config.Config, v string) { c.ThemeGen.Seed = v })
		} else {
			// Nothing saved (every palette was deleted): a free field that
			// still refuses anything that is not an id, so the config stays loadable.
			e.Set = write(func(c *config.Config, v string) error {
				if !theme.ValidSlug(strings.TrimSpace(v)) {
					return fmt.Errorf("settings: appearance.seed: %q is not a saved palette id", v)
				}
				c.ThemeGen.Seed = strings.TrimSpace(v)
				return nil
			})
		}
	}
	return e
}

// templateLabels are the applications as they name themselves.
var templateLabels = map[string]string{
	"alacritty": "Alacritty", "foot": "foot", "ghostty": "Ghostty", "kitty": "kitty", "wezterm": "WezTerm", "niri": "niri",
	"gtk3": "GTK 3", "gtk4": "GTK 4", "qt": "Qt", "kcolorscheme": "KDE colour scheme", "helix": "Helix",
	"btop": "btop", "cava": "CAVA", "starship": "Starship",
}

// clockFormats are the offered layouts. Each is shown as a sample of itself.
var clockFormats = []string{
	"15:04", "15:04:05", "3:04 PM", "3:04:05 PM", "Mon 2 Jan", "Monday 2 January", "2 January 2006", "2006-01-02",
	"Mon 2 Jan 15:04", "Mon 2 Jan 3:04 PM",
}

// clockSample is a moment whose every part tells its place in a format.
var clockSample = time.Date(2026, time.October, 9, 14, 30, 45, 0, time.UTC)

func (r *Registry) addTemplateEntries() {
	for _, name := range []string{
		"alacritty", "foot", "ghostty", "kitty", "wezterm", "niri",
		"gtk3", "gtk4", "qt", "kcolorscheme", "helix",
		"btop", "cava", "starship",
	} {
		// GH #7: only complete templates get a toggle; a stub would brick the
		// application's config one click away.
		if !theming.Complete(name) {
			continue
		}
		label := templateLabels[name]
		r.entries = append(r.entries, Entry{
			Path: "theme.templates." + name, Label: label, Section: "Templates", Group: "Applications", Kind: KindBool,
			Describe: "Write this application's colours when the theme changes.",
			Get:      getBool(func(c config.Config) bool { return c.TemplateEnabled(name) }),
			Set: setBool("theme.templates."+name, func(c *config.Config, b bool) {
				if c.Templates == nil {
					c.Templates = map[string]bool{}
				}
				c.Templates[name] = b
			}),
		})
	}
	r.entries = append(r.entries, Entry{
		Path: "theme.terminal-opacity", Present: PresentSlider, Unit: "%",
		Label: "Terminal opacity", Section: "Templates", Group: "Terminals",
		Describe: "Background opacity written into kitty, ghostty, alacritty, foot and wezterm when their template is on. Open windows update, except foot and kitty windows started before the first change, which take it when reopened. 100 leaves each terminal's own setting alone.",
		Kind:     KindInt,
		Min:      config.TerminalOpacityMin, Max: config.TerminalOpacityMax,
		Get: getInt(func(c config.Config) int { return c.TerminalOpacity }),
		Set: setInt("theme.terminal-opacity", config.TerminalOpacityMin, config.TerminalOpacityMax,
			func(c *config.Config, n int) { c.TerminalOpacity = n }),
	})
}

// ConciseDuration prints a duration the way it is typed: 15m, 1h30m, 90s.
// time.Duration.String spells out zero units (15m0s, 1h0m0s), which the
// field's own description does not.
func ConciseDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// addWidgetEntries gives every option-bearing widget on the bar its own rows,
// addressed by position rather than by widget id.
//
// The entries used to be one per type, reading the first widget of that type
// and writing through eachItem to all of them, so two clocks could not take
// different formats from any interface (D4). An entry now names one item, and
// writing through it mints that item's instance id, because an option change
// is one of the three things D3 counts as addressing a widget.
func (r *Registry) addWidgetEntries(cfg config.Config) {
	refs := config.BarItemRefs(cfg.Bar)
	count := map[string]int{}
	for _, ref := range refs {
		if it := cfg.Bar.ItemAt(ref); it != nil {
			count[WidgetName(*it, nil)]++
		}
	}
	for _, ref := range refs {
		it := cfg.Bar.ItemAt(ref)
		if it == nil {
			continue
		}
		entries := widgetEntries(cfg, ref, *it)
		// The only widget of its type needs no position to tell it apart.
		if name := WidgetName(*it, nil); count[name] == 1 {
			for i := range entries {
				entries[i].Group = name
			}
		}
		r.entries = append(r.entries, entries...)
	}
}

// nightLightScheduled is night light changing between day and night.
func nightLightScheduled(c config.Config) bool {
	return c.NightLight.Mode == config.NightLightModeSunset || c.NightLight.Mode == config.NightLightModeCustom
}

// widgetEntryGroup names the rows of one widget in the pane. Two widgets of a
// type have to be told apart, so the group carries the lane the widget sits in
// and, once it has one, its instance id.
func widgetEntryGroup(ref config.ItemRef, it config.Item) string {
	name := WidgetName(it, nil)
	if it.Instance != "" {
		return name + " (" + it.Instance + ")"
	}
	where := strings.Replace(ref.Lane, "center", "centre", 1) + " " + strconv.Itoa(ref.Path.Index+1)
	// A widget inside a group shares the group's position; without the
	// member, two grouped clocks merged into one card of identical rows.
	if ref.Path.Member >= 0 {
		where += ", item " + strconv.Itoa(ref.Path.Member+1)
	}
	return name + " (" + where + ")"
}

// widgetEntryPath addresses the item rather than the widget type, so two
// clocks produce two distinct paths.
func widgetEntryPath(ref config.ItemRef, option string) string {
	path := "widgets." + ref.Lane + "." + strconv.Itoa(ref.Path.Index)
	if ref.Path.Member >= 0 {
		path += "." + strconv.Itoa(ref.Path.Member)
	}
	return path + "." + option
}

// writeItem resolves the reference against the configuration being written,
// mints the item's id, and hands it to the assignment. A reference that no
// longer resolves is an error rather than a silent no-op: the item was removed
// underneath an open pane, and pretending the write happened would leave the
// surface showing a value nothing holds.
func writeItem(ref config.ItemRef, assign func(*config.Item) error) Setter {
	return write(func(c *config.Config, _ string) error {
		it := c.Bar.ItemAt(ref)
		if it == nil {
			return fmt.Errorf("settings: %s no longer names a widget", ref.Lane)
		}
		config.NewMinter(*c).Ensure(it)
		return assign(it)
	})
}

// WidgetEntriesFor synthesises the option rows for one specific item at
// runtime. It is the seam sub-project A was built for: entries carry their own
// typed accessors, so a setting can be constructed over an arbitrary
// config.Item, which the retired Get/Set switch pair could never express --
// a switch can only name a setting by a path known at compile time.
func WidgetEntriesFor(cfg config.Config, ref config.ItemRef, it config.Item) []Entry {
	return widgetEntries(cfg, ref, it)
}

func widgetEntries(cfg config.Config, ref config.ItemRef, it config.Item) []Entry {
	group := widgetEntryGroup(ref, it)
	read := func(get func(config.Item) string) Getter {
		return func(c config.Config) string {
			if cur := c.Bar.ItemAt(ref); cur != nil {
				return get(*cur)
			}
			return ""
		}
	}
	entries := make([]Entry, 0, 2)
	if it.ID != "workspace" && it.ID != "group" && it.ID != "plugin" {
		entries = append(entries, widgetScrollEntry(ref, it, group, read))
	}
	switch it.ID {
	case "clock":
		// The file may hold any layout; one the list lacks stays offered.
		formats := slices.Clone(clockFormats)
		if it.Format != "" && !slices.Contains(formats, it.Format) {
			formats = append(formats, it.Format)
		}
		samples := make([]string, len(formats))
		for i, format := range formats {
			samples[i] = clockSample.Format(format)
		}
		return append(entries, Entry{
			Path: widgetEntryPath(ref, "format"), Label: "Format",
			Section: "Widgets", Group: group,
			Describe: "How the time or date is written, shown with a sample.",
			Kind:     KindEnum, Present: PresentMenu,
			Options: formats, OptionLabels: samples, Legacy: []string{""},
			Get: read(func(i config.Item) string { return i.Format }),
			Set: func(c *config.Config, v string) error {
				return writeItem(ref, func(i *config.Item) error {
					i.Format = v
					return nil
				})(c, v)
			},
		})
	case "window-title":
		return append(entries, Entry{
			Path: widgetEntryPath(ref, "max-width"), Label: "Maximum width",
			Section: "Widgets", Group: group,
			Describe: "Longest title in logical pixels before it is shortened.",
			Kind:     KindInt, Min: 40, Max: 800,
			Get: read(func(i config.Item) string { return strconv.Itoa(i.MaxWidth) }),
			Set: func(c *config.Config, v string) error {
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil {
					return fmt.Errorf("settings: %s: %q is not a number", widgetEntryPath(ref, "max-width"), v)
				}
				if n < 40 || n > 800 {
					return fmt.Errorf("settings: %s: %d is outside 40 through 800",
						widgetEntryPath(ref, "max-width"), n)
				}
				return writeItem(ref, func(i *config.Item) error {
					i.MaxWidth = n
					return nil
				})(c, v)
			},
		})
	}
	return entries
}

func widgetScrollEntry(ref config.ItemRef, it config.Item, group string, read func(func(config.Item) string) Getter) Entry {
	path := widgetEntryPath(ref, "scroll")
	options := []string{
		string(config.ScrollActionNone),
		string(config.ScrollActionVolume),
		string(config.ScrollActionBrightness),
	}
	defaultValue := string((config.Item{ID: it.ID}).EffectiveScrollAction())
	return Entry{
		Path: path, Label: "Scroll action", Section: "Widgets", Group: group,
		Describe: "Action to perform when the wheel is over this widget.",
		Kind:     KindEnum, Options: options, OptionLabels: []string{"Disabled", "Volume", "Brightness"},
		Get:     read(func(i config.Item) string { return string(i.EffectiveScrollAction()) }),
		Default: func(config.Config) string { return defaultValue },
		Set: func(c *config.Config, value string) error {
			for _, option := range options {
				if value == option {
					return writeItem(ref, func(i *config.Item) error {
						i.Scroll = config.BarScrollAction(value)
						return nil
					})(c, value)
				}
			}
			return fmt.Errorf("settings: %s: %q is not a valid option", path, value)
		},
	}
}

// write adapts a field assignment into a Setter. Every setter carries the same
// two obligations — refuse a nil configuration, and rebase the derived bar
// against the theme it had on entry — and they live here rather than in each
// entry so a new entry cannot forget either.
func write(assign func(*config.Config, string) error) Setter {
	return func(c *config.Config, v string) error {
		if c == nil {
			return fmt.Errorf("settings: nil config")
		}
		from, fromBar := c.Theme, c.Bar
		if err := assign(c, v); err != nil {
			return err
		}
		config.RebaseDerivedBar(c, from, fromBar)
		return nil
	}
}

// monitorRoleEntry is one monitor colour: a menu over the theme's role
// names, so the panel follows the palette rather than a fixed hex value.
func monitorRoleEntry(path, label, describe string, field func(*config.Config) *string) Entry {
	roles := theme.ColorRoleNames()
	return Entry{
		Path: path, Label: label, Describe: describe, Section: "Monitor", Group: "Colours",
		Kind: KindEnum, Options: roles, Present: PresentSwatch,
		Get: func(c config.Config) string { return *field(&c) },
		Set: setEnum(path, roles, func(c *config.Config, v string) { *field(c) = v }),
	}
}

func getBool(read func(config.Config) bool) Getter {
	return func(c config.Config) string { return strconv.FormatBool(read(c)) }
}

func getInt(read func(config.Config) int) Getter {
	return func(c config.Config) string { return strconv.Itoa(read(c)) }
}

func setBool(path string, assign func(*config.Config, bool)) Setter {
	return write(func(c *config.Config, v string) error {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("settings: %s: %q is not a boolean", path, v)
		}
		assign(c, b)
		return nil
	})
}

func setInt(path string, min, max int, assign func(*config.Config, int)) Setter {
	return write(func(c *config.Config, v string) error {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("settings: %s: %q is not an integer", path, v)
		}
		if (min != 0 || max != 0) && (n < min || n > max) {
			return fmt.Errorf("settings: %s: %d is outside %d..%d", path, n, min, max)
		}
		assign(c, n)
		return nil
	})
}

func setEnum(path string, options []string, assign func(*config.Config, string)) Setter {
	return write(func(c *config.Config, v string) error {
		for _, o := range options {
			if o == v {
				assign(c, v)
				return nil
			}
		}
		return fmt.Errorf("settings: %s: %q is not a valid option", path, v)
	})
}

func setNightLight(path string, update func(*config.NightLight, string) error) Setter {
	return write(func(c *config.Config, value string) error {
		candidate := c.NightLight
		if err := update(&candidate, value); err != nil {
			return fmt.Errorf("settings: %s: %w", path, err)
		}
		if err := config.ValidateNightLight(candidate); err != nil {
			return err
		}
		c.NightLight = candidate
		return nil
	})
}

func setString(assign func(*config.Config, string)) Setter {
	return write(func(c *config.Config, v string) error {
		assign(c, v)
		return nil
	})
}

func (r *Registry) Register(entries ...Entry) {
	r.entries = append(r.entries, entries...)
}

// Lookup returns the entry registered under path. A caller that changes a
// setting from outside the surface (an IPC verb, a plugin) still goes through
// the entry's own Setter, so validation lives in exactly one place.
func (r *Registry) Lookup(path string) (Entry, bool) {
	for _, e := range r.entries {
		if e.Path == path {
			return e, true
		}
	}
	return Entry{}, false
}

func (r *Registry) Section(name string) []Entry {
	var out []Entry
	for _, e := range r.entries {
		if e.Section == name {
			out = append(out, e)
		}
	}
	return out
}

// PageEntries is one page of a section, in registry order.
func (r *Registry) PageEntries(section, page string) []Entry {
	var out []Entry
	for _, e := range r.Section(section) {
		if e.Page == page {
			out = append(out, e)
		}
	}
	return out
}

// All is every entry, in registry order.
func (r *Registry) All() []Entry { return append([]Entry(nil), r.entries...) }

func (r *Registry) ByPath(path string) *Entry {
	for i := range r.entries {
		if r.entries[i].Path == path {
			return &r.entries[i]
		}
	}
	return nil
}

// MatchWords reports whether every lower-case word appears in some text.
func MatchWords(words []string, texts ...string) bool {
	all := strings.ToLower(strings.Join(texts, "\n"))
	for _, word := range words {
		if !strings.Contains(all, word) {
			return false
		}
	}
	return true
}

func (r *Registry) Search(q string) []Entry {
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return nil
	}
	var out []Entry
	for _, e := range r.entries {
		// The description is searched too. The word a user knows is often in
		// the explanation rather than in the label, so matching labels alone
		// hides the setting that would have answered them. The path is
		// searched as well: in a localized registry it is the one English
		// string every row still carries. Every word has to be somewhere in
		// the entry, so "dark mode" finds "Colour mode: light or dark".
		if MatchWords(words, e.Label, e.Describe, e.Path) {
			out = append(out, e)
		}
	}
	return out
}

// addTrayEntries renders one group per tray token the configuration already
// names, carrying the two toggles D9 ships. The tokens are not a free-form
// list editor: each is keyed by an item the tray host enumerates, and a token
// whose item is absent is kept and shown rather than quietly dropped.
func (r *Registry) addTrayEntries(cfg config.Config) {
	r.entries = append(r.entries, Entry{
		Path: "tray.show-passive", Label: "Show passive items", Section: "Tray", Group: "Visibility",
		Describe: "Include passive tray items in the bar and drawer.", Kind: KindBool,
		Get: getBool(func(c config.Config) bool { return c.Tray.ShowPassive }),
		Set: setBool("tray.show-passive", func(c *config.Config, b bool) { c.Tray.ShowPassive = b }),
	})
	for _, token := range unionOf(cfg.Tray.Hidden, cfg.Tray.Pinned, cfg.Tray.Order) {
		r.entries = append(r.entries,
			Entry{
				Path: "tray." + token + ".hidden", Label: "Hidden", Section: "Tray", Group: token,
				GroupLiteral: true,
				Describe:     "Keep this item out of the tray.", Kind: KindBool,
				Get: getBool(func(c config.Config) bool { return slices.Contains(c.Tray.Hidden, token) }),
				Set: setBool("tray."+token+".hidden", func(c *config.Config, b bool) {
					c.Tray.Hidden = toggleToken(c.Tray.Hidden, token, b)
				}),
			},
			Entry{
				Path: "tray." + token + ".pinned", Label: "Pinned", Section: "Tray", Group: token,
				GroupLiteral: true,
				Describe:     "Hold this item in the bar rather than the drawer.", Kind: KindBool,
				Get: getBool(func(c config.Config) bool { return slices.Contains(c.Tray.Pinned, token) }),
				Set: setBool("tray."+token+".pinned", func(c *config.Config, b bool) {
					c.Tray.Pinned = toggleToken(c.Tray.Pinned, token, b)
				}),
			},
		)
	}
}

// addOutputEntries reuses the shared controls and validation for each output.
// Discovery adds rows, never persistent configuration.
func (r *Registry) addOutputEntries(cfg config.Config, connectors []string) {
	for _, out := range cfg.Outputs {
		connectors = append(connectors, out.Connector)
	}
	for _, conn := range unionOf(connectors) {
		for _, field := range []struct{ path, key string }{
			{"enabled", "enabled"}, {"edge", "edge"}, {"height", "height"},
			{"gap", "gap"}, {"font-size", "font.size"},
		} {
			base := *r.ByPath("bar." + field.path)
			e := base
			e.Path, e.Group, e.Page = "outputs."+conn+"."+field.path, conn, "Displays"
			e.GroupLiteral = true
			if field.key == "enabled" {
				e.Label, e.Describe = "Show bar", "Draw the bar on this display."
			}
			e.Get = func(c config.Config) string {
				c.Bar = c.ForConnector(conn)
				return base.Get(c)
			}
			e.Default = func(c config.Config) string { return base.Get(c) }
			e.Inherited = func(c config.Config) bool { return !c.OutputBarOverridden(conn, field.key) }
			e.Set = func(c *config.Config, value string) error {
				candidate := c.Clone()
				candidate.Bar = c.ForConnector(conn)
				if err := base.Set(&candidate, value); err != nil {
					return err
				}
				return c.SetOutputBar(conn, field.key, candidate.Bar)
			}
			e.Reset = func(c *config.Config) error { c.ResetOutputBar(conn, field.key); return nil }
			r.entries = append(r.entries, e)
		}
	}
}

// unionOf is the deduplicated, ordered merge the discovered-item sections are
// keyed on. Order is alphabetical because the lists it reads are ordered by
// how the user happened to add things, and a row that moves under the cursor
// is worse than one in an arbitrary but stable place.
func unionOf(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, v := range list {
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// toggleToken adds or removes one token, preserving the order of the rest.
// The loader refuses a repeated token, so adding is conditional.
func toggleToken(list []string, token string, on bool) []string {
	if on {
		if slices.Contains(list, token) {
			return list
		}
		return append(append([]string(nil), list...), token)
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if v != token {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func getFloat(read func(config.Config) float64) Getter {
	return func(c config.Config) string { return strconv.FormatFloat(read(c), 'f', -1, 64) }
}

// getCoordinate is getFloat for one half of a place. Until a place is set by
// its coordinates there is none to show, and 0, 0 is a real place at sea.
func getCoordinate(read func(config.Config) float64) Getter {
	number := getFloat(read)
	return func(c config.Config) string {
		if c.Weather.City != "" || (c.Weather.Latitude == 0 && c.Weather.Longitude == 0) {
			return ""
		}
		return number(c)
	}
}

func setFloat(path string, min, max float64, assign func(*config.Config, float64)) Setter {
	return write(func(c *config.Config, v string) error {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("settings: %s: %q is not a number", path, v)
		}
		if f < min || f > max {
			return fmt.Errorf("settings: %s: %v is outside %v..%v", path, f, min, max)
		}
		assign(c, f)
		return nil
	})
}

func setDuration(path string, assign func(*config.Config, time.Duration)) Setter {
	return write(func(c *config.Config, v string) error {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("settings: %s: %q is not a duration such as 15m", path, v)
		}
		if d <= 0 {
			return fmt.Errorf("settings: %s: %v is not positive", path, d)
		}
		assign(c, d)
		return nil
	})
}

func setNonNegDuration(path string, assign func(*config.Config, time.Duration)) Setter {
	return write(func(c *config.Config, v string) error {
		v = strings.TrimSpace(v)
		if v == "" || v == "0" || v == "0s" {
			assign(c, 0)
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("settings: %s: %q is not a duration such as 15m", path, v)
		}
		if d < 0 {
			return fmt.Errorf("settings: %s: %v is negative", path, d)
		}
		assign(c, d)
		return nil
	})
}

// setFilledString refuses the empty string, for the fields the loader requires
// to carry something.
func setFilledString(path string, assign func(*config.Config, string)) Setter {
	return write(func(c *config.Config, v string) error {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("settings: %s: cannot be empty", path)
		}
		assign(c, v)
		return nil
	})
}

// setPlaceLabel mirrors the loader's rule for a free-text place name: bounded,
// and free of control characters so a stray newline cannot reach a surface.
func setPlaceLabel(path string, assign func(*config.Config, string)) Setter {
	return write(func(c *config.Config, v string) error {
		if len(v) > maxPlaceLabelBytes {
			return fmt.Errorf("settings: %s: is %d bytes, over the %d-byte limit", path, len(v), maxPlaceLabelBytes)
		}
		for _, r := range v {
			if unicode.IsControl(r) {
				return fmt.Errorf("settings: %s: carries a control character", path)
			}
		}
		assign(c, v)
		return nil
	})
}
