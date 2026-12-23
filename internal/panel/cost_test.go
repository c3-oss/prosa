package panel

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
	"github.com/c3-oss/prosa/internal/pricing"
	"github.com/c3-oss/prosa/pkg/session"
	"github.com/stretchr/testify/require"
)

func TestSessionSummaryAuthoritativeAndLegacyFallback(t *testing.T) {
	usd := 12.34
	s := pricedPanelSession("parent", "prompt", 1000)
	s.Cost = &prosav1.CostSummary{Usd: &usd, Status: session.CostCalculated, PricedTokens: 1000}
	require.Equal(t, "$12.34", costSummaryLabel(en, sessionCostSummary(s)))
	s.Cost = &prosav1.CostSummary{Status: session.CostUnavailable, UnpricedTokens: 1000}
	require.Equal(t, "n/a", costSummaryLabel(en, sessionCostSummary(s)))
	s.Cost = nil
	require.Equal(t, session.CostEstimated, sessionCostSummary(s).Status)
	require.Contains(t, costSummaryLabel(en, sessionCostSummary(s)), "~$")
}

func TestRollupSessionCostPreservesQuality(t *testing.T) {
	usd := 1.0
	parent := pricedPanelSession("parent", "prompt", 1000)
	parent.Cost = &prosav1.CostSummary{Usd: &usd, Status: session.CostCalculated, PricedTokens: 1000}
	child := unpricedPanelSession("child", "prompt")
	child.Cost = &prosav1.CostSummary{Status: session.CostUnavailable, UnpricedTokens: 1000}
	cost := pricing.CombineCosts(sessionCostSummary(parent), sessionCostSummary(child))
	require.Equal(t, "$1.00 (partial)", costSummaryLabel(en, cost))
	require.Equal(t, int64(1000), cost.UnpricedTokens)
	child.Cost = &prosav1.CostSummary{Usd: &usd, Status: session.CostEstimated, PricedTokens: 1000}
	cost = pricing.CombineCosts(sessionCostSummary(parent), sessionCostSummary(child))
	require.Equal(t, "~$2.00", costSummaryLabel(en, cost))
}

func TestReportsUseServerCostAndCoverage(t *testing.T) {
	costs := usageReportCost([]*prosav1.AnalyticsRow{
		aRow("codex", "1", "1", "1000", "1000", "0", "0", "1.25", "calculated", "1000", "0"),
		aRow("hermes", "1", "1", "100", "100", "0", "0", "", "unavailable", "0", "100"),
	})
	require.Equal(t, "$1.25 (partial)", costSummaryLabel(en, costs))
}

func TestSidePanelRendersCostQualityMarkers(t *testing.T) {
	usd := 1.25
	views, err := loadViews()
	require.NoError(t, err)
	for _, tc := range []struct{ status, value, label string }{
		{session.CostCalculated, "$1.25", "$1.25"},
		{session.CostEstimated, "~$1.25", "~$1.25"},
		{session.CostPartial, "$1.25", "$1.25 (partial)"},
		{session.CostUnavailable, "", "n/a"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			source := &prosav1.Session{
				Id: tc.status, Agent: "codex", FirstPrompt: "session prompt",
				StartedAt: timestamppb.New(pricingTimeFromDay("2026-10-14")), LastActivityAt: timestamppb.New(pricingTimeFromDay("2026-10-14")),
				Cost: &prosav1.CostSummary{Usd: &usd, Status: tc.status},
			}
			if tc.status == session.CostUnavailable {
				source.Cost.Usd = nil
			}
			cost := sessionCostSummary(source)
			data := sidePanelData{Session: source, Priced: cost.USD != nil, TokensN: 1, Cost: costSummaryLabel(en, cost), Spend: spendLabel(en, cost)}
			var out bytes.Buffer
			require.NoError(t, views["side_panel"].ExecuteTemplate(&out, "side_panel_body", data))
			body := out.String()
			if tc.status == session.CostUnavailable {
				require.Contains(t, body, `<dt>Spend, estimated</dt><dd>No price for this model</dd>`)
				require.NotContains(t, body, "</b> spend</span>")
				return
			}
			require.Contains(t, body, `<span title="`+tc.label+`"><b>`+tc.value+`</b> spend</span>`)
			require.Contains(t, body, `<dt>Spend, estimated</dt><dd>`+tc.label+`</dd>`)
		})
	}
}
