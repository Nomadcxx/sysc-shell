package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/i18n"
)

func TestDatesFollowTheLanguage(t *testing.T) {
	at := time.Date(2026, time.October, 9, 15, 4, 0, 0, time.UTC)
	for lang, want := range map[string][5]string{
		"en": {"Friday, 9 October", "October 2026", "Fri 9 Oct", "Fri 15:04", "3 hours 12 minutes"},
		"es": {"viernes, 9 de octubre", "octubre de 2026", "vie 9 oct", "vie 15:04", "3 h 12 min"},
		"pt": {"sexta-feira, 9 de outubro", "outubro de 2026", "sex 9 out", "sex 15:04", "3 h 12 min"},
		"ja": {"10月9日 金曜日", "2026年10月", "10月9日 (金)", "金 15:04", "3時間 12分"},
		"ko": {"10월 9일 금요일", "2026년 10월", "10월 9일 (금)", "금 15:04", "3시간 12분"},
		"ru": {"пятница, 9 октября", "октябрь 2026", "пт 9 окт", "пт 15:04", "3 ч 12 мин"},
	} {
		tr := func(key, english string) string { return i18n.T(lang, key, english) }
		got := [5]string{
			ccDate(at, tr), dateText(tr, at, "month", "January 2006"), dateText(tr, at, "day", "Mon 2 Jan"),
			dateText(tr, at, "time", "Mon 15:04"), formatUptime(3*time.Hour+12*time.Minute, tr),
		}
		if got != want {
			t.Errorf("%s = %q, want %q", lang, got, want)
		}
		// Every name must resolve, and none may be swallowed by another.
		for m := time.January; m <= time.December; m++ {
			d := time.Date(2026, m, int(m), 0, 0, 0, 0, time.UTC)
			for _, s := range []string{ccDate(d, tr), dateText(tr, d, "month", "January 2006"), dateText(tr, d, "day", "Mon 2 Jan")} {
				if lang != "en" && lang != "ja" && lang != "ko" && (strings.Contains(s, m.String()) || strings.Contains(s, d.Weekday().String())) {
					t.Errorf("%s left English in %q", lang, s)
				}
			}
		}
		if n := weekdayInitials(tr); len(n) != 7 {
			t.Errorf("%s has %d weekday initials", lang, len(n))
		}
	}
	if got := ccDate(at, nil); got != "Friday, 9 October" {
		t.Errorf("without a catalog = %q", got)
	}
}
