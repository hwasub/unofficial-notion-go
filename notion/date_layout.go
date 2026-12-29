package notion

import (
	"html"
	"strings"
	"time"
)

// dateLayouts holds the time.Format layouts of the dates shown to readers.
type dateLayouts struct {
	date      string
	dateTime  string
	clock     string
	shortDate string // timeline axis
}

var englishDateLayouts = dateLayouts{
	date:      "Jan 2, 2006",
	dateTime:  "Jan 2, 2006 3:04 PM",
	clock:     "3:04 PM",
	shortDate: "Jan 2",
}

// The probes differ from layoutProbe in one part each and share its weekday,
// so a layout that formats one of them the same does not show that part.
var (
	layoutProbe       = time.Date(2001, time.February, 3, 4, 5, 0, 0, time.UTC)
	layoutProbeYear   = layoutProbe.AddDate(6, 0, 0)
	layoutProbeMonth  = layoutProbe.AddDate(0, 1, 0)
	layoutProbeDay    = layoutProbe.AddDate(0, 0, 7)
	layoutProbeHour   = layoutProbe.Add(12 * time.Hour)
	layoutProbeMinute = layoutProbe.Add(time.Minute)
)

// dateLayouts returns the layouts for input's language. They are resolved once
// per render.
func (rm recordMap) dateLayouts(input RenderInput) dateLayouts {
	if rm.scratch == nil {
		return localizedDateLayouts(input)
	}
	if rm.scratch.dates == nil {
		layouts := localizedDateLayouts(input)
		rm.scratch.dates = &layouts
	}
	return *rm.scratch.dates
}

func localizedDateLayouts(input RenderInput) dateLayouts {
	if input.T == nil {
		return englishDateLayouts
	}
	layouts := dateLayouts{
		date:      localizedLayout(input, "notion.date_layout", englishDateLayouts.date, layoutProbeYear, layoutProbeMonth, layoutProbeDay),
		dateTime:  localizedLayout(input, "notion.datetime_layout", englishDateLayouts.dateTime, layoutProbeYear, layoutProbeMonth, layoutProbeDay, layoutProbeHour, layoutProbeMinute),
		shortDate: localizedLayout(input, "notion.short_date_layout", englishDateLayouts.shortDate, layoutProbeMonth, layoutProbeDay),
		clock:     englishDateLayouts.clock,
	}
	if clock, ok := strings.CutPrefix(layouts.dateTime, layouts.date); ok && layoutShows(strings.TrimSpace(clock), layoutProbeHour, layoutProbeMinute) {
		layouts.clock = strings.TrimSpace(clock)
	}
	return layouts
}

// localizedLayout returns the Localizer's layout, or fallback when the answer
// would drop part of a date, as text that is not a Go layout does.
func localizedLayout(input RenderInput, key string, fallback string, probes ...time.Time) string {
	if layout := strings.TrimSpace(input.t(key, fallback)); layoutShows(layout, probes...) {
		return layout
	}
	return fallback
}

func layoutShows(layout string, probes ...time.Time) bool {
	base := layoutProbe.Format(layout)
	for _, probe := range probes {
		if probe.Format(layout) == base {
			return false
		}
	}
	return true
}

func dateMentionHTML(label string, datetime string) string {
	if label == "" {
		return ""
	}
	return `<span class="notion-date-mention"><time datetime="` + html.EscapeString(datetime) + `">` + html.EscapeString(label) + `</time></span>`
}

// inlineDate honors explicit author formats while localized mentions keep
// the caller's defaults. A wall clock time has no implied UTC offset.
func inlineDate(value any, layouts dateLayouts) (string, string) {
	data, _ := value.(map[string]any)
	switch data["date_format"] {
	case "YYYY-MM-DD", "full_date_iso":
		layouts.date = "2006-01-02"
	case "YYYY/MM/DD":
		layouts.date = "2006/01/02"
	case "MM/DD/YYYY", "month_day_year":
		layouts.date = "01/02/2006"
	case "DD/MM/YYYY", "day_month_year":
		layouts.date = "02/01/2006"
	case "MMM D, YYYY":
		layouts.date = "Jan 2, 2006"
	case "MMMM D, YYYY":
		layouts.date = "January 2, 2006"
	}
	switch data["time_format"] {
	case "HH:mm", "H:mm", "24_hour":
		layouts.clock = "15:04"
	case "h:mm A", "12_hour":
		layouts.clock = "3:04 PM"
	}
	label, dt := formatDateMention(value, layouts)
	if _, err := time.Parse("2006-01-02", dt); err == nil {
		if clock, ok := data["start_time"].(string); ok {
			for _, layout := range []string{"15:04", "15:04:05", "3:04 PM"} {
				if t, err := time.Parse(layout, clock); err == nil {
					if t.Second() != 0 {
						return label, dt + "T" + t.Format("15:04:05")
					}
					return label, dt + "T" + t.Format("15:04")
				}
			}
		}
	}
	return label, dt
}
