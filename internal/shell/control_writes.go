package shell

import (
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/services"
)

const (
	// controlWriteGap spaces the writes of one control, so a drag does not
	// start a process for every pixel.
	controlWriteGap = 40 * time.Millisecond
	// controlWriteHold is how long a control shows the value it asked for
	// while the service has yet to poll it back.
	controlWriteHold = 3 * time.Second
)

// controlWrite is one control's write queue: the write under way and at most
// one after it, always the newest. Two writes to a control never overlap, so
// an older value cannot land last. Registry.mu guards it.
type controlWrite struct {
	next    func() error
	host    *PanelHost
	running bool
	done    time.Time

	// value is what the control asked for. It stands in for the polled value
	// until the poll agrees or the hold runs out.
	value     int
	asked     bool
	confirmed bool
}

func (q *controlWrite) recent() bool {
	return q != nil && q.asked && (q.running || time.Since(q.done) < controlWriteHold)
}

// scheduleLatest runs a write off the Wayland owner, after the control's write
// under way and in place of any that waits. It is for writes that set a state,
// where only the last one matters. Registry.mu is held.
func (r *Registry) scheduleLatest(h *PanelHost, key string, run func() error) {
	q := r.controlWrites[key]
	if q == nil {
		if r.controlWrites == nil {
			r.controlWrites = map[string]*controlWrite{}
		}
		q = &controlWrite{}
		r.controlWrites[key] = q
	}
	q.next, q.host = run, h
	if !q.running {
		q.running = true
		go r.runControlWrites(q)
	}
}

// scheduleValue is scheduleLatest for a control that shows a value.
func (r *Registry) scheduleValue(h *PanelHost, key string, value int, run func() error) {
	r.scheduleLatest(h, key, run)
	q := r.controlWrites[key]
	q.value, q.asked, q.confirmed = value, true, false
}

func (r *Registry) runControlWrites(q *controlWrite) {
	var err error
	for {
		r.mu.Lock()
		run := q.next
		q.next = nil
		if run == nil {
			break
		}
		r.mu.Unlock()
		err = run()
		select {
		case <-r.closed:
			return
		case <-time.After(controlWriteGap):
		}
	}
	h := q.host
	q.running, q.host, q.done = false, nil, time.Now()
	if err != nil {
		q.asked = false
	}
	if r.panelHosts[h.id] != h {
		r.mu.Unlock()
		return
	}
	h.errLabel = ""
	if err != nil {
		h.errLabel = err.Error()
	}
	r.rebuildPanel(h)
	output, id := h.output, panelSurfaceID(h.id)
	// The invalidation send can block, so it runs with Registry.mu free.
	r.mu.Unlock()
	r.publishSurface(output, id)
}

// shownValue is the value a control should show for a polled one.
// Registry.mu is held.
func (r *Registry) shownValue(key string, polled int) int {
	q := r.controlWrites[key]
	if !q.recent() || q.confirmed {
		return polled
	}
	if !q.running && polled == q.value {
		q.confirmed = true
	}
	return q.value
}

// forgetValues drops what the panel asked for when something else, such as a
// volume key, changes the same thing. Registry.mu is held.
func (r *Registry) forgetValues(prefixes ...string) {
	for key, q := range r.controlWrites {
		for _, prefix := range prefixes {
			if strings.HasPrefix(key, prefix) {
				q.asked = false
			}
		}
	}
}

// changedHere reports whether a control with one of these prefixes was just
// used, so its panel already shows the change. Registry.mu is held.
func (r *Registry) changedHere(prefixes ...string) bool {
	for key, q := range r.controlWrites {
		for _, prefix := range prefixes {
			if strings.HasPrefix(key, prefix) && q.recent() {
				return true
			}
		}
	}
	return false
}

func (r *Registry) shownAudio() (services.AudioState, bool) {
	st, ok := r.audio.CachedState()
	if !ok {
		return st, false
	}
	muted := 0
	if st.Muted {
		muted = 1
	}
	st.Level = r.shownValue("cc:volume", st.Level)
	st.Muted = r.shownValue("cc:mute", muted) == 1
	return st, true
}

// liveSlider reports whether a slider applies while it is dragged. The others
// write the config file or call a plugin, and apply once on release.
func liveSlider(action string) bool {
	return action == "cc:volume" || strings.HasPrefix(action, "cc:brightness") || strings.HasPrefix(action, "audio-vol:")
}
