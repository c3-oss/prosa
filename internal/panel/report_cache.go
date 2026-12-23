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
)

// reportCache keeps recent reports so moving between pages is quick. A stale
// report is shown once more while a new one loads.
type reportCache struct {
	flight  singleflight.Group
	mu      sync.Mutex
	entries map[string]*cachedReport
}

type cachedReport struct {
	resp  *prosav1.GetReportResponse
	at    time.Time
	span  span // the window it was asked for
	stale time.Duration
	busy  bool
}

// staleAfter is how long a report may still be shown. The longer its window,
// the less a few hours change it.
func staleAfter(req *prosav1.GetReportRequest) time.Duration {
	window := req.Until.AsTime().Sub(req.Since.AsTime())
	return min(reportStaleMax, max(reportStaleMin, window/200))
}

type reportSpec struct {
	name string
	req  *prosav1.GetReportRequest
	dst  **prosav1.GetReportResponse
	// covers, when set, receives the window of the report that was used.
	covers *span
}

// loadReports runs every report at once and stores each in its dst.
func (p *Panel) loadReports(ctx context.Context, specs []reportSpec) error {
	g, gctx := errgroup.WithContext(ctx)
	for _, spec := range specs {
		g.Go(func() error {
			got, err := p.report(gctx, spec.req)
			if err != nil {
				return fmt.Errorf("analytics %s: %w", spec.name, err)
			}
			*spec.dst = got.resp
			if spec.covers != nil {
				*spec.covers = got.span
			}
			return nil
		})
	}
	return g.Wait()
}

func (p *Panel) report(ctx context.Context, req *prosav1.GetReportRequest) (*cachedReport, error) {
	if p.reports == nil {
		resp, err := p.fetchReport(ctx, req)
		return newCachedReport(req, resp), err
	}
	key := reportKey(req)
	p.reports.mu.Lock()
	hit := p.reports.entries[key]
	if hit != nil {
		age := time.Since(hit.at)
		if age < reportFresh || (age < hit.stale && hit.busy) {
			p.reports.mu.Unlock()
			return hit, nil
		}
		if age < hit.stale {
			hit.busy = true
			p.reports.mu.Unlock()
			go p.refreshReport(context.WithoutCancel(ctx), key, req)
			return hit, nil
		}
	}
	p.reports.mu.Unlock()

	// Pages that need the same report wait for one request, which goes on if
	// they are closed.
	done := p.reports.flight.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		resp, err := p.fetchReport(ctx, req)
		if err != nil {
			return nil, err
		}
		return p.reports.put(key, newCachedReport(req, resp)), nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Val.(*cachedReport), nil
	}
}

func (p *Panel) refreshReport(ctx context.Context, key string, req *prosav1.GetReportRequest) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := p.fetchReport(ctx, req)
	if err != nil {
		slog.Warn("report refresh failed", "report", req.Report, "err", err)
		p.reports.mu.Lock()
		if e := p.reports.entries[key]; e != nil {
			e.busy = false
		}
		p.reports.mu.Unlock()
		return
	}
	p.reports.put(key, newCachedReport(req, resp))
}

func (p *Panel) fetchReport(ctx context.Context, req *prosav1.GetReportRequest) (*prosav1.GetReportResponse, error) {
	resp, err := p.clients.Analytics.GetReport(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func newCachedReport(req *prosav1.GetReportRequest, resp *prosav1.GetReportResponse) *cachedReport {
	return &cachedReport{resp: resp, at: time.Now(), span: span{req.Since.AsTime(), req.Until.AsTime()}, stale: staleAfter(req)}
}

func (c *reportCache) put(key string, report *cachedReport) *cachedReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]*cachedReport{}
	}
	for k, e := range c.entries {
		if time.Since(e.at) > e.stale {
			delete(c.entries, k)
		}
	}
	c.entries[key] = report
	return report
}

// reportKey names a report by its filters and by its window relative to now,
// so "last 30 days" keeps one key as the clock moves. Short windows are told
// apart to the minute.
func reportKey(req *prosav1.GetReportRequest) string {
	since, until := req.Since.AsTime(), req.Until.AsTime()
	step := 6 * time.Hour
	if until.Sub(since) < 48*time.Hour {
		step = time.Minute
	}
	return strings.Join([]string{
		req.Report,
		until.Sub(since).Round(step).String(),
		nowFn().Sub(until).Round(step).String(),
		req.Agent, req.ProjectMatch, req.ProjectRemote, req.ProjectMarker, req.ProjectPath,
		fmt.Sprintf("%q %q %q %q", req.Agents, req.ProjectMatches, req.DeviceNames, req.Profiles),
	}, "|")
}
