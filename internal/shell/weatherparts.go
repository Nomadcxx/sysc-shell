package shell

import (
	"slices"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// The pieces the weather panel, the Control Centre page and the Home card are
// composed from. Trees are built under Registry.mu from cached state only.

const (
	weatherBodyKey  = "weather-body"
	weatherHoursKey = "weather-hours"

	weatherHoursAction  = "weather-hours"
	weatherDayAction    = "weather-day:"
	weatherRetryAction  = "weather-retry"
	weatherLocateAction = "weather-locate"

	weatherHourKey = "hour:"
	weatherDays    = 6
)

// weatherKit is one build of a weather surface: the reading, the clock at its
// place, and what is needed to size text before it is laid out.
type weatherKit struct {
	lang       weatherLang
	m          theme.Metrics
	measure    ui.MeasureText
	reading    services.Reading
	place      string
	now        time.Time // on the place's own clocks
	configured bool
	trying     bool
}

func newWeatherKit(r *Registry, h *PanelHost) weatherKit {
	// The first tree is built before the surface is configured, and these
	// surfaces size themselves to real text. Should the font fail to load,
	// configure reports it and the estimate stands in here.
	_ = h.ensureText()
	k := weatherKit{lang: weatherPanelLang(h), m: h.metrics(), measure: h.measureText(), now: r.weatherNow()}
	k.trying = h.weatherTrying
	if r != nil {
		k.reading = r.reading
		k.place = weatherLocation(r.cfg.Weather, r.reading)
		k.configured = r.cfg.Weather.Configured
	}
	k.now = weatherPlaceTime(k.reading, k.now)
	return k
}

func (k weatherKit) heading() string {
	if k.place != "" {
		return k.place
	}
	return k.lang.t("wx.title", "Weather")
}

func (k weatherKit) width(n *ui.Node) int {
	w, _ := k.measure(n.Text, ui.TextAttrsOf(n))
	return w
}

func (k weatherKit) lineHeight(role theme.TextRole) int {
	_, h := k.measure("Ag", ui.TextAttrs{Role: role})
	return h
}

func wxText(text string, role theme.TextRole) *ui.Node {
	return &ui.Node{Kind: ui.KindText, Text: text, TextRole: role, Tabular: true}
}

func wxSubtle(text string, role theme.TextRole) *ui.Node {
	n := wxText(text, role)
	n.Tone = ui.ToneSubtle
	return n
}

func wxSpace(w int) *ui.Node { return &ui.Node{Kind: ui.KindColumn, Width: max(w, 0)} }

func wxDrop(h int) *ui.Node { return &ui.Node{Kind: ui.KindColumn, Height: max(h, 0)} }

// cell is a fixed column of a row, with its content centred in the height.
func wxCell(w int, n *ui.Node) *ui.Node {
	n.CenterY = true
	return &ui.Node{Kind: ui.KindColumn, Width: w, Children: []*ui.Node{n}}
}

// fit is the first role in which every text fits the width, or the last one.
// A wide font or a long figure steps the type down rather than losing a digit.
func (k weatherKit) fit(width int, texts []string, roles ...theme.TextRole) theme.TextRole {
	for _, role := range roles[:len(roles)-1] {
		if !slices.ContainsFunc(texts, func(s string) bool {
			n := wxText(s, role)
			n.Tabular = role != theme.RoleHero
			return k.width(n)+2 > width
		}) {
			return role
		}
	}
	return roles[len(roles)-1]
}

// figure is the large temperature of a hero.
func (k weatherKit) figure(width int) *ui.Node {
	text := weatherTemp(k.reading.Temperature)
	n := wxText(text, k.fit(width, []string{text}, theme.RoleHero, theme.RoleDisplayLarge))
	n.Tabular = false
	return n
}

// trailing is a fixed column whose text ends at its right edge.
func (k weatherKit) trailing(w int, n *ui.Node) *ui.Node {
	// Two spare pixels: a painted run can round up past its measured width.
	if lead := w - k.width(n) - 2; lead > 0 {
		return wxCell(w, &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{wxSpace(lead), n}})
	}
	return wxCell(w, n)
}

// wrap breaks text over as many lines as the width needs. It takes its ink
// from whatever it sits on, which a themed container sets.
func (k weatherKit) wrap(text string, role theme.TextRole, width int) []*ui.Node {
	var out []*ui.Node
	for _, line := range wrapLines(text, max(width, 1), func(s string) int { return k.width(wxText(s, role)) }, 0) {
		out = append(out, wxText(line, role))
	}
	return out
}

// facts joins short facts with a dot, starting a new line rather than
// splitting one.
func (k weatherKit) facts(parts []string, role theme.TextRole, width int) []*ui.Node {
	var out []*ui.Node
	line := ""
	for _, p := range parts {
		next := p
		if line != "" {
			next = line + " · " + p
		}
		if line != "" && k.width(wxText(next, role)) > width {
			out = append(out, wxText(line, role))
			next = p
		}
		line = next
	}
	if line != "" {
		out = append(out, wxText(line, role))
	}
	return out
}

func (k weatherKit) height(nodes []*ui.Node, gap int) int {
	h := gap * max(len(nodes)-1, 0)
	for _, n := range nodes {
		_, lh := k.measure(n.Text, ui.TextAttrsOf(n))
		h += lh
	}
	return h
}

// weatherArtNode is an illustration on its scalloped disc. The disc is a wash
// of the ink it inherits, so it needs no colour of its own.
func weatherArtNode(name string, disc, art int) *ui.Node {
	return &ui.Node{Kind: ui.KindStack, Width: disc, Height: disc, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: render.IconScallop, IconSize: disc},
		{Kind: ui.KindIcon, Icon: name, IconSize: art},
	}}
}

func (k weatherKit) art() string {
	return render.WeatherArt(k.reading.Code, weatherIsDay(k.reading.IsDay))
}

// hero is the tinted card a reading leads with.
func (k weatherKit) hero(w, h int, shape ui.Shape, layers ...*ui.Node) *ui.Node {
	fill, ink := weatherInk(k.reading)
	return &ui.Node{
		Kind: ui.KindCapsule, Width: w, Height: h, Shape: shape,
		Fill: ui.FillRole, FillRole: fill, InkRole: ink,
		Name: k.summary(), Role: "group",
		Children: []*ui.Node{{Kind: ui.KindStack, Children: layers}},
	}
}

// summary is the reading in one spoken line.
func (k weatherKit) summary() string {
	parts := []string{weatherTemp(k.reading.Temperature), k.lang.condition(k.reading.Code)}
	parts = append(parts, k.lang.dayRange(k.reading, k.now)...)
	return strings.Join(parts, ", ")
}

// header is the place and how fresh the reading is. ink inherits the ground's
// ink for both lines; on the plain surface the second is quieter.
func (k weatherKit) header(role theme.TextRole, width int, subtle bool) *ui.Node {
	pin := k.m.Text(18)
	name := wxText(k.heading(), role)
	name.Name, name.Role = name.Text, "heading"
	top := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS, Children: []*ui.Node{name}}
	room := width
	if k.place != "" {
		room -= pin + theme.MarginXS
		top.Children = []*ui.Node{{Kind: ui.KindIcon, Icon: "location_on", IconSize: pin}, name}
	}
	name.MaxWidth = max(room, 1)
	col := &ui.Node{Kind: ui.KindColumn, Width: width, Gap: theme.MarginXXXS, Children: []*ui.Node{top}}
	if fresh := k.lang.freshness(k.reading); fresh != "" && k.reading.Observed {
		line := wxText(fresh, theme.RoleCaption)
		if subtle {
			line.Tone = ui.ToneSubtle
		}
		col.Children = append(col.Children, line)
	}
	return col
}

// hours is the sideways strip, with visible pills in view. Its height is fixed
// so that loading, empty and full strips take the same room.
func (k weatherKit) hoursHeight() int {
	return 2*theme.MarginS + 2*k.lineHeight(theme.RoleCaption) + k.lineHeight(theme.RoleTitle) + k.m.Text(32) + 3*theme.MarginXXS
}

func (k weatherKit) hours(width, visible int) *ui.Node {
	height := k.hoursHeight()
	hours := weatherHours(k.reading, k.now)
	pillW := (width - (visible-1)*theme.MarginXS) / visible
	strip := &ui.Node{
		Kind: ui.KindScroll, Horizontal: true, Key: weatherHoursKey, Action: weatherHoursAction,
		Width: width, Height: height, Gap: theme.MarginXS,
		Focusable: len(hours) > visible, FocusInward: true,
		Name: k.lang.t("wx.hourly_forecast", "Hourly forecast"), Role: "list",
	}
	if len(hours) == 0 {
		return &ui.Node{
			Kind: ui.KindCapsule, Width: width, Height: height, Fill: ui.FillContainerHigh, Shape: ui.ShapeExtraLarge,
			Children: []*ui.Node{{Kind: ui.KindColumn, Children: []*ui.Node{{Kind: ui.KindColumn, CenterY: true, Children: []*ui.Node{
				centred(wxSubtle(k.lang.t("wx.no_hourly_forecast", "No hourly forecast yet"), theme.RoleLabel)),
			}}}}},
		}
	}
	current := k.now.Format("2006-01-02T15") + ":00"
	// One size for the whole strip, set by its widest figure.
	temps := []string{weatherTemp(k.reading.Temperature)}
	for _, hour := range hours {
		temps = append(temps, weatherTemp(hour.Temperature))
	}
	role := k.fit(pillW-2*theme.MarginXXXS, temps, theme.RoleTitle, theme.RoleLabel, theme.RoleCaption)
	for _, hour := range hours {
		strip.Children = append(strip.Children, k.hour(hour, hour.Time == current, pillW, height, role))
	}
	return strip
}

func centred(n *ui.Node) *ui.Node {
	n.CenterX = true
	return n
}

func (k weatherKit) hour(hour services.Hour, current bool, w, h int, role theme.TextRole) *ui.Node {
	at, temp, code, day := weatherHourLabel(hour.Time), hour.Temperature, hour.Code, weatherIsDay(hour.IsDay)
	label := at
	if parsed, err := time.Parse(weatherHourLayout, hour.Time); err == nil && parsed.Hour() == 0 {
		// The first hour of a day is where a long scroll needs its bearings.
		label = dateText(k.lang.t, parsed, "weekday", "Mon")
		at = label + " " + at
	}
	rain := wxText(weatherPercent(hour.PrecipProbability), theme.RoleCaption)
	rain.Tone = ui.ToneAccent
	pill := &ui.Node{
		Kind: ui.KindCapsule, Key: weatherHourKey + hour.Time, Width: w, Height: h, Padding: theme.MarginS, PaddingX: theme.MarginXXXS,
		Fill: ui.FillContainerHigh, Shape: ui.ShapeExtraLarge, Role: "listitem",
	}
	if current {
		// The observation is fresher than the hour's forecast, and a strip that
		// disagreed with the figure above it would look broken.
		label = k.lang.t("wx.now", "Now")
		at, temp, code, day = label, k.reading.Temperature, k.reading.Code, weatherIsDay(k.reading.IsDay)
		pill.Fill, rain.Tone = ui.FillAccent, ui.ToneNormal
	}
	pill.Name = strings.Join([]string{at, k.lang.condition(code), weatherTemp(temp),
		k.lang.t("wx.rain", "Rain") + " " + weatherPercent(hour.PrecipProbability)}, ", ")
	pill.Tooltip = strings.Join([]string{
		k.lang.condition(code),
		k.lang.t("wx.humidity", "Humidity") + " " + weatherPercent(hour.Humidity),
		k.lang.t("wx.wind", "Wind") + " " + k.lang.windSpeed(hour.WindSpeed, k.reading.Unit),
	}, "\n")
	pill.Children = []*ui.Node{{Kind: ui.KindColumn, Gap: theme.MarginXXS, Children: []*ui.Node{
		centred(wxText(label, theme.RoleCaption)),
		{Kind: ui.KindIcon, Icon: render.WeatherArt(code, day), IconSize: k.m.Text(32)},
		centred(wxText(weatherTemp(temp), role)),
		centred(rain),
	}}}
	return pill
}

// days is the coming week as one grouped list, its rows sharing out the height.
// The bars share one scale, so a warm day sits to the right of a cold one.
func (k weatherKit) days(width, height, padX int, shape ui.Shape) *ui.Node {
	const gap = theme.MarginXXS
	days := weatherUpcoming(k.reading, k.now, weatherDays)
	group := &ui.Node{Kind: ui.KindColumn, Width: width, Height: height, Gap: gap}
	if len(days) == 0 {
		return group
	}
	lo, hi := days[0].Low, days[0].High
	for _, d := range days {
		lo, hi = min(lo, d.Low), max(hi, d.High)
	}
	// Columns are shared by every row and grow with their widest text; the bar
	// gives up the room.
	cols := dayColumns{name: k.m.Text(40), rain: k.m.Text(42), temp: k.m.Text(38)}
	for _, d := range days {
		cols.name = max(cols.name, k.width(wxText(k.dayName(d), theme.RoleLabel))+2)
		cols.rain = max(cols.rain, k.width(wxText(weatherPercent(d.PrecipitationProbability), theme.RoleCaption))+2)
		for _, v := range []float64{d.Low, d.High} {
			cols.temp = max(cols.temp, k.width(wxText(weatherTemp(v), theme.RoleLabel))+2)
		}
	}
	rows := height - gap*(weatherDays-1)
	for i, d := range days {
		h := rows / weatherDays
		if i < rows%weatherDays {
			h++
		}
		row := k.day(d, lo, hi, width, h, padX, cols)
		row.Shape = shape
		row.TightCorners = ui.CornersTop | ui.CornersBottom
		if i == 0 {
			row.TightCorners &^= ui.CornersTop
		}
		if i == len(days)-1 {
			row.TightCorners &^= ui.CornersBottom
		}
		group.Children = append(group.Children, row)
	}
	return group
}

// dayColumns are the widths every day row shares.
type dayColumns struct{ name, rain, temp int }

func (k weatherKit) dayName(d services.Day) string {
	parsed, err := time.Parse(weatherDateLayout, d.Date)
	if err != nil {
		return d.Date
	}
	return dateText(k.lang.t, parsed, "weekday", "Mon")
}

func (k weatherKit) day(d services.Day, lo, hi float64, width, height, padX int, cols dayColumns) *ui.Node {
	const gap = 8
	long := d.Date
	if parsed, err := time.Parse(weatherDateLayout, d.Date); err == nil {
		long = dateText(k.lang.t, parsed, "full", "Monday, 2 January")
	}
	low, high := weatherTemp(d.Low), weatherTemp(d.High)
	icon := min(k.m.Text(28), height-2)
	barW := max(width-2*padX-cols.name-icon-cols.rain-2*cols.temp-5*gap, 0)
	rain := wxText(weatherPercent(d.PrecipitationProbability), theme.RoleCaption)
	rain.Tone = ui.ToneAccent
	return &ui.Node{
		Kind: ui.KindCapsule, Key: weatherDayAction + d.Date, Action: weatherDayAction + d.Date,
		Width: width, Height: height, PaddingX: padX, Fill: ui.FillContainerHigh,
		Focusable: true, FocusInward: true, Role: "button",
		Name: strings.Join([]string{long, k.lang.condition(d.Code),
			k.lang.t("wx.low", "Low") + " " + low, k.lang.t("wx.high", "High") + " " + high}, ", "),
		Children: []*ui.Node{{Kind: ui.KindRow, Gap: gap, Children: []*ui.Node{
			wxCell(cols.name, wxText(k.dayName(d), theme.RoleLabel)),
			{Kind: ui.KindIcon, Icon: render.WeatherArt(d.Code, true), IconSize: icon},
			wxCell(cols.rain, rain),
			k.trailing(cols.temp, wxSubtle(low, theme.RoleLabel)),
			weatherRangeBar(d.Low, d.High, lo, hi, barW),
			wxCell(cols.temp, wxText(high, theme.RoleLabel)),
		}}},
	}
}

// weatherRangeBar places a day's range on the week's scale.
func weatherRangeBar(low, high, lo, hi float64, width int) *ui.Node {
	const thick = 6
	from, to := 0, width
	if hi > lo {
		from = int((low - lo) / (hi - lo) * float64(width))
		to = int((high - lo) / (hi - lo) * float64(width))
	}
	// A day of one temperature is still a dot on the scale.
	to = min(max(to, from+thick), width)
	from = max(min(from, to-thick), 0)
	fill := &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{
		{Kind: ui.KindCapsule, Width: to - from, Height: thick, Fill: ui.FillAccent, Shape: ui.ShapeStadium},
	}}
	if from > 0 {
		fill.Children = append([]*ui.Node{wxSpace(from)}, fill.Children...)
	}
	return wxCell(width, &ui.Node{Kind: ui.KindStack, Width: width, Height: thick, Children: []*ui.Node{
		{Kind: ui.KindCapsule, Fill: ui.FillContainerHighest, Shape: ui.ShapeStadium},
		fill,
	}})
}

func (k weatherKit) tilesHeight() int {
	return 2*theme.MarginM + k.lineHeight(theme.RoleCaption) + k.lineHeight(theme.RoleLabel)
}

// tiles is the row of supporting facts.
func (k weatherKit) tiles(width int) *ui.Node {
	sun, at := k.lang.nextSun(k.reading, k.now)
	facts := [][2]string{
		{k.lang.t("wx.wind", "Wind"), k.lang.wind(k.reading)},
		{k.lang.t("wx.humidity", "Humidity"), weatherPercent(k.reading.Humidity)},
		{k.lang.t("wx.uv_index", "UV index"), k.lang.uv(k.reading.UVIndex)},
		{sun, at},
	}
	const gap = theme.MarginS
	height := k.tilesHeight()
	row := &ui.Node{Kind: ui.KindRow, Height: height, Gap: gap}
	// A tile is as wide as its words with an equal share of what is left, so a
	// long one does not lose its end while a short one sits half empty.
	role, widths, used := theme.RoleLabel, make([]int, len(facts)), 0
	room := width - gap*(len(facts)-1)
	for _, role = range []theme.TextRole{theme.RoleLabel, theme.RoleCaption} {
		used = 0
		for i, f := range facts {
			// The spare pixels cover rounding between measured and painted text.
			widths[i] = max(k.width(wxText(f[0], theme.RoleCaption)), k.width(wxText(f[1], role))) + 2*theme.MarginM + 2
			used += widths[i]
		}
		if used <= room {
			break
		}
	}
	for i, f := range facts {
		value := wxText(f[1], role)
		share := (room - used) / (len(facts) - i)
		w := widths[i] + share
		room, used = room-w, used-widths[i]
		row.Children = append(row.Children, &ui.Node{
			Kind: ui.KindCapsule, Width: w, Height: height, Padding: theme.MarginM,
			Fill: ui.FillContainerHigh, Shape: ui.ShapeLarge, Name: f[0] + ", " + f[1], Role: "group",
			Children: []*ui.Node{{Kind: ui.KindColumn, Children: []*ui.Node{wxSubtle(f[0], theme.RoleCaption), value}}},
		})
	}
	return row
}

// action is a labelled pill button.
func (k weatherKit) action(label, action string, primary bool) *ui.Node {
	n := &ui.Node{
		Kind: ui.KindButton, Action: action, Name: label, Role: "button", Focusable: true,
		Height: k.m.Text(40), Padding: theme.MarginXL, Shape: ui.ShapeStadium, Fill: ui.FillContainerHighest,
		Children: []*ui.Node{wxText(label, theme.RoleLabel)},
	}
	if primary {
		n.Fill = ui.FillAccent
	}
	return n
}

func (k weatherKit) retry(primary bool) *ui.Node {
	n := k.action(k.lang.t("wx.try_again", "Try again"), weatherRetryAction, primary)
	if k.trying {
		n.Name = k.lang.t("wx.trying", "Trying again…")
		n.Children[0].Text = n.Name
		n.State |= ui.StateDisabled
	}
	return n
}

// empty is the whole-surface state for a surface with no reading: still
// loading, no place to forecast for, or unable to reach the forecast.
func (k weatherKit) empty(width, height int) *ui.Node {
	disc := min(k.m.Text(148), height/3)
	art, title, text := render.WeatherArt(2, true), k.lang.t("wx.loading", "Getting the forecast…"), ""
	var button *ui.Node
	switch {
	case !k.configured:
		title = k.lang.t("wx.no_place", "Where are you?")
		text = k.lang.t("wx.no_place_hint", "Choose a place to see its forecast.")
		button = k.action(k.lang.t("wx.set_location", "Set location"), weatherLocateAction, true)
	case !k.reading.FailedSince.IsZero():
		art = render.WeatherArt(3, true)
		title = k.lang.t("wx.failed", "Can't reach the forecast")
		text = k.lang.t("wx.failed_hint", "Check your connection. We'll keep trying.")
		button = k.retry(true)
	}
	inner := width - 2*theme.MarginXL
	col := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, CenterY: true, Role: "status", Name: title}
	col.Children = append(col.Children,
		&ui.Node{Kind: ui.KindRow, Height: disc, Children: []*ui.Node{wxSpace((width - disc) / 2), weatherArtNode(art, disc, disc*78/100)}}, wxDrop(theme.MarginS))
	for _, line := range k.wrap(title, theme.RoleHeadline, inner) {
		col.Children = append(col.Children, centred(line))
	}
	for _, line := range k.wrap(text, theme.RoleBody, inner) {
		line.Tone = ui.ToneSubtle
		col.Children = append(col.Children, centred(line))
	}
	if button != nil {
		col.Children = append(col.Children, wxDrop(theme.MarginS), centred(button))
	}
	return &ui.Node{Kind: ui.KindColumn, Width: width, Height: height, Children: []*ui.Node{col}}
}

func (k weatherKit) loading() bool {
	return !k.reading.Observed && k.configured && k.reading.FailedSince.IsZero()
}

// skeletonHero holds the hero's place while the first forecast is fetched.
func (k weatherKit) skeletonHero(w, h int) *ui.Node {
	bar := func(bw, bh int) *ui.Node {
		return &ui.Node{Kind: ui.KindRow, Children: []*ui.Node{
			{Kind: ui.KindCapsule, Width: bw, Height: bh, Fill: ui.FillContainerHighest, Shape: ui.ShapeStadium}}}
	}
	text := k.lang.t("wx.loading", "Getting the forecast…")
	lines := k.wrap(text, theme.RoleLabel, w-2*theme.MarginXL)
	col := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, CenterY: true, Children: []*ui.Node{
		bar(k.m.Text(130), k.m.Text(56)), bar(min(k.m.Text(190), w-2*theme.MarginXL), k.m.Text(18))}}
	col.Children = append(col.Children, lines...)
	return &ui.Node{Kind: ui.KindCapsule, Width: w, Height: h, PaddingX: theme.MarginXL, Fill: ui.FillContainerHigh,
		Shape: ui.ShapeExtraLarge, Name: text, Role: "status",
		Children: []*ui.Node{{Kind: ui.KindColumn, Children: []*ui.Node{col}}}}
}

func (k weatherKit) skeletonHours(width, visible int) *ui.Node {
	h := k.hoursHeight()
	row := &ui.Node{Kind: ui.KindRow, Width: width, Height: h, Gap: theme.MarginXS}
	for range visible {
		row.Children = append(row.Children, &ui.Node{Kind: ui.KindCapsule, Width: (width - (visible-1)*theme.MarginXS) / visible,
			Height: h, Fill: ui.FillContainerHigh, Shape: ui.ShapeExtraLarge})
	}
	return row
}

func (k weatherKit) skeletonBlock(w, h int, shape ui.Shape) *ui.Node {
	return &ui.Node{Kind: ui.KindCapsule, Width: w, Height: h, Fill: ui.FillContainerHigh, Shape: shape}
}
