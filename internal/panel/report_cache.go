package panel

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	prosav1 "github.com/c3-oss/prosa/gen/go/prosa/v1"
)

const (
	reportFresh    = time.Minute
	reportStaleMin = 15 * time.Minute
	reportStaleMax = 12 * time.Hour
	reportsKept    = 256
)

// reportCache keeps the last reports so moving between pages is quick. A stale
// report is shown once more while a new one loads.
type reportCache struct {
	flight  singleflight.Group
	mu      sync.Mutex
	entries map[string]*cachedReport
}

type cachedReport struct {
	resp  *prosav1.GetReportResponse
	at    time.Time
	stale time.Duration
}

// staleAfter is how long a report may still be shown. The longer its window,
// the less a few hours change it.
func staleAfter(req *prosav1.GetReportRequest) time.Duration {
	window := req.Until.AsTime().Sub(req.Since.AsTime())
	return min(reportStaleMax, max(reportStaleMin, window/200))
}

// reportSpec asks for a report and says where it goes.
type reportSpec struct {
	req *prosav1.GetReportRequest
	dst **prosav1.GetReportResponse
}

// loadReports runs every report at once and stores each in its dst.
func (p *Panel) loadReports(ctx context.Context, specs []reportSpec) error {
	g, gctx := errgroup.WithContext(ctx)
	for _, spec := range specs {
		g.Go(func() error {
			resp, err := p.report(gctx, spec.req)
			if err != nil {
				return fmt.Errorf("analytics %s: %w", spec.req.Report, err)
			}
			*spec.dst = resp
			return nil
		})
	}
	return g.Wait()
}

// report answers from the cache when it can.
func (p *Panel) report(ctx context.Context, req *prosav1.GetReportRequest) (*prosav1.GetReportResponse, error) {
	reports := p.memory(ctx).reports
	if reports == nil {
		return p.fetchReport(ctx, req)
	}
	key := reportKey(req)
	reports.mu.Lock()
	hit := reports.entries[key]
	reports.mu.Unlock()
	if hit != nil && time.Since(hit.at) < reportFresh {
		return hit.resp, nil
	}

	// Pages that need the same report wait for one request, which goes on if
	// they are closed. A stale report is shown without waiting for it.
	done := reports.flight.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		resp, err := p.fetchReport(ctx, req)
		if err != nil {
			slog.Warn("report failed", "report", req.Report, "err", err)
			return nil, err
		}
		reports.put(key, &cachedReport{resp: resp, at: time.Now(), stale: staleAfter(req)})
		return resp, nil
	})
	if hit != nil && time.Since(hit.at) < hit.stale {
		return hit.resp, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*prosav1.GetReportResponse), nil
	}
}

func (p *Panel) fetchReport(ctx context.Context, req *prosav1.GetReportRequest) (*prosav1.GetReportResponse, error) {
	resp, err := p.clients.Analytics.GetReport(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (c *reportCache) put(key string, report *cachedReport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*cachedReport{}
	}
	c.entries[key] = report
	if len(c.entries) <= reportsKept {
		return
	}
	oldest := key
	for k, e := range c.entries {
		if e.at.Before(c.entries[oldest].at) {
			oldest = k
		}
	}
	delete(c.entries, oldest)
}

// reportKey names a report by its filters and by its window relative to now,
// so "last 30 days" keeps one key as the clock moves. Where a short window
// ends is told apart to the minute. One compared with it has the same length.
func reportKey(req *prosav1.GetReportRequest) string {
	since, until := req.Since.AsTime(), req.Until.AsTime()
	step := 6 * time.Hour
	if until.Sub(since).Round(time.Second) < 48*time.Hour {
		step = time.Minute
	}
	return fmt.Sprintf(
		"%q %s %s %t %q %q %q %q %q %q %q", req.Report, until.Sub(since), nowFn().Sub(until).Round(step), req.CompareSince != nil,
		req.Agent, req.ProjectMatch, req.Agents, req.ProjectMatches, req.Projects, req.DeviceNames, req.Profiles,
	)
}
