package jobs

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// calendarTime is one StartCalendarInterval entry; a field left out matches every value.
type calendarTime struct{ Month, Day, Weekday, Hour, Minute *int }

// schedule is when a job runs, in words, from its job file as JSON; "" when that cannot be read.
func schedule(plist []byte) string {
	var file struct {
		StartCalendarInterval json.RawMessage
		StartInterval         int
		KeepAlive             any // true, or the conditions it is kept alive under
		WatchPaths            []string
		RunAtLoad             bool
	}
	if json.Unmarshal(plist, &file) != nil {
		return ""
	}
	if file.KeepAlive == true {
		return "always on"
	}
	var when []string // launchd starts the job at each of these
	if c := calendar(file.StartCalendarInterval); c != "" {
		when = append(when, c)
	}
	if file.StartInterval > 0 {
		when = append(when, "every "+interval(file.StartInterval))
	}
	if len(file.WatchPaths) > 0 {
		when = append(when, "when files change")
	}
	if _, conditions := file.KeepAlive.(map[string]any); conditions {
		when = append(when, "restarts on conditions")
	}
	switch {
	case len(when) > 0:
		return strings.Join(when, ", ")
	case file.RunAtLoad:
		return "at login"
	}
	return "on demand"
}

func interval(seconds int) string {
	switch {
	case seconds%3600 == 0:
		return fmt.Sprintf("%d h", seconds/3600)
	case seconds%60 == 0:
		return fmt.Sprintf("%d min", seconds/60)
	}
	return fmt.Sprintf("%d s", seconds)
}

// onCalendar stands for calendar times that no short phrase says right.
const onCalendar = "on a calendar"

// calendar is StartCalendarInterval in words; "" when there is none.
func calendar(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var times []calendarTime
	if json.Unmarshal(raw, &times) != nil {
		var one calendarTime
		if json.Unmarshal(raw, &one) != nil {
			return onCalendar
		}
		times = []calendarTime{one}
	}
	if len(times) == 0 {
		return ""
	}
	var words []string
	for _, t := range times {
		w := t.String()
		if w == "" {
			return onCalendar
		}
		words = append(words, w)
	}
	if one, ok := sameBut(words); ok {
		return one
	}
	if len(words) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(words[:2], ", "), len(words)-2)
	}
	return strings.Join(words, ", ")
}

// sameBut joins times that differ in one word: "weekly Sun, Wed 01:00", "daily 02:00, 14:00".
func sameBut(words []string) (string, bool) {
	first := strings.Fields(words[0])
	differs, values := -1, []string{}
	for _, w := range words[1:] {
		f := strings.Fields(w)
		if len(f) != len(first) {
			return "", false
		}
		for i := range f {
			if f[i] == first[i] {
				continue
			}
			if i == 0 || (differs >= 0 && differs != i) {
				return "", false
			}
			differs = i
		}
	}
	if differs < 0 {
		return words[0], true
	}
	for _, w := range words {
		values = append(values, strings.Fields(w)[differs])
	}
	first[differs] = strings.Join(values, ", ")
	if len(values) > 4 {
		first[differs] = strings.Join(values[:2], ", ")
		return fmt.Sprintf("%s and %d more", strings.Join(first, " "), len(values)-2), true
	}
	return strings.Join(first, " "), true
}

// String is the time in words, "" for one that no short phrase says right: without a minute, say, launchd starts the
// job every minute of the hour.
func (t calendarTime) String() string {
	if t.Minute == nil {
		return ""
	}
	if t.Hour == nil {
		if t.Month == nil && t.Day == nil && t.Weekday == nil {
			return fmt.Sprintf("hourly at :%02d", *t.Minute)
		}
		return ""
	}
	at := fmt.Sprintf("%02d:%02d", *t.Hour, *t.Minute)
	switch {
	case t.Month == nil && t.Day == nil && t.Weekday == nil:
		return "daily " + at
	case t.Month == nil && t.Day == nil && *t.Weekday >= 0 && *t.Weekday <= 7: // 0 and 7 are both Sunday
		return "weekly " + time.Weekday(*t.Weekday % 7).String()[:3] + " " + at
	case t.Month == nil && t.Day != nil && t.Weekday == nil:
		return fmt.Sprintf("monthly day %d %s", *t.Day, at)
	case t.Month != nil && t.Day != nil && t.Weekday == nil && *t.Month >= 1 && *t.Month <= 12:
		return fmt.Sprintf("yearly %d %s %s", *t.Day, time.Month(*t.Month).String()[:3], at)
	}
	return ""
}
