// Package config loads and validates the shell's JSON configuration.
//
// A candidate is validated in full before it can replace live state, and a
// failure names the exact field path. JSON comes from the standard library:
// both reference shells store JSON, so no parser dependency is needed.
package config

import (
	"maps"
	"net"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
)

// Item is one validated widget instance. Options live on the instance rather
// than the bar, so one bar can carry two clocks with different formats and two
// filesystem widgets watching different mounts.
type Item struct {
	ID string
	// Scroll is the bounded action performed when the wheel is over this item.
	// Empty follows the item's default, which keeps volume widgets scrollable.
	Scroll BarScrollAction
	// Format is the Go layout string for a clock. Empty on other items.
	Format string
	// Boundary is how often this clock's text can change, derived from Format
	// at load. Zero on other items.
	Boundary time.Duration
	// MaxWidth caps a window title in logical pixels. Zero on other items.
	MaxWidth int

	// Items are the members of a group item, rendered inside one shared
	// capsule. Empty on every other id, and a group may not nest.
	Items []Item

	// Display is "text", "meter" or "graph" on a metric item. Empty elsewhere.
	Display string
	// Interval is the sampling interval for a metric item. Zero elsewhere.
	Interval time.Duration
	// Path names the mount a filesystem item watches. Empty on other items.
	Path string
	// Device names the block device a block item watches.
	Device string
	// Interface names the network interface a network item watches.
	Interface string
	// Direction is "read"/"write" on block and "rx"/"tx" on network.
	Direction string
	// ShowCondition appends the condition word on a weather item.
	ShowCondition bool
	// Label is "percent", "time", "rate" or "none" on a battery item.
	Label string
	// WarnBelow is the percentage at or below which a discharging battery
	// warns. Zero on other items.
	WarnBelow int

	// Plugin, Entry and Instance address an external plugin widget on a
	// "plugin" item and are empty on every built-in one. Instance namespaces
	// this placement's settings, so two copies of one widget can differ.
	Plugin   string
	Entry    string
	Instance string
}

// BarScrollAction is the fixed set of actions a bar item may bind to its
// wheel. An empty value means the item's default action.
type BarScrollAction string

const (
	ScrollActionNone       BarScrollAction = "none"
	ScrollActionVolume     BarScrollAction = "volume"
	ScrollActionBrightness BarScrollAction = "brightness"
)

// EffectiveScrollAction resolves an omitted value without serializing an
// option for every item in the built-in bar.
func (i Item) EffectiveScrollAction() BarScrollAction {
	if i.Scroll != "" {
		return i.Scroll
	}
	if i.ID == "volume" {
		return ScrollActionVolume
	}
	if i.ID == "brightness" {
		return ScrollActionBrightness
	}
	return ScrollActionNone
}

// Plugins is the shell's record of external plugins: which are turned on and
// what the user has configured them with.
//
// Nothing here is checked against what is installed. Configuration cannot know
// that, and a plugin that is temporarily absent must not cost the user their
// settings or their bar layout, so an entry naming an uninstalled plugin is
// preserved and the host shows a placeholder in its place.
type Plugins struct {
	// Enabled lists the plugin ids the user has turned on.
	Enabled []string
	// Settings holds plugin-scoped values, keyed by plugin id.
	Settings map[string]map[string]any
	// Instances holds widget-instance-scoped values, keyed by the placement
	// instance id.
	Instances map[string]map[string]any
	// Sources lists the sources the user added, plus an entry named for the
	// built-in source when the user disabled it. EffectiveSources merges in
	// the built-in one.
	Sources []PluginSource
}

// PluginSource is one git repository the plugin store reads a catalog from.
type PluginSource struct {
	Name    string
	URL     string
	Enabled bool
}

// BuiltinPluginSource is the first-party catalog. It is always present: a
// configuration may disable it but not remove or repoint it.
var BuiltinPluginSource = PluginSource{Name: "sysc", URL: "https://github.com/Nomadcxx/sysc-plugins", Enabled: true}

// EffectiveSources is every source in order, the built-in one first.
func (p Plugins) EffectiveSources() []PluginSource {
	out := []PluginSource{BuiltinPluginSource}
	for _, s := range p.Sources {
		if s.Name == BuiltinPluginSource.Name {
			out[0].Enabled = s.Enabled
			continue
		}
		out = append(out, s)
	}
	return out
}

// Clone is a deep copy, so a candidate cannot alias live configuration.
func (p Plugins) Clone() Plugins { return p.clone() }

func (p Plugins) clone() Plugins {
	out := Plugins{}
	if p.Enabled != nil {
		out.Enabled = append([]string(nil), p.Enabled...)
	}
	out.Settings = cloneValues(p.Settings)
	out.Instances = cloneValues(p.Instances)
	if p.Sources != nil {
		out.Sources = append([]PluginSource(nil), p.Sources...)
	}
	return out
}

func cloneValues(in map[string]map[string]any) map[string]map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(in))
	for k, v := range in {
		var inner map[string]any
		if v != nil {
			inner = make(map[string]any, len(v))
			for ik, iv := range v {
				inner[ik] = clonePluginSettingValue(iv)
			}
		}
		out[k] = inner
	}
	return out
}

// clonePluginSettingValue copies JSON objects and arrays nested inside opaque
// plugin settings. Their leaf values are immutable JSON scalars.
func clonePluginSettingValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = clonePluginSettingValue(value)
		}
		return out
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = clonePluginSettingValue(value)
		}
		return out
	default:
		return value
	}
}

// Clone copies the bar's lanes, each group's members, and the reserve pointer,
// so a draft edit cannot reach the live bar through a shared backing array.
func (b Bar) Clone() Bar {
	out := b
	if b.Left != nil {
		out.Left = cloneLane(b.Left)
	}
	if b.Center != nil {
		out.Center = cloneLane(b.Center)
	}
	if b.Right != nil {
		out.Right = cloneLane(b.Right)
	}
	if b.Reserve != nil {
		reserve := *b.Reserve
		out.Reserve = &reserve
	}
	return out
}

// Clone is a deep copy of every mutable field. Settings panels hold a draft
// they may discard, so an alias into the live value would let a discarded
// draft leave changes behind. TestCloneCopiesEveryMutableField walks the
// struct and fails when a new slice, map, or pointer field is added here
// uncloned (gh #205).
func (c Config) Clone() Config {
	out := c
	out.Bar = c.Bar.Clone()
	out.Outputs = slices.Clone(c.Outputs)
	for i := range out.Outputs {
		out.Outputs[i].Bar = out.Outputs[i].Bar.Clone()
		out.Outputs[i].Set = maps.Clone(out.Outputs[i].Set)
	}
	out.Tray.Hidden = slices.Clone(c.Tray.Hidden)
	out.Tray.Pinned = slices.Clone(c.Tray.Pinned)
	out.Tray.Order = slices.Clone(c.Tray.Order)
	out.Media.Blacklist = slices.Clone(c.Media.Blacklist)
	out.Launcher.Actions = slices.Clone(c.Launcher.Actions)
	for i := range out.Launcher.Actions {
		out.Launcher.Actions[i].Argv = slices.Clone(out.Launcher.Actions[i].Argv)
	}
	out.Launcher.Providers = slices.Clone(c.Launcher.Providers)
	for i := range out.Launcher.Providers {
		out.Launcher.Providers[i].Command = slices.Clone(out.Launcher.Providers[i].Command)
		out.Launcher.Providers[i].OnSelect = slices.Clone(out.Launcher.Providers[i].OnSelect)
	}
	out.Applications.Favourites = slices.Clone(c.Applications.Favourites)
	out.Applications.Hidden = slices.Clone(c.Applications.Hidden)
	out.Templates = maps.Clone(c.Templates)
	out.Plugins = c.Plugins.Clone()
	return out
}

// Bar is the resolved policy for one bar.
type Bar struct {
	Enabled bool
	Edge    string
	Height  int
	Gap     int
	// Reserve overrides how much of the output the compositor keeps clear for
	// this bar. Nil follows the extent, which is what every bar did before the
	// field existed; a stated zero lets windows tile beneath the bar. The
	// pointer is what separates "unset" from "zero", and it is also what keeps
	// Write from emitting a reserve into a document that never asked for one.
	Reserve    *int
	Padding    int
	Spacing    int
	Radius     int
	FontFamily string
	FontSize   int
	Left       []Item
	Center     []Item
	Right      []Item

	// Style is how the bar's ground and pills are painted: one of BarStyles.
	// Shape is whether the bar meets the screen edge or floats off it: one of
	// BarShapes. Both are the bar's own identity, not theme axes.
	Style string
	Shape string
	// FrostOpacity is the frosted ground's opacity and PillOpacity the pills'
	// in the frosted and islands styles, both percentages.
	FrostOpacity int
	PillOpacity  int

	// Row is the density whose bar metrics (pill, padding, item slot, label
	// role) this policy uses when BarFor sized it for its output. It is
	// resolved, never read from or written to the file; empty means the
	// theme's own density.
	Row theme.Density
}

// Body is the drawn height of the bar: the surface extent less the gap that
// keeps the screen edge clickable.
func (b Bar) Body() int { return b.Height - 2*b.Gap }

// Extent is how far the bar reaches from the screen edge: where panels meet it
// and what the exclusive zone follows. A floating bar's gap lives inside the
// surface with a zero layer margin, so it carries one gap, not two; an
// attached bar sits on the screen edge and is its body.
//
// This is the one derivation. The platform reads it for the surface size and
// the shell reads it through Theme.Geometry; they computed it separately until
// Milestone 9, agreeing only because each encoded the same assumption.
func (b Bar) Extent() int {
	if b.Attached() {
		return b.Body()
	}
	return b.Gap + b.Body()
}

// SurfaceExtent is the layer surface's cross-axis size: the extent plus the
// overhang that holds an attached bar's end fillets.
func (b Bar) SurfaceExtent() int { return b.Extent() + b.Overhang() }

// Attached reports whether the bar meets the screen edge. Islands paints no
// ground to attach, so it lays out as floating whatever the shape says.
func (b Bar) Attached() bool { return b.Shape == "attached" && b.Style != "islands" }

// BodyIn places the painted body inside a surface of the given size. The gap
// meets the configured screen edge; an attached body's overhang is on the far
// side and carries its fillets.
func (b Bar) BodyIn(surfaceW, surfaceH int) (x, y, w, h int) {
	if b.Attached() {
		switch b.Edge {
		case "bottom":
			return 0, b.Overhang(), max(0, surfaceW), max(0, surfaceH-b.Overhang())
		case "left":
			return 0, 0, max(0, surfaceW-b.Overhang()), max(0, surfaceH)
		case "right":
			return b.Overhang(), 0, max(0, surfaceW-b.Overhang()), max(0, surfaceH)
		}
		return 0, 0, max(0, surfaceW), max(0, surfaceH-b.Overhang())
	}
	switch b.Edge {
	case "bottom":
		return b.Gap, 0, max(0, surfaceW-2*b.Gap), max(0, surfaceH-b.Gap)
	case "left":
		return b.Gap, b.Gap, max(0, surfaceW-b.Gap), max(0, surfaceH-2*b.Gap)
	case "right":
		return 0, b.Gap, max(0, surfaceW-b.Gap), max(0, surfaceH-2*b.Gap)
	}
	return b.Gap, b.Gap, max(0, surfaceW-2*b.Gap), max(0, surfaceH-b.Gap)
}

// ExclusiveZone is how much of the output the compositor keeps clear. It
// follows the extent unless the document states a reserve, which may be zero.
func (b Bar) ExclusiveZone() int {
	if b.Reserve == nil {
		return b.Extent()
	}
	return *b.Reserve
}

// Overhang is how far an attached bar's surface reaches past its body, to hold
// the concave fillets that curve its ends into the screen's sides. It is
// derived from the shape and never written.
func (b Bar) Overhang() int {
	if b.Attached() {
		return theme.FilletRadius
	}
	return 0
}

// BarStyles and BarShapes are the values bar.style and bar.shape accept, in
// the order the settings registry offers them.
var (
	BarStyles = []string{"frosted", "solid", "islands"}
	BarShapes = []string{"attached", "floating"}
)

// Theme is the composition the palette generator does not produce: the
// independent density, typography, shape, opacity, elevation, and motion axes,
// plus the preset that seeded them.
//
// The composition is embedded rather than nested so every existing
// cfg.Theme.Radius reader keeps working, and so the resolver and the settings
// registry read one type rather than a configuration-shaped copy of it.
type Theme struct {
	// Preset is the bundled composition this theme started from. It is not a
	// mode: every axis below stays independently overridable, and the sparse
	// writer records only the axes that deviate from it.
	Preset theme.Preset
	theme.Composition
}

// ThemeConfig selects how the Material 3 palette is seeded.
type ThemeConfig struct {
	Source string // wallpaper | hex | stock | palette | custom
	Seed   string // image path, #RRGGBB, stock name, palette name, or saved-palette id — follows Source
	Scheme string // matugen scheme-*, default scheme-tonal-spot
	Mode   string // dark | light
}

type Accessibility struct {
	ReducedMotion bool
	HighContrast  bool
}

type Session struct {
	Locker      string // external locker command; empty hides the lock action
	PolkitAgent string // auto stands down for an existing agent; on retries while one holds the session; off disables
	Language    string // UI language code ("es", "ja"...); empty follows the session locale
}

const (
	LauncherAppsPrefix    = "/apps"
	LauncherCalcPrefix    = "/calc"
	LauncherEmojiPrefix   = "/emo"
	LauncherWindowsPrefix = "/win"
	LauncherNotesPrefix   = "/nt"
	LauncherSessionPrefix = "/session"
	LauncherActionsPrefix = "/action"
)

// Launcher holds user-defined launcher providers and fixed actions, and how
// the launcher lays out application results: one of LauncherDisplays.
type Launcher struct {
	Providers []LauncherCommandProvider
	Actions   []LauncherAction
	Display   string
}

// LauncherDisplays are the values launcher.display accepts, in the order the
// Applications settings page offers them. List is the default.
const (
	LauncherDisplayList    = "list"
	LauncherDisplayCompact = "compact"
	LauncherDisplayGrid    = "grid"
)

var LauncherDisplays = []string{LauncherDisplayList, LauncherDisplayCompact, LauncherDisplayGrid}

// LauncherCommandProvider runs an argv listing command and activates a row
// through a second argv command. Templates are replaced within argv tokens.
type LauncherCommandProvider struct {
	Name        string
	Prefix      string
	Glyph       string
	Description string
	Command     []string
	OnSelect    []string
}

// LauncherAction is an argv command and its display metadata.
type LauncherAction struct {
	ID             string
	Label          string
	Comment        string
	Argv           []string
	Dangerous      bool
	AllowDangerous bool
}

// Idle are the display-power timeouts, resolved to durations. A zero timeout
// disables that behavior on that power source; all-zero disables the idle
// service entirely (opt-in, like Media).
type Idle struct {
	BlankAc        time.Duration
	BlankBattery   time.Duration
	SuspendAc      time.Duration
	SuspendBattery time.Duration
	// Lock arms the session-lock behavior on both power sources. The locker
	// holds a logind sleep inhibitor until the compositor confirms the lock,
	// so a suspend armed shorter than lock still cannot outrun locking.
	Lock        time.Duration
	MediaExempt bool // playing media exempts the session from idle behaviors
}

type Panels struct {
	Gap     int // offset from the bar edge, logical px
	Padding int // output edge inset for clamping, logical px
	OSD     string
	// OSDLockKeys turns the Caps and Num Lock OSD on. It is on by default.
	// With it off nothing reads the keyboard LED class, so the shell does
	// not wake up four times a second for a state it never shows.
	OSDLockKeys bool
}

// TrayPreferences are stable service-independent item tokens. Service
// generations deliberately never appear here: reconnecting the tray service
// must not discard a user's placement choices.
type TrayPreferences struct {
	// Enabled controls whether the shell projects tray items into bars. The
	// tray service remains available so the projection can be re-enabled.
	Enabled bool
	// ShowPassive includes tray items with a passive status. It defaults to false.
	ShowPassive bool
	Hidden      []string
	Pinned      []string
	Order       []string
}

// OutputOverride adjusts the bar on one connector.
type OutputOverride struct {
	Connector string
	Bar       Bar
	// Set records fields explicitly supplied below bar, including font.size
	// and items.left/center/right. Nil retains legacy full-Bar literals; a
	// parsed override always has a non-nil map, even when it inherits all.
	Set map[string]bool
}

// Wallpaper is the picker's two library roots plus the gSlapper playback
// settings. Assignments are not here: what is on which output is state, not
// configuration, and lives under $XDG_STATE_HOME (D19).
//
// The directories keep a literal leading tilde. Default() must not read the
// environment, so expansion belongs to whoever opens the directory.
type Wallpaper struct {
	ImageDirectory string
	VideoDirectory string
	// Scale is fill, stretch, original, or panscan, forwarded to GStreamer.
	Scale string
	Loop  bool
	// FPS is the frame cap: 30, 60, or 100.
	FPS          int
	Fade         bool
	FadeDuration float64
	// Hidden is none, auto-pause, or auto-stop: what gSlapper does when the
	// wallpaper is occluded. It also decides whether a video-to-video apply can
	// use IPC `change`, because gSlapper requires --auto-stop for that.
	Hidden string
	// CycleEnabled opts into the global wallpaper rotation policy. CycleMode is
	// interval or time; CycleTime is a local HH:MM daily target.
	CycleEnabled  bool
	CycleMode     string
	CycleInterval time.Duration
	CycleTime     string
	// PauseCovered pauses the wallpaper while a window covers the output, and
	// PauseLocked while the session is locked.
	PauseCovered bool
	PauseLocked  bool
	// OnBattery is keep, pause, or limit-10: the policy for video wallpapers
	// while on battery power.
	OnBattery string
	// LowBatteryPause pauses video wallpapers at this charge percentage
	// (0 disables the threshold).
	LowBatteryPause int
}

// Displays is where display settings live. The shell keeps one path here and
// nothing else: the values themselves belong in the native configuration, so
// a compositor that never loads this file still gets the user's layout. A
// per-output override in this file would be a second source of truth that the
// compositor cannot see.
type Displays struct {
	NiriConfigPath string
	SyscConfigPath string
}

// TerminalArt is what Terminal Art starts on. Palette is a sysc-Go theme
// name; empty means the catalog's first. The catalog is only known at run
// time, so the loader checks the name's shape and the panel checks it exists.
type TerminalArt struct {
	Blur    int
	Palette string
}

// ValidPaletteName holds a palette to letters, digits, and dashes: it reaches
// sysc-terminal's command line, so nothing that reads as a path or an option.
func ValidPaletteName(name string) bool {
	if name == "" || name[0] == '-' {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// wallpaperScales, wallpaperFPS, and wallpaperHidden are closed vocabularies:
// an unknown value fails the load rather than silently falling back, so a typo
// is visible instead of quietly changing what the engine does.
var (
	wallpaperScales     = map[string]bool{"fill": true, "stretch": true, "original": true, "panscan": true}
	wallpaperFPS        = map[int]bool{30: true, 60: true, 100: true}
	wallpaperHidden     = map[string]bool{"none": true, "auto-pause": true, "auto-stop": true}
	wallpaperOnBattery  = map[string]bool{"keep": true, "pause": true, "limit-10": true}
	wallpaperLowBattery = map[int]bool{0: true, 10: true, 15: true, 20: true, 25: true, 30: true}
	wallpaperCycleModes = map[string]bool{"interval": true, "time": true}
)

// Network holds what the Network panel cannot learn from the system.
type Network struct {
	Proxy       Proxy
	VPNServices VPNServices
}

// VPNServices are the providers the Network panel can browse. Each one is
// contacted only once the user has switched it on.
type VPNServices struct {
	Privado bool
}

// Proxy is a SOCKS5 proxy whose status the panel shows. The program that uses
// it holds the login; the shell never does.
type Proxy struct {
	Host string
	Port int
}

// Address is host:port, or "" when no proxy is set.
func (p Proxy) Address() string {
	if p.Host == "" {
		return ""
	}
	return net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
}

// Weather is the process-wide forecast source. Coordinates live here rather
// than on the item because one service serves every bar.
type Weather struct {
	Latitude  float64
	Longitude float64
	Unit      string
	Interval  time.Duration
	// City is an optional place name the shell resolves to coordinates
	// through the forecast provider's geocoding. When configured, exactly one of
	// city or latitude+longitude is accepted.
	City string
	// Location is an optional display label for the place. It never feeds the
	// request; the city or coordinates do that alone.
	Location string
	// Configured is true only when a city or complete coordinate pair exists;
	// preference-only weather settings leave it false.
	Configured bool
}

const (
	NightLightModeOff    = "off"
	NightLightModeSunset = "sunset"
	NightLightModeCustom = "custom"
	NightLightModeAlways = "always"
)

// NightLight is the validated schedule stored under the night-light config
// key. Manual on/off overrides live only in the service and never persist.
type NightLight struct {
	Mode              string
	NightKelvin       int
	DayKelvin         int
	TransitionMinutes int
	Start             string
	End               string
}

func defaultNightLight() NightLight {
	return NightLight{Mode: NightLightModeOff, NightKelvin: 4000, DayKelvin: 6500,
		TransitionMinutes: 30, Start: "20:00", End: "07:00"}
}

// Media selects the active MPRIS player. Names are full well-known bus names,
// so a browser tab can be blacklisted without hiding an unrelated player.
type Media struct {
	Preferred string
	Blacklist []string
}

// ApplicationPreferences stores shell-owned choices by the stable desktop ID
// from sysc-launch. It does not change desktop files or MIME associations.
type ApplicationPreferences struct {
	Favourites      []string
	Hidden          []string
	DefaultTerminal string
}

// Monitor is the system monitor panel. Colours are theme role names, not
// hex, so they follow the wallpaper palette; theme.ColorRoleNames is the
// vocabulary.
type Monitor struct {
	Refresh         int // seconds, 1..10
	SortBackground  string
	SortColor       string
	HoverBackground string
	HoverColor      string
	ShowApps        bool
	ShowProcesses   bool
}

func defaultMonitor() Monitor {
	return Monitor{Refresh: 1, SortBackground: "secondary_container", SortColor: "on_secondary_container",
		HoverBackground: "surface_variant", HoverColor: "on_surface_variant", ShowApps: true, ShowProcesses: true}
}

// Sounds is the shell's own audible cues. Off by default: a shell that starts
// making noise after an update is a defect.
type Sounds struct {
	// Notification plays one short cue when a notification arrives and do
	// not disturb is off.
	Notification bool
	// Volume is the cues' own gain, 0..100, under the system volume.
	Volume int
}

const (
	SoundsVolumeMin     = 0
	SoundsVolumeMax     = 100
	soundsVolumeDefault = 60
)

func defaultSounds() Sounds { return Sounds{Volume: soundsVolumeDefault} }

// Config is an immutable, fully resolved configuration.
type Config struct {
	Bar           Bar
	Theme         Theme
	ThemeGen      ThemeConfig
	Accessibility Accessibility
	Session       Session
	Launcher      Launcher
	Idle          Idle
	Panels        Panels
	Tray          TrayPreferences
	Weather       Weather
	NightLight    NightLight
	Network       Network
	Media         Media
	Applications  ApplicationPreferences
	Monitor       Monitor
	Sounds        Sounds
	Wallpaper     Wallpaper
	TerminalArt   TerminalArt
	Displays      Displays
	Outputs       []OutputOverride
	Templates     map[string]bool
	// TerminalOpacity is the background opacity, in percent, the shell writes
	// into each enabled terminal template's config. 100 leaves it unmanaged.
	TerminalOpacity int
	Plugins         Plugins
}

// The terminal-opacity range. Below 50 text over a busy effect stops reading.
const (
	TerminalOpacityMin = 50
	TerminalOpacityMax = 100
)

// knownItems is the Milestone 3 widget vocabulary through Tranche 3B. The
// Milestone 2 fixture ids are deliberately absent: there is no compatibility
// promise, so a stale configuration fails loudly instead of silently dropping
// a widget.
var knownItems = map[string]struct{}{
	"clock": {}, "workspace": {}, "window-title": {},
	"keyboard-layout": {},
	"cpu":             {}, "memory": {}, "temperature": {}, "gpu": {}, "filesystem": {}, "block": {}, "network": {},
	"weather": {}, "battery": {}, "notifications": {}, "privacy": {},
	"running-apps": {}, "wordmark": {},
	"launcher": {},
	// "wallpaper" opens the picker. It is deliberately not in Default(): a
	// user who wants the glyph adds it, and an existing bar does not change.
	"wallpaper": {},
	// "terminal-art" opens the Terminal Art panel. Opt-in like "wallpaper".
	"terminal-art": {},
	"volume":       {},
	// "wifi" is connectivity: the signal glyph that opens the network panel.
	// It is deliberately not "network", which is already bound above as the
	// throughput rate source with rx/tx directions. Naming it "network" would
	// have meant a configuration migration later.
	"wifi": {},
	// Bluetooth is opt-in: its bar glyph is useful when requested, but adding
	// it to the default would change existing layouts.
	"bluetooth": {},
	// Media is opt-in like Bluetooth: the glyph and title appear only while a
	// player is on the session bus, and the design carries no player picker
	// here — the control centre's Media page is the one picker.
	"media": {},
	// The six capability widgets below have working behaviour behind a
	// settings pane or an internal state machine and deliberately stay out of
	// the default layout, like "wallpaper": a user who wants the surface adds
	// it, and an existing bar does not change.
	//
	// "nightlight" reports and toggles the warm-colour shift.
	"nightlight": {},
	// "idle_inhibitor" reports and toggles the caffeine hold.
	"idle_inhibitor": {},
	// "brightness" reports the backlight level and answers the existing
	// brightness scroll action.
	"brightness": {},
	// "power_profile" reports and cycles the power-profiles-daemon profile.
	"power_profile": {},
	// "lock_keys" reports the caps and num LED state the OSD already shows.
	"lock_keys": {},
	// "theme_mode" reports and toggles light and dark appearance.
	"theme_mode": {},
	// Clipboard is a daemon-backed metadata projection. Its bar glyph is
	// useful even when the per-user daemon is unavailable, so it ships in the
	// default layout and reports that state through its tooltip.
	"clipboard": {},
	// group holds other items inside one capsule. It carries no options of
	// its own; every option belongs to a nested item.
	"group": {},
	// "plugin" is a placement rather than a widget of its own: the item names
	// which external plugin widget fills the slot.
	"plugin": {},
}

// fractionSources yield a value between zero and one, which a meter can fill.
// Rate sources yield bytes per second and have no full scale, so a meter is
// meaningless on them and rejected at load.
var fractionSources = map[string]bool{
	"cpu": true, "memory": true, "temperature": true, "gpu": true, "filesystem": true,
}

// rateSources yield bytes per second.
var rateSources = map[string]bool{"block": true, "network": true}

// blockDirections and networkDirections are deliberately separate vocabularies
// so "rx" on a block device fails rather than silently meaning "read".
var blockDirections = map[string]bool{"read": true, "write": true}
var networkDirections = map[string]bool{"rx": true, "tx": true}

// isMetric reports whether an id names a metric widget.
func isMetric(id string) bool { return fractionSources[id] || rateSources[id] }

const (
	// defaultClockFormat and defaultDateFormat are the two default clock
	// instances. There is no separate date widget: a date is a clock with a
	// coarser layout.
	defaultClockFormat = "15:04"
	defaultDateFormat  = "Mon 2 Jan"
	// defaultTitleMaxWidth matches the shipped default in the reference
	// shells, which cap the focused-window title at 250 to 260 logical pixels.
	defaultTitleMaxWidth = 260
	// defaultMetricInterval is the sampling period a metric item uses unless
	// it names its own.
	defaultMetricInterval = 2 * time.Second
	// defaultMetricDisplay renders a value as text.
	defaultMetricDisplay = "text"
	// defaultWeatherInterval matches the reference shell's fifteen minutes.
	defaultWeatherInterval  = 15 * time.Minute
	defaultWeatherUnit      = "celsius"
	maxWeatherLocationBytes = 80
	defaultBatteryLabel     = "percent"
	defaultBatteryWarnBelow = 20
	// defaultBatteryInterval is coarser than the metric default: a battery
	// percentage moves a point an hour, so sampling it every two seconds would
	// cost wake-ups for nothing.
	defaultBatteryInterval = 30 * time.Second
)

// weatherUnits are the units the API accepts.
var weatherUnits = map[string]bool{"celsius": true, "fahrenheit": true}

// batteryLabels are the label modes a battery item accepts.
var batteryLabels = map[string]bool{
	"percent": true, "time": true, "rate": true, "none": true,
}

// supportedEdges is the set of bar edges implemented by the geometry pipeline.
// Unknown values are rejected with bar.edge field context.
var supportedEdges = map[string]bool{
	"top": true, "bottom": true, "left": true, "right": true,
}

// Default is the built-in configuration, used when no file exists.
func Default() Config {
	c := Config{
		Launcher: Launcher{Display: LauncherDisplayList},
		Bar: Bar{
			Enabled: true, Edge: "top", Gap: 4,
			Style: "frosted", Shape: "attached", FrostOpacity: 65, PillOpacity: 70,
			Left: []Item{
				{ID: "launcher"},
				{ID: "workspace"},
				{ID: "window-title", MaxWidth: defaultTitleMaxWidth},
			},
			// The mark, time and date share one pill, which opens the control
			// centre; a group holding the wordmark is built as that pill.
			// Media sits beside it. Weather is not here: it requires
			// configured coordinates, so a default bar carrying it would fail
			// validation out of the box.
			Center: []Item{
				{ID: "group", Items: []Item{
					{ID: "wordmark"},
					{ID: "clock", Format: defaultClockFormat, Boundary: time.Minute},
					{ID: "clock", Format: defaultDateFormat, Boundary: time.Minute},
				}},
				{ID: "media"},
			},
			Right: []Item{
				{ID: "running-apps"},
				{ID: "group", Items: []Item{
					{ID: "cpu", Display: "radial", Interval: defaultMetricInterval},
					{ID: "memory", Display: "radial", Interval: defaultMetricInterval},
					{ID: "temperature", Display: "radial", Interval: defaultMetricInterval},
					{ID: "gpu", Display: "radial", Interval: defaultMetricInterval},
				}},
				{ID: "clipboard"},
				{ID: "volume"},
				{ID: "privacy"},
				{ID: "notifications"},
			},
		},
		Theme: Theme{Preset: theme.PresetStandard, Composition: standardComposition()},
		ThemeGen: ThemeConfig{
			Source: "wallpaper",
			Scheme: "scheme-tonal-spot",
			Mode:   "dark",
		},
		Panels:     Panels{Gap: 0, Padding: 8, OSD: "bottom-center", OSDLockKeys: true},
		Session:    Session{PolkitAgent: "auto"},
		Monitor:    defaultMonitor(),
		Sounds:     defaultSounds(),
		Idle:       Idle{MediaExempt: true},
		NightLight: defaultNightLight(),
		Wallpaper: Wallpaper{
			// Stills and video share one directory by default, which D9
			// allows: that is how the library on this machine is laid out, and
			// a split default would hide every video behind a second root.
			ImageDirectory:  "~/Pictures/wallpapers",
			VideoDirectory:  "~/Pictures/wallpapers",
			Scale:           "fill",
			Loop:            true,
			FPS:             30,
			FadeDuration:    0.5,
			Hidden:          "none",
			CycleEnabled:    false,
			CycleMode:       "interval",
			CycleInterval:   5 * time.Minute,
			CycleTime:       "06:00",
			PauseCovered:    true,
			PauseLocked:     true,
			OnBattery:       "limit-10",
			LowBatteryPause: 20,
		},
		TerminalOpacity: TerminalOpacityMax,
	}
	// The bar's geometry is derived, not written twice: height, padding,
	// spacing, radius, and text size all follow the resolved composition, and
	// an explicit bar block overrides them afterwards.
	c.Bar = deriveBar(c.Bar, c.Theme)
	return c
}

// standardComposition is the standard preset, which is also the composition a
// file with no preset key resolves to.
func standardComposition() theme.Composition {
	c, ok := theme.PresetComposition(theme.PresetStandard)
	if !ok {
		panic("config: the standard preset is missing")
	}
	return c
}

// deriveBar fills the bar geometry the composition owns. It leaves the bar's
// own identity -- whether it is enabled, its edge, its gap, and its items --
// untouched, because those are not theme axes.
func deriveBar(b Bar, t Theme) Bar {
	m := t.Metrics()
	// A density row gives the visible band; the gap sits outside it, and Body
	// takes it off again. Without the gap here a 21 px mini band kept 13 px
	// of body under a 19 px capsule.
	b.Height = m.BarHeight + 2*b.Gap
	b.Padding = m.BarPadding
	b.Spacing = m.BarSpacing
	b.Radius = t.Radius
	b.FontFamily = t.FontFamily
	b.FontSize = t.TextSize(theme.RoleBody)
	return b
}

// RebaseDerivedBar updates only bar fields that still followed the previous
// theme and bar. Explicit bar overrides remain untouched when a settings edit
// changes the theme axes or the gap that own those fields.
func RebaseDerivedBar(c *Config, from Theme, fromBar Bar) {
	if c == nil {
		return
	}
	before := deriveBar(fromBar, from)
	after := deriveBar(c.Bar, c.Theme)
	if c.Bar.Height == before.Height {
		c.Bar.Height = after.Height
	}
	if c.Bar.Padding == before.Padding {
		c.Bar.Padding = after.Padding
	}
	if c.Bar.Spacing == before.Spacing {
		c.Bar.Spacing = after.Spacing
	}
	if c.Bar.Radius == before.Radius {
		c.Bar.Radius = after.Radius
	}
	if c.Bar.FontFamily == before.FontFamily {
		c.Bar.FontFamily = after.FontFamily
	}
	if c.Bar.FontSize == before.FontSize {
		c.Bar.FontSize = after.FontSize
	}
}

// ForConnector resolves the bar policy for one connector. The first matching
// override wins; unset override fields keep the base value.
func (c Config) ForConnector(name string) Bar {
	for _, o := range c.Outputs {
		if o.Connector == name {
			return o.resolve(c.Bar)
		}
	}
	return c.Bar
}

// BarFor resolves one connector's bar for its output's logical size. The
// standard density sizes its bar per output through theme.AutoBarDensity, so
// one configuration fits a laptop panel and a desktop monitor. Another
// density, an explicit bar height, or an unknown size keeps ForConnector's
// policy; an explicit padding or spacing keeps its own value.
func (c Config) BarFor(connector string, logicalWidth, logicalHeight int) Bar {
	b := c.ForConnector(connector)
	if c.Theme.Density != theme.DensityStandard {
		return b
	}
	row := theme.AutoBarDensity(logicalWidth, logicalHeight)
	before := deriveBar(b, c.Theme)
	if row == theme.DensityStandard || b.Height != before.Height || c.OutputBarOverridden(connector, "height") {
		return b
	}
	sized := c.Theme
	sized.Density = row
	after := deriveBar(b, sized)
	b.Height = after.Height
	if b.Padding == before.Padding && !c.OutputBarOverridden(connector, "padding") {
		b.Padding = after.Padding
	}
	if b.Spacing == before.Spacing && !c.OutputBarOverridden(connector, "spacing") {
		b.Spacing = after.Spacing
	}
	b.Row = row
	return b
}

func (c Config) TemplateEnabled(name string) bool {
	if c.Templates != nil {
		if v, ok := c.Templates[name]; ok {
			return v
		}
	}
	return name == "niri"
}

func pathErr(path, format string, args ...any) error {
	return newPathError(path, format, args...)
}

// KnownItemIDs lists the bar widget vocabulary in a stable order. The config
// vocabulary and the shell's widget builder are two lists that have to agree;
// exporting this lets a test in the shell assert they do, rather than the two
// drifting until an accepted item silently draws nothing.
func KnownItemIDs() []string {
	out := make([]string, 0, len(knownItems))
	for id := range knownItems {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
