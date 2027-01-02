package shell

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"os"
	"runtime/trace"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	launcher "github.com/Nomadcxx/sysc-launch"
	"github.com/Nomadcxx/sysc-notify/protocol"
	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/files"
	"github.com/Nomadcxx/sysc-shell/internal/onboarding"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland/layershell"
	"github.com/Nomadcxx/sysc-shell/internal/privado"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/settings"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	"github.com/Nomadcxx/sysc-shell/internal/wallpaper"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

const (
	keyboardExclusive = uint32(layershell.ZwlrLayerSurfaceV1KeyboardInteractivityExclusive)
	keyboardNone      = uint32(layershell.ZwlrLayerSurfaceV1KeyboardInteractivityNone)
	layerOverlay      = layershell.ZwlrLayerShellV1LayerOverlay

	keyEsc       = 1
	keyBackspace = 14
	keyTab       = 15
	keyEnter     = 28
	keySpace     = 57
	keyHome      = 102
	keyUp        = 103
	keyPageUp    = 104
	keyLeft      = 105
	keyRight     = 106
	keyEnd       = 107
	keyDown      = 108
	keyPageDown  = 109
	keyDelete    = 111
	keyF2        = 60

	btnLeft  = 272
	btnRight = 273

	// shieldQuietFor drops the press that mapped the overlay, so the click
	// that opened a panel cannot dismiss it through the fullscreen shield.
	shieldQuietFor = 400 * time.Millisecond
)

// Trigger is the placement hint for opening a panel on one output.
type Trigger struct {
	BarEdge      string
	BarZone      int
	Align        string
	OutW, OutH   int
	AnchorX      int
	AnchorY      int
	AnchorAction string
}

type settingsWriteChange struct {
	path  string
	value string
	reset bool
}

// PanelHost is one open panel: two surfaces' callbacks, content tree, focus,
// leases, and reveal state.
type PanelHost struct {
	// writeTimer is the pending settings write, if a field or slider has been
	// moved and has not settled yet.
	writeTimer *time.Timer
	// writeTimerGeneration invalidates callbacks from replaced or flushed timers.
	// Registry.mu guards it along with writeTimer.
	writeTimerGeneration uint64
	// settingsWriteRevision and settingsWriteChanges are guarded by
	// Registry.settingsWriteMu.
	settingsWriteRevision uint64
	settingsWriteChanges  []settingsWriteChange
	// powerSharp and powerGround are the whole output as the power menu opened
	// over it, and powerCaptureOutput the output rect they were taken at. The
	// menu crops them to the rect it occupies, so the compact card and the
	// full-screen scrim share one capture (sysc-2253). powerGroundFallback
	// paints the menu opaque when that capture cannot serve its rect: the
	// output changed geometry after the capture.
	powerSharp, powerGround *ui.Image
	powerCaptureOutput      ui.Rect
	powerGroundFallback     bool
	powerLockAvailable      bool
	powerLockLabel          string
	powerFullscreen         bool
	powerConfirm            string
	// powerFitScale is the scale the compact size was measured at.
	powerFitScale int
	// powerFailed is the action whose dispatch failed; errLabel holds why.
	powerFailed        string
	powerReturnSection string
	powerReturnName    string
	powerTrigger       Trigger
	sessionPending     bool
	sessionAttempt     uint64
	id                 PanelID
	output             uint32
	// filesOwner is the files session whose tree this host currently renders
	// (PanelFiles only, set at spawn and on rebuild). Teardown cancels a
	// pending pick only while the host belongs to the current session, so
	// reopening the panel on another output cannot cancel the session that
	// reopen just published.
	filesOwner    *filesSession
	filesClickKey string
	filesClickAt  time.Time
	filesClicks   int
	// openOrder selects the newest panel for outside dismissal.
	openOrder uint64
	// preferredMain is the panel's original bar-axis anchor before reflow.
	preferredMain int
	place         Placement
	// requestedPanel keeps a plugin panel's declared/latest requested body
	// size so output reflow can grow it again after a temporary fit.
	requestedPanel ui.Rect
	// sizedScale is the text scale the panel was sized for, so a change while
	// it is open resizes it before the larger text has to fit.
	sizedScale int
	// exiting marks a closed panel whose surface is still fading out.
	exiting bool
	// rect is the placed panel body in output coordinates, excluding joints.
	rect   ui.Rect
	root   *ui.Node
	focus  []*ui.Node
	roving ui.Roving
	leases []*services.Lease
	// subjectLeases hold the Control Centre's per-interface and per-device rate
	// rings. They are resolved from the first snapshot that names a subject and
	// kept until that subject disappears, so the chart does not hop.
	subjectLeases                                     []*services.Lease
	ccIface, ccDevice                                 string
	ccRootSource, ccRootDevice, ccRootSelectionSource string
	// monitorInterval is the interval the system monitor's leases were taken
	// at, so a reload that changes monitor.refresh can tell to re-lease.
	monitorInterval time.Duration
	// monitorIconRebuild is set while a coalesced rebuild for arriving icons
	// is scheduled.
	monitorIconRebuild bool
	shieldQuiet        time.Time
	// anim is this surface's one clock: every transition it runs shares it, so
	// frames are scheduled from a single place.
	anim        *animator
	stopAnim    chan struct{}
	stopOnce    sync.Once
	badgeCounts map[string]int
	theme       Theme
	// themeFrom is the palette this surface is fading out of. It is the theme
	// as it was rendering when the change arrived, not the last published one,
	// so a reload during a fade continues from what is on screen.
	themeFrom   Theme
	text        *render.TextRenderer
	fontFamily  string
	fontCatalog *registryFontCatalog
	// backdrop is the blurred capture of whatever sat behind this panel,
	// taken before either of its surfaces existed. Nil means no blur, and the
	// panel then paints over whatever the compositor shows, as it always has.
	backdrop *ui.Image
	// backdropSharp is the reduced pre-blur capture, present only when the
	// resolved material compares the two halves (auto-frost).
	backdropSharp *ui.Image
	// global is the output this panel's surface was opened on, which a
	// recapture request has to name.
	global uint32
	// lensPending is true between asking the platform for a fresh ground and
	// receiving it: one capture in flight per surface.
	lensPending bool
	// lensAt is when the last ground arrived, which the cadence measures from.
	lensAt time.Time
	// lensLast is the ground the still-frame skip compares a new frame against.
	lensLast *ui.Image
	// lensFrame is the live ground: a recaptured frame, painted only while the
	// ladder says it is current. It is separate from backdrop so that
	// degrading is a choice of which image to paint rather than a lost frame.
	lensFrame *ui.Image
	// lensFailures counts consecutive captures that never came back, which is
	// how the surface stops asking on a machine that cannot capture.
	lensFailures int
	// lensOursFrame is the shell's own pixels in the recaptured region, which
	// Unmix subtracts. Nil until that buffer is retained, and the ladder reads
	// nil as "the shell cannot account for itself": the recapture then contains
	// this panel, so the ground stays static rather than painting the panel
	// inside itself.
	lensOursFrame *ui.Image
	// paper is the sticky-note fill a floating plugin surface paints as its
	// ground; FillNone keeps the theme's panel ground.
	paper    ui.Fill
	logicalW int
	logicalH int
	scale120 int
	// mods is the modifier state the platform resolved with the latest key.
	mods ui.Mods
	// inputSerial is the serial of the latest key or pointer press this
	// surface handled, carried into a clipboard request so the platform can
	// claim the selection with it.
	inputSerial uint32
	// fieldDrag is the editor a primary press in a single-line field is
	// drag-selecting; nil when none is. The retained field, not a key, names
	// it: a panel search carries neither Key nor Action.
	fieldDrag *ui.Field
	// clickField, clickAt, clickX, clickY and clicks count presses on one
	// field for double- and triple-click selection.
	clickField     *ui.Field
	clickAt        time.Time
	clickX, clickY int
	clicks         int
	// barAdding names the lane whose add-a-widget list is open, empty when
	// none is. The list expands in place the way Menu does, because no
	// popup-over-panel surface exists.
	barAdding    string
	barAddFilter string
	// barDropHint is the current join target or insertion boundary. A drag
	// repaints when the answer changes and stays quiet when it does not.
	barDropHint barDropPreview
	// settingsScroll retains the settings body's scroll offset across a
	// rebuild. Every edit in the lane editor rebuilds the tree, and a fresh
	// tree starts at the top, so without this a drag or a remove threw the
	// user back to the first row and lost their place.
	settingsScroll int
	// settingsRailScroll retains the section list's offset across a rebuild.
	settingsRailScroll int
	// settingsRailRevealPending is a section that must be brought into view on
	// the next layout, including when an IPC open arrives before configure.
	settingsRailRevealPending string
	// displaysRevealPending brings a starting preview's Revert into view on
	// the next layout. It is set once per preview, so scrolling away from the
	// answer afterwards is not taken back.
	displaysRevealPending bool
	// Search results have their own body and keep a separate scroll offset, so
	// returning to the page restores the position the user left there.
	settingsSearchScroll int
	// settingsPage is the open section's page (settings redesign D1). Empty
	// means the section's first.
	settingsPage string
	// barPreview is the last bar preview that resolved, kept so a draft that
	// is mid-edit does not blank the Appearance page's preview.
	barPreview *ui.Image
	// barImages caches rendered bar pictures by the draft, width and scale
	// they were painted from. Building one scans system fonts; the
	// Appearance page cost 38 ms a rebuild on the Wayland owner without it.
	barImages map[string]*ui.Image
	// barCardImages keeps each option's last successful card image while its
	// current draft cannot be rendered.
	barCardImages map[string]*ui.Image
	// settingsScrollTop makes the next rebuild open the body at the top: a
	// page or section switch. rebuildPanel otherwise carries the old offset.
	settingsScrollTop bool
	// settingsSearchScrollTop resets results when the query changes without
	// moving the retained page offset.
	settingsSearchScrollTop bool
	// settingsTreeScale is the scale the settings tree was built at, so a
	// configure at another scale rebuilds it (its measured widths and the bar
	// pictures depend on it).
	settingsTreeScale int
	// headlineTreeScale is the scale a headline header row was measured at;
	// headlineMeasured says the tree has one. See headlineRowHeight.
	headlineTreeScale int
	headlineMeasured  bool
	// wallpaperTreeScale is the same for the wallpaper picker, which measures
	// its rail, path rule and decoding texture as it builds, and sizes its
	// preview decodes in physical pixels.
	wallpaperTreeScale int
	// pluginStoreTreeScale is the same for the plugin store, whose cards,
	// chip rows and wrapped text are measured as they are built.
	pluginStoreTreeScale int
	// onboardingTreeScale is the scale used when the wizard wrapped its copy.
	onboardingTreeScale int
	// pluginName resolves a plugin ID to its catalogue name for the bar
	// editor's rows (settings redesign D9). Set by barLaneStripFor; nil
	// falls back to the plugin ID.
	pluginName         func(id string) string
	focusVisible       bool
	pointerX, pointerY float64
	pointerKnown       bool
	sliderDragged      bool
	// builtSection is the section the current tree was built for.
	builtSection string
	pressed      string
	// pointer is the resolved hover/press state, kept as stable keys so it
	// survives the tree rebuilds that replace every node.
	pointer                  interaction
	drag                     ui.Drag
	lastAction               string
	hoverX, hoverY           int
	monthDelta               int
	errLabel                 string
	menu                     *Menu
	menuPath                 string
	menus                    map[string]*Menu
	settingsBrowseGeneration uint64
	settingsBrowsePath       string
	settingsBrowseDir        string
	settingsBrowseFocus      string
	settingsBrowsePending    bool
	settingsBrowseReady      bool
	settingsBrowseError      string
	sliderDrag               *ui.Node
	scrollDrag               *ui.Node
	stripDrag                stripDrag
	set                      *settings.Registry
	draft                    config.Config
	// barSelected is the chip the lane editor has selected, as the address
	// barRefAction encodes. barOutput is the output whose lanes are being
	// edited, empty for the shared bar (D7).
	barSelected       string
	barOutput         string
	query             string
	section           string
	pageDirection     int
	mediaLease        *services.Lease
	mediaSeekPending  *int64
	mediaSeekTrack    string
	layoutRequested   int
	layoutRequestSeq  uint64
	layoutUnavailable bool
	networkTab        string
	manualEntry       bool
	vpnExpanded       string          // the country whose cities are shown
	vpnOther          bool            // the Other connections page is open
	vpnSignIn         *privado.Server // the location the sign-in form is for
	vpnUser, vpnPass  *ui.Field
	vpnAdd            *services.VPNFile // the file the Add form is for
	vpnAdding         bool              // it was sent and has no answer yet
	vpnName           *ui.Field
	vpnRemoving       string // the profile whose row asks before removing it
	proxyState        vpnProxyState
	stopProxy         context.CancelFunc // set while the proxy is being checked
	manualSSID        *ui.Field
	manualSecurity    services.ManualSecurity
	// weatherTrying is set from "Try again" until the next reading arrives.
	weatherTrying      bool
	pendingSSID        string
	pendingSecretGen   uint64
	password           *ui.Field
	bluetoothInput     *ui.Field
	bluetoothPromptID  services.PromptID
	bluetoothDetails   services.DeviceID
	bluetoothForget    services.DeviceID
	bluetoothRetry     string
	bluetoothDiscovery bool
	search             *ui.Field
	fields             map[string]*ui.Field
	editors            map[string]*retainedEditor

	launcherResults  []launcher.Result
	launcherAppsOnly bool // launcherResults are all applications
	launcherSel      int
	launcherScroll   int
	// launcherActionsBack is set while the actions view shows: it holds the
	// results the view replaced, which Esc puts back.
	launcherActionsBack     *launcherSavedResults
	launcherHistoryBrowsing bool
	launcherHistoryCursor   int
	launcherHistoryDraft    string
	// launcherAttempt stamps the user's current launcher interaction; an
	// activation completion applies only while its stamp is still current.
	// launcherPendingAttempt is handed to the serialized service activation,
	// so a provider can drop a request superseded before its callback runs.
	launcherAttempt        uint64
	launcherPendingAttempt uint64
	// launcherAwaiting is set when a query is sent and cleared only by a
	// snapshot stamped with that query's launcherQueryGen. Until then the
	// rows on screen belong to the previous query, so activating one would
	// run something the field no longer asks for. A snapshot already queued
	// for the previous query must not clear the flag (gh #77, gh #90).
	launcherAwaiting bool
	launcherQueryGen uint64

	wallpaperSnap   wallpaper.Snapshot
	wallpaperDir    string
	wallpaperFilter wallpaper.Filter
	wallpaperOutput string
	// wallpaperCharge feeds the low-battery chip; -1 until a reading exists.
	wallpaperCharge  int
	wallpaperSel     int
	wallpaperFocused bool
	// wallpaperEffectTheme is the last sysc-Go palette picked on Terminal Art.
	wallpaperEffectTheme string
	// wallpaperMenu names the open chrome dropdown ("folder" or "palette"),
	// or is empty when none is. One field rather than a flag each keeps them
	// mutually exclusive: two lists open at once would each claim a slice of
	// the panel the grid was sized against.
	wallpaperMenu string
	// wallpaperPaletteSource and wallpaperPaletteSeed mirror cfg.ThemeGen so
	// the theme combobox can show what is pinned. They are snapshotted when
	// the tree is built, under Registry.mu, like wallpaperSnap.
	wallpaperPaletteSource string
	wallpaperPaletteSeed   string
	// wallpaperThemeErr mirrors Registry.themeErr for the picker's banners.
	wallpaperThemeErr string
	// wallsDraft is a local Settings edit buffer. It is never written to the
	// shell config; Apply sends only its dirty values to sysc-walls.
	wallsDraft      map[string]string
	wallsDirty      map[string]bool
	wallsDraftReady bool
	lockScreen      lockScreenUI

	pluginManagerTab string
	// palettes is the Palettes page state (custom palettes P12). Registry.mu.
	palettes                    paletteUI
	pluginManagerSourceWarning  bool
	pluginManagerRemoveConfirm  string
	pluginManagerError          string
	pluginSourceAddError        string
	pluginSourceRemoveConfirm   string
	pluginManagerExpanded       map[string]bool
	pluginUpdateAllNeedsConsent []string

	pluginStoreQuery          BrowseQuery
	pluginStoreSelected       string
	pluginStoreDetail         string
	pluginStoreConsent        *pluginStorePinnedConsent
	pluginStoreRemoveConfirm  bool
	pluginStoreRefreshErr     string
	pluginStoreDetailErr      string
	pluginStorePending        *pluginStorePendingOp
	pluginStoreDetailScroll   int
	pluginStoreScroll         int
	pluginStoreColumns        int
	pluginStoreRowHeight      int
	pluginStoreGridHeight     int
	pluginStoreConfigured     bool
	pluginStoreCategoriesOpen bool

	notifyFilter string
	notifyExpand string
	notifyMenu   bool

	profiles       []string
	profileActive  string
	profilesOK     bool
	profilePending bool

	audioTab        string
	mixerLease      *services.MixerLease
	pendingVol      map[int]int
	pendingMute     map[int]bool
	pendingAt       time.Time
	audioRouteSinks []services.AudioNode

	monitorPage      string
	processFilter    string
	processSort      string
	processDesc      bool
	processStatus    string
	processStatusErr error
	processSelected  services.ProcessIdentity
	processMemory    services.ProcessMemory
	processMemoryOf  services.ProcessIdentity
	// monitorOptions swaps the info card's facts for the view options.
	monitorOptions bool
	// processExpanded holds the group keys the user opened, and
	// processCollapsed the section keys the user closed. Both are keyed by
	// application or executable, so they survive recycled PIDs.
	processExpanded  map[string]bool
	processCollapsed map[string]bool

	clipboardSelectedID        string
	clipboardMultiSelect       bool
	clipboardSelectedIDs       map[string]struct{}
	clipboardDeleteManyConfirm bool
	clipboardFilter            string
	clipboardConfirmScope      string
	clipboardDeleteConfirmID   string
	clipboardThumbnails        map[string]*ui.Image
	clipboardThumbnailRequest  map[string]struct{}
	// onbPage and onbScroll are the wizard's step and retained body scroll.
	onbPage             onboardingPage
	onbScroll           int
	onbScrollTop        bool
	onbPluginSelections map[string]bool
	// onbMachine caches the default set's hardware probe for this wizard.
	onbMachine    *onbMachine
	onbFontLocale string
	onbFontState  onboardingFontState
	onbMoving     bool
	onbMoveMode   bool
	// onbWordmark is the wizard's painted wordmark, kept until the box or the
	// palette it was painted for changes.
	onbWordmark    *ui.Image
	onbWordmarkFor onbWordmarkKey
	onbGrabX       int
	onbGrabY       int
}

func parsePanelName(name string) (PanelID, error) {
	switch name {
	case "clock":
		return PanelClock, nil
	case "system-monitor":
		return PanelMonitor, nil
	case "session":
		return PanelSession, nil
	case "power", "power-fullscreen":
		return PanelPower, nil
	case "settings":
		return PanelSettings, nil
	case "launcher":
		return PanelLauncher, nil
	case "plugin":
		return PanelPlugin, nil
	case "notifications":
		return PanelNotifications, nil
	case "wallpaper":
		return PanelWallpaper, nil
	case "terminal-art":
		return PanelTerminalArt, nil
	case "audio":
		return PanelAudio, nil
	case "control-center":
		return PanelControlCenter, nil
	case "network":
		return PanelNetwork, nil
	case "bluetooth":
		return PanelBluetooth, nil
	case "weather":
		return PanelWeather, nil
	case "clipboard":
		return PanelClipboard, nil
	case "plugin-store":
		return PanelPluginStore, nil
	case "files":
		return PanelFiles, nil
	case "onboarding":
		return PanelOnboarding, nil
	case "keyboard-layout":
		return PanelKeyboardLayout, nil
	default:
		return 0, fmt.Errorf("unknown panel")
	}
}

func (r *Registry) AuxRequests() <-chan wayland.AuxRequest { return r.aux }

func (r *Registry) TogglePanelByName(name string) error {
	return r.HandlePanelByName("toggle", name, "")
}

func (r *Registry) OpenPanelByName(name string) error {
	return r.HandlePanelByName("open", name, "")
}

func (r *Registry) ClosePanelByName(name string) error {
	return r.HandlePanelByName("close", name, "")
}

// HandlePanelByName validates a requested section before it changes the root.
func (r *Registry) HandlePanelByName(action, name, section string) error {
	id, err := parsePanelName(name)
	if err != nil {
		return err
	}
	section, err = panelSection(id, section)
	if err != nil {
		return err
	}
	if action == "close" {
		r.ClosePanel(id)
		return nil
	}
	if action != "open" && action != "toggle" {
		return fmt.Errorf("unknown panel action")
	}

	var facts machineFacts
	if id == PanelMonitor {
		facts = readMachineFacts()
	}
	out, trig := r.focusedTrigger()
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == PanelMonitor {
		r.machineFacts = facts
	}
	if where, ok := r.panels.Output(id); ok && where == out && r.panelOpenLocked(id) {
		if action == "toggle" {
			r.closePanelLocked(id)
			return nil
		}
		if id == PanelPower {
			r.setPowerPresentationLocked(r.panelHosts[id], name == "power-fullscreen")
		}
		return r.selectPanelSectionLocked(id, section)
	}
	if err := r.openPanelRootLocked(id, out, trig); err != nil {
		return err
	}
	if id == PanelPower {
		r.setPowerPresentationLocked(r.panelHosts[id], name == "power-fullscreen")
	}
	return r.selectPanelSectionLocked(id, section)
}

// openSettingsAtLocked opens the settings panel at one section, through the
// addressing that already exists: panelSection validates the name and
// selectPanelSectionLocked applies it, which is what IPC section addressing
// uses. No second route is added.
func (r *Registry) openSettingsAtLocked(output uint32, requested string) bool {
	section, err := panelSection(PanelSettings, requested)
	if err != nil {
		return true
	}
	if r.panelHosts[PanelSettings] == nil {
		// The output's size, so Settings takes its responsive size (D10)
		// rather than one for a 1920x1080 output that is not there.
		connector := ""
		if bar, ok := r.bars[output]; ok {
			connector = bar.connector()
		}
		if err := r.openPanelRootLocked(PanelSettings, output, r.triggerLocked(output, connector)); err != nil {
			return true
		}
	}
	_ = r.selectPanelSectionLocked(PanelSettings, section)
	return true
}

func panelSection(id PanelID, requested string) (string, error) {
	if requested == "" {
		switch id {
		case PanelControlCenter:
			return "home", nil
		case PanelSettings:
			return "Bar", nil
		default:
			return "", nil
		}
	}
	switch id {
	case PanelMonitor:
		if _, _, ok := parseProcessOrder(requested); ok {
			return requested, nil
		}
	case PanelControlCenter:
		section, ok := ccSectionFor(requested)
		if !ok {
			return "", fmt.Errorf("unknown section %q", requested)
		}
		if !section.Enabled {
			return "", fmt.Errorf("section %q is unavailable", requested)
		}
		return requested, nil
	case PanelSettings:
		if _, _, ok := settingsAddress(requested); ok {
			return requested, nil
		}
	}
	return "", fmt.Errorf("unknown section %q", requested)
}

func (r *Registry) selectPanelSectionLocked(id PanelID, section string) error {
	if section == "" {
		return nil
	}
	h := r.panelHosts[id]
	if h == nil {
		return fmt.Errorf("panel %q is not open", id)
	}
	if id == PanelMonitor {
		// The section is a sort order, not a page: apply it every time,
		// so reopening at the same order after a click still resets it.
		key, desc, _ := parseProcessOrder(section)
		h.monitorPage, h.processSort, h.processDesc = monitorPageProcesses, key, desc
		r.rebuildPanel(h)
		r.publishSurface(h.output, panelSurfaceID(id))
		return nil
	}
	page := ""
	if id == PanelSettings {
		var ok bool
		requested := section
		if section, page, ok = settingsAddress(requested); !ok {
			return fmt.Errorf("unknown section %q", requested)
		}
		if h.section == section && settingsCurrentPage(h, section) == page {
			h.settingsRailRevealPending = section
			if h.logicalW > 0 && h.logicalH > 0 {
				if err := h.configure(h.logicalW, h.logicalH, h.scale120); err != nil {
					return err
				}
			}
			r.publishSurface(h.output, panelSurfaceID(id))
			return nil
		}
		h.settingsScrollTop = true
	} else if h.section == section {
		return nil
	}
	if id == PanelControlCenter {
		h.selectControlCentreSection(r, section)
		r.publishSurface(h.output, panelSurfaceID(id))
		return nil
	}
	if id == PanelSettings {
		h.invalidateSettingsBrowse()
		r.settingsSectionChangingLocked(h, section)
	}
	h.section, h.settingsPage = section, page
	r.rebuildPanel(h)
	r.publishSurface(h.output, panelSurfaceID(id))
	return nil
}

func (r *Registry) focusedTrigger() (uint32, Trigger) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.focusedTriggerLocked()
}

func (r *Registry) focusedTriggerLocked() (uint32, Trigger) {
	var global uint32
	var connector string
	if r.focused != "" {
		for g, bar := range r.bars {
			if bar.connector() == r.focused {
				global, connector = g, r.focused
				break
			}
		}
	}
	if global == 0 {
		for g, bar := range r.bars {
			global, connector = g, bar.connector()
			break
		}
	}
	if global == 0 {
		for g, out := range r.displayOutputs {
			if out.Connector == r.focused {
				global, connector = g, out.Connector
				break
			}
			if global == 0 || g < global {
				global, connector = g, out.Connector
			}
		}
	}
	return global, r.triggerLocked(global, connector)
}

func (r *Registry) triggerFor(global uint32) (uint32, Trigger) {
	r.mu.Lock()
	defer r.mu.Unlock()
	connector := ""
	if bar, ok := r.bars[global]; ok {
		connector = bar.connector()
	}
	return global, r.triggerLocked(global, connector)
}

func (r *Registry) triggerLocked(global uint32, connector string) Trigger {
	out := r.displayOutputs[global]
	if connector == "" {
		connector = out.Connector
	}
	policy := r.cfg.ForConnector(connector)
	trig := Trigger{BarEdge: policy.Edge, BarZone: policy.Extent(), Align: "center"}
	if out.Width > 0 && out.Height > 0 {
		trig.OutW, trig.OutH = out.Width, out.Height
	}
	if !policy.Enabled {
		trig.BarZone = 0
	}
	if bar, ok := r.bars[global]; ok {
		w, h := bar.configuredSize()
		// BarZone is the painted cross extent; an attached bar's overhang lies
		// past its body and must not move panel contact inward.
		cross := h
		if policy.Edge == "left" || policy.Edge == "right" {
			cross = w
		}
		if cross > 0 {
			trig.BarZone = max(0, cross-policy.Overhang())
		}
		// Keep the output's dimensions separate from a narrow side strip.
		ow, oh := bar.outputSize()
		if ow > 0 {
			trig.OutW = ow
		}
		if oh > 0 {
			trig.OutH = oh
		}
		// Before the first output-size notification, a horizontal strip's
		// configured width still identifies the output width, and a side
		// strip's configured height identifies the output height.
		if trig.OutW <= 0 && policy.Edge != "left" && policy.Edge != "right" && w > 0 {
			trig.OutW = w
		}
		if trig.OutH <= 0 && (policy.Edge == "left" || policy.Edge == "right") && h > 0 {
			trig.OutH = h
		}
	}
	return trig
}

// barRectOnOutput converts one bar-local widget rectangle to output
// coordinates, accounting for the strip's actual configured dimensions once.
func barRectOnOutput(local ui.Rect, edge string, outW, outH, barW, barH int) ui.Rect {
	switch edge {
	case "bottom":
		if outH > 0 && barH > 0 {
			local.Y += outH - barH
		}
	case "right":
		if outW > 0 && barW > 0 {
			local.X += outW - barW
		}
	}
	return local
}

// barGeometryOnOutputLocked resolves a bar-local trigger and its painted body
// into output coordinates. The caller holds Registry.mu; BodyIn remains the
// source of the body origin, including attached overhang and floating gaps.
func (r *Registry) barGeometryOnOutputLocked(global uint32, local ui.Rect) (edge string, anchor, body, output ui.Rect) {
	edge = r.cfg.Bar.Edge
	bar := r.bars[global]
	if bar == nil {
		return edge, local, ui.Rect{}, ui.Rect{}
	}
	policy := r.cfg.ForConnector(bar.connector())
	edge = policy.Edge
	barW, barH := bar.configuredSize()
	outW, outH := bar.outputSize()
	output = ui.Rect{W: outW, H: outH}
	if barW <= 0 || barH <= 0 {
		return edge, local, ui.Rect{}, output
	}
	anchor = barRectOnOutput(local, edge, outW, outH, barW, barH)
	x, y, w, h := policy.BodyIn(barW, barH)
	body = barRectOnOutput(ui.Rect{X: x, Y: y, W: w, H: h}, edge, outW, outH, barW, barH)
	return edge, anchor, body, output
}

func barWorkArea(policy config.Bar, output ui.Rect) ui.Rect {
	work := ui.Rect{W: max(output.W, 0), H: max(output.H, 0)}
	zone := max(policy.ExclusiveZone(), 0)
	switch policy.Edge {
	case "bottom":
		work.H = max(0, work.H-min(zone, work.H))
	case "left":
		zone = min(zone, work.W)
		work.X, work.W = zone, work.W-zone
	case "right":
		work.W = max(0, work.W-min(zone, work.W))
	case "top":
		zone = min(zone, work.H)
		work.Y, work.H = zone, work.H-zone
	}
	return work
}

func (r *Registry) OpenPanel(id PanelID, output uint32, trig Trigger) error {
	var facts machineFacts
	if id == PanelMonitor {
		facts = readMachineFacts()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == PanelMonitor {
		r.machineFacts = facts
	}
	return r.openPanelLocked(id, output, trig)
}

// openPanelLocked is OpenPanel's body. Caller holds r.mu.
func (r *Registry) openPanelLocked(id PanelID, output uint32, trig Trigger) error {
	if where, ok := r.panels.Output(id); ok && where == output && r.panelOpenLocked(id) {
		return nil
	}
	return r.openPanelRootLocked(id, output, trig)
}

// openPanelRootLocked opens a new panel or adds it to the current panel group.
// A different modal root still replaces the whole group.
func (r *Registry) openPanelRootLocked(id PanelID, output uint32, trig Trigger) error {
	if where, ok := r.panels.Output(id); ok {
		if where == output && r.panelOpenLocked(id) {
			return nil
		}
		r.closePanelLocked(id)
	}

	// A new panel gesture supersedes the pending menu even when the group
	// keeps its root generation.
	r.pendingTrayMenu = pendingTrayMenu{}
	owner, generation, open := r.roots.current()
	panelGroupOpen := open && owner == panelGroupRoot()
	if !panelGroupOpen {
		generation = r.roots.openRoot(panelGroupRoot())
		r.roots.onClose(generation, func() { r.closePanelGroupLocked() })
	}
	if r.panels.open == nil {
		r.panels.open = make(map[PanelID]uint32)
	}
	r.panels.open[id] = output
	if err := r.spawnPanelLocked(id, output, trig, generation); err != nil {
		r.panels.Close(id)
		if !panelGroupOpen {
			r.roots.closeRoot(generation)
		}
		return err
	}
	if id == PanelOnboarding {
		r.onboardingPending = false
		r.onboardingResume = false
	}
	if id == PanelNotifications {
		r.setCenterOpen(true)
		// The badge clears when the daemon confirms with a history-seen
		// delta; a command that never left keeps the entries unread.
		if ids := r.notify.unseenIDs(); len(ids) > 0 {
			if err := r.sendNotify(protocol.Command{Kind: protocol.CommandHistoryMarkSeen, IDs: ids}); err != nil {
				fmt.Fprintf(os.Stderr, "sysc-shell: mark notifications seen: %v\n", err)
			}
		}
	}
	if id == PanelControlCenter {
		r.refreshWallsLocked()
	}
	return nil
}

// panelOpenLocked reports whether id belongs to the current panel group.
// Caller holds Registry.mu.
func (r *Registry) panelOpenLocked(id PanelID) bool {
	return r.roots.owns(panelGroupRoot()) && r.panelHosts[id] != nil
}

// closePanelGroupLocked runs as the panel group's root cleanup. The panel
// hosts are the authoritative list; each output shield closes with its last
// panel in teardownPanelLocked.
func (r *Registry) closePanelGroupLocked() {
	hadPluginPanel := r.panelHosts[PanelPlugin] != nil
	if h := r.panelHosts[PanelOnboarding]; h != nil {
		// A replacement root interrupted setup; preserve it until that root closes.
		r.preserveOnboardingLocked(h)
	}
	ids := make([]PanelID, 0, len(r.panelHosts))
	for id := range r.panelHosts {
		ids = append(ids, id)
	}
	for _, id := range ids {
		r.panels.Close(id)
		r.teardownPanelLocked(id)
	}
	for id := range r.panels.open {
		r.panels.Close(id)
	}
	if hadPluginPanel && r.plugins != nil {
		ids := r.plugins.snapshotPanelViewIDs()
		go r.plugins.dropPanelViews(ids)
	}
	// A root that goes away takes any visible tooltip with it.
	r.dwell.leave()
}

func (r *Registry) ClosePanel(id PanelID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == PanelOnboarding && r.panelHosts[id] != nil {
		if err := r.markOnboardingOutcomeLocked(onboarding.OutcomeDismissed); err != nil {
			log.Printf("shell: dismiss onboarding: %v", err)
		}
	}
	r.closePanelLocked(id)
	if id != PanelOnboarding {
		r.tryOpenOnboardingLocked(0)
	}
}

// closePanelLocked closes one panel and releases the group root when it was
// the last member.
func (r *Registry) closePanelLocked(id PanelID) {
	h := r.panelHosts[id]
	if h != nil {
		// A hint over a panel that is going would stay on screen until the
		// pointer next moved somewhere that drives the dwell.
		r.dwell.leave()
	}
	output, hasOutput := r.panels.Output(id)
	if h != nil {
		output, hasOutput = h.output, true
	}
	// Closing the page is one of the ways recovery is requested: a live
	// preview the user walked away from is not left applied.
	if id == PanelSettings {
		r.displaysRevertLocked(h)
	}
	r.panels.Close(id)
	r.teardownPanelLocked(id)
	if hasOutput {
		r.restorePanelPositionsLocked(output)
	}
	if len(r.panelHosts) > 0 && r.dwell != nil {
		r.dwell.leave()
	}
	if id == PanelPlugin && r.plugins != nil {
		ids := r.plugins.snapshotPanelViewIDs()
		go r.plugins.dropPanelViews(ids)
	}
	if r.roots.owns(panelGroupRoot()) && len(r.panelHosts) == 0 {
		_, generation, ok := r.roots.current()
		if ok {
			r.roots.closeRoot(generation)
		}
	}
}

func (r *Registry) closePanelsOnOutputLocked(output uint32) {
	if h := r.panelHosts[PanelOnboarding]; h != nil && h.output == output {
		r.preserveOnboardingLocked(h)
	}
	ids := r.panelIDsOnOutputLocked(output)
	hadPluginPanel := false
	for _, id := range ids {
		hadPluginPanel = hadPluginPanel || id == PanelPlugin
		r.panels.Close(id)
		r.teardownPanelLocked(id)
	}
	if len(r.panelHosts) > 0 && r.dwell != nil {
		r.dwell.leave()
	}
	if hadPluginPanel && r.plugins != nil {
		views := r.plugins.snapshotPanelViewIDs()
		go r.plugins.dropPanelViews(views)
	}
	if r.roots.owns(panelGroupRoot()) && len(r.panelHosts) == 0 {
		_, generation, ok := r.roots.current()
		if ok {
			r.roots.closeRoot(generation)
		}
	}
}

func (r *Registry) TogglePanel(id PanelID, output uint32, trig Trigger) error {
	var facts machineFacts
	if id == PanelMonitor {
		facts = readMachineFacts()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == PanelMonitor {
		r.machineFacts = facts
	}
	if where, ok := r.panels.Output(id); ok && where == output {
		r.closePanelLocked(id)
		return nil
	}
	// Moving one panel keeps any other members of the panel group open.
	return r.openPanelRootLocked(id, output, trig)
}

func (r *Registry) DropAux(output uint32, surfaceID string) {
	r.mu.Lock()
	dropped := r.mediaStrip != nil && r.mediaStrip.dropAuxLocked(output, surfaceID)
	r.mu.Unlock()
	if dropped {
		return
	}
	if r.DropTrayAux(output, surfaceID) {
		return
	}
	if r.dropSelectorAux(output, surfaceID) {
		return
	}
	r.mu.Lock()
	plugins := r.plugins
	r.mu.Unlock()
	if plugins != nil && plugins.dropFloatingAux(output, surfaceID) {
		return
	}
	if surfaceID == runningAppMenuSurfaceID || surfaceID == runningAppMenuShieldID {
		r.mu.Lock()
		if h := r.runningMenu; h != nil && h.open_ && h.output == output {
			h.closeLocked()
		}
		r.mu.Unlock()
		return
	}
	if surfaceID == windowSwitcherSurfaceID {
		r.mu.Lock()
		if h := r.windowSwitcher; h != nil && h.open_ && h.output == output {
			h.closeLocked()
		}
		r.mu.Unlock()
		return
	}
	if strings.HasPrefix(surfaceID, "tooltip:") {
		r.mu.Lock()
		r.tooltips.drop(output, surfaceID)
		r.mu.Unlock()
		return
	}
	if escaped, ok := strings.CutPrefix(surfaceID, "depth-clock:"); ok {
		if connector, err := url.PathUnescape(escaped); err == nil {
			r.mu.Lock()
			h := r.depthClocks
			var effects depthClockEffects
			if h != nil {
				effects = h.dropLocked(connector, output)
			}
			r.mu.Unlock()
			if h != nil {
				h.emit(effects)
			}
		}
		return
	}
	if digits, ok := strings.CutPrefix(surfaceID, "osd:"); ok {
		if g, err := strconv.ParseUint(digits, 10, 32); err == nil {
			r.mu.Lock()
			delete(r.osd.open, uint32(g))
			r.mu.Unlock()
		}
		return
	}
	if digits, ok := strings.CutPrefix(surfaceID, panelShieldPrefix); ok {
		shieldOutput, err := strconv.ParseUint(digits, 10, 32)
		if err != nil || uint32(shieldOutput) != output {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.closePanelsOnOutputLocked(output)
		return
	}
	id, ok := panelIDFromAux(surfaceID)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.panelHosts[id]
	if h == nil || h.output != output {
		return
	}
	if id == PanelOnboarding {
		r.preserveOnboardingLocked(h)
	}
	r.closePanelLocked(id)
}

func (r *Registry) dropPanelAux(host *PanelHost) {
	if host == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.panelHosts[host.id] == host {
		r.closePanelLocked(host.id)
	}
}

func (r *Registry) dropPanelShield(output uint32, owner *PanelHost) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if owner != nil && r.panelShields[output] == owner {
		r.closePanelsOnOutputLocked(output)
	}
}

func panelIDFromAux(surfaceID string) (PanelID, bool) {
	name, ok := strings.CutPrefix(surfaceID, "panel:")
	if !ok {
		name, ok = strings.CutPrefix(surfaceID, "shield:")
		if !ok {
			return 0, false
		}
	}
	switch name {
	case "clock":
		return PanelClock, true
	case "system-monitor":
		return PanelMonitor, true
	case "session":
		return PanelSession, true
	case "power":
		return PanelPower, true
	case "settings":
		return PanelSettings, true
	case "launcher":
		return PanelLauncher, true
	case "plugin":
		return PanelPlugin, true
	case "notifications":
		return PanelNotifications, true
	case "wallpaper":
		return PanelWallpaper, true
	case "terminal-art":
		return PanelTerminalArt, true
	case "audio":
		return PanelAudio, true
	case "control-center":
		return PanelControlCenter, true
	case "network":
		return PanelNetwork, true
	case "bluetooth":
		return PanelBluetooth, true
	case "weather":
		return PanelWeather, true
	case "clipboard":
		return PanelClipboard, true
	case "plugin-store":
		return PanelPluginStore, true
	case "files":
		return PanelFiles, true
	case "onboarding":
		return PanelOnboarding, true
	case "keyboard-layout":
		return PanelKeyboardLayout, true
	default:
		return 0, false
	}
}

const panelShieldPrefix = "shield:output:"

func panelShieldSurfaceID(output uint32) string {
	return panelShieldPrefix + strconv.FormatUint(uint64(output), 10)
}

// openPanelHostsLocked returns every other open panel on this output. Caller
// holds r.mu.
func (r *Registry) openPanelHostsLocked(output uint32, except *PanelID) []*PanelHost {
	var hosts []*PanelHost
	for id, h := range r.panelHosts {
		if (except != nil && id == *except) || h == nil || h.output != output || h.rect.W <= 0 || h.rect.H <= 0 {
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts
}

func (r *Registry) restorePanelPositionsLocked(output uint32) map[*PanelHost]bool {
	hosts := r.openPanelHostsLocked(output, nil)
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].openOrder < hosts[j].openOrder })
	placedHosts := make([]*PanelHost, 0, len(hosts))
	placedRects := make([]ui.Rect, 0, len(hosts))
	updated := make(map[*PanelHost]bool, len(hosts))
	for _, h := range hosts {
		anchor := h.rect
		if h.place.sideAxis() {
			anchor.Y = h.preferredMain
		} else {
			anchor.X = h.preferredMain
		}
		work := panelWorkArea(anchor, h.place, placedHosts)
		rect, nextRects := panelArrangement(anchor, work, placedRects,
			ui.Size{W: h.rect.W, H: h.rect.H}, h.place.sideAxis())
		for i, placed := range placedHosts {
			updated[placed] = r.updatePanelPlacementLocked(placed, nextRects[i]) || updated[placed]
		}
		updated[h] = r.updatePanelPlacementLocked(h, rect) || updated[h]
		placedHosts = append(placedHosts, h)
		placedRects = append(nextRects, rect)
	}
	return updated
}

func panelWorkArea(base ui.Rect, place Placement, open []*PanelHost) ui.Rect {
	openRects := make([]ui.Rect, len(open))
	safeEdge := 0
	for i, h := range open {
		openRects[i] = h.rect
		if h.place.Attached() && h.place.BarShape == "attached" {
			safeEdge = max(safeEdge, h.place.Fillet)
		}
	}
	if place.sideAxis() {
		for i, rect := range openRects {
			openRects[i] = transposeRect(rect)
		}
		return transposeRect(panelWorkAreaRects(transposeRect(base), place.horizontalAxis(), openRects, safeEdge))
	}
	return panelWorkAreaRects(base, place, openRects, safeEdge)
}

func barGeometryChanged(a, b config.Bar) bool {
	if a.Enabled != b.Enabled || a.Edge != b.Edge || a.Attached() != b.Attached() ||
		(a.Style == "islands") != (b.Style == "islands") ||
		a.Body() != b.Body() || a.Extent() != b.Extent() || a.SurfaceExtent() != b.SurfaceExtent() ||
		a.Radius != b.Radius || a.ExclusiveZone() != b.ExclusiveZone() {
		return true
	}
	return (!a.Attached() || !b.Attached()) && a.Gap != b.Gap
}

// repositionPanelsLocked adopts the current bar geometry while retaining each
// open panel host. Caller holds Registry.mu.
func (r *Registry) repositionPanelsLocked(output uint32) {
	hosts := r.openPanelHostsLocked(output, nil)
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].openOrder < hosts[j].openOrder })
	if len(hosts) == 0 {
		return
	}
	bar := r.bars[output]
	connector := ""
	if bar != nil {
		connector = bar.connector()
	}
	oldPlaces := make(map[*PanelHost]Placement, len(hosts))
	oldRects := make(map[*PanelHost]ui.Rect, len(hosts))
	for _, h := range hosts {
		oldPlaces[h], oldRects[h] = h.place, h.rect
		trigger := r.triggerLocked(output, connector)
		if trigger.OutW <= 0 {
			trigger.OutW = h.place.Output.W
		}
		if trigger.OutH <= 0 {
			trigger.OutH = h.place.Output.H
		}
		trigger.Align = h.place.Align
		trigger.AnchorAction = h.place.AnchorAction
		if h.id == PanelSettings {
			trigger.Align = "center"
			trigger.AnchorX, trigger.AnchorY = 0, 0
		} else if h.place.AnchorAction != "" {
			bounds := ui.Rect{}
			if bar != nil {
				bounds = bar.actionBounds(h.place.AnchorAction)
			}
			if bounds.W > 0 && bounds.H > 0 {
				trigger = triggerAtAction(bar, trigger, h.place.AnchorAction)
			} else {
				trigger.Align = "center"
				trigger.AnchorX, trigger.AnchorY = 0, 0
			}
		} else if h.place.CenterY {
			trigger.AnchorX, trigger.AnchorY = 0, 0
		} else if h.place.sideAxis() {
			trigger.AnchorY = h.preferredMain
		} else {
			trigger.AnchorX = h.preferredMain
		}
		size := h.place.Panel
		if h.id == PanelPlugin && h.requestedPanel.W > 0 && h.requestedPanel.H > 0 {
			size = h.requestedPanel
		}
		switch h.id {
		case PanelSettings, PanelOnboarding:
			size = panelSizeFor(h.id, trigger.OutW, trigger.OutH, h.metrics())
		case PanelAudio:
			size = panelSizeFor(h.id, trigger.OutW, trigger.OutH, h.metrics())
			if h.ensureText() == nil {
				size.H = audioPanelFit(r, h, size.H)
			}
		case PanelPlugin:
		default:
			if h.sizedScale != h.metrics().TextScale {
				size = panelSizeFor(h.id, trigger.OutW, trigger.OutH, h.metrics())
			}
		}
		h.sizedScale = h.metrics().TextScale
		place := r.panelPlacementLocked(h.id, output, trigger, size)
		r.panelOverlapLocked(output, &place)
		place.Panel.W, place.Panel.H = place.FittedSize()
		if h.id == PanelPower {
			h.powerTrigger = trigger
			h.place = place
			h.fitPowerPlacement()
			place = h.place
		}
		h.place, h.rect = place, place.Rect()
		h.preferredMain = place.mainStart(h.rect)
	}
	updated := r.restorePanelPositionsLocked(output)
	for _, h := range hosts {
		if h.id == PanelPlugin && r.plugins != nil &&
			(oldPlaces[h].Panel.W != h.place.Panel.W || oldPlaces[h].Panel.H != h.place.Panel.H) {
			r.plugins.panelPlacementChangedLocked(output, h.place.Panel)
		}
		if (oldPlaces[h] != h.place || oldRects[h] != h.rect) && !updated[h] {
			r.sendPanelPlacementLocked(h)
		}
	}
}

func (r *Registry) refreshPanelPlacements(global uint32, bar *Bar) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bars[global] != bar {
		return
	}
	r.repositionPanelsLocked(global)
}

func panelWorkAreaRects(base ui.Rect, place Placement, openRects []ui.Rect, safeEdge int) ui.Rect {
	work := place.workArea(base)
	conflict := false
	for _, rect := range openRects {
		if base.Y >= rect.Y+rect.H || rect.Y >= base.Y+base.H {
			continue
		}
		conflict = true
	}
	if !conflict {
		return work
	}
	if place.Attached() && place.BarShape == "attached" {
		safeEdge = max(safeEdge, place.Fillet)
	}
	if safeEdge == 0 {
		return work
	}
	left := max(work.X, safeEdge)
	right := min(work.X+work.W, place.Output.W-safeEdge)
	work.X, work.W = left, max(right-left, 0)
	return work
}

// updatePanelPlacementLocked moves an existing panel without replacing its
// Wayland surface, which keeps its focus and event callbacks attached.
func (r *Registry) updatePanelPlacementLocked(h *PanelHost, rect ui.Rect) bool {
	if h == nil || h.rect == rect {
		return false
	}
	h.rect = rect
	center := rect.X + rect.W/2
	if h.place.sideAxis() {
		center = rect.Y + rect.H/2
	}
	h.place.setMainAnchor(center)
	r.sendPanelPlacementLocked(h)
	return true
}

func (r *Registry) sendPanelPlacementLocked(h *PanelHost) {
	if h == nil {
		return
	}
	spec := r.panelSpec(h, marginsFor(h.rect, h.place))
	width, height := uint32(max(spec.Width, 0)), uint32(max(spec.Height, 0))
	inputRects := spec.InputRects
	if inputRects == nil {
		inputRects = []ui.Rect{{W: int(width), H: int(height)}}
	}
	update := &wayland.AuxUpdate{
		MarginTop:      &spec.MarginTop,
		MarginBottom:   &spec.MarginBottom,
		MarginLeft:     &spec.MarginLeft,
		MarginRight:    &spec.MarginRight,
		Width:          &width,
		Height:         &height,
		SetInputRegion: true,
		InputRects:     inputRects,
	}
	r.sendAux(wayland.AuxRequest{Output: h.output, ID: panelSurfaceID(h.id), Update: update})
}

func (r *Registry) panelIDsOnOutputLocked(output uint32) []PanelID {
	var ids []PanelID
	for id, h := range r.panelHosts {
		if h != nil && h.output == output {
			ids = append(ids, id)
		}
	}
	return ids
}

func (r *Registry) hasPanelOnOutputLocked(output uint32) bool {
	return len(r.panelIDsOnOutputLocked(output)) > 0
}

func (r *Registry) newestPanelOnOutputLocked(output uint32) *PanelHost {
	var newest *PanelHost
	for _, h := range r.panelHosts {
		if h != nil && h.output == output && (newest == nil || h.openOrder > newest.openOrder) {
			newest = h
		}
	}
	return newest
}

func (r *Registry) spawnPanelLocked(id PanelID, output uint32, trig Trigger, generation uint64) error {
	outW, outH := trig.OutW, trig.OutH
	if outW <= 0 {
		outW = 1920
	}
	if outH <= 0 {
		outH = 1080
	}
	metrics := r.panelThemeFor(output).Metrics
	size := panelSizeFor(id, outW, outH, metrics)
	requestedPanel := size
	if id == PanelPlugin && r.plugins != nil {
		size = r.plugins.panelSize()
		requestedPanel = r.plugins.panelRequestedSize()
	}
	trig.OutW, trig.OutH = outW, outH
	place := r.panelPlacementLocked(id, output, trig, size)
	if id == PanelPluginStore {
		w, hgt := place.FittedSize()
		place.Panel.W, place.Panel.H = w, hgt
	}

	// Tuck an attached panel one pixel under an opaque bar. Over a
	// translucent one the doubled row would paint a darker line instead.
	r.panelOverlapLocked(output, &place)

	// Opening again retires the surface still fading out under this id.
	delete(r.panelExits, panelExitKey{output, panelSurfaceID(id)})
	openShield := !r.hasPanelOnOutputLocked(output)
	r.panelOrder++
	h := &PanelHost{
		id:              id,
		output:          output,
		openOrder:       r.panelOrder,
		place:           place,
		requestedPanel:  requestedPanel,
		sizedScale:      metrics.TextScale,
		pointer:         interaction{stateLayer: true},
		stopAnim:        make(chan struct{}),
		shieldQuiet:     time.Now().Add(shieldQuietFor),
		theme:           r.panelThemeFor(output),
		fontFamily:      r.panelFontFamily(output),
		fontCatalog:     &r.fontCatalog,
		wallpaperCharge: -1,
		layoutRequested: -1,
	}
	// Every panel translates through its draft; the ones that edit settings
	// replace it with a whole copy below.
	h.draft.Session.Language = r.cfg.Session.Language
	if id == PanelFiles {
		h.filesOwner = r.files
	}
	// Resolve the surface clock before the first tree is built. Effect phases
	// are keyed by the tree's stable nodes, so the first frame must target the
	// same animator entries as every later rebuild.
	h.anim = newAnimator(r.animClock, r.cfg.Accessibility.ReducedMotion, h.theme.Motion)
	h.anim.Target(panelSurfaceID(id), animVisible, 1)
	if bar, ok := r.bars[output]; ok {
		h.scale120 = bar.scale120()
	}
	if id == PanelSettings {
		if svc := r.wallpaperServiceLocked(); svc != nil {
			svc.RefreshTerminalCatalog()
		}
		h.set = r.settingsForLocked(r.cfg)
		r.refreshPalettesAsync(h)
		h.draft = r.cfg.Clone()
		h.section = "Bar"
		h.search = ui.NewField("")
		h.menus = map[string]*Menu{}
		h.fields = map[string]*ui.Field{}
	}
	if id == PanelOnboarding {
		r.requestOnboardingCatalogLocked()
		h.set = r.settingsForLocked(r.cfg)
		h.draft = r.cfg.Clone()
		if r.onboardingResume {
			h.onbPage = r.onboardingPage
			h.draft = r.onboardingDraft.Clone()
			h.onbPluginSelections = cloneOnboardingPluginSelections(r.onboardingPluginSelections)
			h.set = r.settingsForLocked(h.draft)
			h.errLabel = r.onboardingError
		}
	}
	if id == PanelPluginStore {
		h.search = ui.NewField("")
		h.pluginStoreQuery.Sort = SortName
		h.menus = map[string]*Menu{}
	}
	if id == PanelLauncher {
		h.search = ui.NewField("")
		svc := r.launcherServiceLocked()
		svc.Open()
		r.launcherSendQuery(h, "")
	}
	if id == PanelWallpaper {
		h.search = ui.NewField("")
		h.wallpaperFilter = wallpaper.FilterAll
		h.wallpaperOutput = wallpaper.AllOutputs
		if svc := r.wallpaperServiceLocked(); svc != nil {
			h.wallpaperSnap = svc.Snapshot()
			h.wallpaperOpenDir(r, firstRoot(h.wallpaperSnap))
		}
	}
	if id == PanelTerminalArt {
		h.set = r.settingsForLocked(r.cfg)
		h.draft = r.cfg.Clone()
		h.wallpaperOutput = wallpaper.AllOutputs
		if svc := r.wallpaperServiceLocked(); svc != nil {
			h.wallpaperSnap = svc.Snapshot()
			if p := r.cfg.TerminalArt.Palette; slices.Contains(h.wallpaperSnap.Caps.Catalog.Themes, p) {
				h.wallpaperEffectTheme = p
			}
			svc.RefreshTerminalCatalog()
		}
	}
	if id == PanelAudio {
		h.audioTab = "volumes"
	}
	if id == PanelMonitor {
		h.monitorPage = monitorPageProcesses
		h.processFilter = "all"
		h.processSort, h.processDesc = "mem", true
		h.processExpanded, h.processCollapsed = map[string]bool{}, map[string]bool{}
		h.search = ui.NewField("")
	}
	if id == PanelControlCenter {
		h.section = "home"
	}
	if id == PanelClipboard {
		h.search = ui.NewField("")
		h.clipboardThumbnails = make(map[string]*ui.Image)
		h.clipboardThumbnailRequest = make(map[string]struct{})
	}
	if id == PanelPower {
		h.powerTrigger = trig
	}
	if id == PanelPower || id == PanelOnboarding || id == PanelLauncher {
		// These trees derive geometry from text before Configure runs: onboarding
		// wraps its copy, and the launcher sizes its result viewport. Use real
		// metrics before either initial tree is built.
		if err := h.ensureText(); err != nil {
			return err
		}
	}
	if id == PanelPower {
		h.fitPowerPlacement()
	}
	h.root = r.panelTree(h)
	h.builtSection = h.section
	r.queueFilesPanelImages(h)
	if id == PanelSession {
		_ = h.ensureText()
		h.place.Panel.H = r.sessionSurfaceHeight(h)
	}
	if id == PanelClock || id == PanelAudio {
		if err := h.ensureText(); err == nil {
			if id == PanelClock {
				h.place.Panel.H = clockSurfaceHeight(h)
			} else {
				h.place.Panel.H = audioPanelFit(r, h, h.place.Panel.H)
			}
			h.root = r.panelTree(h)
		}
	}
	if id == PanelNotifications {
		_ = h.ensureText()
		h.place.Panel.H = notificationsSurfaceHeight(h)
		// The notification tree derives its scroll viewport from the panel
		// height. Rebuild it after fitting the surface so the viewport does not
		// retain the initial 300 px fallback and clip the last visible card.
		h.root = r.panelTree(h)
	}
	probe := copyNode(h.root)
	if err := h.resolveEffectMotionLocked(probe); err != nil {
		return err
	}
	resolveProgressMotion(h.anim, probe)
	resolveSpriteMotion(h.anim, probe)
	h.focus = ui.Focusables(h.root)
	h.roving = ui.Roving{Count: len(h.focus)}
	if id == PanelPower {
		h.focusPowerAction("session-lock")
		if r.cfg.Session.Locker == "" {
			h.focusPowerAction("session-suspend")
		}
	}
	if id == PanelWallpaper {
		// The picker opens on its search box rather than on the Close button
		// that happens to be first in the tree.
		h.focusByName(wallpaperSearchName)
		h.wallpaperFocused = true
	}
	if id == PanelTerminalArt {
		// The cards own Enter, so focus starts on them rather than on the
		// output select that happens to come first.
		if effects := artEffects(h); len(effects) > 0 {
			h.focusByName(effects[0])
		}
	}
	if id == PanelAudio {
		h.focusByName("Volumes")
	}
	if id == PanelClipboard {
		h.focusByName("Search")
	}
	if id == PanelPluginStore {
		h.focusPluginStoreSelection()
	}
	if id == PanelOnboarding {
		// Keyboard users land on the primary action, not the Not now button
		// that happens to be first in the tree.
		h.focusByName(onbMainLabelFor(h, h.onbPage))
	}
	if id == PanelKeyboardLayout {
		h.focusKeyboardLayout(r.niriSnapshot.Layouts)
	}
	w, hgt := h.place.FittedSize()
	h.place.Panel.W, h.place.Panel.H = w, hgt
	baseRect := h.place.panelRect()
	h.preferredMain = h.place.mainStart(baseRect)
	openHosts := r.openPanelHostsLocked(output, &id)
	openRects := make([]ui.Rect, len(openHosts))
	for i, open := range openHosts {
		openRects[i] = open.rect
	}
	var placedRects []ui.Rect
	h.rect, placedRects = panelArrangement(baseRect, panelWorkArea(baseRect, h.place, openHosts),
		openRects, ui.Size{W: w, H: hgt}, h.place.sideAxis())
	if h.place.mainStart(h.rect) != h.place.mainStart(baseRect) {
		center := h.rect.X + h.rect.W/2
		if h.place.sideAxis() {
			center = h.rect.Y + h.rect.H/2
		}
		h.place.setMainAnchor(center)
	}
	margins := marginsFor(h.rect, h.place)
	if err := r.acquirePanelLeases(h); err != nil {
		return err
	}
	for i, open := range openHosts {
		r.updatePanelPlacementLocked(open, placedRects[i])
	}

	r.panelHosts[id] = h
	// A recapture request has to name the output the surface was opened on, and
	// the paint path is where one is sent from.
	h.global = output
	r.publishPanelsLocked()

	if openShield {
		if r.panelShields == nil {
			r.panelShields = make(map[uint32]*PanelHost)
		}
		r.panelShields[output] = h
		r.sendAux(wayland.AuxRequest{Output: output, Open: r.shieldSpec(h, generation)})
	}
	r.sendAux(wayland.AuxRequest{Output: output, Open: r.panelSpec(h, margins)})

	if id == PanelSession || id == PanelControlCenter {
		r.scheduleLoadProfiles(h)
	}
	if id == PanelNetwork && r.network != nil && r.network.Available() && !r.network.CachedState().ReadOnly {
		network := r.network
		r.scheduleControl(h, func() error {
			_ = network.RefreshVPNProfiles()
			return network.Scan()
		})
	}
	if id == PanelBluetooth {
		r.startBluetoothDiscoveryLocked(h)
	}

	r.scheduleSurfaceFrames(h)
	return nil
}

// panelPlacementLocked is the single source of axis, edge, detached and
// surface-join placement policy for a panel body on one output.
// Registry.mu is held by the caller.
func (r *Registry) panelPlacementLocked(id PanelID, output uint32, trig Trigger, size ui.Rect) Placement {
	outW, outH := trig.OutW, trig.OutH
	if outW <= 0 {
		outW = 1920
	}
	if outH <= 0 {
		outH = 1080
	}
	gap := r.cfg.Panels.Gap
	if id == PanelPlugin || id == PanelAudio || id == PanelControlCenter || id == PanelPluginStore {
		gap = 0
	}
	place := Placement{
		BarEdge: trig.BarEdge, Output: ui.Rect{W: outW, H: outH}, BarZone: trig.BarZone,
		Gap: gap, Padding: r.cfg.Panels.Padding, Panel: size,
		Align: trig.Align, AnchorX: trig.AnchorX, AnchorY: trig.AnchorY,
		AnchorAction: trig.AnchorAction,
	}
	if id == PanelSettings && place.Align == "" {
		place.Align = "center"
	}
	if id == PanelSession || id == PanelNotifications {
		place.Align = "right"
	}
	if bar, ok := r.bars[output]; ok {
		bt := bar.themeSnapshot()
		place.BarShape, place.BarGap, place.BarRadius, place.Fillet = bt.BarShape, bt.BarGap, bt.Radius, bt.Fillet
	}
	// Settings, the launcher, the clipboard, the plugin store, the file browser,
	// and onboarding float; other panels attach to the bar.
	if id == PanelLauncher || id == PanelSettings || id == PanelClipboard || id == PanelPluginStore || id == PanelFiles || id == PanelOnboarding {
		place.CenterY = true
	}
	if _, hasBar := r.bars[output]; !place.CenterY && (!hasBar || r.panelThemeFor(output).BarStyle == "islands") {
		place.Detached = true
		place.Gap = theme.MarginS
		if !hasBar {
			place.BarZone = 0
		}
	}
	if id == PanelPluginStore {
		// The store centres in the space the bar leaves.
		place.Gap = 0
		place.CenterY = true
		place.Align = "center"
	}
	if id == PanelPower {
		place.BarZone, place.Gap = 0, 0
		place.Align, place.CenterY = "center", true
	}
	if id == PanelClipboard {
		// Clipboard is a true modal centred on the whole output.
		place.BarZone = 0
		place.Gap = 0
		place.CenterY = true
		place.Align = "center"
	}
	if id == PanelOnboarding {
		// A setup dialog is centred on the output, independent of the bar edge
		// or the widget that happened to launch it.
		place.BarZone, place.Gap = 0, 0
		place.AnchorX, place.AnchorY = 0, 0
		place.Align, place.CenterY = "center", true
	}
	return place
}

func (r *Registry) panelOverlapLocked(output uint32, place *Placement) {
	if place.Attached() && r.panelThemeFor(output).Surfaces.Bar == 0xff {
		place.Overlap = 1
	}
}

func (r *Registry) acquirePanelLeases(h *PanelHost) error {
	switch h.id {
	case PanelClock:
		lease, err := r.clock.Acquire(time.Second)
		if err != nil {
			return err
		}
		h.leases = []*services.Lease{lease}
	case PanelMonitor:
		interval := monitorLeaseInterval(r.cfg.Monitor)
		for _, sel := range append(monitorLeaseSelectors(), services.Selector{Source: services.SourceProcess}) {
			lease, err := r.metrics.Acquire(sel, interval)
			if err != nil {
				releaseAll(h.leases)
				h.leases = nil
				return err
			}
			h.leases = append(h.leases, lease)
		}
		h.monitorInterval = interval
	case PanelSession:
		lease, err := r.metrics.Acquire(services.Selector{Source: services.SourceBattery}, time.Second)
		if err != nil {
			return err
		}
		h.leases = []*services.Lease{lease}
	case PanelAudio:
		if r.audio == nil {
			h.errLabel = "audio unavailable"
			return nil
		}
		lease, err := r.audio.MixerAcquire()
		if err != nil {
			h.errLabel = err.Error()
			return nil
		}
		h.mixerLease = lease
	case PanelNetwork:
		lease, err := r.metrics.Acquire(services.Selector{Source: services.SourceNetwork}, time.Second)
		if err != nil {
			return err
		}
		h.leases = []*services.Lease{lease}
	case PanelWeather:
		lease, err := r.weather.Acquire(r.cfg.Weather.Interval)
		if err != nil {
			// An unconfigured weather block has no interval to lease at; the
			// panel still opens and asks for a place.
			return nil
		}
		h.leases = []*services.Lease{lease}
	case PanelControlCenter:
		for _, sel := range append(monitorLeaseSelectors(), services.Selector{Source: services.SourceBattery}) {
			lease, err := r.metrics.Acquire(sel, time.Second)
			if err != nil {
				releaseAll(h.leases)
				h.leases = nil
				return err
			}
			h.leases = append(h.leases, lease)
		}
		lease, err := r.clock.Acquire(time.Second)
		if err != nil {
			releaseAll(h.leases)
			h.leases = nil
			return err
		}
		h.leases = append(h.leases, lease)
		if r.cfg.Weather.Interval > 0 {
			lease, err := r.weather.Acquire(r.cfg.Weather.Interval)
			if err != nil {
				releaseAll(h.leases)
				h.leases = nil
				return err
			}
			h.leases = append(h.leases, lease)
		}
	}
	return nil
}

// refreshMonitorLeasesLocked re-leases an open system monitor at the configured
// refresh when it differs from the interval its leases hold. The new leases
// are taken before the old ones go, so no source stops in between; on a
// failure the monitor keeps sampling at the old interval.
func (r *Registry) refreshMonitorLeasesLocked(h *PanelHost) {
	if h == nil || r.metrics == nil || h.monitorInterval == monitorLeaseInterval(r.cfg.Monitor) {
		return
	}
	old, oldInterval := h.leases, h.monitorInterval
	h.leases = nil
	if err := r.acquirePanelLeases(h); err != nil {
		h.leases, h.monitorInterval = old, oldInterval
		return
	}
	releaseAll(old)
	// Forget the resolved subjects so the next sync re-leases their rate
	// rings at the new interval.
	h.ccIface, h.ccDevice = "", ""
	r.syncRateSubjectsLocked(h, r.sample, h.monitorInterval)
}

// monitorLeaseSelectors are the sources the Control Centre's Monitor page and
// the system monitor's System page chart. Battery is the Control Centre's
// alone, and processes the system monitor's.
func monitorLeaseSelectors() []services.Selector {
	return []services.Selector{
		{Source: services.SourceCPU},
		{Source: services.SourceMemory},
		{Source: services.SourceCPU, Subject: "temperature"},
		{Source: services.SourceGPU},
		{Source: services.SourceFilesystem, Subject: "/"},
		{Source: services.SourceNetwork},
		{Source: services.SourceBlock},
	}
}

// monitorLeaseInterval is the system monitor's sampling interval: the
// configured refresh, never below one second.
func monitorLeaseInterval(m config.Monitor) time.Duration {
	return time.Duration(max(m.Refresh, 1)) * time.Second
}

func placeholderTree() *ui.Node {
	btn := func(text, action string) *ui.Node {
		return &ui.Node{
			Kind: ui.KindButton, Text: text, Action: action,
			Name: text, Role: "button", Focusable: true,
		}
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, Padding: theme.MarginL, Children: []*ui.Node{
		{Kind: ui.KindText, Text: "Panel"},
		btn("Lock", "lock"),
		btn("Two", "two"),
		btn("Three", "three"),
	}}
}

func panelSurfaceID(id PanelID) string { return "panel:" + id.String() }

// blur-exempt: the shield paints nothing. It is a transparent, fullscreen input
// catcher, so it has no ground for a backdrop to sit under, and it opens before
// the panel it guards -- a capture here would photograph the screen a second
// time for no one to look at.
func (r *Registry) shieldSpec(h *PanelHost, generation uint64) *wayland.AuxSpec {
	return &wayland.AuxSpec{
		ID:            panelShieldSurfaceID(h.output),
		Namespace:     "sysc-shell-shield",
		Layer:         layerOverlay,
		Anchor:        uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorBottom | layershell.ZwlrLayerSurfaceV1AnchorLeft | layershell.ZwlrLayerSurfaceV1AnchorRight),
		ExclusiveZone: -1,
		Keyboard:      keyboardNone,
		OnDrop:        func() { r.dropPanelShield(h.output, h) },
		Callbacks: wayland.HostCallbacks{
			Configure: func(int, int, int) error { return nil },
			Render:    func([]byte, int, int, int) error { return nil },
			Handle: func(e wayland.Event) bool {
				if e.Kind != wayland.EventPointerPress {
					return false
				}
				r.mu.Lock()
				defer func() {
					if newest := r.newestPanelOnOutputLocked(h.output); newest == nil || newest.id != PanelOnboarding {
						r.tryOpenOnboardingLocked(0)
					}
					r.mu.Unlock()
				}()
				if !r.roots.owns(panelGroupRoot()) || r.roots.gen() != generation ||
					time.Now().Before(h.shieldQuiet) {
					return false
				}
				// A press over an open panel's own body is not a click
				// outside, even when the compositor hands it to the shield.
				// Taking it as one closed Settings under a click on its rail,
				// and said nothing about why.
				for _, open := range r.panelHosts {
					if open.output == h.output && open.rect.Contains(int(e.X), int(e.Y)) {
						log.Printf("shell: shield took a press inside %s at %.0f,%.0f; keeping the panel open", open.id, e.X, e.Y)
						return false
					}
				}
				newest := r.newestPanelOnOutputLocked(h.output)
				if newest == nil {
					return false
				}
				if newest.id == PanelOnboarding && newest.onbMoveMode {
					newest.moveOnboardingTo(r, int(math.Floor(e.X))-newest.rect.W/2,
						int(math.Floor(e.Y))-newest.rect.H/2)
					return true
				}
				if newest.id == PanelOnboarding {
					if err := r.markOnboardingOutcomeLocked(onboarding.OutcomeDismissed); err != nil {
						log.Printf("shell: dismiss onboarding: %v", err)
					}
				}
				if newest.id == PanelPower {
					r.dismissPowerLocked(newest)
				} else {
					r.closePanelLocked(newest.id)
				}
				return true
			},
		},
	}
}

// glassCadence is how often a visible material surface asks for a fresh ground.
//
// The default is deliberately conservative: the screencopy readback is the
// tranche's largest unmeasured cost, and the design makes the cadence a
// measured value rather than a taste. One hundred milliseconds is one capture in
// ten frames, and the still-frame skip removes most of those.
const glassCadence = 100 * time.Millisecond

// lensSampleRows is how many rows the still-frame skip compares: enough to
// notice a region that changed, far cheaper than the capture itself.
const lensSampleRows = 8

// wantsLens reports whether this surface should keep asking for fresh frames:
// the material paints from a capture, the shell can account for its own pixels
// in that capture, and the captures have not failed past the ladder's cap.
//
// Auto-frost over plain content paints the sharp capture, which no recapture
// replaces, so wantsLens does not distinguish the tones: the gate is the
// ladder's, and a frame that changes nothing is dropped on arrival.
func (h *PanelHost) wantsLens(t Theme) bool {
	// The power menu's ground is a crop of the whole output; a recapture of
	// that region would hold the full-screen menu itself.
	if h.id == PanelPower {
		return false
	}
	m := materialFor(t, true)
	if m.Tone == render.ToneNone || m.Intensity == 0 || h.lensOursFrame == nil {
		return false
	}
	return h.lensFailures < render.MaxLensFailures
}

// lensRung answers whether the frame this surface holds is current. The paint
// path uses it to choose between the live frame and the capture the surface
// opened with, so a stale lens degrades to a ground the surface can trust
// rather than showing content from an unbounded moment ago.
func (h *PanelHost) lensRung(now time.Time) render.LensRung {
	age := time.Duration(0)
	if !h.lensAt.IsZero() && h.lensFrame != nil {
		age = now.Sub(h.lensAt)
	}
	return render.LensRungFor(render.LensState{
		FrameAge:     age,
		Failures:     h.lensFailures,
		OursComplete: h.lensOursFrame != nil,
	})
}

// maybeRecapture asks the platform for one fresh ground when the surface's
// material wants one.
//
// The paint path is the only caller, so "painting" is what "visible" means here.
// While the surface is still fading in the requests are back-to-back, which is
// what makes the ground track the content as the panel appears; afterwards the
// cadence applies, and never more than one capture is in flight.
func (h *PanelHost) maybeRecapture(r *Registry, t Theme, now time.Time) {
	if h.id == PanelPower {
		return
	}
	// A request that never came back is a failure. The owner has no channel to
	// report a dropped capture, and the age bound is the same fact either way:
	// the frame did not arrive.
	if h.lensPending && now.Sub(h.lensAt) > render.MaxLensAge {
		h.lensPending = false
		h.lensFailures++
	}
	if r == nil || h.global == 0 || !h.wantsLens(t) || h.lensPending {
		return
	}
	opacity, _, _ := h.panelReveal()
	interval := lensInterval(opacity < 1)
	if interval > 0 && !h.lensAt.IsZero() && now.Sub(h.lensAt) < interval {
		return
	}
	h.lensAt = now
	if r.trySendAux(wayland.AuxRequest{Output: h.global, ID: panelSurfaceID(h.id), Recapture: true}) {
		h.lensPending = true
	}
}

// lensInterval is how long to wait before asking for another frame: none at all
// while the surface is still appearing, which is what makes the ground track the
// content as the panel fades in, and the cadence once it has settled.
func lensInterval(revealing bool) time.Duration {
	if revealing {
		return 0
	}
	return glassCadence
}

// backdropFor is the image this panel composites beneath its root fill: the
// material's ground when the theme names one, and the blurred capture
// otherwise. A material whose capture never arrived falls back to the capture
// path rather than painting a guess. Its strength is bounded by the text floor,
// not by taste.
func (h *PanelHost) backdropFor(t Theme) *ui.Image {
	if h.id == PanelPower && h.powerGroundFallback {
		return nil
	}
	m := materialFor(t, h.backdrop != nil)
	if m.Tone == render.ToneNone || m.Intensity == 0 {
		return h.backdrop
	}
	ground := h.backdrop
	// The lens is a candidate, not a replacement: while the ladder says the
	// frame is current it paints, and when it stops saying so the surface drops
	// back to the capture it opened with.
	if h.lensFrame != nil && h.lensRung(time.Now()) == render.LensLive {
		ground = h.lensFrame
	}
	ground = render.Materialize(h.backdropSharp, ground, m)
	if m.Refract > 0 {
		ground = render.Refract(ground, h.refractionFor(ground))
	}
	return ground
}

// refractionFor scales this surface's geometry into the capture's pixels: the
// capture is taken at reduced resolution, so a corner radius in logical pixels
// has to come down with it. The profile's own distances are in capture pixels
// already.
//
// The terms are full whenever the material refracts: stage 1 offers one glass
// look, and the intensity axis drives its tone. The press ring rides the ripple
// the latest press started, so it travels while that ripple runs and is gone
// when it has finished.
func (h *PanelHost) refractionFor(img *ui.Image) render.Refraction {
	if img == nil || img.Width <= 0 || img.Height <= 0 {
		return render.Refraction{}
	}
	scale := 1.0
	if w, _ := h.surfaceSize(); w > 0 {
		scale = float64(w) / float64(img.Width)
	}
	radius := int(float64(h.surfaceRadius()) / scale)
	r := render.Refraction{
		W: img.Width, H: img.Height,
		Radius: radius,
		Bend:   1, Fringe: 1, Dome: 1,
	}
	if phase, x, y, ok := h.anim.LastRipple(); ok && phase > 0 && phase < 1 {
		r.Press = phase
		r.PressX, r.PressY = int(float64(x)/scale), int(float64(y)/scale)
	}
	return r
}

// clampMaterialIntensity returns the highest intensity at which the material
// keeps the ground behind a panel's text as legible as that surface already is.
//
// Contrast is not monotone in the ground: it falls as the ground approaches the
// text's own luma, so the bound has to look at every ground, not the extremes
// alone. It sweeps all 256, which is affordable because it is resolved once per
// theme rather than per frame, and takes the strongest intensity that leaves
// every ground at least as legible as it was without the material and never
// below the theme's text floor. Where a surface is already under that floor, the
// material may not make it worse either.
//
// Panels are opaque at the default preset, where no ground shows through and
// nothing binds; at the translucent end the bound bites in the tens.
func clampMaterialIntensity(t Theme, m render.Material, fill render.Color) int {
	if m.Tone == render.ToneNone || fill.A == 0 {
		return 0
	}
	text := theme.Color{R: t.OnSurface.R, G: t.OnSurface.G, B: t.OnSurface.B, A: 0xff}
	contrastAt := func(intensity uint8, ground uint8) float64 {
		l := overlayLuma(fill, render.TransferLuma(m.Tone, intensity, ground))
		return theme.ContrastRatio(text, theme.Color{R: l, G: l, B: l, A: 0xff})
	}
	allowed := 0
	for i := 1; i <= theme.GlassIntensityMax; i++ {
		i8 := uint8(i)
		ok := true
		for g := 0; g <= 255; g++ {
			g8 := uint8(g)
			base := contrastAt(0, g8)
			// Only the grounds this surface already makes legible are the
			// material's business: where the capture itself leaves text under
			// the floor, repairing that is the opacity floor's problem, not the
			// material's, and every range of grounds crosses the text's own luma
			// somewhere.
			//
			// Above the floor the rule is the floor, not the base contrast. One
			// of the two tones always moves the ground towards the text — milk
			// for light text, smoke for dark — so demanding that no ground lose
			// contrast forbids that tone outright. Measured live on 2026-10-15:
			// the first version of this rule left smoke byte-identical to no
			// material at all, and the second left milk at zero in the dark
			// scheme.
			if base < theme.TextContrast {
				continue
			}
			if contrastAt(i8, g8) < theme.TextContrast-materialContrastTolerance {
				ok = false
				break
			}
		}
		if !ok {
			break
		}
		allowed = i
	}
	if limit := int(m.Intensity); allowed > limit {
		allowed = limit
	}
	return allowed
}

// materialContrastTolerance is how much contrast the material may cost a
// ground, in ratio units, before the bound stops it. A material is a deliberate
// change to what shows through, so requiring it to be exact to the last decimal
// would resolve every translucent panel to no material at all; a tenth is below
// the resolution of the floors themselves and far below a visible difference.
const materialContrastTolerance = 0.1

// overlayLuma composites a root fill over a grey ground: the luma the painter
// leaves in a panel's interior. Colour is dropped because the floor is a
// luminance rule and the worst-case contents are achromatic.
func overlayLuma(fill render.Color, ground uint8) uint8 {
	a := float64(fill.A) / 255
	l := float64(fill.R)*0.299 + float64(fill.G)*0.587 + float64(fill.B)*0.114
	return uint8(l*a + float64(ground)*(1-a) + 0.5)
}

// surfaceRadius is the panel's own corner. A detached panel takes Material's
// extra-large step; an attached one keeps the bar's radius so the join and its
// fillet do not move. Children still inherit the theme radius.
func (h *PanelHost) surfaceRadius() int { return h.surfaceRadiusFor(h.theme) }

func (h *PanelHost) surfaceRadiusFor(t Theme) int {
	if h.place.Attached() {
		return t.Radius
	}
	return t.Shapes.ExtraLarge
}

// rootStyle picks the alpha this panel's root fill paints at.
//
// An attached panel normally resolves its root at the *bar's* opacity, because
// with nothing captured behind it the panel and the bar read as one joined
// ground and the detached panel alpha would composite a different colour.
//
// A backdrop makes them separate grounds again. The bar's alpha is fully opaque
// whenever the bar is, so keeping it would paint straight over the blur and
// throw the capture away -- which is exactly what the renderer's
// TestOpaqueRootHidesTheBackdrop asserts an opaque root does.
//
// Only a panel draws its own rim; the bar, toasts and tray surfaces sit
// directly on the shared surface and leave it zero. An attached panel paints
// none either: it and the bar are one ground, and a stroke would read as a
// seam between them.
func (h *PanelHost) rootStyle(t Theme, blurBehind bool) render.Style {
	var s render.Style
	switch {
	case h.place.Attached() && h.backdrop == nil:
		s = t.AttachedPanelStyle()
	case h.place.Attached():
		s = t.PanelStyle()
	default:
		s = t.PanelStyle()
		s.Rim = t.Outline
	}
	s.SurfaceRadius = h.surfaceRadiusFor(t)
	if h.id == PanelSettings {
		s.SurfaceOpacity = max(s.SurfaceOpacity, settingsOpacityFloor)
	} else if h.id == PanelOnboarding && blurBehind && !t.Outlined {
		// Standard and Compact are fully opaque by default, which hides the
		// onboarding backdrop. Keep the setup frame lightly translucent when
		// blur is enabled; its content card remains independently opaque.
		s.SurfaceOpacity = min(s.SurfaceOpacity, opacityAlpha(onboardingBlurOpacityPercent, true))
	}
	// A refracting material draws a wider edge than a hairline: the bevel reads
	// against the surface's own boundary.
	if t.Glass == theme.GlassFull {
		s.RimWidth = 2
	}
	if h.id == PanelPower {
		if h.powerGroundFallback {
			s.SurfaceOpacity = 255
		}
		if h.powerFullscreen {
			// The surface is the scrim over the live desktop; the sheet inside
			// it carries the panel fill.
			s.RootScrim = true
			s.Radius, s.SurfaceRadius = 0, 0
			s.Rim = Color{}
			s.RimWidth = 0
		}
	}
	return s
}

// settingsPanelSize is settings redesign D10: 72 percent of the output's
// width and 88 percent of its height, capped at 1120x820.
func settingsPanelSize(outputW, outputH int) ui.Rect {
	return ui.Rect{W: min(1120, outputW*72/100), H: min(820, outputH*88/100)}
}

// onboardingPanelSize keeps the wizard compact on desktop outputs. Shorter
// outputs retain the settings panel's responsive height, while longer setup
// content scrolls inside the 640-pixel frame.
func onboardingPanelSize(outputW, outputH int) ui.Rect {
	size := settingsPanelSize(outputW, outputH)
	size.H = min(size.H, 640)
	return size
}

// settingsOpacityFloor is the least alpha the settings root paints at (D7):
// the pane is read for minutes at a time, over whatever is behind it.
const settingsOpacityFloor uint8 = 0xf0

// onboardingBlurOpacityPercent leaves enough of the backdrop visible to read
// as glass under the otherwise-opaque Standard and Compact presets.
const onboardingBlurOpacityPercent = 90

func (r *Registry) panelSpec(h *PanelHost, m Margins) *wayland.AuxSpec {
	anchor := uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorLeft)
	switch h.place.BarEdge {
	case "bottom":
		anchor = uint32(layershell.ZwlrLayerSurfaceV1AnchorBottom | layershell.ZwlrLayerSurfaceV1AnchorLeft)
	case "right":
		anchor = uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorRight)
	}
	// Body is the one output-space rectangle shared by placement and capture.
	region := h.rect
	if region.W <= 0 || region.H <= 0 {
		region = h.place.Rect()
	}
	if h.place.CenterY {
		// Floating roots keep one output anchor as the bar moves between
		// edges; their margins already describe an output-space body.
		anchor = uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorLeft)
		m = Margins{Top: region.Y, Left: region.X}
	}
	joints := h.place.Joints()
	m = panelSurfaceMargins(h.place, m)
	width, height := h.surfaceSize()
	opaque := h.theme.BackgroundOpaque()
	if !h.place.Attached() {
		// Floating panels paint at their panel opacity, not the bar's. The
		// opaque-region promise must match the actual root fill or the
		// compositor will skip blending the backdrop.
		opaque = h.rootStyle(h.theme, r.cfg.Theme.BlurBehind).WithPaper(h.paper).RootFill().A == 0xff
	}
	var input []ui.Rect
	if joints != (Joints{}) {
		// The joints and a flush panel's screen-edge wedge hang past the body
		// over whatever is beneath; only the body takes input.
		input = []ui.Rect{h.surfaceBody(width, height)}
		// ponytail: omit the hint for fillet-expanded surfaces; add a body-aware
		// opaque-region API only if compositor profiling shows this matters.
		opaque = false
	}
	// Nil disables the capture entirely, so a shell with blur off pays none of
	// its cost rather than capturing and discarding. A compositor that blurs
	// does the job itself, through BlurShape — unless this surface paints a
	// material, which needs the captured pixels and therefore takes the capture
	// whichever compositor it is on.
	material := materialFor(h.theme, r.cfg.Theme.BlurBehind)
	capture := region
	if h.id == PanelPower {
		// The power menu captures the whole output once and crops it, so
		// full screen has a ground without a recapture (sysc-2253).
		capture = h.place.Output
	}
	var blurRegion *ui.Rect
	if r.cfg.Theme.BlurBehind && (material.Tone != render.ToneNone || !r.caps.Blur) {
		blurRegion = &capture
		// The capture must not hold a panel that is still fading out.
		r.finishPanelExitsLocked()
	}
	return &wayland.AuxSpec{
		ID:            panelSurfaceID(h.id),
		Namespace:     "sysc-shell-panel",
		Layer:         layerOverlay,
		Anchor:        anchor,
		MarginTop:     int32(m.Top),
		MarginBottom:  int32(m.Bottom),
		MarginLeft:    int32(m.Left),
		MarginRight:   int32(m.Right),
		Width:         int32(width),
		Height:        int32(height),
		InputRects:    input,
		ExclusiveZone: -1,
		Keyboard:      keyboardExclusive,
		BlurRegion:    blurRegion,
		BlurRadius:    r.cfg.Theme.BlurRadius,
		BackdropSharp: material.Tone == render.ToneAuto,
		// A material that paints from the blurred ground keeps that ground
		// live: the region stays capturable and the shell asks for frames at
		// its own cadence.
		Recapture: material.Tone != render.ToneNone,
		OnDrop:    func() { r.dropPanelAux(h) },
		Callbacks: wayland.HostCallbacks{
			// Delivered from the Wayland goroutine before the surface exists,
			// so it takes the registry lock exactly as Render does.
			Backdrop: func(sharp, ground *ui.Image) {
				r.mu.Lock()
				defer r.mu.Unlock()
				if h.id == PanelPower {
					h.powerSharp, h.powerGround, h.powerCaptureOutput = sharp, ground, capture
					h.syncPowerGround()
					return
				}
				h.backdropSharp, h.backdrop = sharp, ground
			},
			// A live ground: the frame becomes the lens's candidate, and the
			// ladder decides at paint time whether it is current enough to
			// paint. A frame that matches the last one updates the clock and
			// nothing else, so a still region costs no repaint.
			MaterialFrame: func(img *ui.Image) {
				r.mu.Lock()
				defer r.mu.Unlock()
				h.lensPending = false
				if img == nil {
					h.lensFailures++
					return
				}
				h.lensFailures = 0
				now := time.Now()
				if !render.FrameDiffers(h.lensLast, img, lensSampleRows) {
					h.lensAt = now
					return
				}
				h.lensLast, h.lensAt = img, now
				frame := img
				if h.lensOursFrame != nil {
					frame = render.Unmix(img, h.lensOursFrame)
				}
				h.lensFrame = frame
				r.publishSurface(h.global, panelSurfaceID(h.id))
			},
			BlurShape: func() []ui.Rect {
				r.mu.Lock()
				defer r.mu.Unlock()
				return h.blurShape(r)
			},
			OpaqueBackground: opaque,
			Radius:           h.surfaceRadius(),
			Configure:        h.configureLocking(r),
			Render:           h.renderLocking(r),
			Handle:           h.handle(r),
			WantIME: func() bool {
				// syncIME calls this from the Wayland goroutine outside any
				// handler, so the tree can be mid-rebuild under r.mu (GH #6).
				r.mu.Lock()
				defer r.mu.Unlock()
				n := h.focused()
				return !h.exiting && n != nil && n.Kind == ui.KindTextField
			},
			IBeamAt: func(x, y float64) bool {
				r.mu.Lock()
				defer r.mu.Unlock()
				n := h.hitFocusable(int(math.Floor(x)), int(math.Floor(y)))
				return n != nil && n.Kind == ui.KindTextField
			},
		},
	}
}

// blurShape is the region the compositor blurs behind the panel, in surface
// coordinates: its whole silhouette, joints and screen-edge wedge included. An
// attached panel on a frosted bar blurs so it shares the bar's ground; any
// panel blurs when blur-behind is on and the compositor can. Caller holds
// r.mu.
func (h *PanelHost) blurShape(r *Registry) []ui.Rect {
	// A material paints its own ground from the capture, so the compositor's
	// blur would be a second blur over it.
	if materialFor(h.theme, r.cfg.Theme.BlurBehind).Tone != render.ToneNone {
		return nil
	}
	if !(h.place.Attached() && h.theme.Blur) && !(r.cfg.Theme.BlurBehind && r.caps.Blur) {
		return nil
	}
	opacity, _, _ := h.panelReveal()
	if opacity < panelBlurFloor {
		return nil
	}
	w, hgt := h.logicalW, h.logicalH
	if w <= 0 || hgt <= 0 {
		w, hgt = h.surfaceSize()
	}
	shape := ui.SurfaceShape{Body: h.surfaceBody(w, hgt), Radius: h.surfaceRadius(), Scale: ui.Scale120(h.scale120)}
	if h.place.Attached() {
		j := h.place.Joints()
		shape.AttachEdge = h.place.BarEdge
		shape.JointLeft, shape.JointRight, shape.EdgeFillet = h.revealJoints(opacity)
		shape.EdgeLeft, shape.EdgeRight = j.FlushLeft, j.FlushRight
	}
	return ui.BlurStrips(shape)
}

// edgeExtent is how far a flush panel's surface reaches past its far edge,
// to hold the wedge that curves it into the screen's side.
func (h *PanelHost) edgeExtent(j Joints) int {
	if j.Flush() {
		return h.place.Fillet
	}
	return 0
}

// surfaceSize is the surface the placed panel needs: its body widened by the
// joints and lengthened by any screen-edge wedge.
func (h *PanelHost) surfaceSize() (w, hgt int) {
	j := h.place.Joints()
	if h.place.sideAxis() {
		return h.place.Panel.W + h.edgeExtent(j), h.place.Panel.H + j.Left + j.Right
	}
	return h.place.Panel.W + j.Left + j.Right, h.place.Panel.H + h.edgeExtent(j)
}

// surfaceBody is where the body sits in a surface of the given size: inset by
// the left joint, and below the screen-edge wedge when the bar is on the lower
// edge.
// driveTooltip arms the hover card for the node under the pointer, the way
// the bar does for its widgets. The card is placed on the output, so the
// node's surface rect is moved by where the panel body sits there.
func (h *PanelHost) driveTooltip(r *Registry) {
	text, anchor := tooltipAt(h.root, h.hoverX, h.hoverY)
	text = h.say(text)
	if text == "" {
		r.dwell.leave()
		return
	}
	w, hgt := h.logicalW, h.logicalH
	if w <= 0 || hgt <= 0 {
		w, hgt = h.surfaceSize()
	}
	body := h.surfaceBody(w, hgt)
	anchor.X += h.rect.X - body.X
	anchor.Y += h.rect.Y - body.Y
	r.dwell.enterOnOutput(h.output, anchor, text)
}

// tooltipAt is the hover text of the innermost node under x, y, and that
// node's bounds. The walk only descends into nodes containing the point, so a
// row scrolled out of its list is never found.
func tooltipAt(root *ui.Node, x, y int) (string, ui.Rect) {
	text, bounds := "", ui.Rect{}
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil || !n.Bounds.Contains(x, y) {
			return
		}
		if n.Tooltip != "" {
			text, bounds = n.Tooltip, n.Bounds
		} else if n.Kind == ui.KindButton && n.Name != "" && iconOnlyButton(n) {
			// A glyph alone does not say what it does, and the name every
			// control already carries for assistive software does.
			text, bounds = n.Name, n.Bounds
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	return text, bounds
}

// iconOnlyButton reports a button that shows a glyph and no words.
func iconOnlyButton(n *ui.Node) bool {
	icon := n.Icon != ""
	var words func(*ui.Node) bool
	words = func(n *ui.Node) bool {
		if n == nil {
			return false
		}
		icon = icon || n.Kind == ui.KindIcon
		return n.Text != "" || slices.ContainsFunc(n.Children, words)
	}
	return !words(n) && icon
}

func (h *PanelHost) surfaceBody(w, hgt int) ui.Rect {
	j := h.place.Joints()
	edge := h.edgeExtent(j)
	if h.place.sideAxis() {
		body := ui.Rect{Y: j.Left, W: max(0, w-edge), H: max(0, hgt-j.Left-j.Right)}
		if h.place.BarEdge == "right" {
			body.X = edge
		}
		return body
	}
	body := ui.Rect{X: j.Left, W: max(0, w-j.Left-j.Right), H: max(0, hgt-edge)}
	if h.place.BarEdge == "bottom" {
		body.Y = edge
	}
	return body
}

func panelSurfaceMargins(place Placement, margins Margins) Margins {
	joints := place.Joints()
	if place.sideAxis() {
		margins.Top -= joints.Left
		margins.Bottom -= joints.Right
	} else {
		margins.Left -= joints.Left
		margins.Right -= joints.Right
	}
	return margins
}

// panelFontFamily resolves the font of the output the panel opens on. A panel
// is per-output, so a connector with its own bar font must not open a panel in
// the global family.
func (r *Registry) panelFontFamily(output uint32) string {
	connector := ""
	if bar, ok := r.bars[output]; ok {
		connector = bar.connector()
	}
	return r.cfg.ForConnector(connector).FontFamily
}

func (h *PanelHost) ensureText() error {
	if h.text != nil {
		return nil
	}
	var text *render.TextRenderer
	var err error
	if h.fontCatalog != nil {
		text, err = h.fontCatalog.textRenderer(h.fontFamily)
	} else {
		fonts, mapErr := render.NewSystemFontMap(h.fontFamily, render.DefaultFontCacheDir())
		if mapErr != nil {
			return mapErr
		}
		text = render.NewTextRendererWithFontMap(fonts)
	}
	if err != nil {
		return err
	}
	h.text = text
	return nil
}

// The configure and render callbacks take the registry lock, like handle
// already does. Panel geometry and the panel tree are written from relay
// goroutines — the launcher's result relay rebuilds an open panel, which
// re-lays it out at this geometry — so the compositor's callbacks cannot read
// or write it unlocked. rebuildPanel already runs under the lock and calls
// configure directly, which is why the locking wrapper is separate.
func (h *PanelHost) configureLocking(r *Registry) func(int, int, int) error {
	return func(w, height, scale120 int) error {
		held := r.lockPanelOwner()
		defer r.unlockPanelOwner(held)
		// Settings and the plugin store measure text as their trees are
		// built, first at the bar's scale or none. At another scale the tree
		// is rebuilt before it is laid out: laying out the stale one first
		// can fail to fit and close the surface. A new size needs the same,
		// because the trees size their columns from the placement: an output
		// that rotates re-places the panel after its new scale arrived.
		resized := h.logicalW > 0 && (w != h.logicalW || height != h.logicalH)
		if built, measured := h.treeScale(); measured && (built != scale120 || resized) && ui.Scale120(scale120).Valid() {
			h.logicalW, h.logicalH, h.scale120 = w, height, scale120
			if err := h.ensureText(); err != nil {
				return err
			}
			r.rebuildPanel(h)
		}
		return h.configure(w, height, scale120)
	}
}

func (h *PanelHost) renderLocking(r *Registry) func([]byte, int, int, int) error {
	return func(pixels []byte, width, height, stride int) error {
		held := r.lockPanelOwner()
		defer r.unlockPanelOwner(held)
		// The paint path is where a surface is by definition visible, so it is
		// where a live ground asks for its next frame.
		if r.cfg.Theme.BlurBehind {
			h.maybeRecapture(r, h.theme, time.Now())
		}
		return h.render(r.cfg.Theme.BlurBehind, pixels, width, height, stride)
	}
}

// lockPanelOwner times only panel lock wait and hold while SIGUSR2 tracing is
// active. Ordinary input and paint keep the existing mutex path.
func (r *Registry) lockPanelOwner() *trace.Region {
	wait := shellTraceRegion("shell.Registry.mu.wait")
	r.mu.Lock()
	if wait == nil {
		return nil
	}
	wait.End()
	return shellTraceRegion("shell.Registry.mu.held")
}

func (r *Registry) unlockPanelOwner(held *trace.Region) {
	if held != nil {
		held.End()
	}
	r.mu.Unlock()
}

func shellTraceRegion(name string) *trace.Region {
	if !trace.IsEnabled() {
		return nil
	}
	return trace.StartRegion(context.Background(), name)
}

func (h *PanelHost) configure(w, height, scale120 int) error {
	var focusKey, focusName string
	var focusKind ui.Kind
	if h.id == PanelPluginStore && h.pluginStoreConfigured {
		if focused := h.focused(); focused != nil {
			focusKey, focusName, focusKind = focused.StableKey(), focused.Name, focused.Kind
		}
	}
	if h.id == PanelPower {
		h.syncPowerGround()
	}
	h.logicalW, h.logicalH, h.scale120 = w, height, scale120
	if err := h.ensureText(); err != nil {
		return err
	}
	if h.id == PanelPower {
		action := ""
		if n := h.focused(); n != nil {
			action = n.Action
		}
		h.root = powerTree(h)
		h.focus = ui.Focusables(h.root)
		h.roving.Count = len(h.focus)
		h.focusPowerAction(action)
	}
	ui.SizeControls(h.root, h.metrics())
	box := h.surfaceBody(w, height)
	if h.id == PanelOnboarding && h.root != nil {
		if err := onbFitFrame(h, box); err != nil {
			return err
		}
	}
	layout := func() error {
		if h.root != nil && h.root.Kind == ui.KindRow {
			return ui.Layout(h.root, box, h.measureText())
		}
		return ui.LayoutColumn(h.root, box, h.measureText())
	}
	if err := layout(); err != nil {
		// When an output shrinks, niri can configure a panel once with its
		// old margins against the new output, narrower than the placement
		// the shell has already sent. That configure is transient, so lay
		// out at the placement and let the canvas clip until the next.
		placed := h.place.Panel
		if placed.W <= 0 || placed.H <= 0 || (w >= placed.W && height >= placed.H) {
			return err
		}
		box = h.surfaceBody(max(w, placed.W), max(height, placed.H))
		if err := layout(); err != nil {
			return err
		}
	}
	if h.fitOpenMenu(box) {
		if err := layout(); err != nil {
			return err
		}
		h.fitOpenMenu(box)
	}
	if h.id == PanelSettings {
		if h.settingsRailRevealPending != "" {
			rail := keyedScroll(h.root, settingsRailKey)
			var section *ui.Node
			for _, candidate := range ui.Focusables(rail) {
				if candidate.Action == "section:"+h.settingsRailRevealPending {
					section = candidate
					break
				}
			}
			if rail != nil && section != nil {
				if scrollNodeIntoView(rail, section) {
					if err := layout(); err != nil {
						return err
					}
				}
				h.settingsRailScroll = rail.ScrollOffset
				h.settingsRailRevealPending = ""
			}
		} else if offset, ok := settingsScrollOffsetFor(h.root, settingsRailKey); ok {
			h.settingsRailScroll = offset
		}
		if h.displaysRevealPending {
			body := keyedScroll(h.root, settingsBodyKey)
			for _, n := range ui.Focusables(body) {
				if n.Name != "Revert preview" {
					continue
				}
				if scrollNodeIntoView(body, n) {
					if err := layout(); err != nil {
						return err
					}
				}
				h.settingsScroll = body.ScrollOffset
				h.displaysRevealPending = false
				break
			}
		}
	}
	if h.id != PanelPluginStore {
		return nil
	}
	h.focus = ui.Focusables(h.root)
	h.roving.Count = len(h.focus)
	if !h.pluginStoreConfigured {
		h.pluginStoreConfigured = true
		h.focusPluginStoreSelection()
		return nil
	}
	for i, n := range h.focus {
		if n == nil {
			continue
		}
		if focusKey != "" && n.StableKey() == focusKey || focusKey == "" && focusName != "" && n.Kind == focusKind && n.Name == focusName {
			h.roving.Set(i)
			return nil
		}
	}
	h.focusPluginStoreSelection()
	return nil
}

func (h *PanelHost) measureText() ui.MeasureText {
	scale := ui.Scale120(h.scale120)
	if !scale.Valid() {
		scale = ui.ScaleUnit
	}
	style := h.theme.PanelStyle()
	style.Scale120 = scale
	return func(s string, attrs ui.TextAttrs) (int, int) {
		spec := render.SpecFor(style, attrs)
		if h.text != nil && spec.Size > 0 {
			mw, mh, err := h.text.Measure(s, spec, attrs.Tabular)
			if err == nil {
				return scale.Logical(mw), scale.Logical(mh)
			}
		}
		// ponytail: fallback assumes one 8px cell per rune; the configured text
		// shaper owns script-aware widths whenever it is available.
		return utf8.RuneCountInString(s) * 8, 16
	}
}

// twoLineRowHeight fits a list row's name over its caption at the panel's own
// text size. A nil host measures with the fallback cell.
func (h *PanelHost) twoLineRowHeight(role theme.TextRole, pad int) int {
	if h == nil {
		h = &PanelHost{}
	}
	measure := h.measureText()
	_, name := measure("Ag", ui.TextAttrs{Role: role})
	_, caption := measure("Ag", ui.TextAttrs{Role: theme.RoleCaption})
	return name + theme.MarginXXS + caption + 2*pad
}

// headlineRowHeight is the height of a panel header row titled in
// RoleHeadline: the standard control, or the title's line where that is
// taller, as it is on the mini row (sysc-2250). It measures, so it records the
// scale for treeScale: a configure at another scale, or before the panel had
// its text renderer, rebuilds the tree with real metrics.
func (h *PanelHost) headlineRowHeight(title string) int {
	_, th := h.measureText()(title, ui.TextAttrs{Role: theme.RoleHeadline})
	h.headlineTreeScale, h.headlineMeasured = h.scale120, true
	return max(h.metrics().StandardControl, th)
}

// panelReveal is the surface's reveal: its opacity and slide.
func (h *PanelHost) panelReveal() (opacity float64, offsetX, offsetY int) {
	if h == nil || h.anim == nil || !h.anim.has(panelSurfaceID(h.id), animVisible) {
		return 1, 0, 0
	}
	key := panelSurfaceID(h.id)
	opacity = h.anim.PanelOpacity(key)
	slide := h.anim.PanelSlide(key)
	switch h.place.BarEdge {
	case "top":
		offsetY = -slide
	case "bottom":
		offsetY = slide
	case "left":
		offsetX = -slide
	case "right":
		offsetX = slide
	}
	return opacity, offsetX, offsetY
}

// revealJoints scales each joint and the screen-edge wedge by the reveal's
// opacity, so they grow out of the bar with the panel rather than popping.
func (h *PanelHost) revealJoints(opacity float64) (left, right, edge int) {
	j := h.place.Joints()
	scale := func(v int) int { return int(math.Round(float64(v) * opacity)) }
	return scale(j.Left), scale(j.Right), scale(h.edgeExtent(j))
}

// fitOpenMenu keeps the open list on the panel. A list that does not fit
// below its trigger opens upward when there is more room above, and one that
// fits neither way shows the rows the roomier side holds. It reports whether
// the number of visible rows changed, which needs another layout before the
// list can be placed.
func (h *PanelHost) fitOpenMenu(body ui.Rect) bool {
	m := h.menu
	if !m.Opened() || h.menuPath == "" {
		return false
	}
	var n *ui.Node
	var find func(*ui.Node)
	find = func(c *ui.Node) {
		if c == nil || n != nil {
			return
		}
		if c.Kind == ui.KindMenu && (c.Action == h.menuPath || c.Action == "set:"+h.menuPath) && len(c.Children) > 0 {
			n = c
			return
		}
		for _, child := range c.Children {
			find(child)
		}
	}
	find(h.root)
	if n == nil || n.ItemHeight <= 0 {
		return false
	}
	fixed := 2 * ui.MenuSheetPadding
	if m.filter != nil {
		fixed += n.Children[0].Bounds.H
	}
	fit := func(room int) int { return max((room-fixed)/n.ItemHeight, 0) }
	want := min(menuVisibleRows, m.optionCount())
	below := body.Y + body.H - (n.Bounds.Y + n.Bounds.H)
	above := n.Bounds.Y - body.Y
	rows, up := want, false
	switch {
	case fit(below) >= want:
	case fit(above) > fit(below):
		rows, up = min(want, fit(above)), true
	default:
		rows = max(fit(below), 1)
	}
	if rows != m.visibleRows {
		m.setVisibleRows(rows)
		m.keepCursorVisible()
		n.Children = m.Node().Children
		return true
	}
	if up {
		popup := ui.MenuPopupBounds(n)
		for _, child := range n.Children {
			offsetNodeY(child, n.Bounds.Y-(popup.Y+popup.H))
		}
	}
	return false
}

// markMenuRowHover resolves the open menu's option onto the render copy.
func markMenuRowHover(root *ui.Node, path string, m *Menu, x, y int) {
	if m == nil || path == "" {
		return
	}
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if n.Kind == ui.KindMenu && n.Action == path {
			if i := m.RowAt(n, x, y); i >= 0 && i < len(n.Children) && n.Children[i] != nil {
				n.Children[i].State |= ui.StateHovered
				n.Children[i].HoverProgress = 1
			}
			return
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
}

func markPluginDropZones(root *ui.Node, drag *ui.Drag) {
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if n.Kind == ui.KindDropZone {
			n.DropActive = drag != nil && drag.Accepts(n)
		}
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(root)
}

func (h *PanelHost) render(blurBehind bool, pixels []byte, width, height, stride int) error {
	if err := h.ensureText(); err != nil {
		return err
	}
	c, err := render.NewCanvas(pixels, width, height, stride)
	if err != nil {
		return err
	}
	scale := ui.Scale120(h.scale120)
	if !scale.Valid() {
		scale = ui.ScaleUnit
	}
	w, hgt := h.logicalW, h.logicalH
	if w <= 0 || hgt <= 0 {
		w, hgt = h.surfaceSize()
	}
	body := h.surfaceBody(w, hgt)
	// The painter consumes a copy. Pointer state and effect phase are render
	// values, so neither resolver mutates the retained panel tree.
	page, viewport, pageProgress, pageOffset := h.controlCentrePageVisual()
	if page != nil && pageOffset != 0 {
		offsetNodeY(page, pageOffset)
	}
	// The copy carries only what the view can see: 939 application rows cost
	// tens of megabytes to clone per frame and the painter cannot draw most of
	// them (GH #454). Dropped children keep their slots as bare nodes, so
	// every consumer that addresses children by position -- applyEditorView's
	// live-to-copy mirror above all -- still sees the tree it expects.
	root := copyNodeVisible(h.root, ui.Rect{}, false)
	if h.id == PanelPlugin {
		markPluginDropZones(root, &h.drag)
	}
	if page != nil && pageOffset != 0 {
		offsetNodeY(page, -pageOffset)
	}
	h.applyEditorView(root)
	h.pointer.apply(root, h.anim)
	h.applyFocusView(root)
	if h.menu != nil && h.menu.Opened() && h.menuPath != "" {
		markMenuRowHover(root, h.menuPath, h.menu, h.hoverX, h.hoverY)
	}
	if err := h.resolveEffectMotionLocked(root); err != nil {
		return err
	}
	resolveProgressMotion(h.anim, root)
	h.applyBadgePop(root)
	resolveSpriteMotion(h.anim, root)

	paintTheme := h.paintTheme()
	style := h.rootStyle(paintTheme, blurBehind).WithPaper(h.paper)
	style.Scale120 = scale
	style.Body = body
	opacity, offsetX, offsetY := h.panelReveal()
	if h.place.Attached() {
		style.AttachEdge = h.place.BarEdge
		j := h.place.Joints()
		style.JointLeft, style.JointRight, style.EdgeFillet = h.revealJoints(opacity)
		style.EdgeLeft, style.EdgeRight = j.FlushLeft, j.FlushRight
	}
	style.Backdrop = h.backdropFor(paintTheme)
	err = render.Paint(c, root, h.text, style)
	if err != nil {
		return err
	}
	if viewport != nil && pageProgress < 1 {
		wash := style.RootFill()
		wash.A = uint8(math.Round(float64(wash.A) * (1 - pageProgress)))
		c.FillRounded(scale.PhysicalRect(viewport.Bounds), 0, wash)
	}
	c.ApplySurfaceTransform(opacity, scale.Physical(offsetX), scale.Physical(offsetY))
	return nil
}

func (h *PanelHost) handle(r *Registry) func(wayland.Event) bool {
	return func(e wayland.Event) (changed bool) {
		held := r.lockPanelOwner()
		if h.exiting {
			r.unlockPanelOwner(held)
			return false
		}
		defer func() {
			if r.onboardingPending && r.panelHosts[PanelOnboarding] == nil {
				r.tryOpenOnboardingLocked(0)
			}
			r.unlockPanelOwner(held)
		}()
		wasVisible := h.focusVisible
		switch e.Kind {
		case wayland.EventPointerPress:
			h.focusVisible = false
			h.pointerX, h.pointerY, h.pointerKnown = e.X, e.Y, true
		case wayland.EventPointerAxis:
			if e.AxisValue != 0 || e.AxisDiscrete != 0 || e.AxisValue120 != 0 {
				h.focusVisible = false
			}
		case wayland.EventPointerMotion, wayland.EventPointerEnter:
			moved := !h.pointerKnown || e.X != h.pointerX || e.Y != h.pointerY
			if e.Kind == wayland.EventPointerMotion && moved {
				h.focusVisible = false
				if h.sliderDrag != nil && e.X != h.pointerX {
					h.sliderDragged = true
				}
			}
			h.pointerX, h.pointerY, h.pointerKnown = e.X, e.Y, true
		case wayland.EventPointerLeave:
			h.pointerKnown = false
		}
		defer func() { changed = changed || wasVisible != h.focusVisible && h.focused() != nil }()
		switch e.Kind {
		case wayland.EventKeyPress, wayland.EventPointerPress:
			h.inputSerial = e.Serial
		}
		switch e.Kind {
		case wayland.EventKeyPress:
			h.mods = e.Mods
			return h.keyEvent(r, e)
		case wayland.EventIME:
			return h.applyIME(r, e)
		case wayland.EventPaste:
			return h.applyPaste(r, e.Paste)
		case wayland.EventPointerAxis:
			return h.scrollAxis(r, e)
		case wayland.EventKeyRelease:
			h.mods = e.Mods
			return false
		case wayland.EventPointerEnter, wayland.EventPointerMotion:
			h.hoverX, h.hoverY = int(math.Floor(e.X)), int(math.Floor(e.Y))
			if h.id == PanelOnboarding && h.onbMoving && e.Kind == wayland.EventPointerMotion {
				h.moveOnboardingTo(r, h.rect.X+h.hoverX-h.onbGrabX, h.rect.Y+h.hoverY-h.onbGrabY)
				return false
			}
			if h.drag.Source != nil {
				wasActive := h.drag.Active()
				h.drag.Move(e.X, e.Y)
				if !h.drag.Active() {
					return false
				}
				if h.id == PanelSettings {
					// The settings lane paints one hover target, so repaint only
					// when it changes. Plugin gaps change once when dragging starts.
					return h.barDragHover()
				}
				return !wasActive
			}
			if n := h.sliderDrag; n != nil {
				before := int(n.Value)
				ui.SliderAt(n, h.hoverX)
				if liveSlider(n.Action) && int(n.Value) != before {
					h.commitSlider(r, n)
				}
				return true
			}
			if h.scrollDrag != nil {
				ui.ScrollSetFromY(h.scrollDrag, h.hoverY)
				h.notePluginStoreScroll(h.scrollDrag)
				if h.logicalW > 0 {
					_ = h.configure(h.logicalW, h.logicalH, h.scale120)
				}
				return true
			}
			if h.stripDrag.node != nil {
				return h.dragStrip()
			}
			if h.fieldDrag != nil {
				if n := h.focused(); h.fieldFor(n) == h.fieldDrag {
					h.fieldDrag.SetCaret(h.fieldOffsetAt(n, h.fieldDrag), true)
					h.fieldDrag.SyncTo(n)
					return true
				}
				h.fieldDrag = nil
			}
			h.driveTooltip(r)
			// Only a change of resolved target repaints. Movement inside the
			// control the pointer is already on resolves to the same key and
			// costs nothing.
			return h.pointerChanged(r, h.pointer.setHover(hoverKeyAt(h.root, h.hoverX, h.hoverY)))
		case wayland.EventPointerLeave:
			r.dwell.leave()
			h.pressed = ""
			h.sliderDrag = nil
			h.sliderDragged = false
			h.drag.Cancel()
			h.scrollDrag = nil
			h.stripDrag = stripDrag{}
			h.fieldDrag = nil
			return h.pointerChanged(r, h.pointer.clear())
		case wayland.EventPointerPress:
			h.hoverX, h.hoverY = int(math.Floor(e.X)), int(math.Floor(e.Y))
			// A click acts on the control; its hint has done its job.
			r.dwell.leave()
			if h.id == PanelOnboarding && h.onbMoveMode && e.Button == btnLeft && !e.Mods.Has(ui.ModSuper) {
				if n := h.hitFocusable(h.hoverX, h.hoverY); n == nil || n.Action != "onb-move" {
					h.moveOnboardingTo(r, h.rect.X+h.hoverX-h.rect.W/2,
						h.rect.Y+h.hoverY-h.rect.H/2)
					return false
				}
			}
			if h.id == PanelOnboarding && e.Button == btnLeft && e.Mods.Has(ui.ModSuper) {
				h.onbMoving = true
				h.onbGrabX, h.onbGrabY = h.hoverX, h.hoverY
				h.pressed = ""
				return false
			}
			// The clear glyph sits inside the field's own bounds, so it is
			// resolved before any panel's hit testing gets a look at the point.
			if h.searchClearPress(r, e) {
				return true
			}
			if h.id == PanelWallpaper && h.wallpaperPointerPress(r, e) {
				return true
			}
			if h.id == PanelLauncher && h.launcherPointerPress(r, e) {
				return true
			}
			if s := scrollTrackAt(h.root, h.hoverX, h.hoverY); s != nil {
				h.scrollDrag = s
				ui.ScrollSetFromY(s, h.hoverY)
				h.notePluginStoreScroll(s)
				if h.logicalW > 0 {
					_ = h.configure(h.logicalW, h.logicalH, h.scale120)
				}
				return true
			}
			if n := h.hitFocusable(h.hoverX, h.hoverY); n != nil {
				h.pressed = n.StableKey()
				if h.anim != nil && ui.Animated(n) && h.pressed != "" {
					h.anim.TargetRipple(h.pressed, h.hoverX, h.hoverY)
				}
				h.pointerChanged(r, h.pointer.setPress(n.StableKey()))
				h.setFocus(n)
				if n.Kind == ui.KindDragSource {
					h.drag.Begin(n, e.X, e.Y)
				}
				if isStrip(n) {
					h.stripDrag = stripDrag{node: n, x: h.hoverX, offset: n.ScrollOffset}
				}
				if n.Kind == ui.KindSlider {
					ui.SliderAt(n, h.hoverX)
					h.sliderDrag = n
					h.sliderDragged = false
				}
				if n.Kind == ui.KindTextField && !n.Multiline && (e.Button == btnLeft || e.Button == 0) {
					h.pressField(n, e.Mods)
				}
				return true
			}
			return false
		case wayland.EventPointerRelease:
			h.hoverX, h.hoverY = int(math.Floor(e.X)), int(math.Floor(e.Y))
			if h.id == PanelOnboarding && h.onbMoving && e.Button == btnLeft {
				h.onbMoving = false
				h.pressed = ""
				return false
			}
			h.fieldDrag = nil
			h.stripDrag = stripDrag{}
			if h.sliderDrag != nil {
				n := h.sliderDrag
				ui.SliderAt(n, h.hoverX)
				h.sliderDrag = nil
				h.sliderDragged = false
				h.pointerChanged(r, h.pointer.setPress(""))
				h.pressed = ""
				h.commitSlider(r, n)
				return true // Repaint the released capture even without a receiver.
			}
			if h.scrollDrag != nil {
				h.scrollDrag = nil
				h.afterPluginStoreScroll(r)
				return true
			}
			if h.drag.Active() {
				zone := ui.FindDropZone(h.root, &h.drag)
				dropX, dropY := int(h.drag.X), int(h.drag.Y)
				payload, ok := h.drag.Drop(zone)
				h.drag.Cancel()
				h.pressed = ""
				h.pointerChanged(r, h.pointer.setPress(""))
				if ok && zone != nil {
					if strings.HasPrefix(zone.Action, "bar-lane:") {
						return h.barDrop(r, zone, payload, dropX, dropY)
					}
					r.deliverPluginText(zone.Action, payload, v1.EventDrop)
					return true
				}
				return true
			}
			n := h.hitFocusable(h.hoverX, h.hoverY)
			pressed := h.pressed
			h.pressed = ""
			cleared := h.pointerChanged(r, h.pointer.setPress(""))
			// A press in a text field placed its caret; releasing it is not an
			// activation. Enter submits a field, never the pointer.
			if n != nil && pressed != "" && n.StableKey() == pressed && n.Kind != ui.KindTextField {
				if h.id == PanelFiles && h.filesPointerRelease(r, n) {
					return true
				}
				return h.activate(r)
			}
			return cleared
		}
		return false
	}
}

// multiClickInterval and multiClickSlop bound a double or triple press: the
// same field, soon enough, and near enough to the previous press.
const (
	multiClickInterval = 400 * time.Millisecond
	multiClickSlop     = 4
)

// pressField places the caret of a single-line field under a primary press:
// one press sets it (Shift extends the selection) and starts a drag, two
// select the word there, three select the line. Multiline fields keep
// focus-only presses until the painter exposes per-line hit testing.
func (h *PanelHost) pressField(n *ui.Node, mods ui.Mods) {
	f := h.fieldFor(n)
	if f == nil {
		return
	}
	now := time.Now()
	if f == h.clickField && now.Sub(h.clickAt) <= multiClickInterval &&
		abs(h.hoverX-h.clickX) <= multiClickSlop && abs(h.hoverY-h.clickY) <= multiClickSlop {
		h.clicks++
	} else {
		h.clicks = 1
	}
	h.clickField, h.clickAt, h.clickX, h.clickY = f, now, h.hoverX, h.hoverY
	pos := h.fieldOffsetAt(n, f)
	switch h.clicks {
	case 1:
		f.SetCaret(pos, mods.Has(ui.ModShift))
		h.fieldDrag = f
	case 2:
		f.SelectWordAt(pos)
	default:
		f.SelectLineAt(pos)
	}
	f.BreakUndo()
	f.SyncTo(n)
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// fieldOffsetAt is the text offset under the pointer in a single-line field,
// measured through the field's current scroll the way it was painted.
func (h *PanelHost) fieldOffsetAt(n *ui.Node, f *ui.Field) int {
	view := copyNode(n)
	view.Editing, view.ScrollX = true, f.ScrollX
	return render.FieldOffsetAt(view, h.hoverX, h.measureText())
}

// keyEvent is the live key path: the platform has already resolved the key
// through the active layout.
func (h *PanelHost) keyEvent(r *Registry, e wayland.Event) bool {
	return h.keyInput(r, ui.KeyInput{Code: e.Key, Sym: e.Sym, Text: e.Text, Mods: e.Mods, Serial: e.Serial})
}

// navKey is the code a live key event navigates as; see ui.KeyInput.NavCode.
// Every surface's key switch takes it, never the raw code.
func navKey(e wayland.Event) uint32 {
	return ui.KeyInput{Code: e.Key, Sym: e.Sym}.NavCode()
}

// keyPress resolves a raw evdev code through the US fallback. Tests and any
// caller holding only a code use it.
func (h *PanelHost) keyPress(r *Registry, key uint32) bool {
	return h.keyInput(r, ui.FallbackKey(key, h.mods))
}

func (h *PanelHost) keyInput(r *Registry, k ui.KeyInput) (changed bool) {
	if focusInput(k) && !h.focusVisible {
		h.focusVisible = true
		defer func() { changed = changed || h.focused() != nil }()
	}
	if h.id == PanelPower {
		return h.powerKeyInput(r, k)
	}
	key := k.NavCode()
	if h.id == PanelOnboarding && h.onbMoveMode {
		dx, dy := 0, 0
		switch key {
		case keyLeft:
			dx = -theme.MarginL
		case keyRight:
			dx = theme.MarginL
		case keyUp:
			dy = -theme.MarginL
		case keyDown:
			dy = theme.MarginL
		case keyEnter, keySpace, keyEsc:
			h.onbMoveMode = false
			r.rebuildPanel(h)
			return true
		case keyTab:
			h.onbMoveMode = false
			r.rebuildPanel(h)
		}
		if dx != 0 || dy != 0 {
			h.moveOnboardingTo(r, h.rect.X+dx, h.rect.Y+dy)
			return true
		}
	}
	if h.menu != nil && h.menu.Opened() {
		if !h.menu.Handle(key) {
			// A picker's well takes the keys the menu itself does not: the
			// text of a family name and the keys that edit it, through the
			// same engine as every other field.
			if h.menu.Filtering() {
				var res ui.FieldResult
				if h.menu.Edit(func(f *ui.Field) { res = f.HandleKey(k) }) && res.Handled {
					r.requestClipboard(res, k.Serial)
					r.rebuildPanel(h)
					return true
				}
			}
			return false
		}
		if !h.menu.Opened() && key != keyEsc {
			if strings.HasPrefix(h.menuPath, "plugin-set:") {
				_ = r.handlePluginManager(h, &ui.Node{
					Kind: ui.KindMenu, Action: h.menuPath, Text: h.menu.Value(),
				})
			} else {
				h.applyMenu(r, h.menuPath)
			}
		}
		r.rebuildPanel(h)
		return true
	}
	if key == keyEsc && h.escapeStep(r) {
		return true
	}
	// With nothing typed the search box has no use for the arrows, and the
	// picker opens on it: Left and Right are the grid's, as Up and Down are.
	if n := h.focused(); h.id == PanelWallpaper && (key == keyLeft || key == keyRight) &&
		n != nil && n.Kind == ui.KindTextField && n.Text == "" && h.wallpaperKeyPress(r, key) {
		return true
	}
	// A focused field takes its editing keys first. Space is text there and
	// the accept key everywhere else, because fieldKey reports no focus for a
	// control. Enter submits by falling through to the path it always took,
	// so a launcher still runs its selection and a form still activates.
	// The launcher is type-to-search: its well always has focus, and the list
	// keys (Up, Down, Page, Home, End, Enter) drive the results, not the caret.
	if h.id == PanelFiles && h.filesKeyPress(r, key, k) {
		return true
	}
	if h.id == PanelLauncher && h.launcherKeyPress(r, key) {
		return true
	}
	if res, focused := h.fieldKey(r, k); focused && res.Handled && !res.Submit {
		return true
	}
	if h.id == PanelPluginStore && h.pluginStoreKeyPress(r, key) {
		return true
	}
	if h.id == PanelWallpaper && h.wallpaperKeyPress(r, key) {
		return true
	}
	if h.id == PanelTerminalArt && h.artKeyPress(r, key) {
		return true
	}
	if h.id == PanelClipboard && h.clipboardKeyPress(r, key) {
		return true
	}
	if h.id == PanelSettings && h.barKeyPress(r, key) {
		return true
	}
	if h.id == PanelPlugin {
		// A bare key typed into a field is text, so a field keeps it; one
		// held with Ctrl or Alt that the field did not use above cannot be
		// text, and still reaches the plugin (Notes saves on Ctrl+S).
		typing := false
		if n := h.focused(); n != nil && n.Kind == ui.KindTextField {
			typing = !h.mods.Has(ui.ModCtrl) && !h.mods.Has(ui.ModAlt)
		}
		if !typing {
			mods := make([]string, 0, 3)
			if h.mods.Has(ui.ModAlt) {
				mods = append(mods, "alt")
			}
			if h.mods.Has(ui.ModCtrl) {
				mods = append(mods, "ctrl")
			}
			if h.mods.Has(ui.ModShift) {
				mods = append(mods, "shift")
			}
			if shortcut := panelShortcutKey(k.Sym); shortcut != "" && r.plugins != nil && r.plugins.deliverShortcut(shortcut, mods) {
				return true
			}
		}
	}
	switch key {
	case keyEsc:
		if h.id == PanelSettings && h.settingsBrowsePending {
			h.invalidateSettingsBrowse()
			r.rebuildPanel(h)
			return true
		}
		if h.id == PanelFiles && r.files != nil {
			if len(r.files.pendingDelete) > 0 {
				r.files.pendingDelete = nil
				r.rebuildPanel(h)
				return true
			}
			if r.files.renameFrom != "" {
				r.files.renameFrom, r.files.renameDraft = "", ""
				r.rebuildPanel(h)
				return true
			}
			if len(r.files.selected) > 0 {
				r.files.clearSelected()
				r.rebuildPanel(h)
				return true
			}
		}
		if h.id == PanelMonitor && h.processSelected != (services.ProcessIdentity{}) {
			h.processSelected = services.ProcessIdentity{}
			h.processMemory = services.ProcessMemory{}
			h.processMemoryOf = services.ProcessIdentity{}
			r.rebuildPanel(h)
			return true
		}
		if h.id == PanelSettings && h.query != "" {
			h.query = ""
			h.search = ui.NewField("")
			r.rebuildPanel(h)
			return true
		}
		if h.id == PanelOnboarding {
			if err := r.markOnboardingOutcomeLocked(onboarding.OutcomeDismissed); err != nil {
				log.Printf("shell: dismiss onboarding: %v", err)
			}
		}
		r.closePanelLocked(h.id)
		return true
	case keyTab:
		if h.mods.Has(ui.ModShift) || k.Sym == ui.SymISOLeftTab {
			h.roving.Set(tabStop(h.focus, h.roving.Index(), -1))
		} else {
			h.roving.Set(tabStop(h.focus, h.roving.Index(), 1))
		}
		h.afterFocusChange(r)
		return true
	case keyLeft, keyUp:
		// Up and Down walk the panel; changing a slider they pass over would
		// alter a setting nobody meant to touch.
		if key == keyLeft && (h.adjustSlider(r, key) || h.stepStrip(-1)) {
			return true
		}
		h.roving.Prev()
		h.afterFocusChange(r)
		return true
	case keyRight, keyDown:
		if key == keyRight && (h.adjustSlider(r, key) || h.stepStrip(1)) {
			return true
		}
		h.roving.Next()
		h.afterFocusChange(r)
		return true
	case keyHome, keyEnd:
		if h.adjustSlider(r, key) {
			return true
		}
		off := 1 << 30
		if key == keyHome {
			off = 0
		}
		if !h.scrollTo(off) {
			return false
		}
		h.afterPluginStoreScroll(r)
		return true
	case keyPageUp:
		return h.scrollBodyBy(-h.scrollPage())
	case keyPageDown:
		return h.scrollBodyBy(h.scrollPage())
	case keySpace, keyEnter:
		if n := h.focused(); n != nil && h.anim != nil && ui.Animated(n) {
			if key := n.StableKey(); key != "" {
				h.anim.TargetRipple(key, n.Bounds.X+n.Bounds.W/2, n.Bounds.Y+n.Bounds.H/2)
				r.startSurfaceFrames(h)
			}
		}
		return h.activate(r)
	}
	return false
}

// fieldKey applies one key to the focused text field. Text changes run the
// field's change path (query, plugin change event, setting); caret and
// selection moves only repaint. The bool reports whether a field had focus.
func (h *PanelHost) fieldKey(r *Registry, k ui.KeyInput) (ui.FieldResult, bool) {
	n := h.focused()
	f := h.fieldFor(n)
	if f == nil {
		return ui.FieldResult{}, false
	}
	res := f.HandleKey(k)
	if !res.Handled {
		return res, true
	}
	f.SyncTo(n)
	r.requestClipboard(res, k.Serial)
	if res.Changed {
		h.fieldChanged(r, n, f)
	}
	return res, true
}

// panelShortcutKey names a keysym the way plugin shortcuts are declared:
// "home", a lowercase letter, or a digit. Anything else is not a shortcut.
func panelShortcutKey(sym uint32) string {
	if sym == ui.SymHome {
		return "home"
	}
	sym = uint32(unicode.ToLower(rune(sym)))
	if sym >= 'a' && sym <= 'z' || sym >= '0' && sym <= '9' {
		return string(rune(sym))
	}
	return ""
}

func (h *PanelHost) scrollAxis(r *Registry, e wayland.Event) bool {
	delta := 0
	switch {
	case e.AxisDiscrete != 0:
		delta = int(e.AxisDiscrete) * wheelStepPixels
	case e.AxisValue120 != 0:
		delta = int(e.AxisValue120) * wheelStepPixels / 120
	default:
		delta = int(e.AxisValue)
	}
	if delta == 0 {
		return false
	}
	if h.menuPopupAtPointer() {
		if h.menu.wheel(wheelRows(delta, wheelStepPixels)) {
			r.rebuildPanel(h)
		}
		return true
	}
	if h.id == PanelLauncher {
		// The wheel moves by visual rows: a grid row is l.columns results.
		l := launcherLayoutFor(r, h)
		h.launcherMoveSel(r, wheelRows(delta, l.slot)*l.columns)
		return true
	}
	if s := stripAt(h.root, h.hoverX, h.hoverY); s != nil && (e.Axis == 1 || stripCanMove(s, delta)) {
		return h.scrollByOn(s, delta)
	}
	if !h.scrollBy(delta) {
		return false
	}
	h.afterPluginStoreScroll(r)
	return true
}

const wheelStepPixels = 40

func wheelRows(delta, rowHeight int) int {
	if delta == 0 || rowHeight <= 0 {
		return 0
	}
	rows := delta / rowHeight
	if rows == 0 {
		if delta > 0 {
			return 1
		}
		return -1
	}
	return rows
}

func (h *PanelHost) menuPopupAtPointer() bool {
	if h == nil || h.menu == nil || !h.menu.Opened() || h.menuPath == "" {
		return false
	}
	for _, n := range h.focus {
		if n == nil || n.Kind != ui.KindMenu ||
			(n.Action != h.menuPath && n.Action != "set:"+h.menuPath) {
			continue
		}
		if ui.MenuPopupBounds(n).Contains(h.hoverX, h.hoverY) {
			return true
		}
	}
	return false
}

func (h *PanelHost) scrollBy(delta int) bool {
	return h.scrollByOn(scrollAt(h.root, h.hoverX, h.hoverY), delta)
}

// scrollBodyBy pages the panel's content. Keyboard paging has no pointer to
// aim with, and a panel can hold chrome scrollables beside its content: the
// Settings pane's rail is one, and tree order would hand every page key to
// it. The wheel still goes to whatever is under the pointer.
// scrollPage is how far Page Up and Page Down move: the viewport less a strip
// that stays on screen, so no row is skipped.
func (h *PanelHost) scrollPage() int {
	if s := scrollBody(h.root); s != nil && s.Bounds.H > 0 {
		return max(s.Bounds.H*9/10, 1)
	}
	return max(h.logicalH, 1)
}

func (h *PanelHost) scrollBodyBy(delta int) bool {
	return h.scrollByOn(scrollBody(h.root), delta)
}

func (h *PanelHost) scrollByOn(s *ui.Node, delta int) bool {
	if s == nil {
		return false
	}
	ui.ScrollBy(s, delta)
	h.notePluginStoreScroll(s)
	if h.id == PanelLauncher {
		h.launcherScroll = s.ScrollOffset
	}
	if h.logicalW > 0 {
		_ = h.configure(h.logicalW, h.logicalH, h.scale120)
	}
	return true
}

// scrollBody is the scrollable a panel scrolls as a whole. A panel can hold
// more than one: the Settings pane's rail is chrome beside its content, and
// tree order hands the offset to whichever was built first. The keyed body
// wins when the tree has one; otherwise the first scrollable does.
func scrollBody(root *ui.Node) *ui.Node {
	for _, key := range []string{settingsBodyKey, settingsSearchBodyKey} {
		if s := keyedScroll(root, key); s != nil {
			return s
		}
	}
	return findScroll(root)
}

func keyedScroll(n *ui.Node, key string) *ui.Node {
	if n == nil {
		return nil
	}
	if (n.Kind == ui.KindScroll || n.Kind == ui.KindVirtualList) && n.Key == key {
		return n
	}
	for _, c := range n.Children {
		if got := keyedScroll(c, key); got != nil {
			return got
		}
	}
	return nil
}

func (h *PanelHost) scrollTo(off int) bool {
	s := scrollBody(h.root)
	if s == nil {
		return false
	}
	s.ScrollOffset = off
	ui.ScrollBy(s, 0)
	h.notePluginStoreScroll(s)
	if h.logicalW > 0 {
		_ = h.configure(h.logicalW, h.logicalH, h.scale120)
	}
	return true
}

func findScroll(n *ui.Node) *ui.Node {
	if n == nil {
		return nil
	}
	if scrollsDown(n) {
		return n
	}
	for _, c := range n.Children {
		if got := findScroll(c); got != nil {
			return got
		}
	}
	return nil
}

// scrollAt is the scrollable region the wheel acts on: the deepest one under
// the pointer, or the first in the tree when the pointer is over none.
//
// The fallback is what findScroll alone used to do, and on a panel with one
// scrollable the two agree. They stop agreeing as soon as a panel has two --
// the wallpaper picker has a folder list above its tile grid -- because tree
// order then hands every wheel event to whichever happens to be built first,
// and no amount of clicking in the other one can change that.
//
// Deepest wins because scrollables nest: a list inside a scrolled region is
// the one the pointer is really over.
func scrollAt(root *ui.Node, x, y int) *ui.Node {
	if hit := deepestScrollAt(root, x, y); hit != nil {
		return hit
	}
	return findScroll(root)
}

// scrollTrackAt is the scrollable whose scrollbar track the pointer is on.
// Like scrollAt, this has to consider every scrollable rather than the first:
// a track belongs to one region, and testing only one of two means the other
// region's bar cannot be dragged at all.
func scrollTrackAt(root *ui.Node, x, y int) *ui.Node {
	var hit *ui.Node
	forEachScroll(root, func(s *ui.Node) {
		if hit == nil && ui.ScrollTrack(s).Contains(x, y) {
			hit = s
		}
	})
	return hit
}

func forEachScroll(n *ui.Node, fn func(*ui.Node)) {
	if n == nil {
		return
	}
	if n.Kind == ui.KindScroll || n.Kind == ui.KindVirtualList {
		fn(n)
	}
	for _, c := range n.Children {
		forEachScroll(c, fn)
	}
}

func deepestScrollAt(n *ui.Node, x, y int) *ui.Node {
	if n == nil || !n.Bounds.Contains(x, y) {
		return nil
	}
	for _, c := range n.Children {
		if got := deepestScrollAt(c, x, y); got != nil {
			return got
		}
	}
	if scrollsDown(n) {
		return n
	}
	return nil
}

// scrollsDown reports a vertical scrollable. A sideways strip is never the
// body a page key or a wheel elsewhere in the panel means.
func scrollsDown(n *ui.Node) bool {
	return n.Kind == ui.KindScroll && !n.Horizontal || n.Kind == ui.KindVirtualList
}

func (h *PanelHost) applyIME(r *Registry, e wayland.Event) bool {
	return h.editField(r, func(f *ui.Field) {
		f.DeleteSurrounding(int(e.IMEDeleteBefore), int(e.IMEDeleteAfter))
		if e.IMECommit != "" {
			f.Commit(e.IMECommit)
		}
		f.Preedit(e.IMEPreedit)
	})
}

// pressMenuFilter answers a press inside an open picker that landed on its
// filter well rather than on an option. The menu stays open and the well keeps
// the caret; letting the press fall through would close the menu on the value
// the cursor happened to rest on, so aiming at the well would commit a choice.
// A press on the well's clear glyph never reaches here: searchClearPress takes
// it on the press, before this runs on the release.
func (h *PanelHost) pressMenuFilter(r *Registry) bool {
	r.rebuildPanel(h)
	return true
}

// searchClearPress empties a search well when the press lands on the trailing
// clear glyph paintTextField draws in it. It is here rather than in one
// panel's own handler because the glyph is painted by shared chrome: the
// launcher, the settings search and the wallpaper picker all name their field
// "Search", so wiring it to one would leave a live affordance dead in the
// other two.
func (h *PanelHost) searchClearPress(r *Registry, e wayland.Event) bool {
	if e.Button != btnLeft {
		return false
	}
	n := searchClearAt(h.root, h.hoverX, h.hoverY)
	if n == nil {
		return false
	}
	// editField edits whatever is focused, and a press on the well is a press
	// on the field whether or not it already held focus.
	h.setFocus(n)
	return h.editField(r, func(f *ui.Field) { f.Clear() })
}

// searchClearAt finds the field whose clear glyph covers the point. A text
// field is a leaf, so the glyph leaves nothing in the tree to hit; render owns
// where it was drawn and answers for it here too.
func searchClearAt(n *ui.Node, x, y int) *ui.Node {
	if n == nil {
		return nil
	}
	if render.SearchClearBox(n).Contains(x, y) {
		return n
	}
	for _, c := range n.Children {
		if got := searchClearAt(c, x, y); got != nil {
			return got
		}
	}
	return nil
}

func (h *PanelHost) editField(r *Registry, fn func(*ui.Field)) bool {
	// An open picker owns text entry for as long as it is open. Its well is
	// deliberately not focusable — the menu node takes the presses — so it is
	// answered for here rather than through the focused node.
	if h.menu.Filtering() && h.menu.Opened() {
		if !h.menu.Edit(fn) {
			return false
		}
		r.rebuildPanel(h)
		return true
	}
	n := h.focused()
	f := h.fieldFor(n)
	if f == nil {
		return false
	}
	fn(f)
	f.SyncTo(n)
	return h.fieldChanged(r, n, f)
}

// fieldChanged carries a field's new text to whoever owns it: a plugin's
// change event, the Bluetooth prompt, a panel query, the plugin manager, or
// a setting.
func (h *PanelHost) fieldChanged(r *Registry, n *ui.Node, f *ui.Field) bool {
	if h.id == PanelSettings {
		if lane, ok := strings.CutPrefix(n.Action, "bar-add-filter:"); ok && barLaneLabels[lane] != "" {
			h.barAddFilter = f.Text
			r.rebuildPanel(h)
			return true
		}
		if role, ok := strings.CutPrefix(n.Action, "palette-role:"); ok {
			r.paletteRoleEdited(h, role, f.Text)
			return true
		}
		switch n.Action {
		case "palette-edit-name":
			r.paletteNameEdited(h, f.Text)
			return true
		case pluginManagerFilterAction:
			r.rebuildPanel(h)
			return true
		case "palette-name", "palette-import-path":
			return true // read when their button is pressed; never a setting
		}
	}
	if _, ok := parsePluginAction(n.Action); ok {
		r.deliverPluginText(n.Action, n.Text, v1.EventChange)
		return true
	}
	if n.Action == "bluetooth-prompt-input" {
		r.rebuildPanel(h)
		return true
	}
	switch n.Action {
	case "network-manual-ssid", "network-vpn-username", "network-vpn-password", "network-vpn-name":
		r.rebuildPanel(h)
		return true
	}
	if h.id == PanelFiles && n.Action == files.ActionRename {
		if r.files != nil {
			r.files.renameDraft = f.Text
		}
		return true
	}
	if n.Name == "Search" {
		if n.Action == "network-vpn-search" {
			h.scrollNetworkToTop()
		}
		if h.id == PanelSettings {
			h.invalidateSettingsBrowse()
			h.settingsSearchScrollTop = strings.TrimSpace(f.Text) != ""
		}
		h.query = f.Text
		if h.id == PanelPluginStore {
			h.pluginStoreQuery.Text = f.Text
			h.pluginStoreScroll = 0
		}
		if h.id == PanelLauncher {
			h.launcherHistoryBrowsing = false
			h.launcherHistoryCursor = 0
			h.launcherHistoryDraft = ""
			// A failed activation's error answers that attempt, not the
			// search the user has moved on to.
			h.errLabel = ""
			h.launcherAttempt++
			h.launcherSel = 0
			h.launcherScroll = 0
			r.launcherSendQuery(h, h.query)
		}
		idx := h.roving.Index()
		r.rebuildPanel(h)
		h.roving.Set(idx)
		return true
	}
	if strings.HasPrefix(n.Action, "plugin-set:") {
		// A plugin setting text field is a draft: the well keeps the buffer
		// and Enter or the Save pill commits it. Persisting on every change
		// wrote the config and woke the plugin once per keystroke.
		if n.Kind == ui.KindTextField {
			return true
		}
		return r.handlePluginManager(h, n)
	}
	h.applySetting(r, n)
	return true
}

// fieldFor is the retained editor behind a text-field node: the Bluetooth
// PIN, the network password, a panel search, a plugin field's retained
// editor, or a settings entry. It is created on first use and synced from
// the node, so every path that edits or paints a field shares one state.
func (h *PanelHost) fieldFor(n *ui.Node) *ui.Field {
	if n == nil || n.Kind != ui.KindTextField {
		return nil
	}
	var f *ui.Field
	if n.Action == "bluetooth-prompt-input" && bluetoothBodyVisible(h) {
		if h.bluetoothInput == nil {
			h.bluetoothInput = ui.NewField("")
			h.bluetoothInput.Masked = true
		}
		h.bluetoothInput.SyncFrom(n)
		f = h.bluetoothInput
	} else if n.Action == "network-vpn-name" {
		h.vpnName.SyncFrom(n)
		f = h.vpnName
	} else if n.Action == "network-vpn-username" {
		h.vpnUser.SyncFrom(n)
		f = h.vpnUser
	} else if n.Action == "network-vpn-password" {
		h.vpnPass.SyncFrom(n)
		f = h.vpnPass
	} else if h.id == PanelNetwork && n.Name == "Password" {
		if h.password == nil {
			h.password = ui.NewField("")
			h.password.Masked = true
		}
		h.password.SyncFrom(n)
		f = h.password
	} else if h.id == PanelNetwork && n.Action == "network-manual-ssid" {
		if h.manualSSID == nil {
			h.manualSSID = ui.NewField("")
		}
		h.manualSSID.SyncFrom(n)
		f = h.manualSSID
	} else if _, ok := parsePluginAction(n.Action); ok {
		// Before the panel search: a plugin may call its own field Search,
		// and its updates restore this editor, not h.search.
		k := n.StableKey()
		if h.editors == nil {
			h.editors = map[string]*retainedEditor{}
		}
		slot := h.editors[k]
		if slot == nil {
			slot = &retainedEditor{field: seedField(n), reseed: n.Reseed}
			h.editors[k] = slot
		}
		slot.field.SyncFrom(n)
		slot.field.Masked = n.Masked
		f = slot.field
	} else if n.Name == "Search" {
		if h.search == nil {
			h.search = ui.NewField("")
		}
		h.search.SyncFrom(n)
		f = h.search
	} else if store := pluginSettingStoreKey(n.Action); store != "" {
		if h.fields == nil {
			h.fields = map[string]*ui.Field{}
		}
		f = h.fields[store]
		if f == nil {
			f = seedField(n)
			h.fields[store] = f
		} else {
			f.SyncFrom(n)
		}
	} else {
		path, _ := strings.CutPrefix(n.Action, "set:")
		if h.fields == nil {
			h.fields = map[string]*ui.Field{}
		}
		f = h.fields[path]
		if f == nil {
			f = seedField(n)
			h.fields[path] = f
		} else {
			f.SyncFrom(n)
		}
	}
	return f
}

// applyEditorView marks the focused field on a paint copy and gives it the
// scroll that keeps its caret visible. It runs after layout, so bounds are
// real, and measures with the same text metrics the painter uses.
func (h *PanelHost) applyEditorView(root *ui.Node) {
	focused := h.focused()
	if focused == nil || focused.Kind != ui.KindTextField {
		return
	}
	f := h.fieldFor(focused)
	n := mirrorNode(h.root, root, focused)
	if f == nil || n == nil {
		return
	}
	n.Editing = true
	// The field owns caret and selection. A builder may have written the
	// caret at the end of the text; the painted one is where the user put it.
	f.SyncTo(n)
	box := render.FieldTextRect(n)
	measure := h.measureText()
	attrs := ui.TextAttrsOf(n)
	if n.Multiline {
		lines := strings.Count(ui.DisplayPrefix(n, n.Cursor), "\n")
		_, lineH := measure(" ", attrs)
		visible := max(box.H/max(lineH, 1), 1)
		switch {
		case lines < f.ScrollY:
			f.ScrollY = lines
		case lines >= f.ScrollY+visible:
			f.ScrollY = lines - visible + 1
		}
		n.ScrollY = f.ScrollY
		return
	}
	caretX, _ := measure(ui.DisplayPrefix(n, n.Cursor)+ui.DisplayPreedit(n), attrs)
	textW, _ := measure(ui.DisplayText(n)+ui.DisplayPreedit(n), attrs)
	f.ScrollX = ui.KeepCaretVisible(f.ScrollX, caretX, textW, box.W, 8)
	n.ScrollX = f.ScrollX
}

// mirrorNode finds target in live and returns the node at the same place in
// cp, a copyNode of live. Position, not key: a panel search carries neither a
// Key nor an Action, and copyNode keeps every child in order.
func mirrorNode(live, cp, target *ui.Node) *ui.Node {
	if live == nil || cp == nil {
		return nil
	}
	if live == target {
		return cp
	}
	if len(live.Children) != len(cp.Children) {
		return nil
	}
	for i, c := range live.Children {
		if m := mirrorNode(c, cp.Children[i], target); m != nil {
			return m
		}
	}
	return nil
}

// metrics is the density row a tree builds against. The receiver may be nil:
// a few unit tests compose a subtree without a host, and a panel that cannot
// name its density should still lay out on the default row rather than on
// zeroes.
func (h *PanelHost) metrics() theme.Metrics {
	if h == nil {
		m, _ := theme.MetricsFor(theme.DensityDefault)
		return m
	}
	return h.theme.Metrics
}

// leaveTextField moves focus off a focused text field to the first control
// that is not one, and reports whether it did. A sticky's Esc uses it so the
// first press stops typing and only the second closes the note.
func (h *PanelHost) leaveTextField() bool {
	n := h.focused()
	if n == nil || n.Kind != ui.KindTextField {
		return false
	}
	for i, f := range h.focus {
		if f != nil && f.Kind != ui.KindTextField {
			h.roving.Set(i)
			return true
		}
	}
	return false
}

// escapeCancels are the buttons that back out of a prompt drawn in a panel.
var escapeCancels = []string{
	"network-password-cancel", "network-manual-cancel", "network-vpn-login-cancel", "network-vpn-remove-cancel", "network-vpn-back", "bluetooth-prompt-cancel", "bluetooth-forget-cancel",
	"clipboard:cancel-delete", "clipboard:cancel-delete-many", "clipboard:cancel-clear", "palette-delete-cancel",
	"plugins-remove-cancel", "plugins-source-remove-cancel", "plugins-source-cancel", "store-cancel-confirmation",
}

// escapeStep backs out of an open list or prompt, so Escape closes the panel
// only when there is nothing smaller to close.
func (h *PanelHost) escapeStep(r *Registry) bool {
	if h.wallpaperMenu != "" {
		opener := "wallpaper-menu:" + h.wallpaperMenu
		h.wallpaperMenu = ""
		r.rebuildPanel(h)
		h.focusByAction(opener)
		return true
	}
	if h.id == PanelSettings && h.lockScreen.menu != "" {
		opener := "lockscreen-menu:" + h.lockScreen.menu
		h.lockScreen.menu = ""
		r.rebuildPanel(h)
		h.focusByAction(opener)
		return true
	}
	for _, n := range h.focus {
		if n != nil && n.Action != "" && !n.State.Has(ui.StateDisabled) && slices.Contains(escapeCancels, n.Action) {
			h.setFocus(n)
			return h.activate(r)
		}
	}
	return false
}

// sameTabGroup reports whether two neighbours are one tab strip, rail or row
// of choices: the same role, and one action but for the value it ends in.
func sameTabGroup(a, b *ui.Node) bool {
	if a == nil || b == nil || a.Role != b.Role || a.Role != "tab" && a.Role != "radio" {
		return false
	}
	group := func(action string) string {
		if rest, ok := strings.CutPrefix(action, "pick:"); ok {
			path, _, _ := strings.Cut(rest, "=")
			return "pick:" + path
		}
		return action[:strings.LastIndex(action, ":")+1]
	}
	return group(a.Action) == group(b.Action)
}

// tabStop is where Tab goes from i. A group is one stop, entered at its
// current choice, so a page is one press past the rail and not twenty; the
// arrows still visit every control.
func tabStop(focus []*ui.Node, i, step int) int {
	n := len(focus)
	if n == 0 || i < 0 || i >= n {
		return 0
	}
	next := (i + step + n) % n
	for at := i; next != i && sameTabGroup(focus[at], focus[next]); {
		at, next = next, (next+step+n)%n
	}
	for at := next; ; at += step {
		if focus[at] != nil && focus[at].State.Has(ui.StateSelected) {
			return at
		}
		if at+step < 0 || at+step >= n || !sameTabGroup(focus[at], focus[at+step]) {
			break
		}
	}
	// With no current choice a group is entered at its first member.
	for step < 0 && next > 0 && sameTabGroup(focus[next], focus[next-1]) {
		next--
	}
	return next
}

func (h *PanelHost) focused() *ui.Node {
	if h.roving.Count == 0 {
		return nil
	}
	return h.focus[h.roving.Index()]
}

func (h *PanelHost) adjustSlider(r *Registry, key uint32) bool {
	n := h.focused()
	if n == nil || n.Kind != ui.KindSlider {
		return false
	}
	if !ui.ControlKey(n, key) {
		return false
	}
	return h.commitSlider(r, n)
}

func (h *PanelHost) commitSlider(r *Registry, n *ui.Node) bool {
	if strings.HasPrefix(n.Action, "plugin-set:") {
		return r.handlePluginManager(h, n)
	}
	if strings.HasPrefix(n.Action, "audio-") {
		return h.applyAudioControl(r, n)
	}
	if _, ok := parsePluginAction(n.Action); ok {
		return r.deliverPluginSlider(n.Action, n.Value)
	}
	if h.id == PanelControlCenter && h.activateControlCentre(r, n) {
		return true
	}
	h.applySetting(r, n)
	return true
}

func (h *PanelHost) activate(r *Registry) bool {
	n := h.focused()
	if n == nil || n.State.Has(ui.StateDisabled) {
		return false
	}
	if h.id == PanelPower {
		return h.activatePower(r, n)
	}
	if h.id == PanelAudio && strings.HasPrefix(n.Action, "audio-route:") {
		return h.activateAudioRoute(r, n)
	}
	if h.id == PanelKeyboardLayout {
		return h.activateKeyboardLayout(r, n)
	}
	if h.id == PanelSettings && strings.HasPrefix(n.Action, shortcutsForgetAction) {
		h.forgetShortcuts(r, n.Action)
		return true
	}
	if h.id == PanelClipboard {
		return h.activateClipboard(r, n)
	}
	if h.id == PanelFiles {
		return h.activateFiles(r, n)
	}
	if h.id == PanelPluginStore {
		return h.activatePluginStore(r, n)
	}
	if strings.HasPrefix(n.Action, "walls:") {
		return activateWallsAction(r, h, n)
	}
	if strings.HasPrefix(n.Action, "displays:") {
		return activateDisplaysAction(r, h, n)
	}
	if rest, ok := strings.CutPrefix(n.Action, "pick:displays."); ok {
		// The display entries are not in the config registry, so the pick is
		// resolved against the draft instead of ByPath.
		if path, value, found := strings.Cut(rest, "="); found {
			r.setDisplaysDraftLocked(h, path, value)
		}
		return true
	}
	switch n.Action {
	case "plugin-close", "plugin-retry", "plugin-disable":
		if r.plugins != nil {
			r.plugins.retryOrDisable(n.Action)
		}
		return true
	}
	if _, ok := parsePluginAction(n.Action); ok {
		if n.Kind == ui.KindTextField {
			return r.deliverPluginText(n.Action, n.Text, v1.EventSubmit)
		}
		return r.handlePluginBar(n.Action, wayland.Event{Kind: wayland.EventPointerRelease, Button: 272}, ui.Rect{})
	}
	if strings.HasPrefix(n.Action, "plugin-set:") {
		switch n.Kind {
		case ui.KindToggle:
			ui.Activate(n)
			return r.handlePluginManager(h, n)
		case ui.KindText:
			for _, f := range h.focus {
				if f != nil && f.Kind == ui.KindToggle && f.Action == n.Action {
					ui.Activate(f)
					return r.handlePluginManager(h, f)
				}
			}
			return false
		case ui.KindMenu:
			store := pluginSettingStoreKey(n.Action)
			if m := h.menus[store]; m != nil {
				h.menu = m
				h.menuPath = n.Action
				if !m.Opened() {
					m.Open()
					r.rebuildPanel(h)
					return true
				}
				if !m.PickAt(n, h.hoverX, h.hoverY) {
					// A press inside the popup that is not on an option: the
					// filter well. Keep the menu open and let the well take it.
					return h.pressMenuFilter(r)
				}
				m.Select()
				n.Text = m.Value()
				return r.handlePluginManager(h, n)
			}
			return false
		default:
			return r.handlePluginManager(h, n)
		}
	}
	if r.handlePluginManager(h, n) {
		return true
	}
	if r.handlePalettes(h, n) {
		return true
	}
	if h.id == PanelSettings && strings.HasPrefix(n.Action, "applications:") {
		return h.applicationSettingsAction(r, n)
	}
	if strings.HasPrefix(n.Action, "bluetooth-") && bluetoothBodyVisible(h) {
		return h.activateBluetooth(r, n)
	}
	if h.id == PanelLauncher {
		return false // rows act through launcherKeyPress and launcherPointerPress
	}
	if h.id == PanelControlCenter && h.activateControlCentre(r, n) {
		return true
	}
	if h.id == PanelOnboarding && h.activateOnboarding(r, n) {
		return true
	}
	if n.Kind == ui.KindToggle {
		changed := ui.Activate(n)
		h.applySetting(r, n)
		return changed
	}
	if n.Kind == ui.KindMenu {
		path, _ := strings.CutPrefix(n.Action, "set:")
		if m := h.menus[path]; m != nil {
			h.menu = m
			h.menuPath = path
			if !m.Opened() {
				m.Open()
				r.rebuildPanel(h)
				return true
			}
			if !m.PickAt(n, h.hoverX, h.hoverY) {
				return h.pressMenuFilter(r)
			}
			m.Select()
			h.applyMenu(r, path)
			r.rebuildPanel(h)
			return true
		}
		if h.menu != nil && !h.menu.Opened() {
			h.menu.Open()
			return true
		}
		return false
	}
	if strings.HasPrefix(n.Action, "wallpaper") && h.wallpaperAction(r, n) {
		return true
	}
	if strings.HasPrefix(n.Action, "lockscreen-") && h.lockScreenAction(r, n) {
		return true
	}
	if strings.HasPrefix(n.Action, "art-") && h.artAction(r, n) {
		return true
	}
	if strings.HasPrefix(n.Action, "audio-") && h.applyAudioControl(r, n) {
		return true
	}
	// applyNetworkControl returns false for "network-close", which the shared
	// close path below handles.
	if strings.HasPrefix(n.Action, "network-") && h.applyNetworkControl(r, n) {
		return true
	}
	if h.id == PanelMonitor && h.activateMonitor(r, n) {
		return true
	}
	if strings.HasPrefix(n.Action, "weather-") && h.weatherAction(r, n.Action) {
		return true
	}
	if n.Action == "audio-close" || n.Action == "network-close" || n.Action == "weather-close" {
		r.closePanelLocked(h.id)
		return true
	}
	if strings.HasPrefix(n.Action, "notify:") {
		return h.activateNotify(r, n)
	}
	if strings.HasPrefix(n.Action, "bar-display-") && h.barDisplayAction(r, n.Action) {
		return true
	}
	if strings.HasPrefix(n.Action, "bar-") && h.barActivate(r, n.Action) {
		return true
	}
	if strings.HasPrefix(n.Action, "section:") {
		section := strings.TrimPrefix(n.Action, "section:")
		if h.id == PanelControlCenter {
			return h.selectControlCentreSection(r, section)
		}
		if h.id == PanelSettings {
			h.showSettingsSection(r, section)
			return true
		}
		h.section, h.settingsPage, h.settingsScrollTop = section, "", true
		r.rebuildPanel(h)
		return true
	}
	if section, ok := strings.CutPrefix(n.Action, "search-section:"); ok {
		h.showSettingsSection(r, section)
		h.focusByAction("section:" + section)
		return true
	}
	if id, ok := strings.CutPrefix(n.Action, "search-plugin:"); ok {
		h.showInstalledPlugin(r, id)
		return true
	}
	if page, ok := strings.CutPrefix(n.Action, "page:"); ok {
		h.invalidateSettingsBrowse()
		h.settingsPage, h.settingsScrollTop = page, true
		r.rebuildPanel(h)
		return true
	}
	if rest, ok := strings.CutPrefix(n.Action, "step:"); ok {
		dir, path, found := strings.Cut(rest, ":")
		if e := h.set.ByPath(path); found && e != nil && e.Get != nil {
			value, err := strconv.Atoi(e.Get(h.draft))
			if err == nil {
				if dir == "up" {
					value++
				} else {
					value--
				}
				h.commitSetting(r, e, strconv.Itoa(value))
				r.rebuildPanel(h)
			}
		}
		return true
	}
	if rest, ok := strings.CutPrefix(n.Action, "pick:"); ok {
		path, value, found := strings.Cut(rest, "=")
		if e := h.set.ByPath(path); found && e != nil {
			h.commitSetting(r, e, value)
			if h.id == PanelOnboarding && path == "session.language" {
				r.checkOnboardingFont(h)
			}
			r.rebuildPanel(h)
		}
		return true
	}
	if path, ok := strings.CutPrefix(n.Action, "browse:"); ok {
		r.openSettingsBrowse(h, path)
		return true
	}
	if path, ok := strings.CutPrefix(n.Action, "reset:"); ok {
		if e := h.set.ByPath(path); e != nil && e.Default != nil {
			if e.Reset != nil {
				if err := e.Reset(&h.draft); err != nil {
					h.errLabel = err.Error()
				} else {
					h.set = r.settingsForLocked(h.draft)
					h.deferReset(r, e.Path)
				}
			} else {
				h.commitSetting(r, e, e.Default(h.draft))
			}
			r.rebuildPanel(h)
		}
		return true
	}
	if name, ok := strings.CutPrefix(n.Action, "profile:"); ok {
		r.setSessionProfile(h, name)
		return true
	}
	h.lastAction = n.Action
	switch n.Action {
	case "cal-prev":
		h.monthDelta--
		r.rebuildPanel(h)
	case "cal-next":
		h.monthDelta++
		r.rebuildPanel(h)
	case "plugin-calendar:open":
		if r.plugins != nil {
			_, _ = r.plugins.openPanel("org.sysc.calendar", v1.PanelParams{Entry: "panel"})
		}
	case "session-lock", "session-logout", "session-suspend", "session-display-off", "session-reboot", "session-poweroff":
		r.runSessionAction(h, n.Action)
	case "onboarding:open":
		// Reopening from Settings never touches the lifecycle marker; the
		// wizard only writes it when the user presses its buttons.
		r.closePanelLocked(h.id)
		if err := r.openPanelLocked(PanelOnboarding, h.output, Trigger{}); err != nil {
			log.Printf("shell: reopen onboarding: %v", err)
		}
	}
	return true
}

func (h *PanelHost) activateNotify(r *Registry, n *ui.Node) bool {
	action := n.Action
	h.lastAction = action
	if rest, ok := strings.CutPrefix(action, "notify:center:"); ok {
		switch {
		case rest == "clear", rest == "clear-all":
			r.clearAll()
		case rest == "settings":
			trig := Trigger{BarEdge: h.place.BarEdge, BarZone: h.place.BarZone, OutW: h.place.Output.W, OutH: h.place.Output.H}
			if where, ok := r.panels.Output(PanelSettings); ok && where == h.output {
				r.closePanelLocked(PanelSettings)
			} else {
				_ = r.openPanelRootLocked(PanelSettings, h.output, trig)
			}
		case rest == "close":
			r.closePanelLocked(h.id)
		case rest == "dnd":
			_, on := r.notify.dndState(time.Now())
			r.setDND(!on)
			if r.toasts != nil {
				r.toasts.recompute()
			}
			r.rebuildPanel(h)
		case rest == "schedule":
			h.notifyMenu = !h.notifyMenu
			r.rebuildPanel(h)
		case strings.HasPrefix(rest, "filter:"):
			h.notifyFilter = strings.TrimPrefix(rest, "filter:")
			r.rebuildPanel(h)
		case strings.HasPrefix(rest, "expand:"):
			key := strings.TrimPrefix(rest, "expand:")
			if h.notifyExpand == key {
				h.notifyExpand = ""
			} else {
				h.notifyExpand = key
			}
			r.rebuildPanel(h)
		case strings.HasPrefix(rest, "dismiss-group:"):
			key := strings.TrimPrefix(rest, "dismiss-group:")
			for _, id := range r.notify.idsForGroup(key, h.notifyFilter, r.clockNow()) {
				r.sendNotify(protocol.Command{Kind: protocol.CommandDismiss, ID: id})
			}
		case strings.HasPrefix(rest, "preset:"):
			id := strings.TrimPrefix(rest, "preset:")
			now := time.Now()
			if d, untilOff, ok := dndPresetDuration(id, now); ok {
				if untilOff {
					r.setDND(true)
				} else {
					r.setDNDPresetAt(now, d)
				}
				if r.toasts != nil {
					r.toasts.recompute()
				}
			}
			h.notifyMenu = false
			r.rebuildPanel(h)
		}
		return true
	}
	id, parts, ok := parseCardAction(action)
	if !ok || len(parts) == 0 {
		return true
	}
	switch parts[0] {
	case "dismiss":
		r.sendNotify(protocol.Command{Kind: protocol.CommandDismiss, ID: id})
	case "remove":
		r.sendNotify(protocol.Command{Kind: protocol.CommandHistoryRemove, IDs: []uint32{id}})
	case "default":
		r.invokeNotifyAction(id, "default")
	case "action":
		if len(parts) == 2 {
			r.invokeNotifyAction(id, parts[1])
		}
	case "link":
		// A link in a card body is not a notification command: it hands the
		// target to the desktop opener. The href is bounded again before it
		// leaves, and the opener starts after the registry lock is released.
		if len(parts) == 2 {
			r.openNotificationLink(parts[1])
		}
	}
	return true
}

// clearAll sends the service-owned scopes in order so active notifications
// dismissed by the first command cannot repopulate history after it is cleared.
func (r *Registry) clearAll() {
	r.sendNotify(protocol.Command{Kind: protocol.CommandDismissAll})
	r.sendNotify(protocol.Command{Kind: protocol.CommandHistoryClear})
}

// clearVisible clears exactly what the open filter shows. With the tabs gone
// there is no other unambiguous target: a Clear that emptied the whole store
// while the user was looking at Yesterday would delete what they cannot see.
func (r *Registry) clearVisible(h *PanelHost) {
	now := r.clockNow()
	filter := "all"
	if h != nil && h.notifyFilter != "" {
		filter = h.notifyFilter
	}

	r.notify.mu.Lock()
	var dismiss, remove []uint32
	for _, n := range r.notify.active {
		if historyFilter(filter, n.Timestamp, now) {
			dismiss = append(dismiss, n.ID)
		}
	}
	for _, e := range r.notify.history {
		if historyFilter(filter, e.Timestamp, now) {
			remove = append(remove, e.ID)
		}
	}
	r.notify.mu.Unlock()

	for _, id := range dismiss {
		r.sendNotify(protocol.Command{Kind: protocol.CommandDismiss, ID: id})
	}
	if len(remove) > 0 {
		r.sendNotify(protocol.Command{Kind: protocol.CommandHistoryRemove, IDs: remove})
	}
}

func (h *PanelHost) afterFocusChange(r *Registry) {
	if h.id == PanelSettings {
		h.revealFocusedSettingsSection()
	}
	if h.id == PanelMonitor {
		r.rebuildPanel(h)
		if revealFocusedProcess(h) && h.logicalW > 0 {
			_ = h.configure(h.logicalW, h.logicalH, h.scale120)
		}
	}
	if h.id == PanelClipboard {
		h.clipboardSelectionFromFocus()
		r.rebuildPanel(h)
	}
	if h.id == PanelFiles {
		h.revealFocusedRow()
	}
	h.revealFocusRing()
}

func (h *PanelHost) revealFocusedSettingsSection() {
	n := h.focused()
	if n == nil || !strings.HasPrefix(n.Action, "section:") {
		return
	}
	rail := keyedScroll(h.root, settingsRailKey)
	if !scrollNodeIntoView(rail, n) {
		return
	}
	h.settingsRailScroll = rail.ScrollOffset
	if h.logicalW > 0 && h.logicalH > 0 {
		_ = h.configure(h.logicalW, h.logicalH, h.scale120)
	}
}

func scrollNodeIntoView(view, node *ui.Node) bool {
	if view == nil || node == nil || view.Bounds.H <= 0 || node.Bounds.H <= 0 {
		return false
	}
	previous, offset := view.ScrollOffset, view.ScrollOffset
	switch {
	case node.Bounds.Y < view.Bounds.Y:
		offset -= view.Bounds.Y - node.Bounds.Y
	case node.Bounds.Y+node.Bounds.H > view.Bounds.Y+view.Bounds.H:
		offset += node.Bounds.Y + node.Bounds.H - view.Bounds.Y - view.Bounds.H
	default:
		return false
	}
	if offset == view.ScrollOffset {
		return false
	}
	view.ScrollOffset = offset
	ui.ScrollBy(view, 0)
	return view.ScrollOffset != previous
}

// focusFilesEntry moves roving focus onto a files list row and scrolls it into
// view, so a selection the host made itself (a newly created folder) is also
// the keyboard focus and F2 renames it.
func (h *PanelHost) focusFilesEntry(i int) {
	want := files.EntryAction(i)
	for idx, f := range h.focus {
		if f != nil && f.Action == want {
			h.roving.Set(idx)
			break
		}
	}
	h.revealFocusedRow()
}

// revealFocusedRow scrolls the files list so the focused row is visible.
func (h *PanelHost) revealFocusedRow() {
	if h.roving.Count == 0 {
		return
	}
	n := h.focused()
	if n == nil {
		return
	}
	s := scrollBody(h.root)
	if scrollNodeIntoView(s, n) {
		h.scrollTo(s.ScrollOffset)
	}
}

// queueFilesPanelImages fills the files panel's image nodes from the plugin
// image worker. The files tree names image files with KindImage nodes; the
// worker decodes them and stamps back via applyPluginImage.
func (r *Registry) queueFilesPanelImages(h *PanelHost) {
	if h.id == PanelFiles && r.plugins != nil {
		queuePluginImages(r.plugins, h.root)
	}
}

func (r *Registry) rebuildPanel(h *PanelHost) {
	if h.id == PanelPower {
		old := h.rect
		h.fitPowerPlacement()
		h.rect = h.place.Rect()
		h.logicalW, h.logicalH = h.place.Panel.W, h.place.Panel.H
		if old != h.rect && r.panelHosts[h.id] == h {
			h.syncPowerGround()
			r.sendPanelPlacementLocked(h)
		}
	}
	idx := h.roving.Index()
	if h.id == PanelSettings {
		if offset, ok := settingsScrollOffsetFor(h.root, settingsRailKey); ok {
			h.settingsRailScroll = offset
		}
		if offset, ok := settingsScrollOffsetFor(h.root, settingsBodyKey); ok {
			h.settingsScroll = offset
		}
		if offset, ok := settingsScrollOffsetFor(h.root, settingsSearchBodyKey); ok {
			h.settingsSearchScroll = offset
		}
		if h.settingsScrollTop {
			h.settingsScroll, h.settingsScrollTop = 0, false
		}
		if h.settingsSearchScrollTop {
			h.settingsSearchScroll, h.settingsSearchScrollTop = 0, false
		}
	}
	if h.id == PanelOnboarding {
		h.onbScroll = onboardingScrollOffset(h.root)
		if h.onbScrollTop {
			h.onbScroll, h.onbScrollTop = 0, false
		}
	}
	focusedKey := ""
	focusedName := ""
	focusedKind := ui.Kind(0)
	// Settings rebuilds after config adoption, and plugin panels rebuild on
	// pushed views. Restoring only the roving index can move focus to another
	// control when the tree changes, so carry the focused node's identity.
	// A refreshed Wi-Fi or device list moves its rows the same way, and Enter
	// must not land on whichever one took the focused one's place.
	if focused := h.focused(); focused != nil {
		focusedKey = focused.StableKey()
		focusedName = focused.Name
		focusedKind = focused.Kind
	}
	// A gesture belongs to a node of the outgoing tree. It ends here and is
	// taken up again below by the same control, if the new tree has it.
	gesture := h.takeGesture()
	if h.id == PanelAudio {
		r.syncAudioSize(h)
	}
	h.root = r.panelTree(h)
	h.restoreScrolls(gesture)
	if h.id == PanelFiles {
		h.filesOwner = r.files
	}
	r.queueFilesPanelImages(h)
	if h.id == PanelPlugin {
		if h.editors == nil {
			h.editors = map[string]*retainedEditor{}
		}
		overlayEditors(h.root, h.editors)
	}
	probe := copyNode(h.root)
	if err := h.resolveEffectMotionLocked(probe); err != nil {
		h.errLabel = err.Error()
	}
	resolveProgressMotion(h.anim, probe)
	h.noteBadges(h.root)
	resolveSpriteMotion(h.anim, probe)
	h.focus = ui.Focusables(h.root)
	h.roving.Count = len(h.focus)
	h.roving.Set(idx)
	restoredFocus := false
	if now := h.focused(); now != nil && focusedKey != "" && now.StableKey() == focusedKey {
		restoredFocus = true // two controls can share an action; keep this one
	} else if focusedKey != "" {
		for i, n := range h.focus {
			if n != nil && n.StableKey() == focusedKey {
				h.roving.Set(i)
				restoredFocus = true
				break
			}
		}
	}
	if h.id == PanelPluginStore && !restoredFocus && focusedKey == "" && focusedName != "" {
		for i, n := range h.focus {
			if n != nil && n.Kind == focusedKind && n.Name == focusedName {
				h.roving.Set(i)
				restoredFocus = true
				break
			}
		}
	}
	if h.id == PanelSettings && !restoredFocus && focusedKey == "" && focusedName != "" {
		for i, n := range h.focus {
			if n != nil && n.Kind == focusedKind && n.Name == focusedName {
				h.roving.Set(i)
				restoredFocus = true
				break
			}
		}
	}
	if h.id == PanelSettings && !restoredFocus && !h.focusSettingsSibling(focusedKey) {
		h.roving.Set(0)
	}
	// After the restore: the Preview button that was pressed is gone from an
	// armed tree, and the fallback above would leave the keyboard on Search.
	if h.id == PanelSettings {
		h.focusDisplaysPreview()
	}
	if h.id == PanelPluginStore && !restoredFocus {
		h.focusPluginStoreSelection()
	}
	if h.id == PanelNotifications {
		r.syncNotificationsSize(h)
	}
	if h.id == PanelSession {
		r.syncSessionSize(h)
	}
	if h.id == PanelKeyboardLayout {
		h.focusKeyboardLayout(r.niriSnapshot.Layouts)
	}
	if h.logicalW > 0 {
		// The panel stays open with whatever was laid out, so say why the
		// rest of it is missing.
		if err := h.configure(h.logicalW, h.logicalH, h.scale120); err != nil {
			log.Printf("shell: panel %v: layout stopped: %v", h.id, err)
		}
	}
	h.restoreGesture(gesture)
	if h.stopAnim != nil {
		r.startSurfaceFrames(h)
	}
}

// resolveEffectMotionLocked targets the panel's effect phases on the supplied
// render tree. The caller owns Registry.mu; root is expected to be a copy of
// the retained tree so phase resolution cannot mutate the model being rebuilt.
func (h *PanelHost) resolveEffectMotionLocked(root *ui.Node) error {
	if h == nil || h.anim == nil {
		return nil
	}
	type effectTarget struct {
		node *ui.Node
		key  string
	}
	var targets []effectTarget
	var walk func(*ui.Node) error
	walk = func(n *ui.Node) error {
		if n == nil {
			return nil
		}
		if n.Kind == ui.KindEffect {
			key := n.StableKey()
			if key == "" {
				return fmt.Errorf("shell: effect node is missing a stable key")
			}
			targets = append(targets, effectTarget{node: n, key: key})
		}
		for _, child := range n.Children {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return err
	}

	seen := make(map[string]bool, len(targets))
	for _, target := range targets {
		seen[target.key] = true
		h.anim.TargetLoop(target.key, animEffect, 0, 1, effectTrip, ui.GradientLoop)
		target.node.EffectPhase = h.anim.Value(target.key, animEffect)
	}
	for key := range h.anim.values {
		if key.channel == animEffect && !seen[key.node] {
			delete(h.anim.values, key)
		}
	}
	return nil
}

func (r *Registry) panelTree(h *PanelHost) (root *ui.Node) {
	defer func() { ui.SizeControls(root, h.metrics()) }()
	switch h.id {
	case PanelClock:
		now := r.now
		if now.IsZero() {
			now = time.Now()
		}
		return clockTree(now, h.monthDelta, h.theme, h.tr)
	case PanelMonitor:
		return monitorPanelTree(h, r.monitorViewLocked(h))
	case PanelPower:
		h.powerLockAvailable = r.cfg.Session.Locker != ""
		h.powerLockLabel = r.lockActionLabel()
		return powerTree(h)
	case PanelSession:
		return sessionTree(h, r.sample, r.cfg.Session.Locker)
	case PanelSettings:
		return settingsTree(r, h)
	case PanelLauncher:
		return launcherTree(r, h)
	case PanelWallpaper:
		return wallpaperTree(r, h)
	case PanelTerminalArt:
		return terminalArtTree(r, h)
	case PanelPluginStore:
		return pluginStoreTree(r, h)
	case PanelPlugin:
		if r.plugins != nil {
			return r.plugins.panelTree(h)
		}
		return pluginPanelError("starting", false)
	case PanelNotifications:
		return r.centerTreeFor(h)
	case PanelAudio:
		return audioTree(r, h)
	case PanelControlCenter:
		return controlCentreTree(r, h)
	case PanelNetwork:
		return networkTree(r, h)
	case PanelBluetooth:
		return bluetoothTree(r, h)
	case PanelWeather:
		return weatherTree(r, h)
	case PanelClipboard:
		return clipboardTree(r, h)
	case PanelFiles:
		return r.filesTree(h)
	case PanelOnboarding:
		return onboardingTree(r, h)
	case PanelKeyboardLayout:
		return keyboardLayoutTree(r, h)
	default:
		return placeholderTree()
	}
}

func panelTargetSize(id PanelID) ui.Rect {
	switch id {
	case PanelPower:
		return ui.Rect{W: 420, H: 400}
	case PanelClock:
		return ui.Rect{W: 360, H: 420}
	case PanelMonitor:
		return ui.Rect{W: 800, H: 650}
	case PanelSettings:
		// The open path sizes it from the output (settings redesign D10);
		// this is that rule on the 1920x1080 fallback.
		return settingsPanelSize(1920, 1080)
	case PanelLauncher:
		// 700 is DMS spotlight's own height. FittedSize caps this to the
		// output before placement, so a short screen clamps rather than
		// overflowing -- the lesson the wallpaper picker paid for.
		return ui.Rect{W: 560, H: 700}
	case PanelSession:
		return ui.Rect{W: 420, H: 360}
	case PanelPlugin:
		// Fallback when no plugin view has declared a size yet.
		return ui.Rect{W: 320, H: 280}
	case PanelNotifications:
		return ui.Rect{W: 416, H: 300}
	case PanelWallpaper:
		// The plugin picker's size, not native Noctalia's 980x700. A short
		// output clamps it through Placement.FittedSize (D2).
		return ui.Rect{W: 980, H: 1100}
	case PanelTerminalArt:
		return ui.Rect{W: 640, H: 640}
	case PanelAudio:
		return audioPanelSize(1920, 1080)
	case PanelControlCenter:
		return ui.Rect{W: 700, H: 564}
	case PanelNetwork:
		// Fixed rather than a fraction of the output: the content is a list of
		// SSID rows, whose comfortable width does not scale with the screen.
		return ui.Rect{W: 460, H: 560}
	case PanelBluetooth:
		return ui.Rect{W: 460, H: 560}
	case PanelWeather:
		// The network and Bluetooth width, tall enough for the hours and the
		// days together.
		return ui.Rect{W: 460, H: 700}
	case PanelClipboard:
		return ui.Rect{W: 720, H: 560}
	case PanelPluginStore:
		return ui.Rect{W: 1280, H: 820}
	case PanelFiles:
		// Same box as the system monitor: a file list needs name, size, date
		// and a preview pane, not the compact network-list width.
		return ui.Rect{W: 800, H: 650}
	case PanelOnboarding:
		return onboardingPanelSize(1920, 1080)
	case PanelKeyboardLayout:
		// Two or three layouts are usual; more of them scroll.
		return ui.Rect{W: 360, H: 220}
	default:
		return ui.Rect{W: 280, H: 200}
	}
}

// panelSizeFor is the panel's size on one output, grown with the text scale: a
// panel sized for normal text cannot hold the same content set larger. The
// output still bounds it, less a margin that keeps the desktop in view.
func panelSizeFor(id PanelID, outputW, outputH int, m theme.Metrics) ui.Rect {
	size := panelTargetSize(id)
	switch id {
	case PanelSettings:
		size = settingsPanelSize(outputW, outputH)
	case PanelOnboarding:
		size = onboardingPanelSize(outputW, outputH)
	case PanelAudio:
		size = audioPanelSize(outputW, outputH)
	}
	if m.TextScale <= 100 {
		return size
	}
	return ui.Rect{
		W: max(size.W, min(m.Text(size.W), outputW*92/100)),
		H: max(size.H, min(m.Text(size.H), outputH*88/100)),
	}
}

// textShare grows a column width with the panel rather than with the text. The
// output can bound the panel below the text scale, and a column that ignored
// that would push its neighbours out: the row then fails to lay out, which
// closes the panel. A bounded column ellipsises instead.
func (h *PanelHost) textShare(n int) int {
	m := h.metrics()
	if m.TextScale <= 100 {
		return n
	}
	grown := m.Text(n)
	base := panelSizeFor(h.id, h.place.Output.W, h.place.Output.H, theme.Metrics{}).W
	if h.place.Panel.W <= 0 || h.place.Output.W <= 0 || base <= 0 {
		return grown
	}
	return max(n, min(grown, n*h.place.Panel.W/base))
}

func audioPanelSize(outputW, outputH int) ui.Rect {
	return ui.Rect{
		W: min(max(outputW/3, 720), 1120),
		H: min(max(2*outputH/3, 640), 992),
	}
}

// monitorSurfaceHeight is the tree's intrinsic height plus two radii of
// empty chrome so the rounded bottom clears the last row. One radius still
// clipped Uptime on the 1.25 laptop.
func monitorSurfaceHeight(root *ui.Node, width, radius int, measure ui.MeasureText) int {
	fallback := panelTargetSize(PanelMonitor).H
	if root == nil || measure == nil {
		return fallback
	}
	ht, err := ui.ContentHeight(root, width, measure)
	if err != nil || ht <= 0 {
		return fallback
	}
	if radius < 0 {
		radius = 0
	}
	return ht + 2*radius
}

// sessionProfilesReserved stands in for the power profiles while the panel is
// measured: they load after it opens.
var sessionProfilesReserved = []string{"performance", "balanced", "power-saver"}

// sessionSurfaceHeight is the session panel's height for everything it can
// show: the battery card when the sample carries a battery, and the profile
// row, which arrives after the panel opens and would otherwise push the
// actions past a body sized without it (sysc-596).
func (r *Registry) sessionSurfaceHeight(h *PanelHost) int {
	target := h.metrics().Text(panelTargetSize(PanelSession).H)
	profiles, loaded := h.profiles, h.profilesOK
	if (!loaded || len(profiles) == 0) && r.lookPath != nil && powerProfilesAvailable(r.lookPath) {
		h.profiles, h.profilesOK = sessionProfilesReserved, true
	}
	root := sessionTree(h, r.sample, r.cfg.Session.Locker)
	h.profiles, h.profilesOK = profiles, loaded
	ht, err := ui.ContentHeight(root, h.place.Panel.W, h.measureText())
	if err != nil {
		return target
	}
	return ht
}

// syncSessionSize refits an open session panel. The battery reading can land
// after the panel opens, and a panel sized without it cut its card off.
func (r *Registry) syncSessionSize(h *PanelHost) {
	if h.ensureText() != nil {
		return
	}
	r.resizePanelLocked(h, r.sessionSurfaceHeight(h))
}

// syncAudioSize grows an open mixer to hold what arrived after it opened: the
// device list, a stream, or a warning. It never shrinks, so rows do not jump
// about as streams come and go. It runs before the tree is built, which takes
// its viewport from the panel height.
func (r *Registry) syncAudioSize(h *PanelHost) {
	if h.ensureText() != nil || h.place.Output.W <= 0 {
		return
	}
	limit := panelSizeFor(PanelAudio, h.place.Output.W, h.place.Output.H, h.metrics()).H
	if need := audioPanelFit(r, h, limit); need > h.place.Panel.H {
		r.resizePanelLocked(h, need)
	}
}

// resizePanelLocked gives an open panel a new height and tells the compositor.
func (r *Registry) resizePanelLocked(h *PanelHost, height int) {
	if height == h.place.Panel.H {
		return
	}
	h.place.Panel.H = height
	old := h.rect
	h.rect = h.place.Rect()
	if old == h.rect || r.panelHosts[h.id] != h {
		return
	}
	if h.logicalW > 0 {
		h.logicalW, h.logicalH = h.rect.W, h.rect.H
	}
	r.sendPanelPlacementLocked(h)
}

func notificationsSurfaceHeight(h *PanelHost) int {
	root := h.root
	if root != nil {
		copyRoot := *root
		copyRoot.Children = append([]*ui.Node(nil), root.Children...)
		for i, child := range copyRoot.Children {
			if child == nil || child.Kind != ui.KindScroll {
				continue
			}
			// Measure the body as ordinary content before assigning its viewport.
			// A scroll node's Height is the viewport, not the height of its cards.
			copyRoot.Children[i] = &ui.Node{
				Kind: ui.KindColumn, Gap: child.Gap, Padding: child.Padding, Children: child.Children,
			}
			break
		}
		root = &copyRoot
	}
	ht := monitorSurfaceHeight(root, h.place.Panel.W, h.theme.Radius, h.measureText())
	maxH := min(h.place.Output.H*8/10, 648)
	return max(300, min(ht, maxH))
}

func (r *Registry) syncNotificationsSize(h *PanelHost) {
	_ = h.ensureText()
	h.place.Panel.H = notificationsSurfaceHeight(h)
	w, hgt := h.place.FittedSize()
	h.place.Panel.W, h.place.Panel.H = w, hgt
}

func (h *PanelHost) applySetting(r *Registry, n *ui.Node) {
	if n == nil {
		return
	}
	path, ok := strings.CutPrefix(n.Action, "set:")
	if !ok {
		return
	}
	if key, ok := strings.CutPrefix(path, "walls."); ok {
		setWallsDraft(r, h, key, settingNodeValue(n))
		return
	}
	if key, ok := strings.CutPrefix(path, "displays."); ok {
		// A draft edit sends nothing anywhere: it is a string on the
		// registry until Preview arms a transaction.
		r.setDisplaysDraftLocked(h, key, settingNodeValue(n))
		return
	}
	if path == "idle.after" || path == "idle.delay" {
		h.applyIdleSetting(r, path, settingNodeValue(n))
		return
	}
	if h.set == nil {
		return
	}
	e := h.set.ByPath(path)
	if e == nil {
		return
	}
	var v string
	switch n.Kind {
	case ui.KindToggle:
		v = "false"
		if n.Value != 0 {
			v = "true"
		}
	case ui.KindSlider:
		v = strconv.Itoa(int(n.Value))
	case ui.KindTextField:
		v = n.Text
	case ui.KindMenu:
		v = n.Text
	}
	h.commitSetting(r, e, v)
	// A toggle or a menu can change what else applies: turning the bar off
	// dims the rest of Appearance. Sliders and fields stream, so they wait.
	if h.id == PanelSettings && (n.Kind == ui.KindToggle || n.Kind == ui.KindMenu) {
		r.rebuildPanel(h)
	}
}

func settingNodeValue(n *ui.Node) string {
	if n == nil {
		return ""
	}
	switch n.Kind {
	case ui.KindToggle:
		if n.Value != 0 {
			return "true"
		}
		return "false"
	case ui.KindTextField, ui.KindMenu:
		return n.Text
	default:
		return ""
	}
}

// commitSetting applies one value to the draft, rebuilds the registry from it,
// and writes. The rebuild is what lets an entry's options depend on another
// setting: the seed picker follows the theme source, and a registry built once
// at open would keep offering the previous source's vocabulary for as long as
// the panel stayed up.
func (h *PanelHost) commitSetting(r *Registry, e *settings.Entry, v string) {
	if e != nil && h.id == PanelSettings && e.Kind == settings.KindPath {
		h.invalidateSettingsBrowse()
	}
	if e != nil && (e.Path == "idle.after" || e.Path == "idle.delay") {
		h.applyIdleSetting(r, e.Path, v)
		return
	}
	if err := e.Set(&h.draft, v); err != nil {
		h.errLabel = err.Error()
		r.rebuildPanel(h)
		return
	}
	h.set = r.settingsForLocked(h.draft)
	// A toggle or a menu is a decision the user has finished making, so it
	// goes to the file at once. A slider or a field is a stream of them, and
	// writing per keystroke rewrote the whole document each time.
	switch e.Kind {
	case settings.KindInt, settings.KindString:
		h.deferDraft(r, e.Path, v)
	default:
		h.persistDraft(r)
	}
}

// settingsWriteDelay is how long a stream of edits settles before it is
// written. Short enough that releasing a slider feels like it saved, long
// enough that typing a path is one write rather than one per character.
const settingsWriteDelay = 400 * time.Millisecond

// deferDraft arms the write, replacing any write already armed, so a run of
// edits collapses into the one that follows the last of them.
func (h *PanelHost) deferDraft(r *Registry, path, value string) {
	h.deferWrite(r, settingsWriteChange{path: path, value: value})
}

// deferReset arms a write that replays the entry's Reset rather than storing
// a copied default, so the field returns to inheriting.
func (h *PanelHost) deferReset(r *Registry, path string) {
	h.deferWrite(r, settingsWriteChange{path: path, reset: true})
}

func (h *PanelHost) deferWrite(r *Registry, change settingsWriteChange) {
	if h.writeTimer != nil {
		h.writeTimer.Stop()
	}
	h.writeTimerGeneration++
	generation := h.writeTimerGeneration
	var revision uint64
	if h.id == PanelSettings {
		r.settingsWriteMu.Lock()
		h.settingsWriteRevision++
		revision = h.settingsWriteRevision
		h.settingsWriteChanges = appendSettingsWriteChange(h.settingsWriteChanges, change)
		r.settingsWriteMu.Unlock()
	}
	delay := settingsWriteDelay
	if r != nil && r.writeDelay > 0 {
		delay = r.writeDelay
	}
	h.writeTimer = time.AfterFunc(delay, func() {
		h.writeTimerExpired(r, generation, revision)
	})
}

func (h *PanelHost) writeTimerExpired(r *Registry, generation, revision uint64) {
	r.mu.Lock()
	if r.panelHosts[h.id] != h || h.writeTimer == nil || h.writeTimerGeneration != generation {
		// The host was replaced while the edit was settling; its draft is
		// no longer the one on screen, or a newer timer replaced this one.
		r.mu.Unlock()
		return
	}
	h.writeTimer = nil
	if h.id == PanelTerminalArt {
		h.persistDraft(r)
		r.mu.Unlock()
		return
	}
	r.settingsWriteMu.Lock()
	if h.settingsWriteRevision != revision {
		r.settingsWriteMu.Unlock()
		r.mu.Unlock()
		return
	}
	changes := append([]settingsWriteChange(nil), h.settingsWriteChanges...)
	r.settingsWriteMu.Unlock()
	r.mu.Unlock()
	// scheduleControlResult runs the write off the Wayland owner, re-takes the
	// lock, discards the result if the host has gone, and rebuilds.
	r.scheduleControlResult(h, func() (bool, error) {
		return r.writeDebouncedSettingsChanges(h, changes, revision)
	})
}

func appendSettingsWriteChange(changes []settingsWriteChange, change settingsWriteChange) []settingsWriteChange {
	for i, existing := range changes {
		if existing.path == change.path {
			changes = append(changes[:i], changes[i+1:]...)
			break
		}
	}
	return append(changes, change)
}

// flushDraft writes an edit that has not settled yet. Closing the panel is
// otherwise a way to lose the last thing typed into it.
func (h *PanelHost) flushDraft(r *Registry) {
	if h.writeTimer == nil {
		return
	}
	h.writeTimerGeneration++
	h.writeTimer.Stop()
	h.writeTimer = nil
	if h.id == PanelSettings {
		r.settingsWriteMu.Lock()
		revision := h.settingsWriteRevision
		changes := append([]settingsWriteChange(nil), h.settingsWriteChanges...)
		r.settingsWriteMu.Unlock()
		if len(changes) == 0 {
			return
		}
		apply, err := r.writeSettingsChanges(h, changes, revision, r.configPath, r.cfg.Clone(),
			append([]theme.PaletteInfo(nil), r.palettes...))
		if apply && err != nil {
			h.errLabel = err.Error()
		} else if apply {
			h.errLabel = ""
		}
		return
	}
	h.persistDraft(r)
}

func (h *PanelHost) applyMenu(r *Registry, path string) {
	if path == "" {
		return
	}
	if strings.HasPrefix(path, "audio-route:") {
		h.applyAudioRouteMenu(r, path)
		return
	}
	if h.id == PanelControlCenter && path == caffeineMenuAction {
		if m := h.menus[path]; m != nil {
			r.setCaffeinePreset(h, m.Value())
		}
		return
	}
	if path == artPaletteMenu && h.id == PanelTerminalArt {
		if m := h.menus[path]; m != nil {
			h.artSetPalette(r, m.Value())
		}
		return
	}
	if key, ok := strings.CutPrefix(path, "walls."); ok {
		if r.lockerAcquired {
			return
		}
		if m := h.menus[path]; m != nil {
			setWallsDraft(r, h, key, m.Value())
		}
		return
	}
	if key, ok := strings.CutPrefix(path, "displays."); ok {
		if m := h.menus[path]; m != nil {
			r.setDisplaysDraftLocked(h, key, m.Value())
		}
		return
	}
	if h.set == nil {
		return
	}
	e := h.set.ByPath(path)
	m := h.menus[path]
	if e == nil || m == nil {
		return
	}
	h.commitSetting(r, e, m.Value())
}

func (h *PanelHost) focusByName(name string) {
	for i, n := range h.focus {
		if n != nil && n.Name == name {
			h.roving.Set(i)
			return
		}
	}
}

func (h *PanelHost) focusByAction(action string) bool {
	for i, n := range h.focus {
		if n != nil && n.Action == action {
			h.roving.Set(i)
			return true
		}
	}
	return false
}

// focusSettingsSibling moves the keyboard to another control of the row whose
// focused one went away: Reset leaves once the value is the default, a
// stepper's arrow leaves at its limit, and a plugin's button leaves while the
// store works on it.
func (h *PanelHost) focusSettingsSibling(key string) bool {
	if strings.HasPrefix(key, "plugin") {
		_, id, _ := strings.Cut(key, ":")
		return h.focusByAction("plugins-settings:"+id) || h.focusByAction("plugins-tab:"+h.pluginManagerTab)
	}
	for _, prefix := range []string{"reset:", "step:up:", "step:down:"} {
		path, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		for _, sibling := range []string{"step:down:", "step:up:", "set:", "reset:"} {
			if h.focusByAction(sibling + path) {
				return true
			}
		}
		for i, n := range h.focus {
			if n != nil && strings.HasPrefix(n.Action, "pick:"+path+"=") {
				h.roving.Set(i)
				return true
			}
		}
	}
	return false
}

func (h *PanelHost) setFocus(n *ui.Node) {
	for i, f := range h.focus {
		if f == n {
			h.roving.Set(i)
			return
		}
	}
}

func (h *PanelHost) hitFocusable(x, y int) *ui.Node {
	// An open menu's option rows paint and receive hits outside the trigger.
	// Resolve its overlay before focus rectangles so a covered control cannot
	// steal a press intended for the popup.
	for i := len(h.focus) - 1; i >= 0; i-- {
		n := h.focus[i]
		if n == nil || n.Kind != ui.KindMenu || !ui.MenuPopupBounds(n).Contains(x, y) {
			continue
		}
		if action, ok := ui.Hit(h.root, x, y); ok && action == n.Action {
			return n
		}
	}
	for i := len(h.focus) - 1; i >= 0; i-- {
		n := h.focus[i]
		if n.Bounds.Contains(x, y) {
			return n
		}
	}
	// A virtual list's rows enter the focus order through Item, as copies
	// that are never laid out, so none of them contains any point. Resolve
	// the point in the laid-out tree and answer with the focus entry that
	// carries the same key.
	if hit := laidOutFocusableAt(h.root, x, y); hit != nil {
		key := hit.StableKey()
		for _, n := range h.focus {
			if n != nil && key != "" && n.StableKey() == key {
				return n
			}
		}
	}
	return nil
}

// laidOutFocusableAt is the innermost focusable node under the point in a
// laid-out tree, descending into a virtual list's materialised rows. Every
// container's bounds clip, so a row scrolled out of its list is not hit
// through whatever is drawn over it.
func laidOutFocusableAt(n *ui.Node, x, y int) *ui.Node {
	if n == nil || !n.Bounds.Contains(x, y) {
		return nil
	}
	for i := len(n.Children) - 1; i >= 0; i-- {
		if hit := laidOutFocusableAt(n.Children[i], x, y); hit != nil {
			return hit
		}
	}
	if n.Focusable {
		return n
	}
	return nil
}

// paintTheme is the palette this frame paints with: the published theme once a
// change has settled, or a blend of the outgoing and incoming palettes while
// one is in flight.
func (h *PanelHost) paintTheme() Theme {
	key := panelSurfaceID(h.id)
	if h.anim == nil || !h.anim.has(key, animTheme) {
		return h.theme
	}
	p := h.anim.Value(key, animTheme)
	if p >= 1 {
		return h.theme
	}
	return h.themeFrom.LerpColors(h.theme, p)
}

// retheme moves this surface onto a new palette, crossfading from whatever it
// is currently rendering. A reload that lands mid-fade therefore continues from
// the colours on screen rather than snapping back to the palette it was leaving.
func (h *PanelHost) retheme(next Theme) {
	if h.theme == next {
		return
	}
	h.themeFrom = h.paintTheme()
	h.theme = next
	if h.anim == nil {
		return
	}
	// A speed or reduced-motion change reaches a running surface animation.
	h.anim.Configure(next.Motion, next.Motion.Reduced)
	key := panelSurfaceID(h.id)
	// Restart from zero so the blend runs the whole way from what is rendering.
	h.anim.Reset(key, animTheme)
	h.anim.Target(key, animTheme, 1)
}

func (h *PanelHost) stopAnimation() {
	h.stopOnce.Do(func() { close(h.stopAnim) })
}

// scheduleSurfaceFrames drives this surface's one clock. It publishes a frame
// per tick while any value on the surface is unsettled and returns as soon as
// they all are, so an idle shell schedules nothing. A loop already running is
// left alone: a second target change joins the clock rather than starting a
// second ticker.
func (r *Registry) startSurfaceFrames(h *PanelHost) {
	if h.anim == nil || !h.anim.running.CompareAndSwap(false, true) {
		return
	}
	if h.anim.Settled() && !mediaPageFramesWantedLocked(r, h) {
		h.anim.running.Store(false)
		return
	}
	go r.surfaceFrameLoop(h)
}

// scheduleSurfaceFrames starts the clock and, when there is nothing to animate,
// publishes the one frame the surface still needs. Reduced motion takes that
// second path.
func (r *Registry) scheduleSurfaceFrames(h *PanelHost) {
	r.startSurfaceFrames(h)
	if h.anim == nil || h.anim.Settled() {
		r.publishSurface(h.output, panelSurfaceID(h.id))
	}
}

// pointerChanged aims the surface clock at a newly resolved pointer state and
// starts frames if that put anything in flight. It reports whether the caller
// should invalidate, so an unchanged target stays silent.
func (h *PanelHost) pointerChanged(r *Registry, changed bool) bool {
	if !changed {
		return false
	}
	h.pointer.apply(h.root, h.anim)
	r.startSurfaceFrames(h)
	return true
}

func (r *Registry) surfaceFrameLoop(h *PanelHost) {
	defer func() {
		r.mu.Lock()
		h.anim.running.Store(false)
		r.mu.Unlock()
	}()
	// The cap is resolved per tick rather than once: a surface carrying an
	// effect paces its drift far slower than its interactions, and which of
	// the two is in flight changes while this loop runs.
	frameCap := func() time.Duration {
		r.mu.Lock()
		defer r.mu.Unlock()
		if h.anim.SettledExceptEffects() {
			return effectFrameCap
		}
		return h.anim.frameCap()
	}
	r.mu.Lock()
	wake := h.anim.wake
	r.mu.Unlock()
	animateSurfaceResting(h.stopAnim, wake, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return h.anim.Settled() && !mediaPageFramesWantedLocked(r, h)
	}, func() {
		r.publishPanelFrame(h)
	}, frameCap, func() (time.Duration, bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if mediaPageFramesWantedLocked(r, h) {
			return 0, false
		}
		return h.anim.SpriteRest()
	})
}

// publishPanelFrame publishes a frame for the panel host and rebuilds it when
// its media body changed.
//
// A tick that was already in flight when the panel closed runs this after the
// close removed the host, and the surface it would paint is then gone:
// publishing for it asks the compositor to redraw a surface that no longer
// exists. It also made the ticker look like it was still running after the
// close, because the frame arrived after the test had drained.
func (r *Registry) publishPanelFrame(h *PanelHost) {
	r.mu.Lock()
	if r.panelHosts[h.id] != h {
		r.mu.Unlock()
		return
	}
	if mediaBodyVisible(h) {
		r.rebuildPanel(h)
	}
	out := h.output
	r.mu.Unlock()
	r.publishSurface(out, panelSurfaceID(h.id))
}

func (r *Registry) teardownPanelLocked(id PanelID) {
	// Every close of the store passes here (Escape, close, the shield, another
	// panel taking its place), and each must stop the worker fetching media
	// for a panel no one can see.
	if id == PanelPluginStore && r.pluginStore != nil {
		r.pluginStore.Want(nil)
	}
	if id == PanelNotifications {
		r.setCenterOpen(false)
	}
	h := r.panelHosts[id]
	if id == PanelNetwork && r.network != nil {
		// The teardown cancels the prompt the card was showing, by
		// generation, so a prompt that arrived after this card does not
		// lose its answer. With no card there is nobody to answer any
		// prompt, so the open one goes.
		if h != nil && h.pendingSecretGen != 0 {
			r.network.CancelSecret(h.pendingSecretGen)
		} else {
			r.network.CancelOpenSecret()
		}
	}
	if h == nil {
		return
	}
	if id == PanelLauncher {
		r.rememberLauncherQueryLocked(h)
	}
	h.flushDraft(r)
	if id == PanelSettings && h.palettes.preview {
		h.palettes.preview = false
		go r.themePreviewHide()
	}
	if bluetoothBodyVisible(h) {
		r.stopBluetoothDiscoveryLocked(h)
		r.cancelBluetoothPromptLocked(h)
	}
	if h.mediaLease != nil {
		r.leaveMediaBodyLocked(h)
	}
	h.stopAnimation()
	h.drag.Cancel()
	if id == PanelNetwork {
		h.clearNetworkSecret()
		h.clearManualEntry()
	}
	h.leaveVPNTab()
	if id == PanelMonitor {
		// Owners are resolved for the panel's lifetime (D10).
		r.usernames = nil
	}
	if id == PanelClipboard {
		h.clipboardThumbnails = nil
		h.clipboardThumbnailRequest = nil
		h.clipboardSelectedID = ""
		h.clipboardMultiSelect = false
		h.clipboardSelectedIDs = nil
		h.clipboardDeleteManyConfirm = false
		h.clipboardConfirmScope = ""
		h.clipboardDeleteConfirmID = ""
	}
	if id == PanelFiles && h.filesOwner == r.files {
		// Only the current session's panel cancels its pick; a panel being
		// replaced by a cross-output reopen belongs to an older session, and
		// cancelling here would kill the session the reopen just published.
		r.cancelFilesPickLocked(errFilesCancelled)
		r.files = nil
	}
	delete(r.panelHosts, id)
	r.publishPanelsLocked()
	r.closePanelSurfaceLocked(h)
	if !r.hasPanelOnOutputLocked(h.output) {
		r.sendAux(wayland.AuxRequest{Output: h.output, ID: panelShieldSurfaceID(h.output)})
		delete(r.panelShields, h.output)
	}
	releaseAll(h.leases)
	h.leases = nil
	releaseAll(h.subjectLeases)
	h.subjectLeases, h.ccIface, h.ccDevice = nil, "", ""
	h.ccRootSource, h.ccRootDevice, h.ccRootSelectionSource = "", "", ""
	if h.mixerLease != nil {
		lease := h.mixerLease
		h.mixerLease = nil
		// ponytail: the Audio panel and the Control Centre's Audio page own
		// this potentially blocking poller. If more panel resources gain
		// blocking teardown, return cleanup work from this locked method and
		// drain it through one shared path.
		go lease.Release()
	}
	h.editors = nil
}

func (r *Registry) sendAux(req wayland.AuxRequest) {
	select {
	case r.aux <- req:
	case <-r.closed:
	}
}

// trySendAux sends without waiting. A recapture retries at the next cadence, so
// a busy owner is a frame skipped rather than a paint stalled.
func (r *Registry) trySendAux(req wayland.AuxRequest) bool {
	select {
	case r.aux <- req:
		return true
	case <-r.closed:
		return false
	default:
		return false
	}
}

func (r *Registry) sendAuxWait(ctx context.Context, req wayland.AuxRequest) error {
	req.Reply = make(chan error, 1)
	select {
	case r.aux <- req:
	case <-r.closed:
		return errors.New("shell is closing")
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.Reply:
		return err
	case <-r.closed:
		return errors.New("shell is closing")
	case <-ctx.Done():
		if req.Open != nil {
			// Preserve request order: if open was already dequeued, this close
			// retires it after the owner finishes handling the open.
			select {
			case r.aux <- wayland.AuxRequest{Output: req.Output, ID: req.ID}:
			case <-r.closed:
			}
		}
		return ctx.Err()
	}
}

func (r *Registry) publishSurface(global uint32, surfaceID string) {
	// Blocking is bounded: the owner's bridge goroutine drains this channel
	// into an unbounded queue without taking r.mu (see Registry.publish).
	// Dropping here is a surface that never repaints, which is the defect.
	select {
	case r.invalidations <- wayland.Invalidation{Global: global, SurfaceID: surfaceID}:
	case <-r.closed:
	}
}

func (r *Registry) runSessionAction(h *PanelHost, action string) {
	r.runSessionActionAtAttempt(h, action, h.launcherAttempt)
}

func (r *Registry) runSessionActionAtAttempt(h *PanelHost, action string, launcherAttempt uint64) {
	if h.sessionPending || r.panelHosts[h.id] != h || h.id == PanelLauncher && h.launcherAttempt != launcherAttempt {
		return
	}
	run := r.sessionActionRunnerLocked(action)
	h.sessionPending = true
	h.sessionAttempt++
	attempt := h.sessionAttempt
	// Execute off Registry.mu; holding it across a native request stalls
	// every relay and the Wayland owner (GH #5). Commit only to this host
	// and attempt.
	go func() {
		r.mu.Lock()
		current := r.panelHosts[h.id] == h && h.sessionAttempt == attempt && (h.id != PanelLauncher || h.launcherAttempt == launcherAttempt)
		r.mu.Unlock()
		if !current {
			return
		}
		err := run()
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.panelHosts[h.id] != h || h.sessionAttempt != attempt {
			return
		}
		h.sessionPending = false
		if h.id == PanelLauncher && h.launcherAttempt != launcherAttempt {
			return
		}
		if err != nil {
			log.Printf("shell: %s: %v", action, err)
			h.errLabel = sessionFailureDetail(h, err)
			if h.id == PanelPower {
				h.powerConfirm, h.powerFailed = "", action
			} else {
				h.errLabel = fmt.Sprintf(h.tr("power.failed", "%s failed"), h.sessionActionLabel(action)) + ": " + h.errLabel
			}
			r.rebuildPanel(h)
			if h.id == PanelPower {
				h.focusPowerAction("power:back")
			}
			r.publishSurface(h.output, panelSurfaceID(h.id))
			return
		}
		r.closePanelLocked(h.id)
	}()
}

func (r *Registry) closeAllPanelsLocked() {
	r.roots.release()
	ids := make([]PanelID, 0, len(r.panelHosts))
	for id := range r.panelHosts {
		ids = append(ids, id)
	}
	for _, id := range ids {
		r.panels.Close(id)
		r.teardownPanelLocked(id)
	}
}

// seedField is a fresh editor holding a node's value with the caret where
// the node put it and nothing selected.
func seedField(n *ui.Node) *ui.Field {
	f := ui.NewField(n.Text)
	f.PreeditText = n.Preedit
	f.Multiline, f.SubmitOnEnter, f.Masked = n.Multiline, n.SubmitOnEnter, n.Masked
	f.SetCaret(n.Cursor, false)
	return f
}

type retainedEditor struct {
	field  *ui.Field
	reseed uint64
}

func overlayEditors(root *ui.Node, eds map[string]*retainedEditor) {
	if eds == nil {
		return
	}
	seen := map[string]bool{}
	var walk func(*ui.Node)
	walk = func(n *ui.Node) {
		if n == nil {
			return
		}
		if n.Kind == ui.KindTextField {
			// Host-built settings fields read their editor from the panel's
			// field map; overlaying a retained copy here would stamp the
			// value the setting had when the panel opened back over the
			// node on every rebuild, so each keystroke replaced the last.
			if pluginSettingStoreKey(n.Action) != "" {
				for _, c := range n.Children {
					walk(c)
				}
				return
			}
			k := n.StableKey()
			if k != "" {
				seen[k] = true
				slot := eds[k]
				if slot == nil || n.Reseed > slot.reseed {
					eds[k] = &retainedEditor{field: seedField(n), reseed: n.Reseed}
				} else {
					slot.field.Multiline = n.Multiline
					slot.field.SubmitOnEnter = n.SubmitOnEnter
					slot.field.Masked = n.Masked
					slot.field.SyncTo(n)
				}
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	for k := range eds {
		if !seen[k] {
			delete(eds, k)
		}
	}
}

// notePluginStoreScroll carries a scroll the pointer or a key made on the
// store's tree back to the host, which the next rebuild reads: otherwise any
// snapshot from the worker put the grid back at the top.
func (h *PanelHost) notePluginStoreScroll(s *ui.Node) {
	if h.id != PanelPluginStore || s == nil {
		return
	}
	if h.pluginStoreDetail != "" {
		h.pluginStoreDetailScroll = s.ScrollOffset
	} else if s.Key == "plugin-store-grid" {
		h.pluginStoreScroll = s.ScrollOffset
	}
}

// afterPluginStoreScroll rebuilds the grid after it scrolled, so the rows
// that came into view ask the worker for their screenshots.
func (h *PanelHost) afterPluginStoreScroll(r *Registry) {
	if r != nil && h.id == PanelPluginStore && h.pluginStoreDetail == "" {
		r.rebuildPanel(h)
	}
}

// treeScale is the scale the tree was built at, for a panel whose tree
// measures text as it is built; measured is false for every other panel.
func (h *PanelHost) treeScale() (built int, measured bool) {
	switch h.id {
	case PanelSettings:
		return h.settingsTreeScale, true
	case PanelPluginStore:
		return h.pluginStoreTreeScale, true
	case PanelWallpaper:
		return h.wallpaperTreeScale, true
	case PanelOnboarding:
		return h.onboardingTreeScale, true
	case PanelPower:
		return h.powerFitScale, true
	}
	return h.headlineTreeScale, h.headlineMeasured
}

// applyFocusView adds transient decoration only to the paint copy. Positional
// identity covers unkeyed fields; virtual focus entries need their stable key.
func (h *PanelHost) applyFocusView(root *ui.Node) {
	if h.focusVisible {
		if n := h.paintTarget(root, h.focused()); n != nil && n.Focusable &&
			(!n.State.Has(ui.StateDisabled) || n.AriaDisabled) {
			n.State |= ui.StateFocused
		}
	}
	var dragged *ui.Node
	if h.drag.Active() {
		dragged = h.drag.Source
	} else if h.sliderDragged {
		dragged = h.sliderDrag
	}
	if n := h.paintTarget(root, dragged); n != nil && !n.State.Has(ui.StateDisabled) {
		n.State |= ui.StateDragged
	}
}

func (h *PanelHost) paintTarget(root, target *ui.Node) *ui.Node {
	if target == nil {
		return nil
	}
	if n := mirrorNode(h.root, root, target); n != nil {
		if n.Kind == target.Kind && n.Bounds.W > 0 && n.Bounds.H > 0 {
			return n
		}
		return nil // A pruned placeholder is not a paint target.
	}
	key := target.StableKey()
	if key == "" {
		return nil
	}
	var find func(*ui.Node) *ui.Node
	find = func(n *ui.Node) *ui.Node {
		if n == nil {
			return nil
		}
		if n.Kind == target.Kind && n.StableKey() == key && n.Bounds.W > 0 && n.Bounds.H > 0 {
			return n
		}
		for _, child := range n.Children {
			if found := find(child); found != nil {
				return found
			}
		}
		return nil
	}
	return find(root)
}

func focusInput(k ui.KeyInput) bool {
	if k.Sym == 0 && k.Text == "" {
		k = ui.FallbackKey(k.Code, k.Mods)
	}
	if k.Text != "" || k.Sym >= 32 && k.Sym < 0xff00 {
		return true
	}
	switch k.Sym {
	case ui.SymTab, ui.SymISOLeftTab, ui.SymReturn, ui.SymKPEnter, ui.SymEscape,
		ui.SymLeft, ui.SymRight, ui.SymUp, ui.SymDown, ui.SymHome, ui.SymEnd,
		ui.SymPageUp, ui.SymPageDown, ui.SymBackSpace, ui.SymDelete:
		return true
	}
	return false
}

// revealFocusRing uses the existing scroll clamp, with the renderer's outer
// envelope. Virtual focus entries can be fresh nodes without arranged bounds.
func (h *PanelHost) revealFocusRing() bool {
	return h.focusVisible && h.revealFocusedNode()
}

// revealFocusedNode scrolls the focused control into view whether or not its
// ring shows, for a jump that lands on it.
func (h *PanelHost) revealFocusedNode() bool {
	target := h.focused()
	if target == nil {
		return false
	}
	var box ui.Rect
	if painted := h.paintTarget(h.root, target); painted != nil {
		box = painted.Bounds
	}
	changed := false
	var reveal func(*ui.Node) bool
	reveal = func(n *ui.Node) bool {
		if n == nil {
			return false
		}
		found := n == target || n.Kind == target.Kind && target.StableKey() != "" && n.StableKey() == target.StableKey()
		for _, child := range n.Children {
			if reveal(child) {
				found = true
				break
			}
		}
		if !found && n.Kind == ui.KindVirtualList && n.Item != nil && n.ItemHeight > 0 {
			// ponytail: scan virtual identities only on keyboard focus moves;
			// index them if a real list makes this O(n) scan measurable.
			for i := 0; i < n.ItemCount; i++ {
				if nodeContains(n.Item(i), target) {
					box = ui.Rect{X: n.Bounds.X + n.Padding, Y: n.Bounds.Y + n.Padding + i*n.ItemHeight - n.ScrollOffset, W: n.Bounds.W - 2*n.Padding, H: n.ItemHeight}
					found = true
					break
				}
			}
		}
		if found && scrollsDown(n) && box.H > 0 {
			old := n.ScrollOffset
			envelope := &ui.Node{Bounds: ui.Rect{X: box.X - render.FocusOutset, Y: box.Y - render.FocusOutset, W: box.W + 2*render.FocusOutset, H: box.H + 2*render.FocusOutset}}
			if scrollNodeIntoView(n, envelope) {
				h.notePluginStoreScroll(n)
				box.Y -= n.ScrollOffset - old
				changed = true
			}
		}
		return found
	}
	reveal(h.root)
	if changed && h.logicalW > 0 && h.logicalH > 0 {
		_ = h.configure(h.logicalW, h.logicalH, h.scale120)
	}
	return changed
}
