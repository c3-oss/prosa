package i18n

import "time"

var ptBR = &Locale{
	Tag: "pt-BR", Name: "Português (Brasil)", Forms: 3, FirstDay: time.Sunday,
	Plural: func(n float64, compact bool) int {
		switch {
		case compact && n >= 1e6: // "2 mi de tokens"
			return 2
		case n >= 1 && n < 2: // CLDR has 0 here too, but people write "0 sessões"
			return 0
		}
		return 1
	},
	Join: func(string) string { return "e" },
	Numbers: Numbers{
		Decimal: ",", Group: ".", GroupFrom: 4, Percent: "#%", USD: "US$\u00a0#",
		Compact: []Unit{{1e9, 1e9, "\u00a0bi"}, {1e6, 1e6, "\u00a0mi"}, {1e3, 1e3, "\u00a0mil"}},
		Words:   []Unit{{1e9, 1e9, " bilhão| bilhões"}, {1e6, 1e6, " milhão| milhões"}},
	},
	Lengths: Lengths{
		Day: "#d", Hour: "#h", Minute: "#min", Second: "#s", Now: "agora há pouco",
		Ago: [6]string{"há # min", "há # h", "há # dia|há # dias", "há # sem.", "há # mês|há # meses", "há # ano|há # anos"},
	},
	Dates: Dates{
		Months:      [12]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"},
		ShortMonths: [12]string{"jan.", "fev.", "mar.", "abr.", "mai.", "jun.", "jul.", "ago.", "set.", "out.", "nov.", "dez."},
		Days:        [7]string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"},
		ShortDays:   [7]string{"dom.", "seg.", "ter.", "qua.", "qui.", "sex.", "sáb."},
		Initials:    [7]string{"D", "S", "T", "Q", "Q", "S", "S"},
		Clock:       "HH:mm", ClockSeconds: "HH:mm:ss", Hour: "H'h'",
		Day: "d 'de' MMM", DayYear: "d 'de' MMM 'de' y", Weekday: "EEE, d 'de' MMM", WeekdayYear: "EEE, d 'de' MMM 'de' y",
		LongDay: "d 'de' MMMM", LongDayYear: "d 'de' MMMM 'de' y", FullDay: "EEEE, d 'de' MMMM", FullDayYear: "EEEE, d 'de' MMMM 'de' y",
		Month: "MMMM 'de' y", Stamp: "{date}, {time}", Range: "{from} – {to}", SameMonth: "d|d 'de' MMMM 'de' y",
	},
	Words: map[string]string{},
}
