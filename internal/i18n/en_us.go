package i18n

import (
	"strconv"
	"time"
)

func one(n float64, _ bool) int {
	if n == 1 {
		return 0
	}
	return 1
}

var enUS = &Locale{
	Tag: "en-US", Name: "English", Plural: one, Forms: 2, FirstDay: time.Sunday,
	Join: func(string) string { return "and" },
	Ordinal: func(n int) string {
		suffix := "th"
		if n%100 < 11 || n%100 > 13 {
			switch n % 10 {
			case 1:
				suffix = "st"
			case 2:
				suffix = "nd"
			case 3:
				suffix = "rd"
			}
		}
		return strconv.Itoa(n) + suffix
	},
	Numbers: Numbers{
		Decimal: ".", Group: ",", GroupFrom: 4, Percent: "#%", USD: "$#",
		Compact: []Unit{{1e9, 1e9, "B"}, {1e6, 1e6, "M"}, {1e3, 1e3, "K"}},
		Words:   []Unit{{1e9, 1e9, " billion| billion"}, {1e6, 1e6, " million| million"}},
	},
	Lengths: Lengths{
		Day: "#d", Hour: "#h", Minute: "#m", Second: "#s", Now: "just now",
		Ago: [6]string{"#m ago", "#h ago", "#d ago", "#w ago", "#mo ago", "#y ago"},
	},
	Dates: Dates{
		Months:      [12]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
		ShortMonths: [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
		Days:        [7]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		ShortDays:   [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
		Initials:    [7]string{"S", "M", "T", "W", "T", "F", "S"},
		Clock:       "h:mm a", ClockSeconds: "h:mm:ss a", Hour: "h a",
		Day: "MMM d", DayYear: "MMM d, y", Weekday: "EEE, MMM d", WeekdayYear: "EEE, MMM d, y",
		LongDay: "MMMM d", LongDayYear: "MMMM d, y", FullDay: "EEEE, MMMM d", FullDayYear: "EEEE, MMMM d, y",
		Month: "MMMM y", Stamp: "{date}, {time}", Range: "{from} – {to}", SameMonth: "MMMM d|d, y",
	},
}
