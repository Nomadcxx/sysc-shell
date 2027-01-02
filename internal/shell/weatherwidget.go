package shell

import (
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// panelWeatherAction is the bar click that toggles the weather panel.
const panelWeatherAction = "panel:weather"

// weatherText renders the temperature text and the tone it should paint in.
//
// The three states are deliberately distinct. Nothing fetched yet renders the
// placeholder in the normal tone, because nothing has gone wrong. A fetch that
// has never succeeded renders an error. A reading whose fetch later began
// failing keeps its value and its normal tone, and shows its age: an aged
// temperature is information, a blank widget is not.
func weatherText(lang weatherLang, item config.Item, reading services.Reading) (string, ui.Tone) {
	if !reading.Observed {
		if reading.FailedSince.IsZero() {
			return noWorkspace, ui.ToneNormal
		}
		return lang.t("cc.weather_unavailable", "weather unavailable"), ui.ToneError
	}
	text := weatherTemp(reading.Temperature)
	if item.ShowCondition {
		text += " " + lang.condition(reading.Code)
	}
	if reading.Stale() {
		text += " (" + humaniseAge(time.Since(reading.FetchedAt)) + ")"
	}
	return text, ui.ToneNormal
}

func unitSuffix(u services.Unit) string {
	if u == services.UnitFahrenheit {
		return "°F"
	}
	return "°C"
}

// buildWeatherWidget renders the weather item: the condition's illustration
// beside the temperature, the weather panel as its action, and a structured
// tooltip that carries the reading's facts rather than the item's name.
func buildWeatherWidget(item config.Item, m theme.Metrics) textWidget {
	icon := &ui.Node{Kind: ui.KindIcon, Icon: "cloud"}
	text := &ui.Node{Kind: ui.KindText, Tabular: true, MaxWidth: item.MaxWidth}
	row := &ui.Node{
		Kind: ui.KindRow, Gap: theme.MarginS,
		Action: panelWeatherAction, Name: "Weather", Role: "button",
		Children: []*ui.Node{icon, text},
	}
	tip := new(*ui.Node)
	w := textWidget{node: row, tip: tip}
	var prev weatherRenderKey
	w.refresh = func(v barView) bool {
		now := v.Now
		if now.IsZero() {
			now = time.Now()
		}
		return refreshWeatherWidget(row, tip, item, v.Weather, weatherLang(v.Locale), now, &prev)
	}
	return w
}

// weatherRenderKey says when the widget must be rebuilt: another reading,
// which its fetch time and failure time identify, another language, or a new
// hour, which moves the outlook. The remaining fields are the reading's own,
// for a source that stamps no time.
type weatherRenderKey struct {
	observed    bool
	code        int
	isDay       bool
	temperature float64
	unit        services.Unit
	fetchedAt   time.Time
	failedSince time.Time
	lang        weatherLang
	hour        int64
}

func refreshWeatherWidget(row *ui.Node, tip **ui.Node, item config.Item, reading services.Reading, lang weatherLang, now time.Time, prev *weatherRenderKey) bool {
	key := weatherRenderKey{
		observed: reading.Observed, code: reading.Code, isDay: weatherIsDay(reading.IsDay),
		temperature: reading.Temperature, unit: reading.Unit,
		fetchedAt: reading.FetchedAt, failedSince: reading.FailedSince,
		lang: lang, hour: now.Unix() / 3600,
	}
	if *prev == key {
		return false
	}
	*prev = key

	icon, text := row.Children[0], row.Children[1]
	icon.Icon = "cloud"
	if reading.Observed {
		icon.Icon = render.WeatherArt(reading.Code, key.isDay)
	}
	text.Text, text.Tone = weatherText(lang, item, reading)
	row.Name = lang.t("wx.title", "Weather")
	*tip = weatherTooltipTree(reading, lang, now)
	return true
}

// weatherTooltipTree is the hover surface for the bar item: the condition and
// the outlook, then the facts, then how old the reading is. A placeholder
// carries no facts and builds no tree; a failed fetch names the failure.
func weatherTooltipTree(reading services.Reading, lang weatherLang, now time.Time) *ui.Node {
	if !reading.Observed {
		if reading.FailedSince.IsZero() {
			return nil
		}
		return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: []*ui.Node{
			{Kind: ui.KindText, Text: lang.t("wx.failed", "Can't reach the forecast"), Tone: ui.ToneError},
		}}
	}
	place := weatherPlaceTime(reading, now)
	head := &ui.Node{Kind: ui.KindColumn, Children: []*ui.Node{wxText(lang.condition(reading.Code), theme.RoleTitle)}}
	if today := lang.dayRange(reading, place); len(today) > 0 {
		head.Children = append(head.Children, wxSubtle(strings.Join(today, " · "), theme.RoleCaption))
	}
	lines := []*ui.Node{{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
		{Kind: ui.KindIcon, Icon: render.WeatherArt(reading.Code, weatherIsDay(reading.IsDay)), IconSize: 40}, // token-exempt: a picture, sized to the two lines beside it
		head,
	}}}
	if next := lang.outlook(reading, place); next != "" {
		line := wxText(next, theme.RoleLabel)
		line.Tone = ui.ToneAccent
		lines = append(lines, line)
	}
	fact := func(label, value string) {
		lines = append(lines, &ui.Node{Kind: ui.KindRow, Gap: theme.MarginL, PinEnd: true, Children: []*ui.Node{
			wxSubtle(label, theme.RoleCaption), wxText(value, theme.RoleCaption)}})
	}
	if reading.Apparent != nil {
		fact(lang.t("wx.feels_like_full", "Feels like"), weatherTemp(*reading.Apparent))
	}
	if reading.WindSpeed != nil {
		fact(lang.t("wx.wind", "Wind"), lang.wind(reading))
	}
	if reading.Humidity != nil {
		fact(lang.t("wx.humidity", "Humidity"), weatherPercent(reading.Humidity))
	}
	if fresh := lang.freshness(reading); fresh != "" {
		lines = append(lines, wxSubtle(fresh, theme.RoleCaption))
	}
	return &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginXS, Children: lines}
}
