package shell

import (
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/platform/wayland"
)

// A closing panel leaves the registry at once, so it takes no more input and
// anything may open in its place. Only its surface stays, painting the fade
// its opening mirrors, and closes when the fade settles.

// panelExitTick is the fade's frame pace and panelExitLimit its longest life,
// so a surface can never outlast a clock that stopped.
const (
	panelExitTick  = 16 * time.Millisecond
	panelExitLimit = 500 * time.Millisecond
)

// panelBlurFloor is the opacity below which a panel has no blur behind it. The
// compositor blurs at full strength or not at all, so blurring an almost
// invisible panel shows a hard-edged frosted slab.
const panelBlurFloor = 0.35

type panelExitKey struct {
	output  uint32
	surface string
}

// panelFadesOut reports whether a panel's close is worth a fade. The power
// menu and the session panel give way to a lock, a blank or a log out, and a
// plugin panel may be closing to capture what is under it.
func (h *PanelHost) panelFadesOut() bool {
	switch h.id {
	case PanelPower, PanelSession, PanelPlugin, PanelFiles:
		return false
	}
	if h.anim == nil || h.anim.reduced || h.logicalW <= 0 || h.logicalH <= 0 {
		return false
	}
	return h.anim.Value(panelSurfaceID(h.id), animVisible) > 0
}

// closePanelSurfaceLocked closes a panel's surface, after its fade when it has
// one. Caller holds r.mu and has already removed the host.
func (r *Registry) closePanelSurfaceLocked(h *PanelHost) {
	id := panelSurfaceID(h.id)
	key := panelExitKey{h.output, id}
	delete(r.panelExits, key)
	if !h.panelFadesOut() {
		r.sendAux(wayland.AuxRequest{Output: h.output, ID: id})
		return
	}
	h.anim.TargetCurve(id, animVisible, 0, 0, h.anim.motion.Short, smoothStep)
	h.exiting = true
	if r.panelExits == nil {
		r.panelExits = make(map[panelExitKey]*PanelHost)
	}
	r.panelExits[key] = h
	none := keyboardNone
	r.sendAux(wayland.AuxRequest{Output: h.output, ID: id, Update: &wayland.AuxUpdate{Keyboard: &none, SetInputRegion: true}})
	go r.runPanelExit(h, key)
}

func (r *Registry) runPanelExit(h *PanelHost, key panelExitKey) {
	tick := time.NewTicker(panelExitTick)
	defer tick.Stop()
	deadline := time.Now().Add(panelExitLimit)
	for {
		select {
		case <-r.closed:
			return
		case <-tick.C:
		}
		r.mu.Lock()
		if r.panelExits[key] != h {
			// The panel reopened, or something needed the screen clear.
			r.mu.Unlock()
			return
		}
		if h.anim.valueSettled(key.surface, animVisible) || time.Now().After(deadline) {
			r.finishPanelExitLocked(key)
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		r.publishSurface(key.output, key.surface)
	}
}

func (r *Registry) finishPanelExitLocked(key panelExitKey) {
	delete(r.panelExits, key)
	r.sendAux(wayland.AuxRequest{Output: key.output, ID: key.surface})
}

// finishPanelExitsLocked closes every fading surface now, for a caller about to
// capture the screen.
func (r *Registry) finishPanelExitsLocked() {
	for key := range r.panelExits {
		r.finishPanelExitLocked(key)
	}
}
