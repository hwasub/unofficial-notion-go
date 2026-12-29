package notion

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var dateTokenLayouts = map[string]string{
	"dddd": "Monday", "ddd": "Mon", "dd": "02", "d": "2", "DD": "02", "D": "2",
	"MMMM": "January", "MMM": "Jan", "MM": "01", "M": "1",
	"YYYY": "2006", "yyyy": "2006", "YY": "06", "yy": "06",
	"HH": "15", "hh": "03", "h": "3", "mm": "04", "m": "4", "ss": "05", "s": "5", "A": "PM", "a": "pm",
	"LT": "3:04 PM", "LTS": "3:04:05 PM", "L": "01/02/2006", "LL": "January 2, 2006",
	"LLL": "January 2, 2006 3:04 PM", "LLLL": "Monday, January 2, 2006 3:04 PM",
	"l": "1/2/2006", "ll": "Jan 2, 2006", "lll": "Jan 2, 2006 3:04 PM", "llll": "Mon, Jan 2, 2006 3:04 PM",
}

func dateToken(date time.Time, token string) string {
	if layout := dateTokenLayouts[token]; layout != "" {
		return date.Format(layout)
	}
	switch token {
	case "H":
		return strconv.Itoa(date.Hour())
	case "Do":
		day := date.Day()
		suffix := "th"
		if day < 11 || day > 13 {
			switch day % 10 {
			case 1:
				suffix = "st"
			case 2:
				suffix = "nd"
			case 3:
				suffix = "rd"
			}
		}
		return strconv.Itoa(day) + suffix
	case "DDD":
		return strconv.Itoa(date.YearDay())
	case "DDDD":
		return fmt.Sprintf("%03d", date.YearDay())
	case "W", "WW", "w", "ww":
		_, week := date.ISOWeek()
		if token[0] == 'w' {
			// The English locale starts weeks on Sunday, with Jan 1 in week one.
			saturday := date.AddDate(0, 0, 6-int(date.Weekday()))
			week = (saturday.YearDay()-1)/7 + 1
		}
		if len(token) == 2 {
			return fmt.Sprintf("%02d", week)
		}
		return strconv.Itoa(week)
	case "Q":
		return strconv.Itoa((int(date.Month())-1)/3 + 1)
	case "E":
		return strconv.Itoa((int(date.Weekday())+6)%7 + 1)
	case "X":
		return strconv.FormatInt(date.Unix(), 10)
	case "x":
		return strconv.FormatInt(date.UnixMilli(), 10)
	}
	return ""
}

// Match the longest token first. Bracketed literals and non-Latin text pass
// through unchanged. Unknown tokens cannot safely stand in for a date.
func formulaFormatDate(date time.Time, pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return date.Format(englishDateLayouts.date)
	}
	if len(pattern) > maxFormatDatePattern {
		return ""
	}
	var b strings.Builder
	matched := false
	for len(pattern) > 0 {
		if pattern[0] == '[' {
			literal, rest, ok := strings.Cut(pattern[1:], "]")
			if !ok {
				return ""
			}
			b.WriteString(literal)
			pattern = rest
			continue
		}
		ch, n := utf8.DecodeRuneInString(pattern)
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') {
			part := ""
			for n = min(4, len(pattern)); n > 0; n-- {
				if part = dateToken(date, pattern[:n]); part != "" {
					break
				}
			}
			if n == 0 {
				return ""
			}
			matched = true
			b.WriteString(part)
		} else {
			b.WriteRune(ch)
		}
		pattern = pattern[n:]
	}
	if !matched {
		return ""
	}
	return b.String()
}
