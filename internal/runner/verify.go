package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/results"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

func (r *Runner) verify(ctx context.Context) error {
	if err := r.ecs.Login(ctx); err != nil {
		return err
	}
	statuses, err := r.ecs.ExamCentres(ctx, r.result.ExamID)
	if err != nil {
		return fmt.Errorf("ECS centre monitoring: %w", err)
	}
	downloaded, uploaded := 0, 0
	for _, centre := range r.centres {
		for _, status := range statuses {
			if status.Centre.Code != centre.code {
				continue
			}
			centre.result.ECSDownloaded = status.Downloaded
			centre.result.ECSUploaded = status.Uploaded
			if status.SubmissionRate != nil {
				reported := status.SubmissionRate.Numerator
				centre.result.ECSReported = &reported
			}
		}
		if centre.result.ECSDownloaded {
			downloaded++
		}
		if centre.result.ECSUploaded {
			uploaded++
		}
	}

	overview, err := r.ecs.ExamOverview(ctx, r.result.ExamID)
	if err != nil {
		return fmt.Errorf("ECS overview: %w", err)
	}
	r.result.ECSOverview = map[string]any{}
	for _, key := range []string{"tiles", "timeTrapped", "overTime", "candidates"} {
		if value, ok := overview[key]; ok {
			r.result.ECSOverview[key] = value
		}
	}

	r.result.Checks = append(r.result.Checks,
		count("Centres shown as downloaded in ECS", len(r.centres), downloaded),
		count("Centres shown as uploaded in ECS", len(r.centres), uploaded),
	)
	for _, session := range r.sessions {
		prefix := ""
		if len(r.sessions) > 1 {
			prefix = session.spec.Name + ": "
		}
		states := session.board.States()
		tally := session.board.Tally()
		sitters := session.sitters()
		r.result.Checks = append(r.result.Checks,
			count(prefix+"Candidates who started the exam", sitters, tally["started"]),
			count(prefix+"Candidates who submitted or were still writing at the end", sitters, tally["submitted"]+tally["still writing at end"]),
			count(prefix+"Candidates who could not continue", 0, states[sim.StateFailed]),
			count(prefix+"Candidates rescheduled", session.result.Planned["rescheduled"], tally["rescheduled"]),
		)
	}
	r.logf("   ECS shows %d/%d centres downloaded and %d/%d uploaded", downloaded, len(r.centres), uploaded, len(r.centres))
	if r.scenario.Exam.Proctoring.Enabled {
		return r.verifyProctoring(ctx)
	}
	return nil
}

func (r *Runner) verifyProctoring(ctx context.Context) error {
	expected := len(r.centres) * len(r.sessions)
	giveUp := time.Now().Add(5 * time.Minute)
	for {
		status, err := r.ecs.ProctoringStatus(ctx, r.result.ExamID)
		if err != nil {
			return fmt.Errorf("ECS proctoring status: %w", err)
		}
		analysed := status.Analysis.Queued+status.Analysis.Running == 0 && status.Analysis.LastCompletedAt != nil
		done := status.Packages.Extracted+status.Packages.Failed >= expected && analysed
		if done || time.Now().After(giveUp) {
			finished := "no"
			if analysed {
				finished = "yes"
			}
			r.logf("   ECS proctoring: %d of %d packages extracted, %d failed, analysis finished: %s",
				status.Packages.Extracted, expected, status.Packages.Failed, finished)
			r.result.Checks = append(r.result.Checks,
				count("Proctoring packages extracted in ECS", expected, status.Packages.Extracted),
				count("Proctoring packages that failed in ECS", 0, status.Packages.Failed),
				results.Check{Name: "Proctoring analysis finished in ECS", Expected: "yes", Actual: finished, OK: analysed},
			)
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func count(name string, expected, actual int) results.Check {
	return results.Check{Name: name, Expected: fmt.Sprint(expected), Actual: fmt.Sprint(actual), OK: expected == actual}
}

func (r *Runner) thresholdChecks() []results.Check {
	snapshot := r.result.Metrics
	var checks []results.Check
	if snapshot.Requests > 0 {
		rate := float64(snapshot.Errors) / float64(snapshot.Requests)
		checks = append(checks, results.Check{
			Name:     "Request error rate",
			Expected: fmt.Sprintf("≤ %.2f%%", r.scenario.Thresholds.MaxErrorRate*100),
			Actual:   fmt.Sprintf("%.2f%% (%d of %d)", rate*100, snapshot.Errors, snapshot.Requests),
			OK:       rate <= r.scenario.Thresholds.MaxErrorRate,
		})
	}
	for op, limit := range r.scenario.Thresholds.P95Ms {
		check := results.Check{Name: "p95 " + op, Expected: fmt.Sprintf("≤ %d ms", limit), Actual: "no calls"}
		for _, summary := range snapshot.Ops {
			if summary.Name == op {
				check.Actual = fmt.Sprintf("%.0f ms", summary.P95Ms)
				check.OK = summary.P95Ms <= float64(limit)
			}
		}
		checks = append(checks, check)
	}
	return checks
}
