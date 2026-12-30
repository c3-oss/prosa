package render

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/c3-oss/prosa/internal/store"
)

type heatmapDay struct {
	date  time.Time
	count int64
}

const heatmapLabel = 4 // "Mon "

// analyticsHeatmapTTY draws one column per week, as many of the newest as fit.
func analyticsHeatmapTTY(w io.Writer, r store.AnalyticsResult, width int) error {
	days := parseHeatmapDays(r)
	if len(days) == 0 {
		fmt.Fprintln(w, "no rows")
		return nil
	}
	last := days[len(days)-1].date
	end := last.AddDate(0, 0, -int(last.Weekday()))
	start := days[0].date.AddDate(0, 0, -int(days[0].date.Weekday()))
	weeks, cell, title := int(end.Sub(start).Hours()/24/7)+1, 1, StyleHeader.Render("Sessions per day")
	if fit := width - heatmapLabel; weeks > fit {
		weeks = max(fit, 1)
		start = end.AddDate(0, 0, -7*(weeks-1))
		title += StyleMuted.Render(fmt.Sprintf("  newest %d weeks", weeks))
	} else if 2*weeks <= fit+1 {
		cell = 2
	}

	counts := map[time.Time]int64{}
	first := last
	var total, active int64
	var busiest heatmapDay
	for _, d := range days {
		if d.date.Before(start) {
			continue
		}
		if d.date.Before(first) {
			first = d.date
		}
		counts[d.date] += d.count
		total += d.count
		if d.count > 0 {
			active++
		}
		if d.count >= busiest.count {
			busiest = d
		}
	}
	facts := []fact{{text: plural(int(total), "session")}, {text: plural(int(active), "active day")}}
	if busiest.count > 0 {
		facts = append(facts, fact{text: fmt.Sprintf("most on %s, %d", busiest.date.Format("Jan 2"), busiest.count)})
	}
	grid := max(heatmapLabel+weeks*cell+1-cell, min(width, 72))
	fmt.Fprintf(w, "%s\n\n", spread(title, facts, grid))

	months := []byte(strings.Repeat(" ", weeks*cell+4))
	for week := range weeks {
		for d := range 7 {
			day := start.AddDate(0, 0, 7*week+d)
			at := week * cell
			if day.Day() == 1 && !day.After(last) && (at == 0 || months[at-1] == ' ') {
				copy(months[at:], day.Format("Jan"))
			}
		}
	}
	fmt.Fprintln(w, StyleMuted.Render(strings.Repeat(" ", heatmapLabel)+strings.TrimRight(string(months), " ")))
	for weekday := range 7 {
		label := ""
		if weekday%2 == 1 {
			label = time.Weekday(weekday).String()[:3]
		}
		line := StyleMuted.Render(padRight(label, heatmapLabel))
		for week := range weeks {
			mark := " "
			if day := start.AddDate(0, 0, 7*week+weekday); !day.Before(first) && !day.After(last) {
				mark = heatmapCell(counts[day], busiest.count)
			}
			if week > 0 && cell == 2 {
				line += " "
			}
			line += mark
		}
		fmt.Fprintln(w, line)
	}

	legend := []string{heatmapCell(0, 1) + StyleMuted.Render(" none")}
	for step := range int64(len(heatRamp)) {
		if from, to := heatmapRange(step, busiest.count); from <= to {
			text := fmt.Sprint(from)
			if to > from {
				text += fmt.Sprintf(" to %d", to)
			}
			legend = append(legend, heatmapCell(from, busiest.count)+StyleMuted.Render(" "+text))
		}
	}
	indent := "\n" + strings.Repeat(" ", heatmapLabel)
	fmt.Fprintln(w, indent+strings.Join(legendLines(legend, width-heatmapLabel), indent))
	return nil
}

func parseHeatmapDays(r store.AnalyticsResult) []heatmapDay {
	out := make([]heatmapDay, 0, len(r.Rows))
	for _, row := range r.Rows {
		if len(row.Values) < 2 {
			continue
		}
		d, err := time.Parse("2006-01-02", toString(row.Values[0]))
		if err != nil {
			continue
		}
		out = append(out, heatmapDay{date: d, count: parseInt(row.Values[1])})
	}
	return out
}

// heatmapStep is the step of the ramp for count, between 0 and the last one.
func heatmapStep(count, most int64) int64 {
	return min((count-1)*int64(len(heatRamp))/max(most, 1), int64(len(heatRamp))-1)
}

// heatmapRange is the smallest and the largest count of a step.
func heatmapRange(step, most int64) (int64, int64) {
	n := int64(len(heatRamp))
	return (step*most+n-1)/n + 1, ((step+1)*most + n - 1) / n
}

// heatmapCell falls back to shades of one glyph where there is no color.
func heatmapCell(count, most int64) string {
	plain := lipgloss.ColorProfile() == termenv.Ascii
	if count <= 0 || most <= 0 {
		if plain {
			return "·"
		}
		return StyleRail.Render("■")
	}
	step := heatmapStep(count, most)
	if plain {
		return string([]rune("░▒▓█")[step])
	}
	return lipgloss.NewStyle().Foreground(heatRamp[step]).Render("■")
}

const hoursHeight = 8

// analyticsHoursTTY draws the hours of the day as columns, or as a table when 24 of them
// do not fit.
func analyticsHoursTTY(w io.Writer, r store.AnalyticsResult, width int) error {
	var counts [24]int64
	var most, total int64
	busiest := 0
	for _, row := range r.Rows {
		if len(row.Values) < 2 {
			continue
		}
		if hour := parseInt(row.Values[0]); hour >= 0 && hour < 24 {
			counts[hour] += parseInt(row.Values[1])
			total += parseInt(row.Values[1])
			if counts[hour] > most {
				most, busiest = counts[hour], int(hour)
			}
		}
	}
	const gap = 1
	column := (width+gap)/24 - gap
	if column < 2 || column < len(formatInt(most)) {
		analyticsTableTTY(w, r, width)
		return nil
	}
	column = min(column, 4)
	used := 24*(column+gap) - gap
	facts := []fact{{text: plural(int(total), "session")}, {text: fmt.Sprintf("most at %02d:00", busiest)}}
	fmt.Fprintf(w, "%s\n\n", spread(StyleHeader.Render("Sessions per hour")+"  "+StyleMuted.Render("UTC"), facts, used))
	center := func(s string) string {
		left := (column - lipgloss.Width(s)) / 2
		return padRight(strings.Repeat(" ", left)+s, column)
	}
	blocks := []rune("▁▂▃▄▅▆▇█")
	for level := hoursHeight; level >= 0; level-- {
		cells := make([]string, 24)
		for hour, n := range counts {
			eighths := 0
			if n > 0 {
				eighths = max(int((n*int64(hoursHeight*8)+most/2)/most), 1)
			}
			top := (eighths + 7) / 8 // the level that the column reaches
			switch {
			case n > 0 && level == top:
				cells[hour] = center(formatInt(n))
			case level >= top:
				cells[hour] = strings.Repeat(" ", column)
			default:
				full := min(eighths-level*8, 8)
				cells[hour] = StyleAccent.Render(strings.Repeat(string(blocks[full-1]), column))
			}
		}
		fmt.Fprintln(w, strings.TrimRight(strings.Join(cells, strings.Repeat(" ", gap)), " "))
	}
	fmt.Fprintln(w, StyleRail.Render(strings.Repeat("─", used)))
	labels := make([]string, 24)
	for hour := range labels {
		labels[hour] = center(fmt.Sprintf("%02d", hour))
	}
	fmt.Fprintln(w, StyleMuted.Render(strings.TrimRight(strings.Join(labels, strings.Repeat(" ", gap)), " ")))
	return nil
}
