package shell

import (
	"fmt"
	"strings"
	"time"

	"github.com/Nomadcxx/sysc-shell/internal/theme"
	"github.com/Nomadcxx/sysc-shell/internal/ui"
)

type calCell struct {
	Day     int
	InMonth bool
	Today   bool
}

type Calendar struct {
	Weeks [][]calCell
}

// calendarMonth is the first of the month delta steps away from now.
// AddDate would keep the day of the month and normalize, so 31 Jan +1
// month lands in March; anchoring on day 1 never overflows.
func calendarMonth(now time.Time, delta int) time.Time {
	return time.Date(now.Year(), now.Month()+time.Month(delta), 1, 0, 0, 0, 0, now.Location())
}

func calendarGrid(month, today time.Time) Calendar {
	first := month
	days := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, first.Location()).Day()
	lead := int(first.Weekday())
	prevDays := time.Date(first.Year(), first.Month(), 0, 0, 0, 0, 0, first.Location()).Day()

	var cells []calCell
	for i := lead; i > 0; i-- {
		cells = append(cells, calCell{Day: prevDays - i + 1})
	}
	for d := 1; d <= days; d++ {
		cells = append(cells, calCell{
			Day:     d,
			InMonth: true,
			Today:   d == today.Day() && today.Month() == first.Month() && today.Year() == first.Year(),
		})
	}
	for len(cells)%7 != 0 {
		cells = append(cells, calCell{Day: len(cells) - lead - days + 1})
	}
	weeks := make([][]calCell, 0, len(cells)/7)
	for i := 0; i < len(cells); i += 7 {
		weeks = append(weeks, cells[i:i+7])
	}
	return Calendar{Weeks: weeks}
}

func clockTree(now time.Time, monthDelta int, th Theme, tr translateFunc) *ui.Node {
	view := calendarMonth(now, monthDelta)
	g := calendarGrid(view, now)
	// The month sits between its arrows at one width, so they never move.
	monthW := max(th.Metrics.Text(panelTargetSize(PanelClock).W)-2*th.Metrics.PanelPadding-2*th.Metrics.CompactControl-2*theme.MarginM, 0)
	header := dateText(tr, view, "month", "January 2006")
	col := &ui.Node{Kind: ui.KindColumn, Gap: theme.MarginM, Padding: th.Metrics.PanelPadding, Children: []*ui.Node{
		{Kind: ui.KindText, Text: now.Format("15:04"), Name: "time", TextRole: theme.RolePage},
		{Kind: ui.KindText, Text: dateText(tr, now, "full", "Monday, 2 January")},
		{Kind: ui.KindRow, Gap: theme.MarginM, Children: []*ui.Node{
			calendarArrow("chevron_left", "cal-prev", "Previous month", th),
			{Kind: ui.KindColumn, Width: monthW, Height: th.Metrics.CompactControl, Children: []*ui.Node{
				{Kind: ui.KindText, Text: header, TextRole: theme.RoleTitle, CenterX: true, CenterY: true},
			}},
			calendarArrow("chevron_right", "cal-next", "Next month", th),
		}},
	}}
	// Seven columns and six gaps span the popout's padded width.
	cellW := max((th.Metrics.Text(panelTargetSize(PanelClock).W)-2*th.Metrics.PanelPadding-6*theme.MarginXS)/7, 0)
	weekdays := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS}
	for _, d := range strings.Fields(cardT(tr, "date.weekday_initials", "S M T W T F S")) {
		weekdays.Children = append(weekdays.Children, calendarCell(cellW,
			&ui.Node{Kind: ui.KindText, Text: d, Tone: ui.ToneSubtle, CenterX: true}))
	}
	col.Children = append(col.Children, weekdays)
	for _, week := range g.Weeks {
		row := &ui.Node{Kind: ui.KindRow, Gap: theme.MarginXS}
		for _, cell := range week {
			n := &ui.Node{Kind: ui.KindText, Text: fmt.Sprintf("%d", cell.Day), CenterX: true, Tabular: true}
			switch {
			case cell.Today:
				n.Action = "today"
				n = calendarToday(n, cellW, 0)
			case !cell.InMonth:
				n.Tone = ui.ToneSubtle
			}
			row.Children = append(row.Children, calendarCell(cellW, n))
		}
		col.Children = append(col.Children, row)
	}
	return col
}

// clockSurfaceHeight fits the popout to its longest month. March 2025 spans
// six weeks, so paging through months never outgrows the panel.
func clockSurfaceHeight(h *PanelHost) int {
	longest := time.Date(2025, time.March, 1, 0, 0, 0, 0, time.UTC)
	ht, err := ui.ContentHeight(clockTree(longest, 0, h.theme, h.tr), h.place.Panel.W, h.measureText())
	if err != nil {
		return h.metrics().Text(panelTargetSize(PanelClock).H)
	}
	return ht
}

// calendarToday sets the day on a filled pill. Coloured digits alone were
// easy to miss among thirty others. pad is the pill's room around the digits,
// where the row has any to give.
func calendarToday(day *ui.Node, cellW, pad int) *ui.Node {
	day.TextRole = theme.RoleLabel
	return &ui.Node{Kind: ui.KindCapsule, Width: cellW, Padding: pad, Fill: ui.FillAccent, Shape: ui.ShapeStadium, Children: []*ui.Node{
		{Kind: ui.KindColumn, Width: cellW - 2*pad, Children: []*ui.Node{day}},
	}}
}

// calendarCell is one grid column: a fixed-width box holding its content
// centred in both axes. Every weekday and day uses it, with or without
// events, so the seven columns line up across the header and every week.
func calendarCell(width int, content ...*ui.Node) *ui.Node {
	return &ui.Node{Kind: ui.KindColumn, Width: width, Children: []*ui.Node{
		{Kind: ui.KindColumn, CenterY: true, Gap: ccCalendarDotGap, Children: content},
	}}
}

// calendarArrow is a compact circular icon button. A square button clamps to a
// stadium, which at equal width and height is a circle, so month navigation
// needs no geometry of its own. The accessible name carries the direction: the
// glyph is a ligature and reads as nothing.
func calendarArrow(icon, action, name string, th Theme) *ui.Node {
	return &ui.Node{
		Kind: ui.KindButton, Action: action, Name: name, Role: "button", Focusable: true,
		Width: th.Metrics.CompactControl, Height: th.Metrics.CompactControl,
		Children: []*ui.Node{{Kind: ui.KindIcon, Icon: icon, IconSize: th.Metrics.IconNormal}},
	}
}
