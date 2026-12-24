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
