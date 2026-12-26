package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/c3-oss/prosa/internal/cli/render"
	"github.com/c3-oss/prosa/pkg/importer"
)

// syncCounts is the tally accumulated across a sync run (local import,
// legacy bundle, inline push, remote catch-up, denoise) and rendered by the
// printSummary* methods below.
type syncCounts struct {
	liveImp, liveSkip, liveErr           int
	legacyImp, legacySkip, legacyErr     int
	pushImp, pushSkip, pushErr           int
	catchUpSent, catchUpSkip, catchUpErr int
	localTotal, remoteTotal              int
	denoiseCleaned                       int
	prunableCount                        int
	elsewhere                            int
	prunableBytes                        int64
	pushEnabled                          bool
	remoteUnavailable                    bool
	remoteServer, remoteReason           string
	reconcileErr                         error
	reconcileRan                         bool
	legacyTotal                          int
	bundlePath                           string
	suppressedWarnings                   int
	earlier                              int // left out, the store has a later version
}

// errSyncPartial is a sync that ran to its end and left something out.
var errSyncPartial = errors.New("sync left something out")

func (sc *syncCounts) err() error {
	if sc.legacyErr > 0 {
		errWord := "errors"
		if sc.legacyErr == 1 {
			errWord = "error"
		}
		return fmt.Errorf("%w: legacy bundle partially mirrored with %d %s", errSyncPartial, sc.legacyErr, errWord)
	}
	if sc.reconcileErr != nil {
		return fmt.Errorf("%w: compare with the server: %w", errSyncPartial, sc.reconcileErr)
	}
	if unsent := sc.pushErr + sc.catchUpErr; sc.liveErr+unsent > 0 {
		return fmt.Errorf("%w: %d not imported, %d not sent; `prosa sync --verbose` names them", errSyncPartial, sc.liveErr, unsent)
	}
	return nil
}

func (sc *syncCounts) record(w syncJob, res importer.ImportResult, err error) {
	if err == nil && res.SkipReason == importer.SkipReasonEarlier {
		sc.earlier++
	}
	switch {
	case err != nil:
		if w.legacy {
			sc.legacyErr++
		} else {
			sc.liveErr++
		}
	case res.Skipped:
		if w.legacy {
			sc.legacySkip++
		} else {
			sc.liveSkip++
		}
	default:
		if w.legacy {
			sc.legacyImp++
		} else {
			sc.liveImp++
		}
	}
}

func (sc *syncCounts) recordPush(outcome pushOutcome, err error) {
	if err != nil && outcome != pushFailed {
		outcome = pushFailed
	}
	switch outcome {
	case pushImported:
		sc.pushImp++
	case pushAlreadyHashed, pushSkippedNoUsage, pushSkippedPruned, pushSkippedElsewhere, pushSkippedOutdated:
		sc.pushSkip++
	case pushFailed:
		sc.pushErr++
	}
}

func (sc *syncCounts) recordRemoteUnavailable(push *pusher) {
	if push == nil || !push.remoteUnavailable {
		return
	}
	sc.remoteUnavailable = true
	sc.remoteServer, sc.remoteReason = push.server, push.remoteReason
}

func (sc *syncCounts) remoteUnavailableText() string {
	server := sc.remoteServer
	if server == "" {
		server = "the configured server"
	}
	if sc.remoteReason != "" {
		reason := strings.ToUpper(sc.remoteReason[:1]) + sc.remoteReason[1:]
		return fmt.Sprintf("%s\nThe import on this machine is saved. Run `prosa sync` again when the server at %s is well.", reason, server)
	}
	return fmt.Sprintf("server unavailable at %s; local import is saved. Run `prosa sync` again when it is back.", server)
}

func (sc *syncCounts) title() string {
	if sc.remoteUnavailable {
		return "prosa sync · saved here, not sent"
	}
	if sc.err() != nil {
		return "prosa sync · done with errors"
	}
	return "prosa sync · complete"
}

func (sc *syncCounts) printSummary() {
	fmt.Fprintln(os.Stderr, sc.title())
	fmt.Fprintln(os.Stderr)
	fmt.Fprintf(os.Stderr, "Live:     imported %d · skipped %d · errors %d\n",
		sc.liveImp, sc.liveSkip, sc.liveErr)
	if sc.legacyTotal > 0 {
		fmt.Fprintf(os.Stderr, "Legacy:   imported %d · skipped %d · errors %d (of %d catalog rows)\n",
			sc.legacyImp, sc.legacySkip, sc.legacyErr, sc.legacyTotal)
	}
	if sc.pushEnabled {
		fmt.Fprintf(os.Stderr, "Push:     sent %d · skipped %d · errors %d\n",
			sc.pushImp, sc.pushSkip, sc.pushErr)
	}
	if sc.reconcileRan {
		fmt.Fprintf(os.Stderr,
			"Catch-up: sent %d · skipped %d · errors %d  (local %d · remote %d)\n",
			sc.catchUpSent, sc.catchUpSkip, sc.catchUpErr,
			sc.localTotal, sc.remoteTotal)
	}
	if sc.denoiseCleaned > 0 {
		fmt.Fprintf(os.Stderr, "Denoise:  cleaned %d prompts\n", sc.denoiseCleaned)
	}
	if sc.earlier > 0 {
		fmt.Fprintf(os.Stderr, "Kept:     %s\n", sc.earlierText())
	}
	if sc.prunableCount > 0 {
		fmt.Fprintf(os.Stderr, "Prune:    %s\n", sc.prunableText())
	}
	if sc.elsewhere > 0 {
		fmt.Fprintf(os.Stderr, "Kept:     %s\n", sc.elsewhereText())
	}
	if sc.remoteUnavailable {
		fmt.Fprintf(os.Stderr, "Remote:   %s\n", sc.remoteUnavailableText())
	}
	if sc.legacyTotal > 0 {
		fmt.Fprintf(os.Stderr, "\n%s\n", sc.legacySummaryText())
	}
}

func (sc *syncCounts) printSummaryTTY() {
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, render.StyleHeader.Render(sc.title()))
	fmt.Fprintln(os.Stderr)
	printSummaryTTYRow("Live", "imported", sc.liveImp, sc.liveSkip, sc.liveErr, "")
	if sc.legacyTotal > 0 {
		printSummaryTTYRow("Legacy", "imported", sc.legacyImp, sc.legacySkip, sc.legacyErr,
			fmt.Sprintf("of %d catalog rows", sc.legacyTotal))
	}
	if sc.pushEnabled {
		printSummaryTTYRow("Push", "sent", sc.pushImp, sc.pushSkip, sc.pushErr, "")
	}
	if sc.reconcileRan {
		extra := fmt.Sprintf("local %d · remote %d", sc.localTotal, sc.remoteTotal)
		printSummaryTTYRow("Catch-up", "sent", sc.catchUpSent, sc.catchUpSkip, sc.catchUpErr, extra)
	}
	if sc.denoiseCleaned > 0 {
		fmt.Fprintf(
			os.Stderr, "%s %s %s %d %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Denoise")),
			render.StyleSuccess.Render("cleaned"),
			sc.denoiseCleaned,
			render.StyleMuted.Render("prompts"),
		)
	}
	if sc.earlier > 0 {
		fmt.Fprintf(
			os.Stderr, "%s %s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Kept")),
			render.StyleMuted.Render(sc.earlierText()),
		)
	}
	if sc.prunableCount > 0 {
		fmt.Fprintf(
			os.Stderr, "%s %s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Prune")),
			render.StyleMuted.Render(sc.prunableText()),
		)
	}
	if sc.elsewhere > 0 {
		fmt.Fprintf(
			os.Stderr, "%s %s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Kept")),
			render.StyleMuted.Render(sc.elsewhereText()),
		)
	}
	if sc.remoteUnavailable {
		fmt.Fprintf(
			os.Stderr, "%s %s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Remote")),
			render.StyleMuted.Render(sc.remoteUnavailableText()),
		)
	}
	if sc.suppressedWarnings > 0 {
		fmt.Fprintf(
			os.Stderr, "%s %s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(padSummaryLabel("Warnings")),
			render.StyleMuted.Render(suppressedWarningsText(sc.suppressedWarnings)),
		)
	}
	if sc.legacyTotal > 0 {
		fmt.Fprintln(os.Stderr)
		fmt.Fprintf(
			os.Stderr, "%s %s\n",
			render.StyleRail.Render("│"),
			render.StyleMuted.Render(sc.legacySummaryText()),
		)
	}
}

func (sc *syncCounts) earlierText() string {
	if sc.earlier == 1 {
		return "1 file of an agent ends before the version of its session that prosa has"
	}
	return fmt.Sprintf("%d files of agents end before the versions of their sessions that prosa has", sc.earlier)
}

func (sc *syncCounts) prunableText() string {
	noun := "sessions"
	if sc.prunableCount == 1 {
		noun = "session"
	}
	return fmt.Sprintf("%d %s (%s) already on the server — run `prosa prune` to reclaim disk",
		sc.prunableCount, noun, humanBytes(sc.prunableBytes))
}

func (sc *syncCounts) elsewhereText() string {
	if sc.elsewhere == 1 {
		return "1 session is on the server under another login, and stays there"
	}
	return fmt.Sprintf("%d sessions are on the server under another login, and stay there", sc.elsewhere)
}

func (sc *syncCounts) legacySummaryText() string {
	if sc.legacyErr > 0 {
		return fmt.Sprintf("Legacy bundle partially mirrored in the prosa store: %s", sc.bundlePath)
	}
	return fmt.Sprintf("Legacy bundle mirrored in the prosa store: %s", sc.bundlePath)
}

func suppressedWarningsText(n int) string {
	if n == 1 {
		return "1 diagnostic log suppressed in TTY; use `--verbose` to see it"
	}
	return fmt.Sprintf("%d diagnostic logs suppressed in TTY; use `--verbose` to see them", n)
}

func printSummaryTTYRow(label, primaryVerb string, primary, skipped, errs int, extra string) {
	line := fmt.Sprintf(
		"%s %s %s %d · %s %d · %s %d",
		render.StyleRail.Render("│"),
		render.StyleMuted.Render(padSummaryLabel(label)),
		render.StyleSuccess.Render(primaryVerb), primary,
		render.StyleSkipped.Render("skipped"), skipped,
		render.StyleError.Render("errors"), errs,
	)
	if extra != "" {
		line += " · " + render.StyleMuted.Render(extra)
	}
	fmt.Fprintln(os.Stderr, line)
}

func padSummaryLabel(label string) string {
	if len(label) >= 9 {
		return label
	}
	return label + strings.Repeat(" ", 9-len(label))
}
