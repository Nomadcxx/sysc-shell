package shell

import (
	"context"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland/layershell"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services/shortcuts"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

const (
	shortcutSurfaceID = "global-shortcuts"
	shortcutNamespace = "sysc-shell-global-shortcuts"
	shortcutCardWidth = 560
	shortcutKeyWidth  = 190
	// shortcutChrome is the card's height without its rows, rounded up.
	shortcutChrome = 420
)

// startShortcuts serves the desktop portal's question which global shortcuts
// an app may have, for as long as the shell runs.
func (r *Registry) startShortcuts() {
	r.shortcutsOnce.Do(func() {
		if runningAsTest() {
			return
		}
		go r.runShortcuts(shortcuts.New(shortcuts.Options{Logf: log.Printf}))
	})
}

func (r *Registry) runShortcuts(provider *shortcuts.Provider) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- provider.Run(ctx) }()
	var active *shortcuts.Request
	var done <-chan struct{}
	for {
		select {
		case <-r.closed:
			return
		case err := <-stopped:
			if err != nil {
				log.Printf("shell: global shortcuts: %v", err)
			}
			if active != nil {
				r.finishShortcutPrompt(active)
			}
			return
		case active = <-provider.Requests():
			done = active.Done()
			r.presentShortcutPrompt(active)
		case <-done:
			r.finishShortcutPrompt(active)
			active, done = nil, nil
		case <-r.shortcutEvents:
			if active != nil {
				r.presentShortcutPrompt(active)
			}
		}
	}
}

// signalShortcutPrompt retries a request that had to wait for an output, the
// lock screen or a password prompt.
func (r *Registry) signalShortcutPrompt() {
	if r == nil {
		return
	}
	select {
	case r.shortcutEvents <- struct{}{}:
	default:
	}
}

func (r *Registry) presentShortcutPrompt(request *shortcuts.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.shortcutHost
	if h.open_ || r.polkitLockerRunningLocked() || (r.polkitHost != nil && r.polkitHost.open_) {
		return
	}
	select {
	case <-request.Done():
		return
	default:
	}
	if output, connector, ok := r.polkitOutputLocked(); ok {
		h.openLocked(request, output, connector)
	}
}

func (r *Registry) finishShortcutPrompt(request *shortcuts.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shortcutHost.request_ == request {
		r.shortcutHost.finishLocked(false)
	}
}

// shortcutHost is the window that asks. Every method that ends in Locked, and
// rebuild, needs Registry.mu.
type shortcutHost struct {
	r       *Registry
	request func(wayland.AuxRequest)

	open_     bool
	closed    bool // the surface is gone while the session is locked
	output    uint32
	connector string
	rootGen   uint64
	request_  *shortcuts.Request
	rows      []shortcuts.Shortcut
	app       string
	icon      string

	focus     string // a row's number, allow or deny
	pressed   string
	first     int // the first row shown
	capturing bool

	logicalW, logicalH, scale120 int
	text                         *render.TextRenderer
	fontFamily                   string
	style                        render.Style
	metrics                      theme.Metrics
	root                         *ui.Node
	nodes                        map[string]*ui.Node
}

func newShortcutHost(r *Registry) *shortcutHost {
	return &shortcutHost{r: r, request: func(req wayland.AuxRequest) { r.sendAux(req) }}
}

func (h *shortcutHost) openLocked(request *shortcuts.Request, output uint32, connector string) {
	h.finishLocked(false)
	h.open_, h.closed = true, false
	h.output, h.connector, h.request_ = output, connector, request
	h.rows = append([]shortcuts.Shortcut(nil), request.Shortcuts...)
	h.icon = desktopEntryIcon(request.App)
	h.app = shortcuts.Showable(desktopEntryValue(request.App, "Name"))
	if h.app == "" {
		h.app = shortcuts.Showable(request.App)
	}
	// Keys typed as the window appears must not allow anything.
	h.focus, h.pressed, h.first, h.capturing = "deny", "", 0, false
	current := h.r.panelThemeFor(output)
	h.style, h.metrics = current.OverlayStyle(), current.Metrics
	h.style.NoGround = true
	h.rebuild()
	h.rootGen = h.r.roots.openRoot(shortcutsRoot(output))
	h.r.roots.onClose(h.rootGen, func() { h.finishLocked(false) })
	h.r.dwell.leave()
	h.request(wayland.AuxRequest{Output: output, Open: h.spec()})
}

func (h *shortcutHost) spec() *wayland.AuxSpec {
	request := h.request_
	// blur-exempt: this transparent overlay keeps the session in view around its card, like the password prompt.
	return &wayland.AuxSpec{
		ID: shortcutSurfaceID, Namespace: shortcutNamespace,
		Layer: layershell.ZwlrLayerShellV1LayerOverlay,
		Anchor: uint32(layershell.ZwlrLayerSurfaceV1AnchorTop |
			layershell.ZwlrLayerSurfaceV1AnchorBottom |
			layershell.ZwlrLayerSurfaceV1AnchorLeft |
			layershell.ZwlrLayerSurfaceV1AnchorRight),
		ExclusiveZone: -1,
		Keyboard:      keyboardExclusive,
		// The user presses the key they want, also one the compositor binds.
		InhibitShortcuts: true,
		Callbacks: wayland.HostCallbacks{
			Configure: h.configureLocking,
			Render:    h.renderLocking,
			Handle:    h.handleLocking,
		},
		OnDrop: func() {
			h.r.mu.Lock()
			defer h.r.mu.Unlock()
			if h.request_ == request && !h.closed {
				h.finishLocked(false)
			}
		},
	}
}

// finishLocked closes the window with the user's answer.
func (h *shortcutHost) finishLocked(allow bool) {
	if !h.open_ {
		return
	}
	request, rows, gen := h.request_, h.rows, h.rootGen
	h.open_, h.rootGen, h.request_, h.rows, h.capturing = false, 0, nil, nil, false
	h.root, h.nodes = &ui.Node{Kind: ui.KindColumn}, nil
	h.closeSurface()
	if allow {
		request.Allow(rows)
	} else {
		request.Deny()
	}
	if gen != 0 {
		h.r.roots.closeRoot(gen)
	}
}

func (h *shortcutHost) closeSurface() {
	if h.closed || h.output == 0 {
		return
	}
	h.closed = true
	h.request(wayland.AuxRequest{Output: h.output, ID: shortcutSurfaceID})
}

// holdLocked takes the window away while the session is locked.
func (h *shortcutHost) holdLocked(locked bool) {
	switch {
	case !h.open_:
	case locked:
		h.pressed, h.capturing = "", false
		h.closeSurface()
	case h.closed:
		h.closed = false
		h.rebuild()
		h.request(wayland.AuxRequest{Output: h.output, Open: h.spec()})
	}
}

func (h *shortcutHost) configureLocking(width, height, scale120 int) error {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.logicalW, h.logicalH, h.scale120 = width, height, scale120
	h.style.Scale120 = ui.Scale120(max(scale120, int(ui.ScaleUnit)))
	h.style.Body = ui.Rect{W: width, H: height}
	h.rebuild()
	return h.relayout()
}

func (h *shortcutHost) renderLocking(pixels []byte, width, height, stride int) error {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	fontFamily := h.r.cfg.ForConnector(h.connector).FontFamily
	if h.text == nil || h.fontFamily != fontFamily {
		text, err := h.r.textRenderer(fontFamily)
		if err != nil {
			return err
		}
		h.text, h.fontFamily = text, fontFamily
		h.rebuild()
	}
	if err := h.relayout(); err != nil {
		return err
	}
	canvas, err := render.NewCanvas(pixels, width, height, stride)
	if err != nil {
		return err
	}
	return render.Paint(canvas, h.root, h.text, h.style)
}

func (h *shortcutHost) handleLocking(event wayland.Event) bool {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.handleLocked(event)
}

func (h *shortcutHost) relayout() error {
	if h.logicalW <= 0 || h.logicalH <= 0 || h.root == nil {
		return nil
	}
	return ui.LayoutColumn(h.root, ui.Rect{W: h.logicalW, H: h.logicalH}, h.measure())
}

func (h *shortcutHost) measure() ui.MeasureText {
	return func(value string, attrs ui.TextAttrs) (int, int) {
		if h.text != nil {
			if w, height, err := h.text.Measure(value, render.SpecFor(h.style, attrs), attrs.Tabular); err == nil {
				return w, height
			}
		}
		return len([]rune(value)) * 8, 18
	}
}

func (h *shortcutHost) retheme(next Theme) {
	scale, body := h.style.Scale120, h.style.Body
	h.style, h.metrics = next.OverlayStyle(), next.Metrics
	h.style.NoGround = true
	h.style.Scale120, h.style.Body = scale, body
	h.rebuild()
}

// shown is how many rows fit.
func (h *shortcutHost) shown() int {
	fit := 8
	if h.logicalH > 0 {
		fit = min(fit, (h.logicalH-shortcutChrome)/(h.metrics.StandardControl+theme.MarginM))
	}
	return min(max(fit, 1), len(h.rows))
}

func (h *shortcutHost) row() (int, bool) {
	i, err := strconv.Atoi(h.focus)
	return i, err == nil && i >= 0 && i < len(h.rows)
}

func (h *shortcutHost) rebuild() {
	width := shortcutCardWidth
	if h.logicalW > 0 {
		width = min(width, max(h.logicalW-48, 280))
	}
	inner := max(width-2*theme.MarginL, 1)
	title, body := "Allow global shortcuts?", "These keys will work for the app in every window."
	allow, deny := "Allow", "Deny"
	if h.request_ != nil && h.request_.Change {
		title, body = "Change global shortcuts", "These keys work for the app in every window."
		allow, deny = "Save", "Cancel"
	}
	line := func(text string, role theme.TextRole, tone ui.Tone) *ui.Node {
		return &ui.Node{Kind: ui.KindText, Text: text, TextRole: role, Tone: tone, MaxWidth: inner}
	}
	appWidth := max(inner-h.metrics.IconLarge-theme.MarginS, 1)
	names := []*ui.Node{{Kind: ui.KindText, Text: h.app, TextRole: theme.RoleLabel, MaxWidth: appWidth}}
	// The name comes from the app; the id beside it tells two apps apart.
	if h.request_ != nil {
		if id := shortcuts.Showable(h.request_.App); id != h.app {
			names = append(names, &ui.Node{Kind: ui.KindText, Text: id, TextRole: theme.RoleMono, Tone: ui.ToneSubtle, MaxWidth: appWidth})
		}
	}
	children := []*ui.Node{
		line("////// SHORTCUTS //////", theme.RoleMono, ui.ToneAccent),
		{Kind: ui.KindText, Text: title, TextRole: theme.RoleTitle, Name: title, Role: "heading", MaxWidth: inner},
		line(body, theme.RoleBody, ui.ToneNormal),
		line("REQUESTED BY", theme.RoleMono, ui.ToneSubtle),
		{Kind: ui.KindRow, Gap: theme.MarginS, CenterY: true, Children: []*ui.Node{
			h.appIcon(), {Kind: ui.KindColumn, Width: appWidth, Children: names},
		}},
		{Kind: ui.KindSeparator, Width: inner},
	}

	h.nodes = make(map[string]*ui.Node)
	shown := h.shown()
	if i, ok := h.row(); ok {
		h.first = min(max(h.first, i-shown+1), i)
	}
	h.first = max(min(h.first, len(h.rows)-shown), 0)
	keyWidth := min(shortcutKeyWidth, inner/2)
	textWidth := inner - keyWidth - theme.MarginM
	typing := ""
	for i := range h.rows {
		if shortcuts.TakesTyping(h.rows[i].Key) {
			typing = shortcuts.Label(h.rows[i].Key)
		}
	}
	for i := h.first; i < h.first+shown; i++ {
		s, id := h.rows[i], strconv.Itoa(i)
		label := shortcuts.Label(s.Key)
		if label == "" {
			label = "Not set"
		}
		if h.capturing && h.focus == id {
			label = "Press a key…"
		}
		children = append(children, &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, CenterY: true, Children: []*ui.Node{
			{Kind: ui.KindText, Text: s.Description, TextRole: theme.RoleBody, MinWidth: textWidth, MaxWidth: textWidth},
			h.button(id, label, s.Description+": "+label, keyWidth),
		}})
	}
	if shown < len(h.rows) {
		children = append(children, line(fmt.Sprintf("%d to %d of %d", h.first+1, h.first+shown, len(h.rows)), theme.RoleCaption, ui.ToneSubtle))
	}
	switch {
	case h.capturing:
		children = append(children, line("Esc keeps the old key. Backspace leaves it without one.", theme.RoleCaption, ui.ToneSubtle))
	case typing != "":
		children = append(children, line(typing+" will no longer type in any window. Add Ctrl, Alt or Super.", theme.RoleCaption, ui.ToneWarning))
	default:
		children = append(children, line("Select a key to change it.", theme.RoleCaption, ui.ToneSubtle))
	}
	children = append(children, &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
		h.button("allow", allow, allow, 0), h.button("deny", deny, deny, 0)}})

	h.root = &ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{{
		Kind: ui.KindCapsule, Width: width, Padding: theme.MarginL,
		Shape: ui.ShapeExtraLarge, Fill: ui.FillContainerHigh, CenterX: true, CenterY: true,
		Children: []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginM, Children: children}},
	}}}
	_ = h.relayout()
}

func (h *shortcutHost) appIcon() *ui.Node {
	if image := h.r.lookupNotifyIcon(h.icon); image != nil {
		return &ui.Node{Kind: ui.KindImage, Image: image, ImageSize: h.metrics.IconLarge}
	}
	return &ui.Node{Kind: ui.KindIcon, Icon: "keyboard", IconSize: h.metrics.IconLarge}
}

func (h *shortcutHost) button(id, label, name string, width int) *ui.Node {
	node := &ui.Node{
		Kind: ui.KindButton, Text: label, Action: "shortcuts:" + id,
		Name: name, Role: "button", Focusable: true,
		Width: width, Height: h.metrics.StandardControl, Padding: theme.MarginS,
		Shape: ui.ShapeMedium, Fill: ui.FillSoft,
	}
	if id == "allow" {
		node.Fill = ui.FillAccent
	}
	if width <= 0 {
		if measured, _, err := ui.Measure(node, h.measure()); err == nil {
			width = measured
		}
		node.Width = max(width, h.metrics.StandardControl*2)
	}
	if h.focus == id {
		node.Stroke, node.StrokeFill = 1, ui.FillOutline
	}
	h.nodes[id] = node
	return node
}

// handleLocked reports whether the event changed the window, which redraws it.
func (h *shortcutHost) handleLocked(event wayland.Event) bool {
	if !h.open_ {
		return false
	}
	left := event.Button == 0 || event.Button == buttonLeft
	switch event.Kind {
	case wayland.EventKeyPress:
		return h.keyLocked(event)
	case wayland.EventPointerPress:
		h.pressed, h.capturing = "", false
		if hit := h.hit(event); hit != "" && left {
			h.focus, h.pressed = hit, hit
		}
		h.rebuild()
		return true
	case wayland.EventPointerRelease:
		pressed := h.pressed
		h.pressed = ""
		if pressed != "" && left && h.hit(event) == pressed {
			h.activateLocked()
			return true
		}
	case wayland.EventPointerAxis:
		if h.capturing || event.AxisValue == 0 || h.shown() == len(h.rows) {
			return false
		}
		h.first += int(math.Copysign(1, event.AxisValue))
		if _, ok := h.row(); ok {
			h.focus = "deny" // a focused row would pull the list back
		}
		h.rebuild()
		return true
	case wayland.EventPointerLeave:
		h.pressed = ""
	}
	return false
}

func (h *shortcutHost) keyLocked(event wayland.Event) bool {
	sym := event.Sym
	if sym == 0 && event.Key != 0 {
		sym = ui.FallbackKey(event.Key, event.Mods).Sym
	}
	bare := !event.Mods.Has(ui.ModCtrl) && !event.Mods.Has(ui.ModAlt) &&
		!event.Mods.Has(ui.ModSuper) && !event.Mods.Has(ui.ModShift)
	if h.capturing {
		i, ok := h.row()
		switch {
		case !ok || bare && sym == ui.SymEscape:
			h.capturing = false
		case bare && sym == ui.SymBackSpace:
			h.rows[i].Key, h.capturing = "", false
		default:
			key := shortcuts.Key(map[string]bool{
				"Control": event.Mods.Has(ui.ModCtrl), "Alt": event.Mods.Has(ui.ModAlt),
				"Shift": event.Mods.Has(ui.ModShift), "Super": event.Mods.Has(ui.ModSuper),
			}, event.KeyName)
			if key == "" {
				return true // a modifier so far
			}
			for j := range h.rows {
				if strings.EqualFold(h.rows[j].Key, key) {
					h.rows[j].Key = ""
				}
			}
			h.rows[i].Key, h.capturing = key, false
		}
		h.rebuild()
		return true
	}
	switch nav := (ui.KeyInput{Code: event.Key, Sym: sym}).NavCode(); {
	case nav == keyEsc:
		h.finishLocked(false)
	case nav == keyTab:
		h.moveFocus(event.Mods.Has(ui.ModShift) || sym == ui.SymISOLeftTab)
		h.rebuild()
	case sym == ui.SymUp, sym == ui.SymDown:
		h.moveFocus(sym == ui.SymUp)
		h.rebuild()
	case nav == keyEnter, sym == ' ':
		h.activateLocked()
	default:
		return false
	}
	return true
}

// moveFocus goes through the rows, then Allow and Deny.
func (h *shortcutHost) moveFocus(back bool) {
	at, ok := h.row()
	if !ok {
		at = len(h.rows)
		if h.focus == "deny" {
			at++
		}
	}
	stops, step := len(h.rows)+2, 1
	if back {
		step = stops - 1
	}
	switch at = (at + step) % stops; at {
	case len(h.rows):
		h.focus = "allow"
	case len(h.rows) + 1:
		h.focus = "deny"
	default:
		h.focus = strconv.Itoa(at)
	}
}

func (h *shortcutHost) activateLocked() {
	switch h.focus {
	case "allow":
		h.finishLocked(true)
	case "deny":
		h.finishLocked(false)
	default:
		h.capturing = true
		h.rebuild()
	}
}

func (h *shortcutHost) hit(event wayland.Event) string {
	for id, node := range h.nodes {
		if node.Bounds.Contains(int(math.Floor(event.X)), int(math.Floor(event.Y))) {
			return id
		}
	}
	return ""
}
