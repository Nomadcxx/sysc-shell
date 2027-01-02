package shell

import (
	"strings"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// weatherTree builds PanelWeather: the place, the reading, the hours, the days
// and four facts. Every read here is cached; this runs under Registry.mu and
// on the Wayland owner, where a fetch would stall every bar on the machine.
func weatherTree(r *Registry, h *PanelHost) *ui.Node {
	k := newWeatherKit(r, h)
	size := panelTargetSize(PanelWeather)
	size.W, size.H = k.m.Text(size.W), k.m.Text(size.H)
	if h.place.Panel.W > 0 {
		size.W = h.place.Panel.W
	}
	if h.place.Panel.H > 0 {
		size.H = h.place.Panel.H
	}
	const pad = 14
	width := size.W - 2*pad
	header := weatherPanelHeader(k, width)
	bodyH := max(size.H-2*pad-header.Height-theme.MarginL, 0)

	body := &ui.Node{Kind: ui.KindScroll, Key: weatherBodyKey, Height: bodyH, ScrollbarGap: theme.MarginXXS}
	switch {
	case k.reading.Observed:
		heroH := weatherPanelHeroHeight(k, width)
		daysH := k.m.Text(208)
		// Spare height opens the gaps, and a tight screen closes them before
		// anything has to scroll.
		spare := bodyH - heroH - k.hoursHeight() - daysH - k.tilesHeight()
		body.Gap = min(max(spare/3, theme.MarginS), 24)
		body.Children = []*ui.Node{
			weatherPanelHero(k, width, heroH), k.hours(width, 7), k.days(width, daysH, 12, ui.ShapeLarge), k.tiles(width),
		}
	case k.loading():
		body.Gap = theme.MarginM
		body.Children = []*ui.Node{
			k.skeletonHero(width, k.m.Text(190)), k.skeletonHours(width, 7),
			k.skeletonBlock(width, k.m.Text(208), ui.ShapeLarge), k.skeletonBlock(width, k.tilesHeight(), ui.ShapeLarge),
		}
	default:
		body.Children = []*ui.Node{k.empty(width, bodyH)}
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginL, Padding: pad, Children: []*ui.Node{header, body}}
}

func weatherPanelHeader(k weatherKit, width int) *ui.Node {
	const indent = 6
	size := k.m.Text(44)
	end := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginS}
	room := width - indent - size - theme.MarginM
	if k.reading.Stale() {
		retry := k.retry(false)
		if w, _, err := ui.Measure(retry, k.measure); err == nil {
			room -= w + theme.MarginS
		}
		end.Children = append(end.Children, retry)
	}
	end.Children = append(end.Children, &ui.Node{
		Kind: ui.KindButton, Action: "weather-close", Name: k.lang.t("notify.close", "Close"), Role: "button",
		Focusable: true, Width: size, Height: size, Shape: ui.ShapeCircle, Fill: ui.FillContainerHigh,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: "close", IconSize: k.m.Text(20)}},
	})
	lead := &ui.Node{Kind: ui.KindRow, Width: max(room+indent, 1), Children: []*ui.Node{
		wxSpace(indent), k.header(theme.RoleTitle, max(room, 1), true)}}
	height := max(size, k.lineHeight(theme.RoleTitle)+k.lineHeight(theme.RoleCaption)+theme.MarginXXXS)
	return &ui.Node{Kind: ui.KindRow, Height: height, PinEnd: true, Gap: theme.MarginM, Children: []*ui.Node{lead, end}}
}

const weatherHeroInset = 20

// weatherPanelDisc is the hero's scalloped disc. It gives way before the text.
func weatherPanelDisc(k weatherKit, width int) int { return min(k.m.Text(180), width*42/100) }

func weatherPanelHeroText(k weatherKit, width int) []*ui.Node {
	// The disc is a faint wash that text may run over; the picture on it is not.
	disc := weatherPanelDisc(k, width)
	room := width - weatherHeroInset - 10 - disc + disc*11/100
	lines := []*ui.Node{wxText(weatherTemp(k.reading.Temperature), theme.RoleHero)}
	lines[0].Tabular = false
	lines = append(lines, k.wrap(k.lang.condition(k.reading.Code), theme.RoleHeadline, room)...)
	facts := k.lang.dayRange(k.reading, k.now)
	if k.reading.Apparent != nil {
		facts = append(facts, k.lang.t("wx.feels_like_full", "Feels like")+" "+weatherTemp(*k.reading.Apparent))
	}
	// The facts sit below the picture, so they may reach further under it.
	return append(lines, k.facts(facts, theme.RoleLabel, room+disc*15/100)...)
}

func weatherPanelHeroHeight(k weatherKit, width int) int {
	return max(k.m.Text(190), k.height(weatherPanelHeroText(k, width), 0)+2*theme.MarginM)
}

func weatherPanelHero(k weatherKit, width, height int) *ui.Node {
	disc := weatherPanelDisc(k, width)
	text := weatherPanelHeroText(k, width)
	return k.hero(width, height, ui.ShapeExtraLarge,
		&ui.Node{Kind: ui.KindRow, Children: []*ui.Node{wxSpace(width - disc - 10), weatherArtNode(k.art(), disc, disc*78/100)}},
		&ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{{Kind: ui.KindRow, CenterY: true, Children: []*ui.Node{
			wxSpace(weatherHeroInset), {Kind: ui.KindColumn, Width: width - weatherHeroInset, Children: text}}}}},
	)
}

// weatherAction handles the controls the weather surfaces share, in the panel
// and in the Control Centre.
func (h *PanelHost) weatherAction(r *Registry, action string) bool {
	switch {
	case action == weatherHoursAction:
		// Pressing the strip is the start of a drag, not a command.
		return true
	case action == weatherRetryAction:
		if r.weather != nil {
			r.weather.Refresh()
			h.weatherTrying = true
			r.rebuildPanel(h)
		}
		return true
	case action == weatherLocateAction:
		return r.openSettingsAtLocked(h.output, "Weather")
	case strings.HasPrefix(action, weatherDayAction):
		return h.showWeatherDay(strings.TrimPrefix(action, weatherDayAction))
	}
	return false
}

// showWeatherDay moves the strip to the first hour of a date.
func (h *PanelHost) showWeatherDay(date string) bool {
	strip := keyedScroll(h.root, weatherHoursKey)
	if strip == nil {
		return true
	}
	for _, pill := range strip.Children {
		if strings.HasPrefix(pill.Key, weatherHourKey+date) {
			return h.scrollByOn(strip, pill.Bounds.X-strip.Bounds.X)
		}
	}
	return true
}

// ccWeather is the Control Centre page: the reading, the days beside it and
// the hours across the bottom.
func ccWeather(r *Registry, h *PanelHost) *ui.Node {
	k := newWeatherKit(r, h)
	const gap = 10
	width, height := ccBodyWidth(h), k.m.Text(ccPageH)
	page := &ui.Node{Kind: ui.KindColumn, Height: height, Gap: gap}
	hoursH := k.hoursHeight()
	topH := max(height-hoursH-gap, 0)
	heroW := min(k.m.Text(250), width*42/100)
	daysW := width - heroW - gap
	switch {
	case k.reading.Observed:
		page.Children = []*ui.Node{
			{Kind: ui.KindRow, Height: topH, Gap: gap, Children: []*ui.Node{
				ccWeatherHero(k, heroW, topH), k.days(daysW, topH, 16, ui.ShapeExtraLarge)}},
			k.hours(width, 8),
		}
	case k.loading():
		page.Children = []*ui.Node{
			{Kind: ui.KindRow, Height: topH, Gap: gap, Children: []*ui.Node{
				k.skeletonHero(heroW, topH), k.skeletonBlock(daysW, topH, ui.ShapeExtraLarge)}},
			k.skeletonHours(width, 8),
		}
	default:
		page.Children = []*ui.Node{k.empty(width, height)}
	}
	return page
}

func ccWeatherHero(k weatherKit, width, height int) *ui.Node {
	const inset = 18
	room := width - weatherHeroInset - inset
	text := []*ui.Node{wxText(weatherTemp(k.reading.Temperature), theme.RoleHero)}
	text[0].Tabular = false
	text = append(text, k.wrap(k.lang.condition(k.reading.Code), theme.RoleHeadline, room)...)
	if next := k.lang.outlook(k.reading, k.now); next != "" {
		text = append(text, k.wrap(next, theme.RoleLabel, room)...)
	} else {
		text = append(text, k.facts(k.lang.dayRange(k.reading, k.now), theme.RoleLabel, room)...)
	}
	textH := k.height(text, 0)

	head := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{wxSpace(weatherHeroInset)}}
	headW := room
	if k.reading.Stale() {
		size := k.m.Text(40)
		headW -= size + theme.MarginS
		retry := k.retry(false)
		retry.Padding, retry.Width, retry.Height, retry.Shape = 0, size, size, ui.ShapeCircle
		retry.Children = []*ui.Node{{Kind: ui.KindIcon, Icon: "restart_alt", IconSize: k.m.Text(20)}}
		head.Children = append(head.Children, k.header(theme.RoleTitle, headW, false), wxSpace(theme.MarginS), retry)
	} else {
		head.Children = append(head.Children, k.header(theme.RoleTitle, headW, false))
	}
	headH := k.lineHeight(theme.RoleTitle) + k.lineHeight(theme.RoleCaption) + theme.MarginXXXS
	// The picture takes what the two blocks of text leave, up to its full size.
	// The figure's own line box is taller than its digits, which the disc may
	// reach into.
	top := inset + headH + theme.MarginXS
	disc := min(k.m.Text(148), max(height-inset-textH-top+k.lineHeight(theme.RoleHero)/5, 0))
	head.Height = max(headH, k.m.Text(40))
	return k.hero(width, height, ui.ShapeExtraLarge,
		&ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{wxDrop(top),
			{Kind: ui.KindRow, Height: disc, Children: []*ui.Node{wxSpace(width - disc - 14), weatherArtNode(k.art(), disc, disc*77/100)}}}},
		&ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{wxDrop(height - inset - textH),
			{Kind: ui.KindRow, Height: textH, Children: []*ui.Node{wxSpace(weatherHeroInset), {Kind: ui.KindColumn, Width: room, Children: text}}}}},
		&ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{wxDrop(inset - 4), head}},
	)
}

// ccHomeWeather is the Home card: the clock and date, and the weather beside
// them. Without a reading it is a plain clock that says what is missing.
func ccHomeWeather(r *Registry, h *PanelHost, clock, date string, width int) *ui.Node {
	k := newWeatherKit(r, h)
	const pad = theme.MarginXL
	height := k.m.Text(ccHomeWeatherH)
	time := wxText(clock, theme.RoleDisplayLarge)
	time.Role, time.Name = "heading", clock
	day := wxText(date, theme.RoleCaption)
	// Two spare pixels: painted text can round up past its measured width.
	leadW := max(k.width(time), k.width(day)) + 2
	lead := []*ui.Node{time, day}

	card := &ui.Node{Kind: ui.KindCapsule, Width: width, Height: height, Shape: ui.ShapeLarge, Fill: ui.FillContainerHigh}
	disc := 0
	var right []*ui.Node
	if k.reading.Observed {
		fill, ink := weatherInk(k.reading)
		card.Fill, card.FillRole, card.InkRole = ui.FillRole, fill, ink
		disc = min(k.m.Text(84), height-2*theme.MarginS)
	}
	endPad := theme.MarginM
	if disc == 0 {
		endPad = pad
	}
	gap := theme.MarginL
	rightW := max(width-pad-leadW-gap-disc-theme.MarginS-endPad, 1)
	switch {
	case k.reading.Observed:
		note := k.lang.condition(k.reading.Code)
		if k.reading.Stale() {
			note = k.lang.freshness(k.reading)
		}
		right = append([]*ui.Node{wxText(weatherTemp(k.reading.Temperature), theme.RoleDisplayLarge)},
			k.wrap(note, theme.RoleCaption, rightW)...)
	case !k.configured:
	case k.loading():
		right = k.wrap(k.lang.t("wx.loading", "Getting the forecast…"), theme.RoleCaption, rightW)
	default:
		right = k.wrap(k.lang.t("wx.failed", "Can't reach the forecast"), theme.RoleCaption, rightW)
		for _, n := range right {
			n.Tone = ui.ToneError
		}
	}
	for i, n := range right {
		right[i] = k.trailing(rightW, n)
	}
	block := func(w int, nodes []*ui.Node) *ui.Node {
		return &ui.Node{Kind: ui.KindColumn, Width: w, Children: []*ui.Node{{Kind: ui.KindColumn, CenterY: true, Children: nodes}}}
	}
	row := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{wxSpace(pad), block(leadW, lead), wxSpace(gap), block(rightW, right)}}
	if disc > 0 {
		row.Children = append(row.Children, wxSpace(theme.MarginS), weatherArtNode(k.art(), disc, disc*76/100))
	}
	card.Children = []*ui.Node{row}
	return card
}
