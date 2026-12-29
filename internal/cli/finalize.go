package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/runner"
	"github.com/aucampia/checkmuxer/internal/state"
)

// FinalizeCmd is `checkmuxer finalize`.
type FinalizeCmd struct {
	stateFlags
}

// Run implements the command.
func (c *FinalizeCmd) Run(env *Env) error {
	env.useStateDir(c.StateDir)

	sc, ok := newSessionContext(env, "finalize")
	if !ok {
		return nil
	}

	finalize := func(records []state.Record) error {
		for _, s := range state.Sessions(records) {
			if !s.Completed && s.CollectorPID != 0 {
				sc.stopCollector(s)
			}
		}

		records = sc.read()
		runs := state.CheckRuns(records)

		for _, cr := range runs {
			if cr.CheckRunID != 0 && !cr.Completed {
				sc.cancel(env, cr)
			}
		}

		if state.Finalized(records) {
			return nil
		}

		sc.writeSummary(runs)

		return sc.journal.Append(state.Record{Event: state.EventFinalized, Key: state.NewKey()})
	}

	// The job has ended, so no begin or end races finalize, and the check
	// runs left open and the step summary matter more than the lock.
	err := sc.locked(finalize)
	if errors.Is(err, errNoLock) {
		sc.warnf("%v; finalizing without it", err)
		err = finalize(sc.read())
	}

	if err != nil {
		sc.warnf("%v", err)
	}

	return nil
}

// cancel completes a check run the job left open as cancelled, with the
// output its session kept, and marks it completed in cr and the journal.
func (sc *sessionContext) cancel(env *Env, cr *state.CheckRun) {
	completed := time.Now().UTC()
	duration := completed.Sub(cr.Started)
	completion := checks.Completion{
		Name:        cr.Name,
		Conclusion:  checks.Cancelled,
		CompletedAt: completed,
		Title:       cr.Name + ": " + checks.Cancelled,
		Summary: fmt.Sprintf("Not completed when the job ended, so `checkmuxer finalize` cancelled it after %s.",
			duration.Round(time.Millisecond)),
	}

	if cr.Session {
		tail := runner.NewTail(tailLines, tailBytes)
		if err := capture.ReadTail(sc.journal.SessionLog(cr.Key), 2*tailBytes, tail); err != nil {
			sc.warnf("%s: could not read the output: %v", cr.Name, err)
		}

		if text := tail.String(); text != "" {
			completion.Text = checks.CodeBlock(text)
		}
	}

	if err := sc.reporter.Complete(context.Background(), cr.CheckRunID, completion); err != nil {
		sc.warnf("%s: could not cancel the check run: %v", cr.Name, err)
		return
	}

	cr.Completed, cr.Conclusion, cr.DurationS = true, checks.Cancelled, duration.Round(time.Millisecond).Seconds()
	printResult(env, cr.Name, checks.Cancelled, "by finalize, as the job ended", duration)

	if err := sc.journal.Append(state.Record{
		Event: state.EventCompleted, Key: cr.Key, CheckRunID: cr.CheckRunID,
		Conclusion: checks.Cancelled, DurationS: cr.DurationS,
	}); err != nil {
		sc.warnf("could not write to the journal: %v", err)
	}
}

// writeSummary appends a line for each check run to GITHUB_STEP_SUMMARY.
func (sc *sessionContext) writeSummary(runs []*state.CheckRun) {
	if sc.cfg.StepSummary == "" || len(runs) == 0 {
		return
	}

	var b strings.Builder

	b.WriteString("## Checks\n\n")

	for _, cr := range runs {
		b.WriteString(sc.summaryLine(cr) + "\n")
	}

	f, err := os.OpenFile(sc.cfg.StepSummary, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		sc.warnf("could not write the step summary: %v", err)
		return
	}

	_, err = f.WriteString(b.String())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		sc.warnf("could not write the step summary: %v", err)
	}
}

// summaryLine is one check run in the step summary, as in
// "- ✅ [lint](URL): success in 1.2s".
func (sc *sessionContext) summaryLine(cr *state.CheckRun) string {
	switch {
	case cr.CheckRunID == 0:
		return "- ➖ " + cr.Name + ": not reported"
	case !cr.Completed:
		return fmt.Sprintf("- ⏳ [%s](%s): in progress, as it couldn't be cancelled", cr.Name, sc.checkRunURL(cr.CheckRunID))
	}

	return fmt.Sprintf("- %s [%s](%s): %s in %s", conclusionMark(cr.Conclusion), cr.Name,
		sc.checkRunURL(cr.CheckRunID), cr.Conclusion, roundDuration(cr.DurationS))
}

func (sc *sessionContext) checkRunURL(id int64) string {
	return sc.cfg.ServerURL + "/" + sc.cfg.Repository + "/runs/" + strconv.FormatInt(id, 10)
}

func conclusionMark(conclusion string) string {
	switch conclusion {
	case checks.Success:
		return "✅"
	case checks.Failure:
		return "❌"
	case checks.Cancelled:
		return "🚫"
	default:
		return "➖"
	}
}

// roundDuration shows milliseconds under a second and tenths above.
func roundDuration(seconds float64) string {
	d := time.Duration(seconds * float64(time.Second))
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}

	return d.Round(100 * time.Millisecond).String()
}
