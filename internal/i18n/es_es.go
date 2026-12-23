package i18n

import (
	"strings"
	"time"
)

var esES = &Locale{
	Tag: "es-ES", Name: "Español (España)", Forms: 3, FirstDay: time.Monday,
	Plural: func(n float64, compact bool) int {
		switch {
		case compact && n >= 1e6: // "2 M de tokens"
			return 2
		case n == 1:
			return 0
		}
		return 1
	},
	Join: func(next string) string {
		next = strings.ToLower(next)
		if strings.HasPrefix(next, "i") || strings.HasPrefix(next, "í") || strings.HasPrefix(next, "hi") && !strings.HasPrefix(next, "hie") {
			return "e"
		}
		return "y"
	},
	Letters: map[string]string{"ñ": "n~"},
	Numbers: Numbers{
		Decimal: ",", Group: ".", GroupFrom: 5, Percent: "#\u00a0%", USD: "#\u00a0US$",
		Compact: []Unit{{1e10, 1e9, "\u00a0mil\u00a0M"}, {1e6, 1e6, "\u00a0M"}, {1e3, 1e3, "\u00a0mil"}},
		Words:   []Unit{{1e9, 1e9, " mil millones| mil millones"}, {1e6, 1e6, " millón| millones"}},
	},
	Lengths: Lengths{
		Day: "#d", Hour: "#h", Minute: "#min", Second: "#s", Now: "ahora mismo",
		Ago: [6]string{"hace # min", "hace # h", "hace # día|hace # días", "hace # sem.", "hace # mes|hace # meses", "hace # año|hace # años"},
	},
	Dates: Dates{
		Months:      [12]string{"enero", "febrero", "marzo", "abril", "mayo", "junio", "julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre"},
		ShortMonths: [12]string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sept", "oct", "nov", "dic"},
		Days:        [7]string{"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"},
		ShortDays:   [7]string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"},
		Initials:    [7]string{"D", "L", "M", "X", "J", "V", "S"},
		Clock:       "H:mm", ClockSeconds: "H:mm:ss", Hour: "H\u00a0'h'",
		Day: "d MMM", DayYear: "d MMM y", Weekday: "EEE, d MMM", WeekdayYear: "EEE, d MMM y",
		LongDay: "d 'de' MMMM", LongDayYear: "d 'de' MMMM 'de' y", FullDay: "EEEE, d 'de' MMMM", FullDayYear: "EEEE, d 'de' MMMM 'de' y",
		Month: "MMMM 'de' y", Stamp: "{date}, {time}", Range: "{from} – {to}", SameMonth: "d|d 'de' MMMM 'de' y",
	},
	Words: map[string]string{},
}
