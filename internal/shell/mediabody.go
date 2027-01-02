package shell

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

const mediaSeekAction = "media:seek:"

// mediaBody is the one Media tree used by the control centre. It reads the
// Registry's retained snapshot and player list; all service writes stay in the
// activation seam below.
func mediaBody(r *Registry, h *PanelHost) *ui.Node {
	m := DefaultTheme().Metrics
	if h != nil {
		if hm := h.metrics(); hm.StandardControl > 0 {
			m = hm
		}
	}
	var state services.MediaState
	var players []services.Player
	if r != nil {
		state, players = mediaBodyStateLocked(r)
	}
	if h != nil {
		track := state.Player + "\x00" + state.Title
		if h.mediaSeekTrack != "" && h.mediaSeekTrack != track {
			h.mediaSeekPending = nil
		}
		h.mediaSeekTrack = track
	}

	if !state.Available {
		return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginL, Children: []*ui.Node{
			mediaNotice(m, "Nothing playing", "Start a player to control it here"),
		}}
	}

	position := state.PositionUS
	if h != nil && h.mediaSeekPending != nil {
		position = *h.mediaSeekPending
	}
	children := []*ui.Node{
		mediaNowPlaying(r, h, state, m),
		h.sayTree(mediaPlayback(state, position, m, mediaSeekWidth(h, state, m))),
	}
	// One player is the one already playing: a list of it is no choice.
	if len(players) > 1 {
		children = append(children, h.sayTree(mediaPlayers(state, players, m)))
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginL, Children: children}
}

func mediaNotice(m theme.Metrics, title, detail string) *ui.Node {
	return monitorCard(m, []*ui.Node{
		{Kind: ui.KindIcon, Icon: "music_note", IconSize: m.IconLarge},
		{Kind: ui.KindText, Text: title, TextRole: theme.RoleTitle},
		{Kind: ui.KindText, Text: detail, TextRole: theme.RoleCaption},
	})
}

func mediaNowPlaying(r *Registry, h *PanelHost, state services.MediaState, m theme.Metrics) *ui.Node {
	var art *ui.Image
	if r != nil && h != nil {
		art = mediaArtImageLocked(r, h.output, state.ArtKey, mediaArtBox)
	}
	background := &ui.Node{
		Kind: ui.KindImage, Width: mediaArtBox, Height: mediaArtBox,
		ImageSize: mediaArtBox, Image: art, Background: true, Shape: ui.ShapeCard,
	}
	foregroundChildren := []*ui.Node{
		{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: ccText(state.Title), TextRole: theme.RoleTitle},
			{Kind: ui.KindText, Text: ccText(state.Artist), TextRole: theme.RoleLabel},
			{Kind: ui.KindText, Text: ccText(state.Album), TextRole: theme.RoleCaption},
			{Kind: ui.KindText, Text: ccText(state.Identity), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle},
		}},
	}
	if art == nil {
		foregroundChildren = append([]*ui.Node{{
			Kind: ui.KindCapsule, Width: mediaArtBox, Height: mediaArtBox,
			Fill: ui.FillContainerHighest, Shape: ui.ShapeMedium,
			Children: []*ui.Node{{Kind: ui.KindIcon, Icon: "music_note", IconSize: m.IconNormal}},
		}}, foregroundChildren...)
	}
	return &ui.Node{
		// The card chrome stays outside the stack; its padding moves into the
		// foreground layer so the background can fill the card edge to edge.
		Kind: ui.KindCapsule, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard,
		Children: []*ui.Node{{Kind: ui.KindStack, Children: []*ui.Node{
			background,
			mediaVeil(),
			{Kind: ui.KindColumn, Padding: m.CardPadding, Children: []*ui.Node{{
				Kind: ui.KindRow, Gap: theme.MarginL, Children: foregroundChildren,
			}}},
		}}},
	}
}

// mediaVeil covers cover art with the card's own colour, so the words over it
// keep the theme's contrast in light and dark. With no art it is the card.
func mediaVeil() *ui.Node {
	return &ui.Node{Kind: ui.KindCapsule, Fill: ui.FillContainerHigh, Shape: ui.ShapeCard, Opacity: 80}
}

func mediaButton(icon, action, name string, enabled bool) *ui.Node {
	n := centreIconButton(icon, action, name)
	if !enabled {
		ccDisable(n)
	}
	return n
}

// mediaTimeRoom is the text both times keep room for, so the bar between them
// does not move as the track plays past an hour.
func mediaTimeRoom(state services.MediaState) string {
	if state.LengthUS >= 3600*1_000_000 {
		return mediaTime(state.LengthUS)
	}
	return "00:00"
}

// mediaSeekWidth is what the card has left between the two times.
func mediaSeekWidth(h *PanelHost, state services.MediaState, m theme.Metrics) int {
	if h == nil {
		return ccSliderW
	}
	timeW, _ := settingsMeasure(h)(mediaTimeRoom(state), ui.TextAttrs{Role: theme.RoleCaption, Tabular: true})
	return max(ccBodyWidth(h)-2*m.CardPadding-2*timeW-2*theme.MarginM, 1)
}

// mediaPlayback is the page's one set of controls: the position between its
// elapsed and total times, and the buttons under it.
func mediaPlayback(state services.MediaState, position int64, m theme.Metrics, width int) *ui.Node {
	var control *ui.Node
	if state.CanSeek && state.LengthUS > 0 {
		control = &ui.Node{
			Kind: ui.KindSlider, Action: mediaSeekAction + strconv.FormatInt(position, 10),
			Name: "Position", Role: "slider", Focusable: true, Width: width,
			Value: float64(position), Min: 0, Max: float64(state.LengthUS), Step: 1_000_000,
		}
	} else {
		value := 0.0
		if state.LengthUS > 0 {
			value = float64(position) / float64(state.LengthUS)
		}
		control = &ui.Node{Kind: ui.KindMeter, Width: width, Value: value, Absent: state.LengthUS <= 0}
	}
	at := func(us int64) *ui.Node {
		return &ui.Node{Kind: ui.KindText, Text: mediaTime(us), MinWidthText: mediaTimeRoom(state), Tabular: true, TextRole: theme.RoleCaption}
	}
	return monitorCard(m, []*ui.Node{
		{Kind: ui.KindRow, Gap: theme.MarginM, CenterY: true, Children: []*ui.Node{at(position), control, at(state.LengthUS)}},
		{Kind: ui.KindRow, Gap: theme.MarginM, Children: mediaTransportButtons(state, true)},
	})
}

func mediaPlayers(state services.MediaState, players []services.Player, m theme.Metrics) *ui.Node {
	return monitorCard(m, append([]*ui.Node{monitorCardTitle("Players", 0)}, mediaPlayerRows(state, players, m)...))
}

func mediaPlayerRows(state services.MediaState, players []services.Player, m theme.Metrics) []*ui.Node {
	rows := make([]*ui.Node, 0, len(players))
	for _, player := range players {
		name := strings.TrimSpace(player.Identity)
		if name == "" {
			name = player.Bus
		}
		selected := player.Active || player.Bus == state.Player
		rowChildren := []*ui.Node{{Kind: ui.KindText, Text: name}}
		if selected {
			rowChildren = append(rowChildren, &ui.Node{Kind: ui.KindIcon, Icon: "check", IconSize: m.IconNormal})
		}
		row := &ui.Node{
			Kind: ui.KindButton, Action: "media:player:" + player.Bus, Name: name,
			Role: "button", Focusable: true, Height: m.StandardControl,
			Shape: ui.ShapeSmall, PinEnd: true, Padding: m.ButtonPadding,
			Children: []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, PinEnd: true,
				Children: rowChildren}},
		}
		if selected {
			row.State |= ui.StateSelected
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		rows = append(rows, &ui.Node{Kind: ui.KindText, Text: "No players found", TextRole: theme.RoleCaption})
	}
	return rows
}

func mediaTime(us int64) string {
	if us <= 0 {
		return "00:00"
	}
	seconds := us / 1_000_000
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

func mediaBodyVisible(h *PanelHost) bool {
	return h != nil && h.id == PanelControlCenter && h.section == "media"
}

// mediaBodyStateLocked keeps the retained snapshot authoritative for the page
// while taking the interpolated position from the service's memory-only cache.
// The relay remains the sole bridge for metadata and player-set changes.
func mediaBodyStateLocked(r *Registry) (services.MediaState, []services.Player) {
	if r == nil {
		return services.MediaState{}, nil
	}
	state, players := r.mediaState, r.mediaPlayers
	if r.media != nil {
		state.PositionUS = r.media.CachedState().PositionUS
	}
	return state, players
}

func mediaPageFramesWantedLocked(r *Registry, h *PanelHost) bool {
	if r == nil || !mediaBodyVisible(h) {
		return false
	}
	return r.mediaState.Status == services.PlaybackPlaying || h.mediaSeekPending != nil
}

// startMediaBodyLocked gives the page its own service lease. The bar has a
// separate lease, so opening the page never changes the bar's ownership.
func (r *Registry) startMediaBodyLocked(h *PanelHost) {
	if r == nil || !mediaBodyVisible(h) || h.mediaLease != nil || r.media == nil {
		return
	}
	lease, err := r.media.Acquire()
	if err != nil {
		h.errLabel = err.Error()
		return
	}
	h.mediaLease = lease
}

func (r *Registry) leaveMediaBodyLocked(h *PanelHost) {
	if h == nil || h.mediaLease == nil {
		return
	}
	lease := h.mediaLease
	h.mediaLease = nil
	// ponytail: releasing a media watch waits for an in-flight bus enumeration;
	// keep that bounded wait off the Wayland owner and let a new lease keep the
	// service alive if the page is entered again before it finishes.
	go lease.Release()
}

func (h *PanelHost) activateMedia(r *Registry, n *ui.Node) bool {
	if h == nil || r == nil || n == nil || h.id != PanelControlCenter || (h.section != "media" && h.section != "home") {
		return false
	}
	run, seekTo, ok := mediaControl(r.media, n)
	if !ok {
		return false
	}
	if seekTo == nil {
		r.scheduleControl(h, run)
		return true
	}
	value := *seekTo
	h.mediaSeekPending = &value
	r.rebuildPanel(h)
	r.startSurfaceFrames(h)
	r.scheduleControl(h, func() error {
		err := run()
		r.mu.Lock()
		if r.panelHosts[h.id] == h && h.mediaSeekPending != nil && *h.mediaSeekPending == value {
			h.mediaSeekPending = nil
		}
		r.mu.Unlock()
		return err
	})
	return true
}
