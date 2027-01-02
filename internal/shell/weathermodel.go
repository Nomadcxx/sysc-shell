package shell

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/config"
	"github.com/Nomadcxx/sysc-shell/internal/i18n"
	"github.com/Nomadcxx/sysc-shell/internal/render"
	"github.com/Nomadcxx/sysc-shell/internal/services"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

// What the weather surfaces say. Everything here turns a cached reading and a
// clock into words and choices; weatherparts.go turns those into nodes.

// weatherLang is the resolved interface locale of a weather surface. The bar
// has no panel to ask, so the words take a locale rather than a host.
type weatherLang string

func (l weatherLang) t(key, english string) string { return i18n.T(string(l), key, english) }

func weatherPanelLang(h *PanelHost) weatherLang {
	if h == nil {
		return ""
	}
	return weatherLang(settingsLocale(h))
}

func (l weatherLang) condition(code int) string {
	word := render.WeatherCondition(code)
	return l.t(condKey(word), word)
}

// condKey maps an English condition word to its catalog key suffix.
func condKey(word string) string {
	return "wx.cond." + strings.ToLower(strings.ReplaceAll(word, " ", ""))
}

// age is how old a reading is, at one unit.
func (l weatherLang) age(age time.Duration) string {
	unit, one, other, n := "minutes", "%d minute old", "%d minutes old", int(age.Minutes())
	switch {
	case age >= 24*time.Hour:
		unit, one, other, n = "days", "%d day old", "%d days old", int(age.Hours())/24
	case age >= time.Hour:
		unit, one, other, n = "hours", "%d hour old", "%d hours old", int(age.Hours())
	}
	return fmt.Sprintf(plural(string(l), "wx.age."+unit, n, one, other), n)
}

// freshness is the line under the place: when the reading was taken, or how
// old it has become once the updates stopped arriving.
func (l weatherLang) freshness(reading services.Reading) string {
	if reading.FetchedAt.IsZero() {
		return ""
	}
	if reading.Stale() {
		return l.age(time.Since(reading.FetchedAt))
	}
	return l.t("wx.updated", "Updated") + " " + reading.FetchedAt.Format("15:04")
}

// weatherTemp is a whole-degree temperature with a true minus sign. The unit's
// letter is left to Settings: every figure on a weather surface shares it.
func weatherTemp(v float64) string {
	n := int(math.Round(v))
	if n < 0 {
		return fmt.Sprintf("−%d°", -n)
	}
	return fmt.Sprintf("%d°", n)
}

func weatherPercent(v *float64) string {
	if v == nil {
		return absent
	}
	return fmt.Sprintf("%.0f%%", *v)
}

// windSpeed is a whole-number speed in the unit it was requested in, which
// follows the temperature unit.
func (l weatherLang) windSpeed(v *float64, unit services.Unit) string {
	if v == nil {
		return absent
	}
	if unit == services.UnitFahrenheit {
		return fmt.Sprintf("%.0f %s", *v, l.t("wx.unit.mph", "mph"))
	}
	return fmt.Sprintf("%.0f %s", *v, l.t("wx.unit.kmh", "km/h"))
}

func (l weatherLang) wind(reading services.Reading) string {
	wind := l.windSpeed(reading.WindSpeed, reading.Unit)
	if reading.WindSpeed != nil && reading.WindDirection != nil {
		name := windCompass(*reading.WindDirection)
		wind += " " + l.t("wx.dir."+strings.ToLower(name), name)
	}
	return wind
}

// windCompass renders a bearing as one of the eight named directions.
func windCompass(degrees float64) string {
	names := [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}
	return names[int((degrees+22.5)/45)%8]
}

// uv is the index with the World Health Organization's word for it.
func (l weatherLang) uv(v *float64) string {
	if v == nil {
		return absent
	}
	n := int(math.Round(*v))
	key, word := "extreme", "Extreme"
	switch {
	case n <= 2:
		key, word = "low", "Low"
	case n <= 5:
		key, word = "moderate", "Moderate"
	case n <= 7:
		key, word = "high", "High"
	case n <= 10:
		key, word = "very_high", "Very high"
	}
	return fmt.Sprintf("%d %s", n, l.t("wx.uv."+key, word))
}

// weatherLocation names the place the reading describes. A configured label
// wins, then the geocoded city name; raw coordinates are never a heading.
func weatherLocation(w config.Weather, reading services.Reading) string {
	if w.Location != "" {
		return w.Location
	}
	if reading.Location != "" {
		return reading.Location
	}
	if w.Configured {
		return w.City
	}
	return ""
}

// weatherNow is the clock the weather surfaces read. A nil registry or a nil
// clock falls back to the wall clock.
func (r *Registry) weatherNow() time.Time {
	if r == nil || r.weatherClock == nil {
		return time.Now()
	}
	return r.weatherClock()
}

var weatherZones sync.Map // zone name to *time.Location

// weatherPlaceTime is now on the clocks of the place the reading describes,
// which is what every time in a forecast is written in.
func weatherPlaceTime(reading services.Reading, now time.Time) time.Time {
	if reading.Timezone == nil {
		return now
	}
	if loc, ok := weatherZones.Load(*reading.Timezone); ok {
		return now.In(loc.(*time.Location))
	}
	loc, err := time.LoadLocation(*reading.Timezone)
	if err != nil {
		return now
	}
	weatherZones.Store(*reading.Timezone, loc)
	return now.In(loc)
}

const (
	weatherDateLayout = "2006-01-02"
	weatherHourLayout = "2006-01-02T15:04"
)

// weatherToday is the forecast for the current date at the place, or nil. A
// reading kept across midnight must not show yesterday's range as today's.
func weatherToday(reading services.Reading, place time.Time) *services.Day {
	date := place.Format(weatherDateLayout)
	for i := range reading.Daily {
		if reading.Daily[i].Date == date {
			return &reading.Daily[i]
		}
	}
	return nil
}

// weatherUpcoming is the days after the current one.
func weatherUpcoming(reading services.Reading, place time.Time, limit int) []services.Day {
	date := place.Format(weatherDateLayout)
	for i := range reading.Daily {
		if reading.Daily[i].Date > date {
			return reading.Daily[i:min(i+limit, len(reading.Daily))]
		}
	}
	return nil
}

// weatherHours is the hourly forecast from the current hour on.
func weatherHours(reading services.Reading, place time.Time) []services.Hour {
	hour := place.Format("2006-01-02T15") + ":00"
	for i := range reading.Hourly {
		if reading.Hourly[i].Time >= hour {
			return reading.Hourly[i:]
		}
	}
	return nil
}

func weatherHourLabel(value string) string {
	parsed, err := time.Parse(weatherHourLayout, value)
	if err != nil {
		return value
	}
	return parsed.Format("15:04")
}

// outlook is the one thing worth knowing about the next twelve hours: when it
// starts, or when it eases. It is empty when neither is coming.
func (l weatherLang) outlook(reading services.Reading, place time.Time) string {
	const window, likely = 12, 50.0
	hours := weatherHours(reading, place)
	hours = hours[:min(window, len(hours))]
	chance := func(i int) float64 {
		if p := hours[i].PrecipProbability; p != nil {
			return *p
		}
		return 0
	}
	if wet, _ := weatherWet(reading.Code); wet {
		for i := range hours {
			if chance(i) >= likely {
				continue
			}
			if i == 0 {
				return ""
			}
			return fmt.Sprintf(l.t("wx.outlook.easing", "Easing after %s"), weatherHourLabel(hours[i-1].Time))
		}
		return ""
	}
	for i := range hours {
		if chance(i) < likely {
			continue
		}
		_, snow := weatherWet(hours[i].Code)
		switch {
		case i == 0 && snow:
			return l.t("wx.outlook.snow_soon", "Snow likely this hour")
		case i == 0:
			return l.t("wx.outlook.rain_soon", "Rain likely this hour")
		case snow:
			return fmt.Sprintf(l.t("wx.outlook.snow", "Snow likely from %s"), weatherHourLabel(hours[i].Time))
		}
		return fmt.Sprintf(l.t("wx.outlook.rain", "Rain likely from %s"), weatherHourLabel(hours[i].Time))
	}
	return ""
}

// weatherWet reads a code through the icon vocabulary, so there is no second
// table of WMO codes.
func weatherWet(code int) (wet, snow bool) {
	switch render.WeatherIconName(code, true) {
	case "rain", "thunderstorm":
		return true, false
	case "snow", "heavy-snow":
		return true, true
	}
	return false, false
}

// nextSun is the next sunrise or sunset at the place.
func (l weatherLang) nextSun(reading services.Reading, place time.Time) (label, at string) {
	now := place.Format(weatherHourLayout)
	for _, d := range reading.Daily {
		if d.Sunrise > now {
			return l.t("wx.sunrise", "Sunrise"), weatherHourLabel(d.Sunrise)
		}
		if d.Sunset > now {
			return l.t("wx.sunset", "Sunset"), weatherHourLabel(d.Sunset)
		}
	}
	return l.t("wx.sunset", "Sunset"), absent
}

// dayRange is today's high and low, in the order the eye wants them.
func (l weatherLang) dayRange(reading services.Reading, place time.Time) []string {
	today := weatherToday(reading, place)
	if today == nil {
		return nil
	}
	return []string{
		l.t("wx.high", "High") + " " + weatherTemp(today.High),
		l.t("wx.low", "Low") + " " + weatherTemp(today.Low),
	}
}

func weatherIsDay(flag *bool) bool { return flag == nil || *flag }

// weatherInk is the container a reading's hero sits on, and the ink that goes
// with it: bright skies take the primary pair, night the tertiary, and every
// other daytime condition the quieter secondary.
func weatherInk(reading services.Reading) (fill, ink ui.PaintRole) {
	if !weatherIsDay(reading.IsDay) {
		return ui.PaintTertiaryContainer, ui.PaintOnTertiaryContainer
	}
	switch render.WeatherIconName(reading.Code, true) {
	case "clear-day", "partly-cloudy":
		return ui.PaintPrimaryContainer, ui.PaintOnPrimaryContainer
	}
	return ui.PaintSecondaryContainer, ui.PaintOnSecondaryContainer
}

// humaniseAge renders an age at one significant unit. A bar has no room for
// "1h32m14s", and the reader only needs to know roughly how old this is.
func humaniseAge(age time.Duration) string {
	switch {
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(age.Hours())/24)
	case age >= time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	case age >= time.Minute:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	}
	return "now"
}
