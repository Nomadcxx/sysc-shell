package shell

import (
	"strings"
	"time"
)

// dateText formats t in the interface language. english is a Go layout; the
// catalog holds the translated one under "date.layout."+key, still spelled
// with Go's English names, which are then replaced by the local ones.
func dateText(tr translateFunc, t time.Time, key, english string) string {
	layout := cardT(tr, "date.layout."+key, english)
	weekday, month := t.Weekday().String(), t.Month().String()
	months, days := "date.months_short", "date.weekdays_short"
	switch {
	case key == "month":
		// A month on its own: Russian inflects the name inside a date.
		months = "date.months_alone"
	case strings.Contains(layout, "January"):
		months = "date.months"
	default:
		month = month[:3]
	}
	if strings.Contains(layout, "Monday") {
		days = "date.weekdays"
	} else {
		weekday = weekday[:3]
	}
	return strings.NewReplacer(
		weekday, dateName(tr, days, int(t.Weekday()), 7, weekday),
		month, dateName(tr, months, int(t.Month())-1, 12, month),
	).Replace(t.Format(layout))
}

// weekdayInitials heads a calendar's columns, Sunday first.
func weekdayInitials(tr translateFunc) []string {
	english := "S M T W T F S"
	if names := strings.Fields(cardT(tr, "date.weekday_initials", english)); len(names) == 7 {
		return names
	}
	return strings.Fields(english)
}

// dateName is entry i of a catalog list of n names separated by spaces.
func dateName(tr translateFunc, key string, i, n int, english string) string {
	if names := strings.Fields(cardT(tr, key, "")); len(names) == n {
		return names[i]
	}
	return english
}
