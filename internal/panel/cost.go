package panel

import (
	"strconv"
	"strings"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/i18n"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
)

func sessionCostSummary(s *prosav1.Session) session.CostSummary {
	if s == nil {
		return session.CostSummary{Status: session.CostUnavailable}
	}
	if s.Cost != nil {
		return session.CostSummary{USD: s.Cost.Usd, Status: s.Cost.Status, PricedTokens: s.Cost.PricedTokens, UnpricedTokens: s.Cost.UnpricedTokens}
	}
	usage := tokenUsageFromProto(s.Usage)
	model := s.Model
	return pricing.SessionCost(session.Session{Model: &model, Usage: &usage, StartedAt: sessionStartedAt(s)})
}

func costSummaryLabel(l *i18n.Locale, cost session.CostSummary) string {
	if cost.USD == nil {
		return l.T("n/a")
	}
	label := l.USD(*cost.USD)
	switch cost.Status {
	case session.CostEstimated:
		return "~" + label
	case session.CostPartial:
		return l.T("{spend} (partial)", "spend", label)
	}
	return label
}

// spendLabel is the amount in lists and tables. costSummaryLabel, on hover,
// has the cents and says when tokens are missing from it.
func spendLabel(l *i18n.Locale, cost session.CostSummary) string {
	if cost.USD == nil {
		return l.T("n/a")
	}
	label := l.USDShort(*cost.USD)
	if cost.Status == session.CostEstimated {
		return "~" + label
	}
	return label
}

// exactCost is the amount that tables sort by, or nothing when it is not known.
func exactCost(cost session.CostSummary) string {
	if cost.USD == nil {
		return ""
	}
	return strconv.FormatFloat(*cost.USD, 'f', -1, 64)
}

func reportCost(values []string, index int, totalTokens int64) session.CostSummary {
	out := session.CostSummary{Status: session.CostUnavailable, UnpricedTokens: totalTokens}
	if index >= len(values) {
		return out
	}
	if value, err := strconv.ParseFloat(strings.TrimSpace(values[index]), 64); err == nil {
		out.USD = &value
		out.Status = session.CostEstimated
		out.PricedTokens = totalTokens
		out.UnpricedTokens = 0
	}
	if len(values) >= index+4 {
		out.Status = values[index+1]
		out.PricedTokens = parsePanelInt(values[index+2])
		out.UnpricedTokens = parsePanelInt(values[index+3])
	}
	return out
}

func usageReportCost(rows []*prosav1.AnalyticsRow) session.CostSummary {
	costs := make([]session.CostSummary, 0, len(rows))
	for _, row := range rows {
		if len(row.Values) >= 8 {
			costs = append(costs, reportCost(row.Values, 7, parsePanelInt(row.Values[3])))
		}
	}
	return pricing.CombineCosts(costs...)
}
