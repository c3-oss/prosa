package panel

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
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
	resps []*prosav1.GetReportResponse
	at    time.Time
	stale time.Duration
}

// staleAfter is how long a report may still be shown. The longer its window,
// the less a few hours change it.
func staleAfter(req *prosav1.GetReportRequest) time.Duration {
	window := req.Until.AsTime().Sub(req.Since.AsTime())
	return min(reportStaleMax, max(reportStaleMin, window/200))
}

// reportSpec asks for one report, or for several that a page compares.
type reportSpec struct {
	name string
	reqs []*prosav1.GetReportRequest
	dsts []**prosav1.GetReportResponse
}

// loadReports runs every report at once and stores each in its dst.
func (p *Panel) loadReports(ctx context.Context, specs []reportSpec) error {
	g, gctx := errgroup.WithContext(ctx)
	for _, spec := range specs {
		g.Go(func() error {
			resps, err := p.report(gctx, spec.reqs...)
			if err != nil {
				return fmt.Errorf("analytics %s: %w", spec.name, err)
			}
			for i, dst := range spec.dsts {
				*dst = resps[i]
			}
			return nil
		})
	}
	return g.Wait()
}

// report answers from the cache when it can. Reports asked for in one call are
// loaded and kept together, so they are always of the same age.
func (p *Panel) report(ctx context.Context, reqs ...*prosav1.GetReportRequest) ([]*prosav1.GetReportResponse, error) {
	if p.reports == nil {
		return p.fetchReports(ctx, reqs)
	}
	keys := make([]string, len(reqs))
	for i, req := range reqs {
		keys[i] = reportKey(req)
	}
	key := strings.Join(keys, "\n")
	p.reports.mu.Lock()
	hit := p.reports.entries[key]
	p.reports.mu.Unlock()
	if hit != nil && time.Since(hit.at) < reportFresh {
		return hit.resps, nil
	}

	// Pages that need the same report wait for one request, which goes on if
	// they are closed. A stale report is shown without waiting for it.
	done := p.reports.flight.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		resps, err := p.fetchReports(ctx, reqs)
		if err != nil {
			slog.Warn("report failed", "report", reqs[0].Report, "err", err)
			return nil, err
		}
		p.reports.put(key, &cachedReport{resps: resps, at: time.Now(), stale: staleAfter(reqs[0])})
		return resps, nil
	})
	if hit != nil && time.Since(hit.at) < hit.stale {
		return hit.resps, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.([]*prosav1.GetReportResponse), nil
	}
}

func (p *Panel) fetchReports(ctx context.Context, reqs []*prosav1.GetReportRequest) ([]*prosav1.GetReportResponse, error) {
	out := make([]*prosav1.GetReportResponse, len(reqs))
	g, ctx := errgroup.WithContext(ctx)
	for i, req := range reqs {
		g.Go(func() error {
			resp, err := p.clients.Analytics.GetReport(ctx, connect.NewRequest(req))
			if err == nil {
				out[i] = resp.Msg
			}
			return err
		})
	}
	return out, g.Wait()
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
// ends is told apart to the minute.
func reportKey(req *prosav1.GetReportRequest) string {
	since, until := req.Since.AsTime(), req.Until.AsTime()
	step := 6 * time.Hour
	if until.Sub(since).Round(time.Second) < 48*time.Hour {
		step = time.Minute
	}
	return fmt.Sprintf(
		"%q %s %s %q %q %q %q %q %q %q", req.Report, until.Sub(since), nowFn().Sub(until).Round(step),
		req.Agent, req.ProjectMatch, req.Agents, req.ProjectMatches, req.Projects, req.DeviceNames, req.Profiles,
	)
}
