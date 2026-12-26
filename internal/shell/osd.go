package shell

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland/layershell"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

const (
	// osdWidth is the surface's width and the widest card it holds. A card is
	// osdCardWidth unless its text needs more; the rest of the surface stays
	// clear, so a longer message needs no new surface.
	osdWidth     = 440
	osdCardWidth = 220
	osdHeight    = 64
	osdHide      = 1500 * time.Millisecond
)

type OSDManager struct {
	r       *Registry
	hideFor time.Duration
	timer   *time.Timer
	open    map[uint32]bool
	view    OSDView
	theme   Theme
	// anim is the OSD's one clock. Its surfaces appear together and share a
	// single visibility transition, so there is one animator here rather than
	// a timer per output. The auto-hide timer below is a dismissal timeout,
	// not an animation.
	anim     *animator
	stopAnim chan struct{}
	stopOnce sync.Once
	text     *render.TextRenderer
}

func newOSDManager(r *Registry, hide time.Duration) *OSDManager {
	if hide <= 0 {
		hide = osdHide
	}
	return &OSDManager{r: r, hideFor: hide, open: map[uint32]bool{}}
}

func (m *OSDManager) Visible() bool {
	if m == nil {
		return false
	}
	return len(m.open) > 0
}

func (m *OSDManager) Show(v OSDView) {
	if m == nil || m.r == nil {
		return
	}
	m.r.mu.Lock()
	if v.Kind == osdDND {
		// A relay can wait here behind another DND change; sample after the lock so an older event cannot overwrite it.
		_, v.On = m.r.dndStateAt(m.r.clockNow())
	}
	aux, pubs, startReveal := m.prepareShow(v)
	m.r.mu.Unlock()
	for _, req := range aux {
		m.r.sendAux(req)
	}
	for _, p := range pubs {
		m.r.publishSurface(p.Global, p.SurfaceID)
	}
	if startReveal {
		go m.revealLoop()
	}
}

func (m *OSDManager) prepareShow(v OSDView) (aux []wayland.AuxRequest, pubs []wayland.Invalidation, startReveal bool) {
	if v.Level < 0 {
		v.Level = 0
	}
	if v.Level > 100 {
		v.Level = 100
	}
	wasHidden := len(m.open) == 0
	m.view = v
	m.theme = m.r.panelTheme()
	pos := m.r.cfg.Panels.OSD
	pad := m.r.cfg.Panels.Padding
	size := ui.Rect{W: osdWidth, H: osdHeight}
	for global := range m.r.bars {
		// The bar's last configure is its exclusive-zone strip, not the
		// screen: on a side bar that is 48x1080, so centring a card in it
		// pinned the card to the screen edge, on top of the bar (#112).
		out := ui.Rect{W: 1920, H: 1080}
		zone, edge := m.r.cfg.Bar.Height, ""
		if bar := m.r.bars[global]; bar != nil {
			if w, h := bar.outputSize(); w > 0 && h > 0 {
				out.W, out.H = w, h
			} else if bar.configured.set {
				out.W, out.H = bar.configured.width, bar.configured.height
			}
			zone = exclusiveBarZone(bar)
			edge = bar.themeSnapshot().BarEdge
		}
		anchor, margins := osdPlace(pos, out, size, zone, pad, edge)
		id := osdSurfaceID(global)
		if !m.open[global] {
			aux = append(aux, wayland.AuxRequest{Output: global, Open: m.spec(id, anchor, margins)})
			m.open[global] = true
		}
		pubs = append(pubs, wayland.Invalidation{Global: global, SurfaceID: id})
	}
	if m.timer == nil {
		m.timer = time.AfterFunc(m.hideFor, m.hideAll)
	} else {
		m.timer.Reset(m.hideFor)
	}
	if wasHidden {
		m.anim = newAnimator(nil, m.r.cfg.Accessibility.ReducedMotion, m.theme.Motion)
		m.anim.Target(osdAnimKey, animVisible, 1)
		m.stopAnim = make(chan struct{})
		m.stopOnce = sync.Once{}
		startReveal = !m.anim.Settled()
		if startReveal {
			// The reveal loop marks the animator as running before it
			// starts, so a reader never sees an idle animator while the
			// reveal is still in flight. The panel path keeps the same flag
			// for the same reason.
			m.anim.running.Store(true)
		}
	}
	return aux, pubs, startReveal
}

func (m *OSDManager) hideAll() {
	if m == nil || m.r == nil {
		return
	}
	m.r.mu.Lock()
	aux := m.prepareHide()
	m.r.mu.Unlock()
	for _, req := range aux {
		m.r.sendAux(req)
	}
}

func (m *OSDManager) prepareHide() []wayland.AuxRequest {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.stopAnim != nil {
		m.stopOnce.Do(func() { close(m.stopAnim) })
	}
	var aux []wayland.AuxRequest
	for global := range m.open {
		aux = append(aux, wayland.AuxRequest{Output: global, ID: osdSurfaceID(global)})
	}
	m.open = map[uint32]bool{}
	return aux
}

// retheme updates a visible OSD and reports the surfaces that need repainting.
// Registry.mu is held by the caller.
func (m *OSDManager) retheme(t Theme) []wayland.Invalidation {
	if m.anim != nil {
		// The animator's table follows the published theme even while the OSD
		// is hidden, so the next reveal uses the current motion.
		m.anim.Configure(t.Motion, t.Motion.Reduced)
	}
	if !m.Visible() {
		return nil
	}
	m.theme = t
	pubs := make([]wayland.Invalidation, 0, len(m.open))
	for global := range m.open {
		pubs = append(pubs, wayland.Invalidation{Global: global, SurfaceID: osdSurfaceID(global)})
	}
	return pubs
}

// blur-exempt: design D13 names the OSD as out of scope. It is a brief,
// transient readout rather than a surface the eye rests on, and it would pay a
// capture and a blur on every volume or brightness step.
func (m *OSDManager) spec(id string, anchor uint32, mgn Margins) *wayland.AuxSpec {
	return &wayland.AuxSpec{
		ID:            id,
		Namespace:     "sysc-shell-osd",
		Layer:         layerOverlay,
		Anchor:        anchor,
		MarginTop:     int32(mgn.Top),
		MarginBottom:  int32(mgn.Bottom),
		MarginLeft:    int32(mgn.Left),
		MarginRight:   int32(mgn.Right),
		Width:         osdWidth,
		Height:        osdHeight,
		ExclusiveZone: -1,
		Keyboard:      keyboardNone,
		// A readout never wants a click. Without an empty input region the
		// default full-surface region swallowed the clicks meant for whatever
		// the card is drawn over (#112).
		InputRects: []ui.Rect{},
		Callbacks: wayland.HostCallbacks{
			Configure: func(int, int, int) error { return nil },
			Render:    m.renderLocking,
			Handle:    func(wayland.Event) bool { return false },
		},
	}
}

func (m *OSDManager) renderLocking(pixels []byte, width, height, stride int) error {
	m.r.mu.Lock()
	defer m.r.mu.Unlock()
	return m.render(pixels, width, height, stride)
}

// ensureText builds the OSD's text renderer once, from the same system font
// resolution the panels use. Registry.mu is held.
func (m *OSDManager) ensureText() error {
	if m.text != nil {
		return nil
	}
	text, err := m.r.textRenderer(m.r.cfg.ForConnector("").FontFamily)
	if err != nil {
		return err
	}
	m.text = text
	return nil
}

// cardBody is the card's place on the surface: against the screen edge the OSD
// is configured to sit at, or centred.
func (m *OSDManager) cardBody(scale ui.Scale120) ui.Rect {
	w := osdCardWidth - 16
	if !osdMetered(m.view.Kind) {
		style := m.theme.PanelStyle()
		style.Scale120 = scale
		spec := render.SpecFor(style, ui.TextAttrs{Role: osdLabelRole(m.view)})
		if tw, _, err := m.text.Measure(osdLabel(m.view), spec, false); err == nil {
			w = min(max(w, scale.Logical(tw)+1+osdLabelInset(m.view)), osdWidth-16)
		}
	}
	x := (osdWidth - w) / 2
	switch pos := m.r.cfg.Panels.OSD; {
	case strings.HasSuffix(pos, "left"):
		x = 8
	case strings.HasSuffix(pos, "right"):
		x = osdWidth - 8 - w
	}
	return ui.Rect{X: x, Y: 8, W: w, H: osdHeight - 16}
}

// layoutView lays the current view out inside the OSD body at the given
// scale and returns it with the style it paints with.
func (m *OSDManager) layoutView(scale ui.Scale120, body ui.Rect) (*ui.Node, render.Style, error) {
	style := m.theme.PanelStyle()
	style.Scale120 = scale
	style.Body = body
	measure := func(s string, attrs ui.TextAttrs) (int, int) {
		spec := render.SpecFor(style, attrs)
		if w, h, err := m.text.Measure(s, spec, attrs.Tabular); err == nil {
			return scale.Logical(w), scale.Logical(h)
		}
		return len(s) * 8, 16
	}
	root := osdTree(m.view)
	if err := ui.LayoutColumn(root, body, measure); err != nil {
		return nil, style, err
	}
	return root, style, nil
}

func (m *OSDManager) render(pixels []byte, width, height, stride int) error {
	c, err := render.NewCanvas(pixels, width, height, stride)
	if err != nil {
		return err
	}
	if err := m.ensureText(); err != nil {
		return err
	}
	// The buffer is physical pixels; the OSD is laid out in logical ones.
	scale := ui.Scale120(120 * width / osdWidth)
	if !scale.Valid() {
		scale = ui.ScaleUnit
	}
	slide := m.slidePx()
	body := m.cardBody(scale)
	body.Y += slide
	root, style, err := m.layoutView(scale, body)
	if err != nil {
		return err
	}
	root.Children = append(root.Children, osdHandleNodes(m.view, osdFindKey(root, "osd-meter"))...)
	return render.Paint(c, root, m.text, style)
}

func (m *OSDManager) slidePx() int {
	if m == nil || m.anim == nil {
		return 0
	}
	return m.anim.PanelSlide(osdAnimKey)
}

// osdAnimKey names the OSD's shared visibility value. Its surfaces appear
// together, so one key covers every output.
const osdAnimKey = "osd"

func (m *OSDManager) revealLoop() {
	m.r.mu.Lock()
	stop := m.stopAnim
	anim := m.anim
	m.r.mu.Unlock()
	if anim != nil {
		// The reveal ends when this loop retires, so the flag clears only
		// after the settling frame has been published. A reader that waits
		// for the flag to fall therefore waits for the last frame too.
		defer anim.running.Store(false)
	}
	animateSurface(stop, func() bool {
		m.r.mu.Lock()
		defer m.r.mu.Unlock()
		return m.anim == nil || m.anim.Settled()
	}, func() {
		m.r.mu.Lock()
		pubs := make([]wayland.Invalidation, 0, len(m.open))
		for global := range m.open {
			pubs = append(pubs, wayland.Invalidation{Global: global, SurfaceID: osdSurfaceID(global)})
		}
		m.r.mu.Unlock()
		for _, p := range pubs {
			m.r.publishSurface(p.Global, p.SurfaceID)
		}
	}, func() time.Duration {
		// Asked per tick, so a reload's cap reaches a reveal in flight. A nil
		// animator answers zero: no pacing, one publish per tick.
		m.r.mu.Lock()
		defer m.r.mu.Unlock()
		return m.anim.frameCap()
	})
}

func osdSurfaceID(global uint32) string { return fmt.Sprintf("osd:%d", global) }

func osdPlace(pos string, output, size ui.Rect, barZone, pad int, edge string) (uint32, Margins) {
	m := osdMargins(pos, output, size, barZone, pad, edge)
	anchor := uint32(layershell.ZwlrLayerSurfaceV1AnchorTop | layershell.ZwlrLayerSurfaceV1AnchorLeft)
	if strings.HasPrefix(pos, "bottom") {
		anchor = uint32(layershell.ZwlrLayerSurfaceV1AnchorBottom | layershell.ZwlrLayerSurfaceV1AnchorLeft)
	}
	return anchor, m
}

func osdMargins(pos string, output, size ui.Rect, barZone, pad int, edge string) Margins {
	// A side bar spends its thickness horizontally: the drawable width shrinks
	// and a left bar moves its origin. Only a top or bottom bar reserves height
	// as a vertical inset (#112).
	origin, avail := 0, output.W
	inset := barZone + pad
	switch edge {
	case "left":
		origin, avail, inset = barZone, max(output.W-barZone, 0), pad
	case "right":
		avail, inset = max(output.W-barZone, 0), pad
	case "top", "bottom":
		inset = barZone + pad
	}
	if inset < 0 {
		inset = 0
	}
	left := func(align string) int {
		switch align {
		case "left":
			return origin + pad
		case "right":
			return origin + avail - size.W - pad
		default:
			return origin + (avail-size.W)/2
		}
	}
	var m Margins
	switch pos {
	case "top-left":
		m = Margins{Top: inset, Left: left("left")}
	case "top-center":
		m = Margins{Top: inset, Left: left("center")}
	case "top-right":
		m = Margins{Top: inset, Left: left("right")}
	case "center-left":
		m = Margins{Top: (output.H - size.H) / 2, Left: left("left")}
	case "center":
		m = Margins{Top: (output.H - size.H) / 2, Left: left("center")}
	case "center-right":
		m = Margins{Top: (output.H - size.H) / 2, Left: left("right")}
	case "bottom-left":
		m = Margins{Bottom: inset, Left: left("left")}
	case "bottom-right":
		m = Margins{Bottom: inset, Left: left("right")}
	default: // bottom-center
		m = Margins{Bottom: inset, Left: left("center")}
	}
	return clampOSD(m, pos, output, size)
}

func clampOSD(m Margins, pos string, output, size ui.Rect) Margins {
	if m.Left < 0 {
		m.Left = 0
	}
	if maxL := output.W - size.W; maxL >= 0 && m.Left > maxL {
		m.Left = maxL
	}
	if strings.HasPrefix(pos, "bottom") {
		if m.Bottom < 0 {
			m.Bottom = 0
		}
		if maxB := output.H - size.H; maxB >= 0 && m.Bottom > maxB {
			m.Bottom = maxB
		}
		return m
	}
	if m.Top < 0 {
		m.Top = 0
	}
	if maxT := output.H - size.H; maxT >= 0 && m.Top > maxT {
		m.Top = maxT
	}
	return m
}
