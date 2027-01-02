package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/services"
)

// outlookReading has one hour per chance, from noon, all with one code.
func outlookReading(code, hourCode int, chances ...float64) services.Reading {
	r := services.Reading{Observed: true, Code: code}
	for i, c := range chances {
		r.Hourly = append(r.Hourly, services.Hour{
			Time: time.Date(2026, 10, 9, 12+i, 0, 0, 0, time.UTC).Format(weatherHourLayout), Code: hourCode, PrecipProbability: ptrF(c)})
	}
	return r
}

func TestWeatherOutlook(t *testing.T) {
	t.Parallel()
	noon := time.Date(2026, 10, 9, 12, 20, 0, 0, time.UTC)
	late := make([]float64, 14)
	late[13] = 90
	for _, tc := range []struct {
		name    string
		reading services.Reading
		want    string
	}{
		{"dry", outlookReading(1, 1, 0, 10, 49), ""},
		{"rain later", outlookReading(1, 61, 0, 10, 50, 80), "Rain likely from 14:00"},
		{"snow later", outlookReading(1, 71, 0, 60), "Snow likely from 13:00"},
		{"rain now", outlookReading(1, 61, 60, 80), "Rain likely this hour"},
		{"easing", outlookReading(61, 61, 90, 70, 20), "Easing after 13:00"},
		{"wet with no end in view", outlookReading(61, 61, 90, 70, 80), ""},
		{"past the window", outlookReading(1, 61, late...), ""},
		{"no hours", services.Reading{Observed: true, Code: 1}, ""},
	} {
		if got := weatherLang("en").outlook(tc.reading, noon); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Yesterday's forecast still in the cache after midnight must not lead.
func TestWeatherDaysFollowThePlacesDate(t *testing.T) {
	t.Parallel()
	r := services.Reading{Daily: []services.Day{
		{Date: "2026-10-09", High: 9}, {Date: "2026-10-10", High: 10}, {Date: "2026-10-11", High: 11}}}
	for _, tc := range []struct {
		at    time.Time
		today float64
		next  string
	}{
		{time.Date(2026, 10, 9, 23, 59, 0, 0, time.UTC), 9, "2026-10-10"},
		{time.Date(2026, 10, 10, 0, 1, 0, 0, time.UTC), 10, "2026-10-11"},
	} {
		today, next := weatherToday(r, tc.at), weatherUpcoming(r, tc.at, 6)
		if today == nil || today.High != tc.today || len(next) == 0 || next[0].Date != tc.next {
			t.Errorf("%v: today %+v, upcoming %+v", tc.at, today, next)
		}
	}
	if got := weatherToday(r, time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)); got != nil {
		t.Errorf("a day with no forecast = %+v", got)
	}
}

func TestWeatherNextSun(t *testing.T) {
	t.Parallel()
	r := services.Reading{Daily: []services.Day{
		{Sunrise: "2026-10-09T06:41", Sunset: "2026-10-09T18:51"},
		{Sunrise: "2026-10-10T06:42", Sunset: "2026-10-10T18:49"}}}
	for _, tc := range []struct {
		hour      int
		label, at string
	}{{5, "Sunrise", "06:41"}, {12, "Sunset", "18:51"}, {20, "Sunrise", "06:42"}} {
		label, at := weatherLang("en").nextSun(r, time.Date(2026, 10, 9, tc.hour, 0, 0, 0, time.UTC))
		if label != tc.label || at != tc.at {
			t.Errorf("at %d: %s %s, want %s %s", tc.hour, label, at, tc.label, tc.at)
		}
	}
}

func TestWeatherFigures(t *testing.T) {
	t.Parallel()
	en := weatherLang("en")
	for v, want := range map[float64]string{0: "0 Low", 2.4: "2 Low", 3: "3 Moderate", 6: "6 High", 8: "8 Very high", 11: "11 Extreme"} {
		if got := en.uv(ptrF(v)); got != want {
			t.Errorf("uv(%g) = %q, want %q", v, got, want)
		}
	}
	if got := en.uv(nil); got != absent {
		t.Errorf("unknown uv = %q", got)
	}
	for v, want := range map[float64]string{-0.4: "0°", -12: "−12°", 103.6: "104°"} {
		if got := weatherTemp(v); got != want {
			t.Errorf("weatherTemp(%g) = %q, want %q", v, got, want)
		}
	}
	r := services.Reading{WindSpeed: ptrF(14), WindDirection: ptrF(225)}
	if got := en.wind(r); got != "14 km/h SW" {
		t.Errorf("wind = %q", got)
	}
	r.Unit = services.UnitFahrenheit
	if got := en.wind(r); got != "14 mph SW" {
		t.Errorf("wind in the US units = %q", got)
	}
}

func TestTheWeatherBarAndTooltipAreTranslated(t *testing.T) {
	t.Parallel()
	es := weatherLang("es")
	word := es.condition(0)
	if word == weatherLang("en").condition(0) {
		t.Fatal("the condition is not translated")
	}
	r := observedWeather()
	lines := strings.Join(collectTooltipLines(weatherTooltipTree(r, es, assetNow)), "\n")
	if !strings.Contains(lines, es.condition(r.Code)) || strings.Contains(lines, "Humidity") {
		t.Fatalf("tooltip is not in Spanish:\n%s", lines)
	}
}
