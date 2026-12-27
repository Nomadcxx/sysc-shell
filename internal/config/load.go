package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Nomadcxx/sysc-shell/internal/i18n"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// Wire types use pointers so an absent field is distinguishable from its zero
// value and inherits the default instead of overwriting it with zero.
type wireFont struct {
	Family *string `json:"family,omitempty"`
	Size   *int    `json:"size,omitempty"`
}

// wireItem decodes either a bare id string or an object carrying that id plus
// its options. Both reference shells attach options per instance, and a
// max-width has nowhere else to live.
type wireItem struct {
	ID       string  `json:"id"`
	Scroll   *string `json:"scroll,omitempty"`
	Format   *string `json:"format,omitempty"`
	MaxWidth *int    `json:"max-width,omitempty"`

	Display   *string `json:"display,omitempty"`
	Interval  *string `json:"interval,omitempty"`
	Path      *string `json:"path,omitempty"`
	Device    *string `json:"device,omitempty"`
	Interface *string `json:"interface,omitempty"`
	Direction *string `json:"direction,omitempty"`

	ShowCondition *bool `json:"show-condition,omitempty"`

	Label     *string `json:"label,omitempty"`
	WarnBelow *int    `json:"warn-below,omitempty"`

	Plugin   *string     `json:"plugin,omitempty"`
	Entry    *string     `json:"entry,omitempty"`
	Instance *string     `json:"instance,omitempty"`
	Items    *[]wireItem `json:"items,omitempty"`
}

func (i *wireItem) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return err
		}
		*i = wireItem{ID: id}
		return nil
	}
	// A local type without this method, so decoding the object form does not
	// recurse into UnmarshalJSON.
	type plain wireItem
	var p plain
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return err
	}
	*i = wireItem(p)
	return nil
}

type wireItems struct {
	Left   *[]wireItem `json:"left,omitempty"`
	Center *[]wireItem `json:"center,omitempty"`
	Right  *[]wireItem `json:"right,omitempty"`
}

type wireBar struct {
	Enabled *bool      `json:"enabled,omitempty"`
	Edge    *string    `json:"edge,omitempty"`
	Height  *int       `json:"height,omitempty"`
	Gap     *int       `json:"gap,omitempty"`
	Reserve *int       `json:"reserve,omitempty"`
	Padding *int       `json:"padding,omitempty"`
	Spacing *int       `json:"spacing,omitempty"`
	Style   *string    `json:"style,omitempty"`
	Shape   *string    `json:"shape,omitempty"`
	Frost   *int       `json:"frost-opacity,omitempty"`
	Pill    *int       `json:"pill-opacity,omitempty"`
	Font    *wireFont  `json:"font,omitempty"`
	Items   *wireItems `json:"items,omitempty"`
}

type wireTheme struct {
	Preset         *string `json:"preset,omitempty"`
	Density        *string `json:"density,omitempty"`
	FontFamily     *string `json:"font-family,omitempty"`
	MonoFontFamily *string `json:"mono-font-family,omitempty"`
	FontScale      *int    `json:"font-scale,omitempty"`
	FontWeight     *int    `json:"font-weight,omitempty"`
	Radius         *int    `json:"radius,omitempty"`
	InputRadius    *int    `json:"input-radius,omitempty"`
	Motion         *string `json:"motion,omitempty"`
	MotionSpeed    *int    `json:"motion-speed,omitempty"`
	BarOpacity     *int    `json:"bar-opacity,omitempty"`
	PanelOpacity   *int    `json:"panel-opacity,omitempty"`
	OverlayOpacity *int    `json:"overlay-opacity,omitempty"`
	BlurBehind     *bool   `json:"blur-behind,omitempty"`
	BlurRadius     *int    `json:"blur-radius,omitempty"`
	Glass          *string `json:"glass,omitempty"`
	GlassIntensity *int    `json:"glass-intensity,omitempty"`
	Elevation      *string `json:"elevation,omitempty"`
	FrameCap       *string `json:"frame-cap,omitempty"`
}

type wireThemeGen struct {
	Source *string `json:"source,omitempty"`
	Seed   *string `json:"seed,omitempty"`
	Scheme *string `json:"scheme,omitempty"`
	Mode   *string `json:"mode,omitempty"`
}

type wireAccessibility struct {
	ReducedMotion *bool `json:"reduced-motion,omitempty"`
	HighContrast  *bool `json:"high-contrast,omitempty"`
}

type wireSession struct {
	Locker      *string `json:"locker,omitempty"`
	PolkitAgent *string `json:"polkit_agent,omitempty"`
	Language    *string `json:"language,omitempty"`
}

type wireLauncher struct {
	Providers []wireLauncherCommandProvider `json:"providers,omitempty"`
	Actions   []wireLauncherAction          `json:"actions,omitempty"`
	Display   *string                       `json:"display,omitempty"`
}

type wireLauncherCommandProvider struct {
	Name        string   `json:"name"`
	Prefix      string   `json:"prefix"`
	Glyph       string   `json:"glyph,omitempty"`
	Description string   `json:"description,omitempty"`
	Command     []string `json:"command"`
	OnSelect    []string `json:"on_select"`
}

type wireLauncherAction struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Comment        string   `json:"comment,omitempty"`
	Argv           []string `json:"argv"`
	Dangerous      bool     `json:"dangerous,omitempty"`
	AllowDangerous bool     `json:"allow_dangerous,omitempty"`
}

type wireIdle struct {
	BlankAc        *string `json:"blank_ac,omitempty"`
	BlankBattery   *string `json:"blank_battery,omitempty"`
	SuspendAc      *string `json:"suspend_ac,omitempty"`
	SuspendBattery *string `json:"suspend_battery,omitempty"`
	Lock           *string `json:"lock,omitempty"`
	MediaExempt    *bool   `json:"media_exempt,omitempty"`
}

type wirePanels struct {
	Gap         *int    `json:"gap,omitempty"`
	Padding     *int    `json:"padding,omitempty"`
	OSD         *string `json:"osd,omitempty"`
	OSDLockKeys *bool   `json:"osd_lock_keys,omitempty"`
}

type wireTrayPreferences struct {
	Enabled     *bool    `json:"enabled,omitempty"`
	ShowPassive *bool    `json:"show-passive,omitempty"`
	Hidden      []string `json:"hidden,omitempty"`
	Pinned      []string `json:"pinned,omitempty"`
	Order       []string `json:"order,omitempty"`
}

type wireOutput struct {
	Connector *string  `json:"connector,omitempty"`
	Bar       *wireBar `json:"bar,omitempty"`
}

type wireNetwork struct {
	Proxy       *wireProxy       `json:"proxy,omitempty"`
	VPNServices *wireVPNServices `json:"vpn-services,omitempty"`
}

type wireVPNServices struct {
	Privado bool `json:"privado,omitempty"`
}

type wireProxy struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type wireWeather struct {
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
	City      *string  `json:"city,omitempty"`
	Unit      *string  `json:"unit,omitempty"`
	Interval  *string  `json:"interval,omitempty"`
	Location  *string  `json:"location,omitempty"`
}

type wireNightLight struct {
	Mode              *string `json:"mode,omitempty"`
	NightKelvin       *int    `json:"night_kelvin,omitempty"`
	DayKelvin         *int    `json:"day_kelvin,omitempty"`
	TransitionMinutes *int    `json:"transition_minutes,omitempty"`
	Start             *string `json:"start,omitempty"`
	End               *string `json:"end,omitempty"`
}

type wireMedia struct {
	Preferred *string  `json:"preferred,omitempty"`
	Blacklist []string `json:"blacklist,omitempty"`
}

type wireApplicationPreferences struct {
	Favourites      []string `json:"favourites,omitempty"`
	Hidden          []string `json:"hidden,omitempty"`
	DefaultTerminal *string  `json:"default-terminal,omitempty"`
}

type wireSounds struct {
	Notification *bool `json:"notification,omitempty"`
	Volume       *int  `json:"volume,omitempty"`
}

type wireMonitor struct {
	Refresh         *int    `json:"refresh,omitempty"`
	SortBackground  *string `json:"sort_column_background,omitempty"`
	SortColor       *string `json:"sort_column_color,omitempty"`
	HoverBackground *string `json:"hover_background,omitempty"`
	HoverColor      *string `json:"hover_color,omitempty"`
	ShowApps        *bool   `json:"show_apps,omitempty"`
	ShowProcesses   *bool   `json:"show_processes,omitempty"`
}

type wireWallpaper struct {
	ImageDirectory *string  `json:"image_directory,omitempty"`
	VideoDirectory *string  `json:"video_directory,omitempty"`
	Scale          *string  `json:"scale,omitempty"`
	Loop           *bool    `json:"loop,omitempty"`
	FPS            *int     `json:"fps,omitempty"`
	Fade           *bool    `json:"fade,omitempty"`
	FadeDuration   *float64 `json:"fade_duration,omitempty"`
	Hidden         *string  `json:"hidden,omitempty"`
	CycleEnabled   *bool    `json:"cycle_enabled,omitempty"`
	CycleMode      *string  `json:"cycle_mode,omitempty"`
	CycleInterval  *string  `json:"cycle_interval,omitempty"`
	CycleTime      *string  `json:"cycle_time,omitempty"`

	PauseCovered    *bool   `json:"pause_covered,omitempty"`
	PauseLocked     *bool   `json:"pause_locked,omitempty"`
	OnBattery       *string `json:"on_battery,omitempty"`
	LowBatteryPause *int    `json:"low_battery_pause,omitempty"`
}

type wireTerminalArt struct {
	Blur    *int    `json:"blur,omitempty"`
	Palette *string `json:"palette,omitempty"`
}

type wireDisplays struct {
	NiriConfigPath *string `json:"niri-config-path,omitempty"`
	SyscConfigPath *string `json:"sysc-config-path,omitempty"`
}

type wireConfig struct {
	Bar           *wireBar                    `json:"bar,omitempty"`
	Theme         *wireTheme                  `json:"theme,omitempty"`
	ThemeGen      *wireThemeGen               `json:"theme-gen,omitempty"`
	Accessibility *wireAccessibility          `json:"accessibility,omitempty"`
	Session       *wireSession                `json:"session,omitempty"`
	Launcher      *wireLauncher               `json:"launcher,omitempty"`
	Idle          *wireIdle                   `json:"idle,omitempty"`
	Panels        *wirePanels                 `json:"panels,omitempty"`
	Tray          *wireTrayPreferences        `json:"tray,omitempty"`
	Weather       *wireWeather                `json:"weather,omitempty"`
	NightLight    *wireNightLight             `json:"night-light,omitempty"`
	Media         *wireMedia                  `json:"media,omitempty"`
	Network       *wireNetwork                `json:"network,omitempty"`
	Monitor       *wireMonitor                `json:"monitor,omitempty"`
	Sounds        *wireSounds                 `json:"sounds,omitempty"`
	Wallpaper     *wireWallpaper              `json:"wallpaper,omitempty"`
	TerminalArt   *wireTerminalArt            `json:"terminal-art,omitempty"`
	Displays      *wireDisplays               `json:"displays,omitempty"`
	Outputs       []wireOutput                `json:"outputs,omitempty"`
	Templates     map[string]bool             `json:"templates,omitempty"`
	Applications  *wireApplicationPreferences `json:"applications,omitempty"`
	// TerminalOpacity is Config.TerminalOpacity; absent means 100.
	TerminalOpacity *int         `json:"terminal-opacity,omitempty"`
	Plugins         *wirePlugins `json:"plugins,omitempty"`
}

type wirePlugins struct {
	Enabled   []string                  `json:"enabled,omitempty"`
	Settings  map[string]map[string]any `json:"settings,omitempty"`
	Instances map[string]map[string]any `json:"instances,omitempty"`
	Sources   []wirePluginSource        `json:"sources,omitempty"`
}

// This id remains only so the loader can migrate old configurations.
const legacyWeatherPluginID = "org.sysc.weather"

type wirePluginSource struct {
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

var sourceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

const (
	maxApplicationPreferenceIDs = 4096
	maxApplicationDesktopIDSize = 4095
)

func validApplicationDesktopID(id string) bool {
	if id == "" || len(id) > maxApplicationDesktopIDSize || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if r == '/' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// validSourceURL admits https repositories and local file:// ones, which is
// how an author tests a catalog before publishing it.
func validSourceURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return err
	case u.Scheme == "https" && u.Host != "":
		return nil
	case u.Scheme == "file" && u.Host == "" && path.IsAbs(u.Path):
		return nil
	}
	return fmt.Errorf("%q must be an https:// or file:/// URL", raw)
}

// ValidatePluginSource applies the config loader's rules to a custom source
// before the Settings page writes it.
func ValidatePluginSource(name, rawURL string) error {
	if !sourceNamePattern.MatchString(name) {
		return fmt.Errorf("%q is not a source name: use up to 32 lower-case letters, digits and dashes", name)
	}
	if name == BuiltinPluginSource.Name {
		return fmt.Errorf("%q is reserved for the built-in source", name)
	}
	return validSourceURL(rawURL)
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?$`)

// ValidColor reports whether v is a colour this package will accept. It is the
// one rule: a setter that writes a colour, and a field that marks one valid as
// it is typed, must agree with the loader, or a value marks itself good and is
// then refused by the very write it was typed for. The value is matched as it
// will be stored, so a caller that tolerates surrounding space trims before
// asking rather than having the rule trim on its behalf.
func ValidColor(v string) bool { return colorPattern.MatchString(v) }

// DefaultPath is $XDG_CONFIG_HOME/sysc-shell/config.json.
func DefaultPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "sysc-shell", "config.json")
}

// Load reads and validates a configuration file. A missing file is not an
// error: the built-in defaults apply.
func Load(path string) (Config, error) {
	return load(path, false)
}

// LoadRequired reads and validates an existing configuration file. Reloads use
// this entry point so a temporarily absent file cannot replace live settings
// with startup defaults.
func LoadRequired(path string) (Config, error) {
	return load(path, true)
}

func load(path string, required bool) (Config, error) {
	if path == "" {
		if !required {
			return Default(), nil
		}
		return Config{}, &Diagnostic{Message: "configuration path is empty"}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !required {
		return Default(), nil
	}
	if err != nil {
		return Config{}, readDiagnostic(path, err)
	}
	cfg, err := parseCandidate(data)
	if err != nil {
		return Config{}, diagnosticAt(path, data, decoderOffset(err), err)
	}
	return cfg, nil
}

// Parse decodes and validates a complete candidate, returning a resolved
// Config only when every field passes.
func Parse(data []byte) (Config, error) {
	cfg, err := parseCandidate(data)
	if err != nil {
		return Config{}, diagnosticAt("<config>", data, decoderOffset(err), err)
	}
	return cfg, nil
}

// parseCandidate contains the strict decode and validation path shared by
// startup, public Parse calls and reloads. Callers bind failures to a filename
// and the bytes from that exact read.
func parseCandidate(data []byte) (Config, error) {
	var wire wireConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		offset := decoderOffset(err)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			offset = int64(len(data)) + 1
		}
		return Config{}, parseIssueFor(err, offset)
	}
	firstEnd := decoder.InputOffset()
	// The trailing value decodes as raw JSON: the strict field check applies to
	// the configuration, and a second object carrying fields is still just a
	// second value. Malformed trailing bytes stay a syntax error.
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		offset := decoderOffset(err)
		if err == nil {
			err = extraJSONValueError{}
			offset = offsetAfterFirstValue(data, firstEnd)
		}
		return Config{}, parseIssueFor(err, offset)
	}

	cfg := Default()
	if wire.Theme == nil || (wire.Theme.Preset == nil && wire.Theme.Density == nil) {
		cfg.Theme.Density = theme.DensityStandard
	}
	if wire.Theme != nil {
		theme, err := applyTheme(cfg.Theme, *wire.Theme, "theme")
		if err != nil {
			return Config{}, err
		}
		cfg.Theme = theme
	}
	if wire.ThemeGen != nil {
		gen, err := applyThemeGen(cfg.ThemeGen, *wire.ThemeGen, "theme-gen")
		if err != nil {
			return Config{}, err
		}
		cfg.ThemeGen = gen
	}
	if wire.Accessibility != nil {
		cfg.Accessibility = applyAccessibility(cfg.Accessibility, *wire.Accessibility)
	}
	if wire.Session != nil {
		session, err := applySession(cfg.Session, *wire.Session)
		if err != nil {
			return Config{}, err
		}
		cfg.Session = session
	}
	if wire.Launcher != nil {
		launcher, err := applyLauncher(*wire.Launcher, "launcher")
		if err != nil {
			return Config{}, err
		}
		cfg.Launcher = launcher
	}
	if wire.Idle != nil {
		idle, err := applyIdle(cfg.Idle, *wire.Idle)
		if err != nil {
			return Config{}, err
		}
		cfg.Idle = idle
	}
	if wire.Panels != nil {
		panels, err := applyPanels(cfg.Panels, *wire.Panels, "panels")
		if err != nil {
			return Config{}, err
		}
		cfg.Panels = panels
	}
	if wire.Tray != nil {
		prefs, err := applyTrayPreferences(*wire.Tray)
		if err != nil {
			return Config{}, err
		}
		cfg.Tray = prefs
	}
	if wire.Wallpaper != nil {
		paper, err := applyWallpaper(cfg.Wallpaper, *wire.Wallpaper, "wallpaper")
		if err != nil {
			return Config{}, err
		}
		cfg.Wallpaper = paper
	}
	if wire.TerminalArt != nil && wire.TerminalArt.Blur != nil {
		if n := *wire.TerminalArt.Blur; n < 0 || n > 64 {
			return Config{}, pathErr("terminal-art.blur", "must be in 0..64")
		} else {
			cfg.TerminalArt.Blur = n
		}
	}
	if wire.TerminalArt != nil && wire.TerminalArt.Palette != nil {
		if p := *wire.TerminalArt.Palette; p != "" && !ValidPaletteName(p) {
			return Config{}, pathErr("terminal-art.palette", "%q is not a palette name", p)
		}
		cfg.TerminalArt.Palette = *wire.TerminalArt.Palette
	}
	if wire.Displays != nil {
		displays, err := applyDisplays(Displays{}, *wire.Displays, "displays")
		if err != nil {
			return Config{}, err
		}
		cfg.Displays = displays
	}

	// The base bar's geometry derives from the resolved composition before any
	// explicit bar block is applied, so the precedence is preset, then theme
	// axes, then the derived bar, then bar, then output. This supersedes the
	// radius mirror that stood here: deriveBar sets the radius along with the
	// rest of the geometry, from one place.
	cfg.Bar = deriveBar(cfg.Bar, cfg.Theme)
	if wire.Bar != nil {
		bar, err := applyBar(cfg.Bar, *wire.Bar, "bar")
		if err != nil {
			return Config{}, err
		}
		cfg.Bar = bar
	}

	if wire.Weather != nil {
		weather, err := applyWeather(*wire.Weather, "weather")
		if err != nil {
			return Config{}, err
		}
		cfg.Weather = weather
	}
	if wire.NightLight != nil {
		nightLight, err := applyNightLight(cfg.NightLight, *wire.NightLight, "night-light")
		if err != nil {
			return Config{}, err
		}
		cfg.NightLight = nightLight
	}
	if wire.Network != nil && wire.Network.Proxy != nil {
		proxy, err := applyProxy(*wire.Network.Proxy, "network.proxy")
		if err != nil {
			return Config{}, err
		}
		cfg.Network.Proxy = proxy
	}
	if wire.Network != nil && wire.Network.VPNServices != nil {
		cfg.Network.VPNServices = VPNServices(*wire.Network.VPNServices)
	}
	if wire.Media != nil {
		media, err := applyMedia(*wire.Media, "media")
		if err != nil {
			return Config{}, err
		}
		cfg.Media = media
	}
	if wire.Applications != nil {
		applications, err := applyApplicationPreferences(*wire.Applications, "applications")
		if err != nil {
			return Config{}, err
		}
		cfg.Applications = applications
	}
	if wire.Sounds != nil {
		sounds, err := applySounds(*wire.Sounds, "sounds")
		if err != nil {
			return Config{}, err
		}
		cfg.Sounds = sounds
	}
	if wire.Monitor != nil {
		monitor, err := applyMonitor(*wire.Monitor, "monitor")
		if err != nil {
			return Config{}, err
		}
		cfg.Monitor = monitor
	}

	seen := make(map[string]struct{}, len(wire.Outputs))
	for i, o := range wire.Outputs {
		path := fmt.Sprintf("outputs[%d]", i)
		if o.Connector == nil || *o.Connector == "" {
			return Config{}, pathErr(path+".connector", "must be a non-empty connector name")
		}
		if _, dup := seen[*o.Connector]; dup {
			return Config{}, pathErr(path+".connector", "%q appears more than once", *o.Connector)
		}
		seen[*o.Connector] = struct{}{}

		bar := cfg.Bar
		if o.Bar != nil {
			var err error
			if bar, err = applyBar(cfg.Bar, *o.Bar, path+".bar"); err != nil {
				return Config{}, err
			}
		}
		set := map[string]bool{}
		if o.Bar != nil {
			set = outputFields(*o.Bar)
		}
		cfg.Outputs = append(cfg.Outputs, OutputOverride{Connector: *o.Connector, Bar: bar, Set: set})
	}
	if wire.Plugins != nil {
		plugins, err := applyPlugins(*wire.Plugins, "plugins")
		if err != nil {
			return Config{}, err
		}
		cfg.Plugins = plugins
	}
	migrateLegacyWeather(&cfg, wire.Weather)
	if err := requireWeatherWhenUsed(cfg); err != nil {
		return Config{}, err
	}
	if len(wire.Templates) > 0 {
		cfg.Templates = wire.Templates
	}
	if v := wire.TerminalOpacity; v != nil {
		if *v < TerminalOpacityMin || *v > TerminalOpacityMax {
			return Config{}, pathErr("terminal-opacity", "%d is outside %d..%d", *v, TerminalOpacityMin, TerminalOpacityMax)
		}
		cfg.TerminalOpacity = *v
	}
	if err := consistentInstances(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

const (
	launcherActionMaxIDBytes    = 64
	launcherActionMaxLabelBytes = 128
	launcherActionMaxArgvCount  = 32
	launcherActionMaxArgBytes   = 4096
)

func applyLauncher(w wireLauncher, path string) (Launcher, error) {
	out := Launcher{
		Providers: make([]LauncherCommandProvider, 0, len(w.Providers)),
		Actions:   make([]LauncherAction, 0, len(w.Actions)),
		Display:   LauncherDisplayList,
	}
	if w.Display != nil {
		if !slices.Contains(LauncherDisplays, *w.Display) {
			return Launcher{}, pathErr(path+".display", "%q is not one of list, compact, grid", *w.Display)
		}
		out.Display = *w.Display
	}
	reservedPrefixes := map[string]struct{}{
		LauncherAppsPrefix: {}, LauncherCalcPrefix: {}, LauncherEmojiPrefix: {},
		LauncherWindowsPrefix: {}, LauncherNotesPrefix: {}, LauncherSessionPrefix: {}, LauncherActionsPrefix: {},
	}
	seenPrefixes := make(map[string]struct{}, len(w.Providers))
	for i, provider := range w.Providers {
		field := fmt.Sprintf("%s.providers[%d]", path, i)
		if strings.TrimSpace(provider.Name) == "" || len(provider.Name) > launcherActionMaxLabelBytes {
			return Launcher{}, pathErr(field+".name", "must be non-empty and at most %d bytes", launcherActionMaxLabelBytes)
		}
		if len(provider.Prefix) < 2 || len(provider.Prefix) > launcherActionMaxIDBytes ||
			provider.Prefix[0] != '/' || strings.TrimSpace(provider.Prefix) != provider.Prefix ||
			strings.IndexFunc(provider.Prefix, unicode.IsSpace) >= 0 {
			return Launcher{}, pathErr(field+".prefix", "must be a slash prefix without whitespace and at most %d bytes", launcherActionMaxIDBytes)
		}
		if _, exists := reservedPrefixes[provider.Prefix]; exists {
			return Launcher{}, pathErr(field+".prefix", "%q is reserved", provider.Prefix)
		}
		if _, exists := seenPrefixes[provider.Prefix]; exists {
			return Launcher{}, pathErr(field+".prefix", "%q appears more than once", provider.Prefix)
		}
		seenPrefixes[provider.Prefix] = struct{}{}
		if err := validateLauncherArgv(provider.Command, field+".command", "{query}"); err != nil {
			return Launcher{}, err
		}
		if err := validateLauncherArgv(provider.OnSelect, field+".on_select", "{query}", "{selection}"); err != nil {
			return Launcher{}, err
		}
		if len(provider.Glyph) > launcherActionMaxLabelBytes {
			return Launcher{}, pathErr(field+".glyph", "must be at most %d bytes", launcherActionMaxLabelBytes)
		}
		if len(provider.Description) > 512 {
			return Launcher{}, pathErr(field+".description", "must be at most 512 bytes")
		}
		out.Providers = append(out.Providers, LauncherCommandProvider{
			Name: provider.Name, Prefix: provider.Prefix, Glyph: provider.Glyph,
			Description: provider.Description, Command: slices.Clone(provider.Command),
			OnSelect: slices.Clone(provider.OnSelect),
		})
	}
	seen := make(map[string]struct{}, len(w.Actions))
	for i, action := range w.Actions {
		field := fmt.Sprintf("%s.actions[%d]", path, i)
		if strings.TrimSpace(action.ID) == "" || len(action.ID) > launcherActionMaxIDBytes {
			return Launcher{}, pathErr(field+".id", "must be non-empty and at most %d bytes", launcherActionMaxIDBytes)
		}
		if _, exists := seen[action.ID]; exists {
			return Launcher{}, pathErr(field+".id", "%q appears more than once", action.ID)
		}
		seen[action.ID] = struct{}{}
		if strings.TrimSpace(action.Label) == "" || len(action.Label) > launcherActionMaxLabelBytes {
			return Launcher{}, pathErr(field+".label", "must be non-empty and at most %d bytes", launcherActionMaxLabelBytes)
		}
		if action.AllowDangerous && !action.Dangerous {
			return Launcher{}, pathErr(field+".allow_dangerous", "requires dangerous to be true")
		}
		if len(action.Argv) == 0 || len(action.Argv) > launcherActionMaxArgvCount || strings.TrimSpace(action.Argv[0]) == "" {
			return Launcher{}, pathErr(field+".argv", "must contain 1..%d arguments and a non-empty executable", launcherActionMaxArgvCount)
		}
		for j, arg := range action.Argv {
			if len(arg) > launcherActionMaxArgBytes {
				return Launcher{}, pathErr(fmt.Sprintf("%s.argv[%d]", field, j), "exceeds %d bytes", launcherActionMaxArgBytes)
			}
		}
		out.Actions = append(out.Actions, LauncherAction{
			ID: action.ID, Label: action.Label, Comment: action.Comment,
			Argv: slices.Clone(action.Argv), Dangerous: action.Dangerous,
			AllowDangerous: action.AllowDangerous,
		})
	}
	return out, nil
}

func validateLauncherArgv(argv []string, field string, forbiddenExecutableTemplates ...string) error {
	if len(argv) == 0 || len(argv) > launcherActionMaxArgvCount || strings.TrimSpace(argv[0]) == "" {
		return pathErr(field, "must contain 1..%d arguments and a non-empty executable", launcherActionMaxArgvCount)
	}
	for _, template := range forbiddenExecutableTemplates {
		if strings.Contains(argv[0], template) {
			return pathErr(field, "executable cannot contain %s", template)
		}
	}
	for i, arg := range argv {
		if len(arg) > launcherActionMaxArgBytes {
			return pathErr(fmt.Sprintf("%s[%d]", field, i), "exceeds %d bytes", launcherActionMaxArgBytes)
		}
	}
	return nil
}

// applyPlugins validates the plugin section.
//
// It checks identifiers and nothing else. Which plugins exist, and what
// settings each one declares, are the plugin host's to know; configuration
// that tried to decide either would reject a valid document whenever a plugin
// was uninstalled or upgraded.
func applyPlugins(w wirePlugins, path string) (Plugins, error) {
	out := Plugins{}
	seen := make(map[string]struct{}, len(w.Enabled))
	for i, id := range w.Enabled {
		field := fmt.Sprintf("%s.enabled[%d]", path, i)
		if !v1.ValidPluginID(id) {
			return Plugins{}, pathErr(field, "%q is not a plugin id", id)
		}
		if _, dup := seen[id]; dup {
			return Plugins{}, pathErr(field, "%q appears more than once", id)
		}
		seen[id] = struct{}{}
		out.Enabled = append(out.Enabled, id)
	}

	var err error
	if out.Settings, err = settingValues(w.Settings, path+".settings", v1.ValidPluginID, "a plugin id"); err != nil {
		return Plugins{}, err
	}
	if out.Instances, err = settingValues(w.Instances, path+".instances", v1.ValidEntryID, "an instance id"); err != nil {
		return Plugins{}, err
	}

	names := make(map[string]struct{}, len(w.Sources))
	for i, ws := range w.Sources {
		field := fmt.Sprintf("%s.sources[%d]", path, i)
		if !sourceNamePattern.MatchString(ws.Name) {
			return Plugins{}, pathErr(field+".name", "%q is not a source name", ws.Name)
		}
		if _, dup := names[ws.Name]; dup {
			return Plugins{}, pathErr(field+".name", "%q appears more than once", ws.Name)
		}
		names[ws.Name] = struct{}{}
		if ws.Name == BuiltinPluginSource.Name {
			if ws.URL != "" {
				return Plugins{}, pathErr(field+".url", "the built-in source cannot be repointed")
			}
		} else if err := validSourceURL(ws.URL); err != nil {
			return Plugins{}, pathErr(field+".url", "%v", err)
		}
		out.Sources = append(out.Sources, PluginSource{Name: ws.Name, URL: ws.URL, Enabled: ws.Enabled == nil || *ws.Enabled})
	}
	return out, nil
}

// migrateLegacyWeather keeps configurations using the retired reference
// widget loadable after its placement and saved location move to native weather.
func migrateLegacyWeather(cfg *Config, native *wireWeather) {
	if hasLegacyWeatherPlacement(*cfg) {
		settings := cfg.Plugins.Settings[legacyWeatherPluginID]
		showCondition, _ := settings["bar_condition"].(bool)
		if !cfg.Weather.Configured {
			lat, latOK := settings["latitude"].(float64)
			lon, lonOK := settings["longitude"].(float64)
			if latOK && lonOK && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 {
				cfg.Weather.Latitude = lat
				cfg.Weather.Longitude = lon
				cfg.Weather.Configured = true
			}
		}
		if cfg.Weather.Configured && (native == nil || native.Unit == nil) {
			if unit, ok := settings["unit"].(string); ok && weatherUnits[unit] {
				cfg.Weather.Unit = unit
			} else if cfg.Weather.Unit == "" {
				cfg.Weather.Unit = defaultWeatherUnit
			}
		}
		if cfg.Weather.Configured && (native == nil || native.Interval == nil) {
			if value, ok := settings["interval"].(string); ok {
				if interval, err := time.ParseDuration(value); err == nil && interval > 0 {
					cfg.Weather.Interval = interval
				}
			}
			if cfg.Weather.Interval <= 0 {
				cfg.Weather.Interval = defaultWeatherInterval
			}
		}

		configured := cfg.Weather.Configured
		// The native widget cannot load without a place; keep its opaque legacy
		// settings, but remove the unusable placement if none can be recovered.
		cfg.Bar.Left = migrateLegacyWeatherItems(cfg.Bar.Left, configured, showCondition)
		cfg.Bar.Center = migrateLegacyWeatherItems(cfg.Bar.Center, configured, showCondition)
		cfg.Bar.Right = migrateLegacyWeatherItems(cfg.Bar.Right, configured, showCondition)
		for i := range cfg.Outputs {
			cfg.Outputs[i].Bar.Left = migrateLegacyWeatherItems(cfg.Outputs[i].Bar.Left, configured, showCondition)
			cfg.Outputs[i].Bar.Center = migrateLegacyWeatherItems(cfg.Outputs[i].Bar.Center, configured, showCondition)
			cfg.Outputs[i].Bar.Right = migrateLegacyWeatherItems(cfg.Outputs[i].Bar.Right, configured, showCondition)
		}
	}

	cfg.Plugins.Enabled = slices.DeleteFunc(cfg.Plugins.Enabled, func(id string) bool {
		return id == legacyWeatherPluginID
	})
}

func hasLegacyWeatherPlacement(cfg Config) bool {
	if containsLegacyWeather(cfg.Bar.Left) || containsLegacyWeather(cfg.Bar.Center) || containsLegacyWeather(cfg.Bar.Right) {
		return true
	}
	for _, output := range cfg.Outputs {
		if containsLegacyWeather(output.Bar.Left) || containsLegacyWeather(output.Bar.Center) || containsLegacyWeather(output.Bar.Right) {
			return true
		}
	}
	return false
}

func containsLegacyWeather(items []Item) bool {
	for _, item := range items {
		if (item.ID == "plugin" && item.Plugin == legacyWeatherPluginID) || containsLegacyWeather(item.Items) {
			return true
		}
	}
	return false
}

func migrateLegacyWeatherItems(items []Item, configured, showCondition bool) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if item.ID == "plugin" && item.Plugin == legacyWeatherPluginID {
			if configured {
				out = append(out, Item{ID: "weather", ShowCondition: showCondition})
			}
			continue
		}
		if item.ID == "group" {
			item.Items = migrateLegacyWeatherItems(item.Items, configured, showCondition)
			if len(item.Items) == 0 {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// settingValues validates one scope's map of owner to values. Values
// themselves are opaque here: the manifest declares their types, and the host
// validates a candidate against it before committing.
func settingValues(in map[string]map[string]any, path string,
	validOwner func(string) bool, ownerKind string) (map[string]map[string]any, error) {

	if len(in) == 0 {
		return nil, nil
	}
	out := make(map[string]map[string]any, len(in))
	for owner, values := range in {
		if !validOwner(owner) {
			return nil, pathErr(path, "%q is not %s", owner, ownerKind)
		}
		inner := make(map[string]any, len(values))
		for key, value := range values {
			if !v1.ValidEntryID(key) {
				return nil, pathErr(path+"."+owner, "%q is not a setting key", key)
			}
			inner[key] = value
		}
		out[owner] = inner
	}
	return out, nil
}

// consistentInstances proves one placement instance id never names two
// different widgets.
//
// Instance settings are stored once for the whole configuration, so the same
// id on two outputs is the same placement wearing one set of values. That is
// deliberate. Letting it name a timer on one output and a clock on another
// would make those shared values meaningless.
func consistentInstances(cfg Config) error {
	owner := make(map[string]Item)
	check := func(b Bar, path string) error {
		for _, section := range [][]Item{b.Left, b.Center, b.Right} {
			for _, it := range flattenItems(section) {
				if it.Instance == "" {
					continue
				}
				prev, seen := owner[it.Instance]
				switch {
				case !seen:
				case it.ID == "group" || prev.ID == "group":
					// A group is a structural container, not a placement, so
					// it has no equivalent of the shared-across-outputs case
					// below. Two groups wearing one id is always ambiguous:
					// nothing could say which one a drop or a dissolve meant.
					return pathErr(path, "instance %q names more than one group", it.Instance)
				case prev.ID != it.ID:
					return pathErr(path, "instance %q names both a %s and a %s",
						it.Instance, prev.ID, it.ID)
				case it.ID == "plugin" && (prev.Plugin != it.Plugin || prev.Entry != it.Entry):
					return pathErr(path, "instance %q names both %s/%s and %s/%s",
						it.Instance, prev.Plugin, prev.Entry, it.Plugin, it.Entry)
				}
				owner[it.Instance] = it
			}
		}
		return nil
	}
	if err := check(cfg.Bar, "bar"); err != nil {
		return err
	}
	for i, o := range cfg.Outputs {
		if err := check(o.Bar, fmt.Sprintf("outputs[%d].bar", i)); err != nil {
			return err
		}
	}
	return nil
}

const (
	maxTrayPreferences = 128
	maxTrayTokenBytes  = 4 << 10
)

func applyTrayPreferences(w wireTrayPreferences) (TrayPreferences, error) {
	validate := func(path string, values []string) ([]string, error) {
		if len(values) > maxTrayPreferences {
			return nil, pathErr(path, "has %d entries; maximum is %d", len(values), maxTrayPreferences)
		}
		seen := make(map[string]struct{}, len(values))
		out := make([]string, len(values))
		for i, value := range values {
			if value == "" {
				return nil, pathErr(fmt.Sprintf("%s[%d]", path, i), "must not be empty")
			}
			if len(value) > maxTrayTokenBytes {
				return nil, pathErr(fmt.Sprintf("%s[%d]", path, i), "exceeds %d bytes", maxTrayTokenBytes)
			}
			if _, ok := seen[value]; ok {
				return nil, pathErr(fmt.Sprintf("%s[%d]", path, i), "%q appears more than once", value)
			}
			seen[value] = struct{}{}
			out[i] = value
		}
		return out, nil
	}
	hidden, err := validate("tray.hidden", w.Hidden)
	if err != nil {
		return TrayPreferences{}, err
	}
	pinned, err := validate("tray.pinned", w.Pinned)
	if err != nil {
		return TrayPreferences{}, err
	}
	order, err := validate("tray.order", w.Order)
	if err != nil {
		return TrayPreferences{}, err
	}
	enabled := false
	if w.Enabled != nil {
		enabled = *w.Enabled
	}
	showPassive := false
	if w.ShowPassive != nil {
		showPassive = *w.ShowPassive
	}
	return TrayPreferences{Enabled: enabled, ShowPassive: showPassive, Hidden: hidden, Pinned: pinned, Order: order}, nil
}

var proxyHostName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// applyProxy validates a proxy address. Its errors do not repeat the host,
// where a login may have been typed by mistake.
func applyProxy(w wireProxy, path string) (Proxy, error) {
	if !proxyHostName.MatchString(w.Host) && net.ParseIP(w.Host) == nil {
		return Proxy{}, pathErr(path+".host", "must be a host name or IP address, without a login or port")
	}
	if w.Port < 1 || w.Port > 65535 {
		return Proxy{}, pathErr(path+".port", "must be in 1..65535")
	}
	return Proxy(w), nil
}

// applyWeather validates weather preferences and, when present, one place:
// a city the shell geocodes or explicit coordinates.
func applyWeather(w wireWeather, path string) (Weather, error) {
	out := Weather{
		Unit:     defaultWeatherUnit,
		Interval: defaultWeatherInterval,
	}

	if w.City != nil && *w.City != "" {
		label, err := weatherPlaceLabel(*w.City, path+".city")
		if err != nil {
			return Weather{}, err
		}
		out.City = label
		if w.Latitude != nil || w.Longitude != nil {
			return Weather{}, pathErr(path+".city", "cannot be set together with latitude and longitude")
		}
		out.Configured = true
	} else if w.Latitude != nil || w.Longitude != nil {
		if w.Latitude == nil {
			return Weather{}, pathErr(path+".latitude", "is required")
		}
		if *w.Latitude < -90 || *w.Latitude > 90 {
			return Weather{}, pathErr(path+".latitude", "%v is outside -90 through 90", *w.Latitude)
		}
		out.Latitude = *w.Latitude

		if w.Longitude == nil {
			return Weather{}, pathErr(path+".longitude", "is required")
		}
		if *w.Longitude < -180 || *w.Longitude > 180 {
			return Weather{}, pathErr(path+".longitude", "%v is outside -180 through 180", *w.Longitude)
		}
		out.Longitude = *w.Longitude
		out.Configured = true
	} else if w.Unit == nil && w.Interval == nil {
		return Weather{}, pathErr(path+".latitude", "is required")
	}

	if w.Unit != nil {
		if !weatherUnits[*w.Unit] {
			return Weather{}, pathErr(path+".unit", "%q is not celsius or fahrenheit", *w.Unit)
		}
		out.Unit = *w.Unit
	}
	if w.Interval != nil {
		interval, err := time.ParseDuration(*w.Interval)
		if err != nil {
			return Weather{}, pathErr(path+".interval", "%q is not a duration such as 15m", *w.Interval)
		}
		if interval <= 0 {
			return Weather{}, pathErr(path+".interval", "%v is not positive", interval)
		}
		out.Interval = interval
	}
	if w.Location != nil {
		label, err := weatherPlaceLabel(*w.Location, path+".location")
		if err != nil {
			return Weather{}, err
		}
		if label != "" && !out.Configured {
			return Weather{}, pathErr(path+".location", "requires a configured city or coordinates")
		}
		out.Location = label
	}
	return out, nil
}

func applyNightLight(base NightLight, w wireNightLight, path string) (NightLight, error) {
	out := base
	if w.Mode != nil {
		out.Mode = *w.Mode
	}
	if w.NightKelvin != nil {
		out.NightKelvin = *w.NightKelvin
	}
	if w.DayKelvin != nil {
		out.DayKelvin = *w.DayKelvin
	}
	if w.TransitionMinutes != nil {
		out.TransitionMinutes = *w.TransitionMinutes
	}
	if w.Start != nil {
		out.Start = *w.Start
	}
	if w.End != nil {
		out.End = *w.End
	}
	if err := validateNightLight(out, path); err != nil {
		return NightLight{}, err
	}
	return out, nil
}

// ValidateNightLight applies the same trust-boundary rules used by config
// loading to a Settings or IPC candidate.
func ValidateNightLight(n NightLight) error { return validateNightLight(n, "night-light") }

func validateNightLight(n NightLight, path string) error {
	switch n.Mode {
	case NightLightModeOff, NightLightModeSunset, NightLightModeCustom, NightLightModeAlways:
	default:
		return pathErr(path+".mode", "%q is not off, sunset, custom or always", n.Mode)
	}
	if n.NightKelvin < 2500 || n.NightKelvin > 6000 || n.NightKelvin%100 != 0 {
		return pathErr(path+".night_kelvin", "%d is outside 2500 through 6000 in steps of 100", n.NightKelvin)
	}
	if n.DayKelvin < 4500 || n.DayKelvin > 6500 || n.DayKelvin%100 != 0 {
		return pathErr(path+".day_kelvin", "%d is outside 4500 through 6500 in steps of 100", n.DayKelvin)
	}
	if n.DayKelvin < n.NightKelvin {
		return pathErr(path+".day_kelvin", "%d must be at least night_kelvin (%d)", n.DayKelvin, n.NightKelvin)
	}
	switch n.TransitionMinutes {
	case 0, 15, 30, 60:
	default:
		return pathErr(path+".transition_minutes", "%d is not 0, 15, 30 or 60", n.TransitionMinutes)
	}
	if !validClock(n.Start) {
		return pathErr(path+".start", "%q must be HH:MM in 24-hour time", n.Start)
	}
	if !validClock(n.End) {
		return pathErr(path+".end", "%q must be HH:MM in 24-hour time", n.End)
	}
	if n.Start == n.End {
		return pathErr(path+".end", "must differ from start")
	}
	return nil
}

func validClock(v string) bool {
	if len(v) != len("15:04") {
		return false
	}
	_, err := time.Parse("15:04", v)
	return err == nil
}

// weatherPlaceLabel validates a free-text place label: bounded, and free of
// control characters, so a stray newline cannot reach a rendered surface.
func weatherPlaceLabel(value, path string) (string, error) {
	if len(value) > maxWeatherLocationBytes {
		return "", pathErr(path, "is %d bytes, over the %d-byte limit", len(value), maxWeatherLocationBytes)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", pathErr(path, "carries a control character")
		}
	}
	return value, nil
}

const mprisNamePrefix = "org.mpris.MediaPlayer2."

func isMPRISName(name string) bool {
	if len(name) > 255 || !strings.HasPrefix(name, mprisNamePrefix) {
		return false
	}
	suffix := name[len(mprisNamePrefix):]
	if suffix == "" {
		return false
	}
	start := true
	for i := 0; i < len(suffix); i++ {
		c := suffix[i]
		if c == '.' {
			if start {
				return false
			}
			start = true
			continue
		}
		if start {
			if !isBusNameStart(c) {
				return false
			}
			start = false
			continue
		}
		if !isBusNameChar(c) {
			return false
		}
	}
	return !start
}

func isBusNameStart(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func isBusNameChar(c byte) bool {
	return isBusNameStart(c) || c >= '0' && c <= '9'
}

// applySounds resolves the sounds block over its defaults.
func applySounds(w wireSounds, path string) (Sounds, error) {
	out := defaultSounds()
	if w.Notification != nil {
		out.Notification = *w.Notification
	}
	if w.Volume != nil {
		if *w.Volume < SoundsVolumeMin || *w.Volume > SoundsVolumeMax {
			return Sounds{}, pathErr(path+".volume", "%d is outside %d through %d", *w.Volume, SoundsVolumeMin, SoundsVolumeMax)
		}
		out.Volume = *w.Volume
	}
	return out, nil
}

// applyDisplays resolves the displays block. The path has to be absolute: it
// is handed to the compositor as a configuration root and to the shell's own
// include, where a relative path would resolve against two different
// directories.
func applyDisplays(base Displays, w wireDisplays, path string) (Displays, error) {
	for _, field := range []struct {
		name   string
		source *string
		target *string
	}{
		{"niri-config-path", w.NiriConfigPath, &base.NiriConfigPath},
		{"sysc-config-path", w.SyscConfigPath, &base.SyscConfigPath},
	} {
		if field.source == nil {
			continue
		}
		p := *field.source
		if p != "" && !filepath.IsAbs(p) {
			return base, pathErr(path+"."+field.name, "%q is not an absolute path", p)
		}
		if p != "" {
			p = filepath.Clean(p)
		}
		*field.target = p
	}
	return base, nil
}

// applyMonitor resolves the monitor block over its defaults. A colour must be
// a theme role name: an unknown one is refused like any other invalid value
// rather than painted as a default the user did not ask for.
func applyMonitor(w wireMonitor, path string) (Monitor, error) {
	out := defaultMonitor()
	if w.Refresh != nil {
		if *w.Refresh < 1 || *w.Refresh > 10 {
			return Monitor{}, pathErr(path+".refresh", "%d is outside 1 through 10", *w.Refresh)
		}
		out.Refresh = *w.Refresh
	}
	for _, f := range []struct {
		key string
		in  *string
		out *string
	}{
		{"sort_column_background", w.SortBackground, &out.SortBackground},
		{"sort_column_color", w.SortColor, &out.SortColor},
		{"hover_background", w.HoverBackground, &out.HoverBackground},
		{"hover_color", w.HoverColor, &out.HoverColor},
	} {
		if f.in == nil {
			continue
		}
		if !theme.ValidColorRole(*f.in) {
			return Monitor{}, pathErr(path+"."+f.key, "%q is not a theme colour role", *f.in)
		}
		*f.out = *f.in
	}
	if w.ShowApps != nil {
		out.ShowApps = *w.ShowApps
	}
	if w.ShowProcesses != nil {
		out.ShowProcesses = *w.ShowProcesses
	}
	return out, nil
}

func applyMedia(w wireMedia, path string) (Media, error) {
	out := Media{}
	if w.Preferred != nil {
		if *w.Preferred != "" && !isMPRISName(*w.Preferred) {
			return Media{}, pathErr(path+".preferred", "%q is not an MPRIS well-known name", *w.Preferred)
		}
		out.Preferred = *w.Preferred
	}
	seen := make(map[string]struct{}, len(w.Blacklist))
	for i, name := range w.Blacklist {
		field := fmt.Sprintf("%s.blacklist[%d]", path, i)
		if !isMPRISName(name) {
			return Media{}, pathErr(field, "%q is not an MPRIS well-known name", name)
		}
		if _, ok := seen[name]; ok {
			return Media{}, pathErr(field, "%q appears more than once", name)
		}
		seen[name] = struct{}{}
		out.Blacklist = append(out.Blacklist, name)
	}
	return out, nil
}

func applyApplicationPreferences(w wireApplicationPreferences, path string) (ApplicationPreferences, error) {
	validate := func(field string, ids []string) error {
		if len(ids) > maxApplicationPreferenceIDs {
			return pathErr(path+"."+field, "has more than %d desktop IDs", maxApplicationPreferenceIDs)
		}
		seen := make(map[string]struct{}, len(ids))
		for i, id := range ids {
			itemPath := fmt.Sprintf("%s.%s[%d]", path, field, i)
			if !validApplicationDesktopID(id) {
				return pathErr(itemPath, "%q is not a valid desktop ID", id)
			}
			if _, ok := seen[id]; ok {
				return pathErr(itemPath, "%q appears more than once", id)
			}
			seen[id] = struct{}{}
		}
		return nil
	}
	if err := validate("favourites", w.Favourites); err != nil {
		return ApplicationPreferences{}, err
	}
	if err := validate("hidden", w.Hidden); err != nil {
		return ApplicationPreferences{}, err
	}
	favouriteIDs := make(map[string]struct{}, len(w.Favourites))
	for _, id := range w.Favourites {
		favouriteIDs[id] = struct{}{}
	}
	for i, id := range w.Hidden {
		if _, ok := favouriteIDs[id]; ok {
			return ApplicationPreferences{}, pathErr(fmt.Sprintf("%s.hidden[%d]", path, i), "%q also appears in favourites", id)
		}
	}
	out := ApplicationPreferences{
		Favourites: slices.Clone(w.Favourites),
		Hidden:     slices.Clone(w.Hidden),
	}
	if w.DefaultTerminal != nil {
		if !validApplicationDesktopID(*w.DefaultTerminal) {
			return ApplicationPreferences{}, pathErr(path+".default-terminal", "%q is not a valid desktop ID", *w.DefaultTerminal)
		}
		out.DefaultTerminal = *w.DefaultTerminal
	}
	return out, nil
}

// requireWeatherWhenUsed is the configuration's one cross-section rule: a
// weather widget needs coordinates, and they live in a different block.
//
// Without this the widget would render an error forever because of a block the
// user was never told to write. Every override is checked too, because an
// override can introduce the widget on one output alone.
func requireWeatherWhenUsed(cfg Config) error {
	if cfg.Weather.Configured {
		return nil
	}
	bars := []Bar{cfg.Bar}
	for _, o := range cfg.Outputs {
		bars = append(bars, o.Bar)
	}
	for _, bar := range bars {
		for _, section := range [][]Item{bar.Left, bar.Center, bar.Right} {
			for _, item := range flattenItems(section) {
				if item.ID == "weather" {
					return pathErr("weather.latitude",
						"is required because a weather widget is configured")
				}
			}
		}
	}
	return nil
}

// flattenItems yields every item in a section, descending one level into a
// group so cross-section rules cannot be evaded by nesting.
func flattenItems(section []Item) []Item {
	out := make([]Item, 0, len(section))
	for _, item := range section {
		// The group itself is yielded as well as its members. It used to be
		// dropped, which meant consistentInstances had never seen a group and
		// could not have caught a duplicate group id. Its other caller,
		// requireWeatherWhenUsed, matches on item.ID == "weather" and is
		// indifferent to the extra wrapper.
		out = append(out, item)
		if item.ID == "group" {
			out = append(out, item.Items...)
		}
	}
	return out
}

func applyBar(base Bar, w wireBar, path string) (Bar, error) {
	out := base
	if w.Enabled != nil {
		out.Enabled = *w.Enabled
	}
	if w.Edge != nil {
		supported, known := supportedEdges[*w.Edge]
		if !known {
			return Bar{}, pathErr(path+".edge", "%q is not one of top, bottom, left, right", *w.Edge)
		}
		if !supported {
			return Bar{}, pathErr(path+".edge",
				"%q is not supported in this milestone; use top or bottom", *w.Edge)
		}
		out.Edge = *w.Edge
	}
	if w.Height != nil {
		out.Height = *w.Height
	}
	if w.Gap != nil {
		// A gap with no height moves the bar rather than shrinking it: the
		// body the base drew stays, and the height grows by the new gap.
		if w.Height == nil {
			out.Height = base.Height - 2*base.Gap + 2**w.Gap
		}
		out.Gap = *w.Gap
	}
	if w.Reserve != nil {
		// Copied rather than aliased: the wire value is scratch, and a stated
		// zero must stay distinguishable from an absent field.
		v := *w.Reserve
		out.Reserve = &v
	}
	if w.Padding != nil {
		out.Padding = *w.Padding
	}
	if w.Spacing != nil {
		out.Spacing = *w.Spacing
	}
	if w.Style != nil {
		if !slices.Contains(BarStyles, *w.Style) {
			return Bar{}, pathErr(path+".style", "%q is not one of frosted, solid, islands", *w.Style)
		}
		out.Style = *w.Style
	}
	if w.Shape != nil {
		if !slices.Contains(BarShapes, *w.Shape) {
			return Bar{}, pathErr(path+".shape", "%q is not one of attached, floating", *w.Shape)
		}
		out.Shape = *w.Shape
	}
	for _, o := range []struct {
		key string
		in  *int
		out *int
	}{{"frost-opacity", w.Frost, &out.FrostOpacity}, {"pill-opacity", w.Pill, &out.PillOpacity}} {
		if o.in == nil {
			continue
		}
		if *o.in < theme.OpacityMinFrost || *o.in > theme.OpacityMax {
			return Bar{}, pathErr(path+"."+o.key, "%d is outside %d through %d", *o.in, theme.OpacityMinFrost, theme.OpacityMax)
		}
		*o.out = *o.in
	}
	if w.Font != nil {
		if w.Font.Family != nil {
			out.FontFamily = *w.Font.Family
		}
		if w.Font.Size != nil {
			out.FontSize = *w.Font.Size
		}
	}
	if w.Items != nil {
		var err error
		if out.Left, err = items(w.Items.Left, out.Left, path+".items.left"); err != nil {
			return Bar{}, err
		}
		if out.Center, err = items(w.Items.Center, out.Center, path+".items.center"); err != nil {
			return Bar{}, err
		}
		if out.Right, err = items(w.Items.Right, out.Right, path+".items.right"); err != nil {
			return Bar{}, err
		}
	}
	return out, validateBar(out, path)
}

// validateBar enforces every range rule, reporting the field path that failed.
func validateBar(b Bar, path string) error {
	if b.Gap < 0 {
		return pathErr(path+".gap", "%d is negative", b.Gap)
	}
	if body := b.Body(); body <= 0 {
		return pathErr(path+".height",
			"%d with gap %d leaves a body of %d; the minimum is %d",
			b.Height, b.Gap, body, 2*b.Gap+1)
	}
	if b.Reserve != nil && *b.Reserve < 0 {
		return pathErr(path+".reserve", "%d is negative", *b.Reserve)
	}
	if b.Padding < 0 {
		return pathErr(path+".padding", "%d is negative", b.Padding)
	}
	if b.Spacing < 0 {
		return pathErr(path+".spacing", "%d is negative", b.Spacing)
	}
	if b.FontSize <= 0 {
		return pathErr(path+".font.size", "%d is not positive", b.FontSize)
	}
	// An instance id namespaces one placement's settings. Two placements on
	// one bar sharing an id would silently share values, which is the opposite
	// of what the id exists for.
	seen := make(map[string]struct{})
	for _, section := range [][]Item{b.Left, b.Center, b.Right} {
		for _, it := range section {
			if it.ID != "plugin" {
				continue
			}
			if _, dup := seen[it.Instance]; dup {
				return pathErr(path, "plugin instance %q is placed more than once", it.Instance)
			}
			seen[it.Instance] = struct{}{}
		}
	}
	return nil
}

// items resolves one section, rejecting the whole candidate on the first
// failure and naming its exact field path.
func items(supplied *[]wireItem, base []Item, path string) ([]Item, error) {
	if supplied == nil {
		return base, nil
	}
	out := make([]Item, 0, len(*supplied))
	for i, w := range *supplied {
		item, err := resolveItem(w, fmt.Sprintf("%s[%d]", path, i))
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// resolvePlacement validates a "plugin" item: the slot that says which
// external plugin widget fills this position on the bar.
//
// It resolves no plugin. A placement is written before the plugin starts, can
// outlive an uninstall, and must survive both, so this checks that the three
// identifiers are well formed and leaves existence to the host.
func resolvePlacement(w wireItem, path string) (Item, error) {
	for _, unwanted := range []struct {
		name string
		set  bool
	}{
		{"format", w.Format != nil}, {"max-width", w.MaxWidth != nil},
		{"scroll", w.Scroll != nil},
		{"display", w.Display != nil}, {"interval", w.Interval != nil},
		{"path", w.Path != nil}, {"device", w.Device != nil},
		{"interface", w.Interface != nil}, {"direction", w.Direction != nil},
		{"show-condition", w.ShowCondition != nil},
		{"label", w.Label != nil}, {"warn-below", w.WarnBelow != nil},
	} {
		if unwanted.set {
			return Item{}, pathErr(path+"."+unwanted.name,
				"is a built-in widget option and is not accepted on a plugin placement")
		}
	}

	item := Item{ID: "plugin"}
	for _, f := range []struct {
		name  string
		value *string
		dest  *string
		valid func(string) bool
		kind  string
	}{
		{"plugin", w.Plugin, &item.Plugin, v1.ValidPluginID, "a plugin id"},
		{"entry", w.Entry, &item.Entry, v1.ValidEntryID, "a widget entry id"},
		{"instance", w.Instance, &item.Instance, v1.ValidEntryID, "an instance id"},
	} {
		if f.value == nil {
			return Item{}, pathErr(path+"."+f.name, "is required on a plugin placement")
		}
		if !f.valid(*f.value) {
			return Item{}, pathErr(path+"."+f.name, "%q is not %s", *f.value, f.kind)
		}
		*f.dest = *f.value
	}
	return item, nil
}

// resolveItem validates one item and fills in its defaults. An option supplied
// on an item that does not accept it is an error rather than a silently
// ignored field, so a misplaced setting is visible.
func resolveItem(w wireItem, path string) (Item, error) {
	if _, ok := knownItems[w.ID]; !ok {
		return Item{}, pathErr(path, "%q is not a known item", w.ID)
	}
	if w.ID == "plugin" {
		return resolvePlacement(w, path)
	}
	if w.Scroll != nil {
		switch w.ID {
		case "workspace":
			return Item{}, pathErr(path+".scroll", "is reserved for workspace cycling")
		case "group":
			return Item{}, pathErr(path+".scroll", "belongs to a group member")
		}
		if !validBarScrollAction(*w.Scroll) {
			return Item{}, pathErr(path+".scroll", "%q is not one of none, volume, brightness", *w.Scroll)
		}
	}
	for _, misplaced := range []struct {
		name string
		set  bool
	}{{"plugin", w.Plugin != nil}, {"entry", w.Entry != nil}} {
		if misplaced.set {
			return Item{}, pathErr(path+"."+misplaced.name,
				"is accepted only on a plugin placement, not on %q", w.ID)
		}
	}
	item := Item{ID: w.ID}

	// An instance id is accepted on every item, including a group. It is what
	// makes one widget addressable: without it two clocks on one bar are
	// indistinguishable, and a per-widget option write reaches every widget of
	// that type. Ids are minted lazily by whatever addresses the widget, so an
	// absent one is the normal case and not a default to fill in. The rule is
	// the placement's rule, so the vocabulary stays one vocabulary.
	//
	// Validated here so a malformed id is reported with the other field
	// errors, but applied at the end -- see the assignment before the return.
	var instance string
	if w.Instance != nil {
		if !v1.ValidEntryID(*w.Instance) {
			return Item{}, pathErr(path+".instance", "%q is not an instance id", *w.Instance)
		}
		instance = *w.Instance
	}

	if w.Items != nil && w.ID != "group" {
		return Item{}, pathErr(path+".items", "is accepted only on a group, not on %q", w.ID)
	}
	if w.ID == "group" {
		if w.Items == nil || len(*w.Items) == 0 {
			return Item{}, pathErr(path+".items", "a group needs at least one item")
		}
		for i, nested := range *w.Items {
			// One level only. A nested group would paint a capsule inside a
			// capsule, which the design rejected after the workspace row
			// showed two surfaces reading as one blob.
			if nested.ID == "group" {
				return Item{}, pathErr(fmt.Sprintf("%s.items[%d]", path, i), "a group may not contain a group")
			}
			member, err := resolveItem(nested, fmt.Sprintf("%s.items[%d]", path, i))
			if err != nil {
				return Item{}, err
			}
			item.Items = append(item.Items, member)
		}
		item.Instance = instance
		return item, nil
	}

	if w.Format != nil && w.ID != "clock" {
		return Item{}, pathErr(path+".format", "is accepted only on a clock, not on %q", w.ID)
	}
	if w.MaxWidth != nil && w.ID != "window-title" && w.ID != "weather" {
		return Item{}, pathErr(path+".max-width", "is accepted only on a window-title, not on %q", w.ID)
	}
	if w.ShowCondition != nil && w.ID != "weather" {
		return Item{}, pathErr(path+".show-condition",
			"is accepted only on a weather widget, not on %q", w.ID)
	}
	if w.Label != nil && w.ID != "battery" {
		return Item{}, pathErr(path+".label",
			"is accepted only on a battery widget, not on %q", w.ID)
	}
	if w.WarnBelow != nil && w.ID != "battery" {
		return Item{}, pathErr(path+".warn-below",
			"is accepted only on a battery widget, not on %q", w.ID)
	}
	if !isMetric(w.ID) {
		for _, unwanted := range []struct {
			name string
			set  bool
		}{
			{"display", w.Display != nil},
			{"path", w.Path != nil},
			{"device", w.Device != nil},
			{"interface", w.Interface != nil},
			{"direction", w.Direction != nil},
		} {
			if unwanted.set {
				return Item{}, pathErr(path+"."+unwanted.name,
					"is accepted only on a metric item, not on %q", w.ID)
			}
		}
	}
	// interval is accepted on the metric items and on battery, which is also
	// sampled. The selectors below stay rejected on battery.
	if w.Interval != nil && !isMetric(w.ID) && w.ID != "battery" {
		return Item{}, pathErr(path+".interval",
			"is accepted only on a sampled item, not on %q", w.ID)
	}

	switch w.ID {
	case "clock":
		item.Format = defaultClockFormat
		if w.Format != nil {
			item.Format = *w.Format
		}
		boundary, err := clockBoundary(item.Format)
		if err != nil {
			return Item{}, pathErr(path+".format", "%s", err)
		}
		item.Boundary = boundary
	case "window-title":
		item.MaxWidth = defaultTitleMaxWidth
		if w.MaxWidth != nil {
			if *w.MaxWidth <= 0 {
				return Item{}, pathErr(path+".max-width", "%d is not positive", *w.MaxWidth)
			}
			item.MaxWidth = *w.MaxWidth
		}
	default:
		// The metric ids come from isMetric, the one predicate the writer also
		// uses. Two hand-kept lists is how gpu and temperature ended up on the
		// loader's and not the writer's, and every write dropped their state.
		if !isMetric(w.ID) {
			break
		}
		resolved, err := resolveMetric(w, path)
		if err != nil {
			return Item{}, err
		}
		item = resolved
	case "weather":
		if w.ShowCondition != nil {
			item.ShowCondition = *w.ShowCondition
		}
		if w.MaxWidth != nil {
			if *w.MaxWidth <= 0 {
				return Item{}, pathErr(path+".max-width", "%d is not positive", *w.MaxWidth)
			}
			item.MaxWidth = *w.MaxWidth
		}
	case "battery":
		item.Label = defaultBatteryLabel
		item.WarnBelow = defaultBatteryWarnBelow
		// A battery is a sampled source, so it carries an interval like the
		// metric items do. Without this the lease in Task 5 would be acquired
		// at zero and rejected as non-positive, and the bar would fail to
		// build.
		item.Interval = defaultBatteryInterval
		if w.Interval != nil {
			interval, err := time.ParseDuration(*w.Interval)
			if err != nil {
				return Item{}, pathErr(path+".interval",
					"%q is not a duration such as 30s", *w.Interval)
			}
			if interval <= 0 {
				return Item{}, pathErr(path+".interval", "%v is not positive", interval)
			}
			item.Interval = interval
		}
		if w.Label != nil {
			if !batteryLabels[*w.Label] {
				return Item{}, pathErr(path+".label",
					"%q is not one of percent, time, rate, none", *w.Label)
			}
			item.Label = *w.Label
		}
		if w.WarnBelow != nil {
			if *w.WarnBelow < 1 || *w.WarnBelow > 99 {
				return Item{}, pathErr(path+".warn-below",
					"%d is outside 1 through 99", *w.WarnBelow)
			}
			item.WarnBelow = *w.WarnBelow
		}
	}
	// Applied last, deliberately. The metric branch replaces the accumulated
	// item wholesale with resolveMetric's own, so anything set before the
	// switch is discarded for those seven ids -- which silently cost a nested
	// cpu widget its id. Setting identity after the switch means a branch that
	// rebuilds the item cannot drop it.
	if w.Scroll != nil {
		item.Scroll = BarScrollAction(*w.Scroll)
	}
	item.Instance = instance
	return item, nil
}

func validBarScrollAction(action string) bool {
	switch BarScrollAction(action) {
	case ScrollActionNone, ScrollActionVolume, ScrollActionBrightness:
		return true
	default:
		return false
	}
}

// resolveMetric validates one metric item and fills in its defaults.
//
// A selector naming an absent mount, device or interface is deliberately not
// an error here: devices are hot-plugged and interfaces come and go, so the
// widget validates as well-formed and renders the unavailable placeholder
// until its subject appears.
func resolveMetric(w wireItem, path string) (Item, error) {
	item := Item{
		ID:       w.ID,
		Display:  defaultMetricDisplay,
		Interval: defaultMetricInterval,
	}

	if w.Display != nil {
		switch *w.Display {
		case "text", "graph":
		case "radial":
			if rateSources[w.ID] {
				return Item{}, pathErr(path+".display",
					"a radial gauge needs a full scale, which the rate source %q has none", w.ID)
			}
		case "meter":
			if rateSources[w.ID] {
				return Item{}, pathErr(path+".display",
					"a meter needs a full scale, which the rate source %q has none", w.ID)
			}
		default:
			return Item{}, pathErr(path+".display",
				"%q is not one of text, meter, graph, radial", *w.Display)
		}
		item.Display = *w.Display
	}

	if w.Interval != nil {
		interval, err := time.ParseDuration(*w.Interval)
		if err != nil {
			return Item{}, pathErr(path+".interval", "%q is not a duration such as 2s", *w.Interval)
		}
		if interval <= 0 {
			return Item{}, pathErr(path+".interval", "%v is not positive", interval)
		}
		item.Interval = interval
	}

	// Each selector is required on exactly one id and rejected on the others,
	// so a path on a CPU widget cannot be silently ignored.
	if err := selector(w.Path, w.ID, "filesystem", path+".path", &item.Path); err != nil {
		return Item{}, err
	}
	if err := selector(w.Device, w.ID, "block", path+".device", &item.Device); err != nil {
		return Item{}, err
	}
	if err := selector(w.Interface, w.ID, "network", path+".interface", &item.Interface); err != nil {
		return Item{}, err
	}

	switch w.ID {
	case "block":
		item.Direction = "read"
		if w.Direction != nil {
			if !blockDirections[*w.Direction] {
				return Item{}, pathErr(path+".direction",
					"%q is not one of read, write", *w.Direction)
			}
			item.Direction = *w.Direction
		}
	case "network":
		item.Direction = "rx"
		if w.Direction != nil {
			if !networkDirections[*w.Direction] {
				return Item{}, pathErr(path+".direction", "%q is not one of rx, tx", *w.Direction)
			}
			item.Direction = *w.Direction
		}
	default:
		if w.Direction != nil {
			return Item{}, pathErr(path+".direction",
				"is accepted only on block and network, not on %q", w.ID)
		}
	}
	return item, nil
}

// selector requires an option on the one id that needs it and rejects it
// elsewhere. A machine has many mounts, devices and interfaces, so there is no
// defensible default and the option cannot be optional.
func selector(supplied *string, id, wantID, path string, dest *string) error {
	if id != wantID {
		if supplied != nil {
			return pathErr(path, "is accepted only on %q, not on %q", wantID, id)
		}
		return nil
	}
	// Trimmed before the emptiness check: " " is a typo, not a mount point, and
	// accepting it would load a widget that waits forever for a subject that
	// cannot exist.
	if supplied == nil || strings.TrimSpace(*supplied) == "" {
		return pathErr(path, "is required on %q", wantID)
	}
	*dest = strings.TrimSpace(*supplied)
	return nil
}

// clockProbeBase is a fixed instant in UTC, so boundary derivation is
// deterministic and independent of the machine's clock and zone.
var clockProbeBase = time.Date(2026, 8, 30, 15, 4, 5, 0, time.UTC)

// clockProbes ascend, so the first one that changes the rendered text names
// the resolution the layout displays. The long tail exists to distinguish a
// legitimately coarse layout such as "January 2006" from a typo.
var clockProbes = []time.Duration{
	time.Second, time.Minute, time.Hour,
	24 * time.Hour, 32 * 24 * time.Hour, 400 * 24 * time.Hour,
}

// clockBoundary reports how often a layout's text can change.
//
// time.Format never returns an error, so a layout cannot be validated by
// parsing it; it can be validated by observing it. A layout that renders
// identically at every probe does not depend on the time at all, which is what
// a non-layout such as "HH:MM" does.
//
// The result is capped at one minute even for a daily layout. Truncating to a
// day would truncate to UTC midnight rather than local midnight, so a date
// would flip at the wrong moment and break across a daylight-saving change.
// Re-rendering once a minute and detecting no change is correct and needs no
// calendar arithmetic.
func clockBoundary(layout string) (time.Duration, error) {
	base := clockProbeBase.Format(layout)
	for _, probe := range clockProbes {
		if clockProbeBase.Add(probe).Format(layout) == base {
			continue
		}
		if probe == time.Second {
			return time.Second, nil
		}
		return time.Minute, nil
	}
	return 0, fmt.Errorf(
		"%q does not change with time; a Go layout uses a reference instant such as 15:04", layout)
}

// applyTheme resolves the composition: the named preset reseeds every axis,
// then each explicit field overrides the one it names. A file that names no
// preset keeps the standard one, which is what makes an existing file load
// unchanged.
func applyTheme(base Theme, w wireTheme, path string) (Theme, error) {
	out := base
	if w.Preset != nil {
		p := theme.Preset(*w.Preset)
		comp, ok := theme.PresetComposition(p)
		if !ok {
			return Theme{}, pathErr(path+".preset",
				"%q is not one of standard, compact, expressive", *w.Preset)
		}
		out.Preset = p
		out.Composition = comp
	}
	if w.Density != nil {
		d := theme.Density(*w.Density)
		if _, ok := theme.MetricsFor(d); !ok {
			return Theme{}, pathErr(path+".density",
				"%q is not one of mini, compact, default, comfortable, spacious", *w.Density)
		}
		out.Density = d
	}
	if w.Motion != nil {
		m := theme.MotionStyle(*w.Motion)
		if m != theme.MotionStandard && m != theme.MotionExpressive {
			return Theme{}, pathErr(path+".motion",
				"%q is not one of standard, expressive", *w.Motion)
		}
		out.Motion = m
	}
	if w.Elevation != nil {
		e := theme.Elevation(*w.Elevation)
		switch e {
		case theme.ElevationNone, theme.ElevationSubtle, theme.ElevationStandard:
		default:
			return Theme{}, pathErr(path+".elevation",
				"%q is not one of none, subtle, standard", *w.Elevation)
		}
		out.Elevation = e
	}
	if w.FrameCap != nil {
		c := theme.RepaintCap(*w.FrameCap)
		if !slices.Contains(theme.RepaintCaps(), c) {
			return Theme{}, pathErr(path+".frame-cap",
				"%q is not one of display, 60, 90, 120", *w.FrameCap)
		}
		out.FrameCap = c
	}
	// A bool has no range to check, so it takes no row in the table below.
	if w.BlurBehind != nil {
		out.BlurBehind = *w.BlurBehind
	}
	if w.Glass != nil {
		m := theme.GlassMaterial(*w.Glass)
		if !slices.Contains(theme.GlassMaterialNames(), *w.Glass) {
			return Theme{}, pathErr(path+".glass", "%q is not one of %s",
				*w.Glass, strings.Join(theme.GlassMaterialNames(), ", "))
		}
		out.Glass = m
	}
	for _, f := range []struct {
		key      string
		supplied *string
		dest     *string
	}{
		{"font-family", w.FontFamily, &out.FontFamily},
		{"mono-font-family", w.MonoFontFamily, &out.MonoFontFamily},
	} {
		if f.supplied == nil {
			continue
		}
		if *f.supplied == "" {
			return Theme{}, pathErr(path+"."+f.key, "is empty")
		}
		*f.dest = *f.supplied
	}
	for _, f := range []struct {
		key      string
		supplied *int
		dest     *int
		min, max int
	}{
		{"font-scale", w.FontScale, &out.FontScale, theme.FontScaleMin, theme.FontScaleMax},
		{"font-weight", w.FontWeight, &out.FontWeight, theme.FontWeightMin, theme.FontWeightMax},
		{"radius", w.Radius, &out.Radius, theme.RadiusMin, theme.RadiusMax},
		// The parallel ladder for interactive elements, bounded like its
		// sibling because it is the same kind of measurement.
		{"input-radius", w.InputRadius, &out.InputRadius, theme.RadiusMin, theme.RadiusMax},
		{"motion-speed", w.MotionSpeed, &out.MotionSpeed, theme.SpeedMin, theme.SpeedMax},
		{"bar-opacity", w.BarOpacity, &out.BarOpacity, theme.OpacityMin, theme.OpacityMax},
		// Panels take the blurred floor so the axis can reach it at all;
		// opacityAlpha still clamps back to OpacityMin without a backdrop.
		{"panel-opacity", w.PanelOpacity, &out.PanelOpacity, theme.OpacityMinBlurred, theme.OpacityMax},
		{"overlay-opacity", w.OverlayOpacity, &out.OverlayOpacity, theme.OpacityMin, theme.OpacityMax},
		{"blur-radius", w.BlurRadius, &out.BlurRadius, theme.BlurRadiusMin, theme.BlurRadiusMax},
		{"glass-intensity", w.GlassIntensity, &out.GlassIntensity, theme.GlassIntensityMin, theme.GlassIntensityMax},
	} {
		if f.supplied == nil {
			continue
		}
		if *f.supplied < f.min || *f.supplied > f.max {
			return Theme{}, pathErr(path+"."+f.key,
				"%d is outside %d..%d", *f.supplied, f.min, f.max)
		}
		*f.dest = *f.supplied
	}
	if err := out.Composition.Valid(); err != nil {
		return Theme{}, pathErr(path, "%v", err)
	}
	return out, nil
}

var themeSources = map[string]bool{"wallpaper": true, "hex": true, "stock": true, "palette": true, "custom": true}
var themeModes = map[string]bool{"dark": true, "light": true}
var osdPositions = map[string]bool{
	"top-left": true, "top-center": true, "top-right": true,
	"center-left": true, "center": true, "center-right": true,
	"bottom-left": true, "bottom-center": true, "bottom-right": true,
}

func applyThemeGen(base ThemeConfig, w wireThemeGen, path string) (ThemeConfig, error) {
	out := base
	if w.Source != nil {
		if !themeSources[*w.Source] {
			return ThemeConfig{}, pathErr(path+".source", "%q is not one of wallpaper, hex, stock, palette, custom", *w.Source)
		}
		out.Source = *w.Source
	}
	if w.Seed != nil {
		out.Seed = *w.Seed
	}
	if w.Scheme != nil {
		out.Scheme = *w.Scheme
	}
	if w.Mode != nil {
		if !themeModes[*w.Mode] {
			return ThemeConfig{}, pathErr(path+".mode", "%q is not one of dark, light", *w.Mode)
		}
		out.Mode = *w.Mode
	}
	if out.Source == "hex" && !colorPattern.MatchString(out.Seed) {
		return ThemeConfig{}, pathErr(path+".seed", "%q is not #RRGGBB or #RRGGBBAA", out.Seed)
	}
	if out.Source == "stock" {
		if _, ok := theme.StockSeed(out.Seed); !ok {
			return ThemeConfig{}, pathErr(path+".seed", "%q is not a known stock theme", out.Seed)
		}
	}
	if out.Source == "custom" && !theme.ValidSlug(out.Seed) {
		return ThemeConfig{}, pathErr(path+".seed", "%q is not a saved palette id", out.Seed)
	}
	return out, nil
}

func applyAccessibility(base Accessibility, w wireAccessibility) Accessibility {
	if w.ReducedMotion != nil {
		base.ReducedMotion = *w.ReducedMotion
	}
	if w.HighContrast != nil {
		base.HighContrast = *w.HighContrast
	}
	return base
}

func applySession(base Session, w wireSession) (Session, error) {
	if w.Locker != nil {
		base.Locker = *w.Locker
	}
	if w.PolkitAgent != nil {
		switch *w.PolkitAgent {
		case "auto", "on", "off":
			base.PolkitAgent = *w.PolkitAgent
		default:
			return Session{}, pathErr("session.polkit_agent", "%q is not auto, on, or off", *w.PolkitAgent)
		}
	}
	if w.Language != nil {
		base.Language = *w.Language
	}
	if base.Language != "" && !slices.Contains(i18n.Codes, base.Language) {
		return base, pathErr("session.language", "%q is not a supported language code", base.Language)
	}
	return base, nil
}

func applyIdle(base Idle, w wireIdle) (Idle, error) {
	out := base
	for _, f := range []struct {
		name string
		in   *string
		to   *time.Duration
	}{
		{"blank_ac", w.BlankAc, &out.BlankAc},
		{"blank_battery", w.BlankBattery, &out.BlankBattery},
		{"suspend_ac", w.SuspendAc, &out.SuspendAc},
		{"suspend_battery", w.SuspendBattery, &out.SuspendBattery},
		{"lock", w.Lock, &out.Lock},
	} {
		if f.in == nil {
			continue
		}
		d, err := time.ParseDuration(*f.in)
		if err != nil || d < 0 {
			return Idle{}, pathErr("idle."+f.name, "%q is not a duration such as 5m", *f.in)
		}
		*f.to = d
	}
	if w.MediaExempt != nil {
		out.MediaExempt = *w.MediaExempt
	}
	return out, nil
}

func applyWallpaper(base Wallpaper, w wireWallpaper, path string) (Wallpaper, error) {
	out := base
	if w.ImageDirectory != nil {
		out.ImageDirectory = *w.ImageDirectory
	}
	if w.VideoDirectory != nil {
		out.VideoDirectory = *w.VideoDirectory
	}
	if w.Scale != nil {
		out.Scale = *w.Scale
	}
	if w.Loop != nil {
		out.Loop = *w.Loop
	}
	if w.FPS != nil {
		out.FPS = *w.FPS
	}
	if w.Fade != nil {
		out.Fade = *w.Fade
	}
	if w.FadeDuration != nil {
		out.FadeDuration = *w.FadeDuration
	}
	if w.Hidden != nil {
		out.Hidden = *w.Hidden
	}
	if w.CycleEnabled != nil {
		out.CycleEnabled = *w.CycleEnabled
	}
	if w.CycleMode != nil {
		out.CycleMode = *w.CycleMode
	}
	if w.CycleInterval != nil {
		interval, err := time.ParseDuration(*w.CycleInterval)
		if err != nil {
			return Wallpaper{}, pathErr(path+".cycle_interval", "%q is not a duration such as 30m", *w.CycleInterval)
		}
		out.CycleInterval = interval
	}
	if w.CycleTime != nil {
		out.CycleTime = *w.CycleTime
	}
	if w.PauseCovered != nil {
		out.PauseCovered = *w.PauseCovered
	}
	if w.PauseLocked != nil {
		out.PauseLocked = *w.PauseLocked
	}
	if w.OnBattery != nil {
		out.OnBattery = *w.OnBattery
	}
	if w.LowBatteryPause != nil {
		out.LowBatteryPause = *w.LowBatteryPause
	}

	if !wallpaperScales[out.Scale] {
		return Wallpaper{}, pathErr(path+".scale", "%q is not a known scaling mode", out.Scale)
	}
	if !wallpaperFPS[out.FPS] {
		return Wallpaper{}, pathErr(path+".fps", "%d is not 30, 60, or 100", out.FPS)
	}
	if !wallpaperHidden[out.Hidden] {
		return Wallpaper{}, pathErr(path+".hidden", "%q is not a known hidden policy", out.Hidden)
	}
	if !wallpaperCycleModes[out.CycleMode] {
		return Wallpaper{}, pathErr(path+".cycle_mode", "%q is not interval or time", out.CycleMode)
	}
	if out.CycleInterval < time.Minute {
		return Wallpaper{}, pathErr(path+".cycle_interval", "%s is shorter than one minute", out.CycleInterval)
	}
	parsedCycleTime, err := time.Parse("15:04", out.CycleTime)
	if err != nil || parsedCycleTime.Format("15:04") != out.CycleTime {
		return Wallpaper{}, pathErr(path+".cycle_time", "%q is not a local time in HH:MM form", out.CycleTime)
	}
	if !wallpaperOnBattery[out.OnBattery] {
		return Wallpaper{}, pathErr(path+".on_battery", "%q is not a known battery policy", out.OnBattery)
	}
	if !wallpaperLowBattery[out.LowBatteryPause] {
		return Wallpaper{}, pathErr(path+".low_battery_pause", "%d is not off or 10, 15, 20, 25, or 30", out.LowBatteryPause)
	}
	if out.FadeDuration < 0 {
		return Wallpaper{}, pathErr(path+".fade_duration", "%v is negative", out.FadeDuration)
	}
	if out.ImageDirectory == "" || out.VideoDirectory == "" {
		return Wallpaper{}, pathErr(path, "the library directories cannot be empty")
	}
	return out, nil
}

func applyPanels(base Panels, w wirePanels, path string) (Panels, error) {
	out := base
	if w.Gap != nil {
		out.Gap = *w.Gap
	}
	if w.Padding != nil {
		out.Padding = *w.Padding
	}
	if w.OSD != nil {
		if !osdPositions[*w.OSD] {
			return Panels{}, pathErr(path+".osd", "%q is not a known position", *w.OSD)
		}
		out.OSD = *w.OSD
	}
	if w.OSDLockKeys != nil {
		out.OSDLockKeys = *w.OSDLockKeys
	}
	if out.Gap < 0 {
		return Panels{}, pathErr(path+".gap", "%d is negative", out.Gap)
	}
	if out.Padding < 0 {
		return Panels{}, pathErr(path+".padding", "%d is negative", out.Padding)
	}
	return out, nil
}
