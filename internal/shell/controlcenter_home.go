package shell

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
	v1 "github.com/Nomadcxx/sysc-shell/plugin/v1"
)

// The Home page is one row table that fits its viewport without scrolling
// (B1, 2026-10-08). Every width is derived from the body width and the gap;
// TestControlCentreHomeFitsTheViewportWithoutScrolling holds the sum.
const (
	ccHomeGap      = theme.MarginM
	ccHomeTopH     = 104
	ccHomeToggleH  = 44
	ccHomeSplitH   = 196
	ccHomeWeatherH = 98
	ccHomeSliderH  = 40
	// ccHomeMeterH is the media card's read-only progress line.
	ccHomeMeterH = 4
)

// ccHomeHeight is the page height with the given number of slider rows.
func ccHomeHeight(m theme.Metrics, sliderRows int) int {
	return m.Text(ccHomeTopH) + m.Text(ccHomeToggleH) + m.Text(ccHomeSplitH) + sliderRows*m.Text(ccHomeSliderH) + (2+sliderRows)*ccHomeGap
}

// ccHomeRightW is the right column: whatever the body leaves after the left
// column and the gap, so the column always ends on the body edge.
func ccHomeRightW(m theme.Metrics, body int) int {
	return max(body-ccLeftW(m, body)-ccHomeGap, 0)
}

func ccHome(r *Registry, h *PanelHost) *ui.Node {
	m := h.metrics()
	tr := ccT(h, r)
	body := ccBodyWidth(h)
	identity := ccIdentity{}
	snap := services.Snapshot{}
	now := time.Time{}
	reading := services.Reading{}
	caffeine, dnd := false, false
	var audio services.AudioState
	var brightness services.BrightnessState
	var media services.MediaState
	var displays []services.DisplayInfo
	var wallsStatus string
	audioOK, brightnessOK := false, false
	if r != nil {
		identity = r.controlIdentity
		snap, now, reading = r.sample, r.now, r.reading
		caffeine = r.inhibitWanted
		wallsStatus = wallsServiceStatus(r.wallsSnapshot, tr)
		if r.notify != nil {
			_, dnd = r.notify.dndState(now)
		}
		if r.audio != nil {
			audio, audioOK = r.shownAudio()
		}
		if r.brightness != nil {
			brightness, brightnessOK = r.brightness.CachedState()
			brightness.Level = r.shownValue("cc:brightness", brightness.Level)
			displays = r.brightness.CachedDisplays()
			for i := range displays {
				displays[i].Level = r.shownValue("cc:brightness:"+displays[i].ID, displays[i].Level)
			}
		}
		media = r.mediaState
	}

	half := (body - ccHomeGap) / 2
	top := &ui.Node{Kind: ui.KindRow, Height: m.Text(ccHomeTopH), Gap: ccHomeGap, Children: []*ui.Node{
		ccHomeIdentity(r, h, identity, half),
		ccHomeMediaCard(r, h, media, body-half-ccHomeGap),
	}}
	toggles := ccHomeToggles(r, h, body, caffeine, wallsStatus, tr)
	split := &ui.Node{Kind: ui.KindRow, Height: m.Text(ccHomeSplitH), Gap: ccHomeGap, Children: []*ui.Node{
		{Kind: ui.KindColumn, Width: ccLeftW(m, body), Height: m.Text(ccHomeSplitH), Gap: ccHomeGap, Children: []*ui.Node{
			ccHomeWeather(r, m, now, reading, tr),
			ccHomeSystem(m, snap, ccLeftW(m, body), tr),
		}},
		ccHomeTiles(m, h, snap, audio, audioOK, dnd, ccHomeRightW(m, body), tr),
	}}
	sliders := ccHomeSliders(m, audio, audioOK, brightness, brightnessOK, displays, body, tr)
	children := append([]*ui.Node{top, toggles, split}, sliders...)
	return &ui.Node{Kind: ui.KindColumn, Height: ccHomeHeight(m, len(sliders)), Gap: ccHomeGap, Children: children}
}

func ccHomeIdentity(r *Registry, h *PanelHost, identity ccIdentity, width int) *ui.Node {
	m := h.metrics()
	tr := ccT(h, r)
	rows := []*ui.Node{
		{Kind: ui.KindText, Text: ccText(identity.Name), TextRole: theme.RoleTitle},
		{Kind: ui.KindText, Text: ccText(identity.Account), TextRole: theme.RoleCaption},
		{Kind: ui.KindText, Text: cardT(tr, "cc.uptime", "Uptime") + " " + uptimeText(identity.Uptime, tr), TextRole: theme.RoleCaption},
	}
	if h != nil && h.errLabel != "" {
		// The card has a fixed height, so a failure takes the lines under the
		// name and wraps there; on one line its cause was cut off.
		note := h.wrappedText(h.errLabel, theme.RoleCaption, ui.ToneError, max(width-2*m.CardPadding-ccAvatarSize-theme.MarginL, 1), 3)
		note.Role, note.Name = "status", h.errLabel
		rows = []*ui.Node{rows[0], note}
	}
	card := monitorCard(m, []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginL, CenterY: true, Children: []*ui.Node{
		ccAvatar(r, h, identity),
		{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: rows},
	}}})
	card.Width, card.Height = width, m.Text(ccHomeTopH)
	return card
}

// ccHomeMediaCard is Now playing with real transport: art behind a scrim,
// title, artist and source, previous/play/next and a read-only progress line.
// Seeking lives on the Media page and in the bar strip. With no player it is
// an empty state of the same size, so the row never shifts.
func ccHomeMediaCard(r *Registry, h *PanelHost, media services.MediaState, width int) *ui.Node {
	m := h.metrics()
	tr := ccT(h, r)
	card := &ui.Node{Kind: ui.KindCapsule, Width: width, Height: m.Text(ccHomeTopH),
		Fill: ui.FillContainerHigh, Shape: ui.ShapeCard, Name: cardT(tr, "cc.now_playing", "Now playing"), Role: "group"}
	if !media.Available {
		card.Padding = m.CardPadding
		card.Children = []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginL, CenterY: true, Children: []*ui.Node{
			{Kind: ui.KindIcon, Icon: "music_note", IconSize: m.IconLarge},
			{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
				{Kind: ui.KindText, Text: cardT(tr, "cc.nothing_playing", "Nothing playing"), TextRole: theme.RoleLabel},
				{Kind: ui.KindText, Text: h.say("Start a player to control it here"), TextRole: theme.RoleCaption},
			}},
		}}}
		return card
	}
	card.Action = "section:media"
	progress := 0.0
	if media.LengthUS > 0 {
		progress = float64(media.PositionUS) / float64(media.LengthUS)
	}
	textW := width - 2*m.CardPadding // titles ellipsise inside the card
	buttons := mediaTransportButtons(media, false)
	buttonW := centreIconSize + 2*centreIconPad
	// The progress line takes what the buttons and their gaps leave.
	meterW := max(textW-len(buttons)*(buttonW+theme.MarginS), 0)
	transport := append(buttons, &ui.Node{Kind: ui.KindMeter, Value: progress, Width: meterW,
		Height: ccHomeMeterH, Absent: media.LengthUS <= 0, Name: "Position"})
	// Title, artist and source on one caption line, then transport: the most
	// that fits 104px at 150% font scale, so the column carries no gap.
	var byline []string
	for _, part := range []string{media.Artist, media.Identity} {
		if strings.TrimSpace(part) != "" {
			byline = append(byline, part)
		}
	}
	foreground := &ui.Node{Kind: ui.KindColumn, Padding: m.CardPadding, Children: []*ui.Node{
		{Kind: ui.KindText, Text: ccText(media.Title), TextRole: theme.RoleLabel, MaxWidth: textW},
		{Kind: ui.KindText, Text: ccText(strings.Join(byline, " · ")), TextRole: theme.RoleCaption, Tone: ui.ToneSubtle, MaxWidth: textW},
		{Kind: ui.KindRow, Gap: theme.MarginS, CenterY: true, Children: transport},
	}}
	layers := []*ui.Node{}
	if r != nil && h != nil {
		if art := mediaArtImageLocked(r, h.output, media.ArtKey, m.Text(ccHomeTopH)); art != nil {
			layers = append(layers,
				&ui.Node{Kind: ui.KindImage, Image: art, ImageSize: m.Text(ccHomeTopH), Background: true, Shape: ui.ShapeCard},
				mediaVeil())
		}
	}
	card.Children = []*ui.Node{{Kind: ui.KindStack, Children: append(layers, foreground)}}
	return card
}

func ccHomeToggles(r *Registry, h *PanelHost, body int, caffeine bool, wallsStatus string, tr translateFunc) *ui.Node {
	supported := false
	nightState := services.NightLightState{}
	if r != nil && r.nightLight != nil {
		nightState = r.nightLight.State()
		supported = nightState.Supported
	}
	count := 4
	if supported {
		count++
	}
	var pluginActions []pluginQuickAction
	if r != nil && r.plugins != nil {
		pluginActions = r.plugins.quickActions(r.cfg.Plugins.Enabled)
		count += len(pluginActions)
	}
	w := (body - (count-1)*ccHomeGap) / count
	caffeineButton := caffeinePresetControl(r, h, w, tr)
	saverLabel := cardT(tr, "cc.screensaver", "Screensaver")
	screensaver := ccHomePill(h.metrics(), w, "schedule", saverLabel, "settings-section:Screensaver", false)
	screensaver.Tooltip = saverLabel + ": " + ccText(wallsStatus)
	if caffeine && r != nil && r.wallsSnapshot.Running() {
		screensaver.Tooltip += ". " + cardT(tr, "cc.screensaver.caffeine", "Caffeine does not pause the screensaver.")
	}
	children := []*ui.Node{
		caffeineButton,
		ccHomePill(h.metrics(), w, "wallpaper", cardT(tr, "cc.wallpaper", "Wallpaper"), "cc:wallpaper", false),
		ccHomePill(h.metrics(), w, "terminal", cardT(tr, "cc.terminal_art", "Terminal Art"), "cc:terminal-art", false),
		screensaver,
	}
	if supported {
		night := ccHomePill(h.metrics(), w, "bedtime", cardT(tr, "cc.night", "Night"), "cc:nightlight", nightState.Active)
		night.Tooltip = nightLightTooltip(nightState, tr)
		children = append(children, night)
	}
	for _, action := range pluginActions {
		children = append(children, ccPluginQuickAction(h, w, action))
	}
	return &ui.Node{Kind: ui.KindRow, Height: h.metrics().Text(ccHomeToggleH), Gap: ccHomeGap, Children: children}
}

func ccPluginQuickAction(h *PanelHost, width int, action pluginQuickAction) *ui.Node {
	tr := hostT(h)
	checking := cardT(tr, "cc.service.checking", "Checking")
	unavailable := cardT(tr, "cc.service.unavailable", "Unavailable")
	label, tooltip, tone := checking, cardT(tr, "cc.service.waiting", "Waiting for the plugin to report service status."), ui.ToneSubtle
	selected, disabled, named := false, false, false
	switch {
	case !action.running:
		label, tone, disabled = unavailable, ui.ToneError, true
		tooltip = cmp.Or(action.status.Message, cardT(tr, "cc.service.not_running", "The plugin is not running."))
	case action.status.Busy:
		label, tone, disabled = cardT(tr, "cc.service.working", "Working"), ui.ToneAccent, true
		tooltip = cardT(tr, "cc.service.changing", "The service is changing state.")
	case !action.hasStatus || action.status.State == v1.ServiceStateUnknown:
		disabled = true
	case action.status.State == v1.ServiceStateActive:
		label, selected, named, tone = cardT(tr, "cc.on", "On"), true, true, ui.ToneNormal
		tooltip = cardT(tr, "cc.service.toggle_off", "Activate to turn it off.")
	case action.status.State == v1.ServiceStateInactive:
		label, named = cardT(tr, "cc.off", "Off"), true
		tooltip = cardT(tr, "cc.service.toggle_on", "Activate to turn it on.")
	case action.status.State == v1.ServiceStateUnavailable:
		label, tone, disabled = unavailable, ui.ToneError, true
		tooltip = cmp.Or(action.status.Message, cardT(tr, "cc.service.service_unavailable", "The service is unavailable."))
	case action.status.State == v1.ServiceStateError:
		label, tone, disabled = cardT(tr, "cc.service.error", "Error"), ui.ToneError, true
		tooltip = strings.TrimSpace(action.status.Message + " " + cardT(tr, "cc.service.error_hint", "Open details and refresh status before changing state."))
	default:
		disabled = true
	}
	if message := action.status.Message; message != "" && !strings.Contains(tooltip, message) {
		tooltip += " " + message
	}
	tooltip = action.label + ": " + tooltip
	displayLabel := label
	if named {
		displayLabel = action.label + " " + label
	}
	actionID := "cc:plugin-service:" + action.pluginID + ":" + action.serviceID + ":" + action.action
	n := ccHomePill(h.metrics(), width, action.icon, displayLabel, actionID, selected)
	if named {
		// In a crowded row the state would be the part cut off, so the pill
		// keeps the name alone, as Night does: its fill and tooltip say which.
		natural := *n
		natural.Width = 0
		if w, _, err := ui.Measure(&natural, h.measureText()); err == nil && w > width {
			n = ccHomePill(h.metrics(), width, action.icon, action.label, actionID, selected)
		}
	}
	n.Name = action.label + ": " + label
	n.Tooltip = tooltip
	if tone == ui.ToneError {
		n.Fill = ui.FillErrorContainer
		tone = ui.ToneNormal
	}
	if len(n.Children) > 1 {
		n.Children[1].Tone = tone
	}
	if disabled {
		ccDisable(n)
	}
	return n
}

func caffeinePresetControl(r *Registry, h *PanelHost, width int, tr translateFunc) *ui.Node {
	options, values := caffeinePresetOptions(tr)
	active, duration := false, time.Duration(0)
	if r != nil {
		active, duration = r.inhibitWanted, r.inhibitDuration
	}
	index := 0
	for i, value := range values {
		preset, ok := caffeinePresetFor(value)
		if ok && preset.active == active && preset.duration == duration {
			index = i
			break
		}
	}
	var m *Menu
	if h != nil {
		if h.menus == nil {
			h.menus = map[string]*Menu{}
		}
		m = h.menus[caffeineMenuAction]
	}
	if m == nil || !m.Opened() {
		m = newMenu(options, values, index, false)
		if h != nil {
			h.menus[caffeineMenuAction] = m
		}
	} else {
		m.reseed(options, values, index)
	}
	n := m.Node()
	n.Action = caffeineMenuAction
	n.Name = cardT(tr, "cc.caffeine", "Caffeine")
	status := options[index]
	if active && !r.inhibitUntil.IsZero() {
		now := r.now
		if now.IsZero() {
			now = time.Now()
		}
		status = fmt.Sprintf("%dm", caffeineRemainingMinutes(r.inhibitUntil, now))
	}
	n.Text = n.Name + " " + status
	n.TextRole, n.Tooltip = theme.RoleCaption, n.Text
	n.Width, n.Height, n.Shape = width, h.metrics().Text(ccHomeToggleH), ui.ShapeStadium
	if active {
		n.State |= ui.StateSelected
		n.Fill = ui.FillAccent
	}
	n.Padding = theme.MarginS
	var holding []string
	if r != nil {
		for _, inh := range r.externalInhibitors {
			if name := ccText(inh.App); name != ccDash {
				holding = append(holding, name)
			}
		}
	}
	if len(holding) > 0 {
		n.Tooltip = "Idle held: " + strings.Join(holding, ", ")
	}
	return n
}

func ccHomePill(m theme.Metrics, width int, icon, label, action string, selected bool) *ui.Node {
	n := ccQuickAccessButton(width, icon, label, action, selected)
	n.Height = m.Text(ccHomeToggleH)
	// Five or more share the row, so the label is small and the tooltip
	// repeats it in full for when it is still cut off.
	n.Tooltip = label
	for _, c := range n.Children {
		if c.Kind == ui.KindText {
			c.TextRole = theme.RoleCaption
		}
	}
	return n
}

func ccHomeWeather(r *Registry, m theme.Metrics, now time.Time, reading services.Reading, tr translateFunc) *ui.Node {
	summary, tone := ccWeatherSummary(reading, tr)
	// In a row, so the plate is as wide as its text and not the card.
	card := monitorCard(m, []*ui.Node{{Kind: ui.KindRow, Children: []*ui.Node{
		weatherPlate(&ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
			monitorCardTitle(ccClock(now), 0),
			{Kind: ui.KindText, Text: ccDate(now, tr), TextRole: theme.RoleCaption},
			{Kind: ui.KindText, Text: summary, Tone: tone},
		}}),
	}}})
	card.Height = m.Text(ccHomeWeatherH)
	// The clock and date own the leading edge, so the scene sits against the
	// trailing one and the scrim fades from the text side.
	return weatherCardWithEffect(card, reading, weatherHomeEffectKey, 1, r.weatherNow())
}

func ccHomeSystem(m theme.Metrics, snap services.Snapshot, width int, tr translateFunc) *ui.Node {
	gpuSelector, gpuOK := selectGPU(snap)
	slotWidth := (width - 2*m.CardPadding - 3*theme.MarginM) / 4
	row := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginM, CenterY: true, Children: []*ui.Node{
		ccResourceGroup(snap, "cpu", cardT(tr, "cc.cpu", "CPU"), services.Selector{Source: services.SourceCPU}, true, slotWidth, tr),
		ccResourceGroup(snap, "memory", cardT(tr, "cc.memory", "Memory"), services.Selector{Source: services.SourceMemory}, true, slotWidth, tr),
		ccResourceGroup(snap, "temperature", cardT(tr, "cc.temp", "Temp"), services.Selector{Source: services.SourceCPU, Subject: "temperature"}, true, slotWidth, tr),
		ccResourceGroup(snap, "gpu", cardT(tr, "cc.gpu", "GPU"), gpuSelector, gpuOK, slotWidth, tr),
	}}
	card := monitorCard(m, []*ui.Node{row})
	card.Name, card.Role = cardT(tr, "cluster.System", "System"), "group"
	card.Height = m.Text(ccHomeSplitH) - m.Text(ccHomeWeatherH) - ccHomeGap
	return card
}

func ccHomeTiles(m theme.Metrics, h *PanelHost, snap services.Snapshot, audio services.AudioState, audioOK, dnd bool, width int, tr translateFunc) *ui.Node {
	tileW := (width - ccHomeGap) / 2
	tileH := (m.Text(ccHomeSplitH) - ccHomeGap) / 2
	battery := ccDash
	if b := snap.Battery; b != nil && b.Present && b.ChargeValid {
		battery = fmt.Sprintf("%.0f%%", b.Charge*100)
	}
	profile := ccDash
	if h != nil && h.profileActive != "" {
		profile = cardT(tr, "session.profile."+h.profileActive, powerProfileLabel(h.profileActive))
	}
	// The tile says what the sound is doing now; its name says what pressing
	// it does.
	soundIcon, soundLabel, soundAction := "volume_up", cardT(tr, "cc.sound", "Sound"), cardT(tr, "cc.mute", "Mute")
	if audio.Muted {
		soundIcon, soundLabel, soundAction = "volume_off", cardT(tr, "cc.muted", "Muted"), cardT(tr, "cc.unmute", "Unmute")
	}
	mute := ccQuickTile(m, tileW, soundIcon, soundLabel, ccPercent(audio.Level, audioOK), "cc:mute", audio.Muted)
	mute.Name, mute.Tooltip = soundAction, soundAction
	if !audioOK {
		ccDisable(mute)
	}
	dndTile := ccQuickTile(m, tileW, "do_not_disturb_on", cardT(tr, "cc.dnd", "DND"), ccOnOff(dnd, tr), "cc:dnd", dnd)
	dndTile.Name = cardT(tr, "notify.dnd", "Do not disturb")
	nextProfile := hProfileNext(h)
	profileTile := ccQuickTile(m, tileW, "balance", cardT(tr, "cc.profile", "Profile"), profile, "cc:profile:"+nextProfile, false)
	profileTile.Name = cardT(tr, "session.power_profile", "Power profile")
	if nextProfile == "" {
		profileTile = ccQuickTile(m, tileW, "balance", cardT(tr, "cc.profile", "Profile"), h.say("Unavailable"), "", false)
		profileTile.Name = cardT(tr, "session.power_profile", "Power profile")
		profileTile.Tooltip = h.say("Install power-profiles-daemon to choose a profile")
		ccDisable(profileTile)
	}
	// Battery is a readout in the same filled tile as its neighbours: one
	// tile style for every state on the page.
	batteryTile := ccQuickTile(m, tileW, "battery_full", cardT(tr, "session.battery", "Battery"), battery, "", false)
	batteryTile.Role, batteryTile.Focusable = "group", false
	for _, t := range []*ui.Node{mute, dndTile, profileTile, batteryTile} {
		t.Height = tileH
	}
	return &ui.Node{Kind: ui.KindColumn, Width: width, Height: m.Text(ccHomeSplitH), Gap: ccHomeGap, Children: []*ui.Node{
		{Kind: ui.KindRow, Height: tileH, Gap: ccHomeGap, Children: []*ui.Node{mute, dndTile}},
		{Kind: ui.KindRow, Height: tileH, Gap: ccHomeGap, Children: []*ui.Node{profileTile, batteryTile}},
	}}
}

// ccHomeSliders is the volume row and the brightness rows.
func ccHomeSliders(m theme.Metrics, audio services.AudioState, audioOK bool, brightness services.BrightnessState, brightnessOK bool, displays []services.DisplayInfo, body int, tr translateFunc) []*ui.Node {
	volume := ccHomeSlider(m, "volume_up", cardT(tr, "cc.volume", "Volume"), "cc:volume", audio.Level, audioOK, body)
	return append([]*ui.Node{volume}, ccBrightnessRows(m, brightness, brightnessOK, displays, body, tr)...)
}

// ccBrightnessRows is one row for one display, two half-width sliders in one
// row for two, and a row per display beyond that. Three or more displays are
// the one case where Home scrolls.
func ccBrightnessRows(m theme.Metrics, single services.BrightnessState, singleOK bool, displays []services.DisplayInfo, body int, tr translateFunc) []*ui.Node {
	label := cardT(tr, "cc.brightness", "Brightness")
	switch {
	case len(displays) <= 1:
		row := ccHomeSlider(m, "brightness_high", label, "cc:brightness", single.Level, singleOK, body)
		if !singleOK {
			// Most desktop screens have no brightness the shell can set.
			cells := row.Children[0]
			cells.Children = append(cells.Children[:2:2], &ui.Node{
				Kind: ui.KindText, Text: phrase(tr, "No adjustable display found"), Tone: ui.ToneSubtle})
		}
		return []*ui.Node{row}
	case len(displays) == 2:
		half := (body - ccHomeGap) / 2
		row := &ui.Node{Kind: ui.KindRow, Height: m.Text(ccHomeSliderH), Gap: ccHomeGap}
		for _, d := range displays {
			row.Children = append(row.Children,
				ccHomeSlider(m, "brightness_high", d.Label, "cc:brightness:"+d.ID, d.Level, d.OK, half))
		}
		return []*ui.Node{row}
	default:
		rows := make([]*ui.Node, 0, len(displays))
		for _, d := range displays {
			rows = append(rows, ccHomeSlider(m, "brightness_high", label+" "+d.Label, "cc:brightness:"+d.ID, d.Level, d.OK, body))
		}
		return rows
	}
}

// ccHomeSliderLabelW is the slider label column at the normal text size.
const ccHomeSliderLabelW = 96

// ccHomeSlider is ccSlider at the Home row height, with the control sized to
// what its row leaves: icon, label column, value and three gaps.
func ccHomeSlider(m theme.Metrics, icon, label, action string, value int, ok bool, width int) *ui.Node {
	n := ccSlider(m, icon, label, action, value, ok)
	n.Height, n.Width = m.Text(ccHomeSliderH), width
	row := n.Children[0]
	labelW := m.Text(ccHomeSliderLabelW)
	row.Children[1].Width, row.Children[1].MaxWidth = labelW, labelW
	row.Children[2].Width = max(width-2*m.CardPadding-m.IconNormal-labelW-m.Text(ccValueW)-3*theme.MarginM, 48)
	return n
}
