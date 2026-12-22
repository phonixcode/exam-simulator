package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/ecs"
	"github.com/MorgenExamV2/exam-simulator/internal/eds"
	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
	"github.com/MorgenExamV2/exam-simulator/internal/report"
	"github.com/MorgenExamV2/exam-simulator/internal/results"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

type Runner struct {
	scenario *scenario.Scenario
	recorder *metrics.Recorder
	ecs      *ecs.Client
	out      io.Writer
	dir      string
	result   *results.Result

	runTag         string
	examSubjectIDs []string
	subjectNumbers map[string]int
	startCode      string
	centres        []*centreRun
	sessions       []*sessionRun
	correct        map[string]bool
	load           *loadRun
}

type centreRun struct {
	code      string
	serverURL string
	network   int
	password  string
	created   bool
	admin     *eds.Admin
	result    *results.CentreResult
}

type sessionRun struct {
	spec         scenario.Session
	code         string
	slot         scenario.Slot
	board        *sim.Board
	centres      []*sittingCentre
	result       *results.SessionResult
	stillWriting []*eds.ExamSocket
}

type sittingCentre struct {
	sim.Centre
	plans  []sim.Plan
	result *results.SessionCentre
}

func New(s *scenario.Scenario, out io.Writer) *Runner {
	recorder := metrics.New()
	tag := runTag()
	return &Runner{
		scenario:       s,
		recorder:       recorder,
		ecs:            ecs.New(s.ECS.URL, s.ECS.Email, s.ECS.Password, recorder),
		out:            out,
		dir:            filepath.Join(s.OutputDir, time.Now().Format("20060102-150405")+"-"+tag),
		runTag:         tag,
		subjectNumbers: map[string]int{},
		result: &results.Result{
			Scenario: s.Name,
			RunTag:   tag,
			ECSURL:   s.ECS.URL,
			Format:   s.Exam.Format,
			Delivery: s.Exam.DeliveryMethod,
			TimeTrap: s.Exam.TimeTrapMinutes,
			Files:    map[string]string{},
		},
	}
}

func (r *Runner) Run(ctx context.Context) (*results.Result, error) {
	r.result.StartedAt = time.Now()
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return nil, err
	}
	r.logf("Run %s: %s", r.runTag, r.scenario.Name)
	r.logf("Output: %s", r.dir)

	failure := r.runPhases(ctx, []phase{
		{"Check servers", r.preflight},
		{"Set up exam in ECS", r.setupExam},
		{"Load answer keys", r.loadAnswerKeys},
	})
	if r.scenario.Mode == scenario.ModeSetup {
		r.closeOut(failure)
		return r.result, r.writeOutputs()
	}
	if r.scenario.Mode == scenario.ModeUpload {
		if failure == nil {
			failure = r.runPhases(ctx, []phase{
				{"Download centre packages from ECS", r.downloadPackages},
				{"Upload to ECS and wait for grading", r.uploadAndGrade},
			})
		}
		r.closeOut(failure)
		return r.result, r.writeOutputs()
	}
	downloaded := ""
	for _, session := range r.sessions {
		if failure != nil {
			break
		}
		var phases []phase
		if date := session.result.Date; date != downloaded {
			downloaded = date
			phases = append(phases, phase{"Download " + date + " to EDS", func(ctx context.Context) error { return r.downloadDay(ctx, date) }})
		}
		label := session.spec.Name
		failure = r.runPhases(ctx, append(phases, []phase{
			{label + ": start", func(ctx context.Context) error { return r.openSession(ctx, session) }},
			{label + ": candidates sit", func(ctx context.Context) error { return r.sit(ctx, session) }},
			{label + ": end", func(ctx context.Context) error { return r.endSession(ctx, session) }},
			{label + ": upload to ECS", func(ctx context.Context) error { return r.upload(ctx, session) }},
		}...))
	}
	if failure == nil {
		failure = r.runPhases(ctx, []phase{{"Verify in ECS", r.verify}})
	}
	r.closeOut(failure)
	return r.result, r.writeOutputs()
}

type phase struct {
	name string
	run  func(context.Context) error
}

func (r *Runner) runPhases(ctx context.Context, phases []phase) error {
	for _, p := range phases {
		if err := r.phase(ctx, p.name, p.run); err != nil {
			r.result.StopReason = fmt.Sprintf("%s: %v", p.name, err)
			return err
		}
	}
	return nil
}

func (r *Runner) phase(ctx context.Context, name string, run func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.logf("== %s", name)
	at := r.recorder.Since()
	started := time.Now()
	err := run(ctx)
	phase := results.Phase{Name: name, At: at, Seconds: time.Since(started).Seconds(), OK: err == nil}
	if err != nil {
		phase.Error = err.Error()
		r.logf("   FAILED: %v", err)
	}
	r.result.Phases = append(r.result.Phases, phase)
	return err
}

func (r *Runner) closeOut(failure error) {
	r.result.FinishedAt = time.Now()
	r.result.Tally = map[string]int{}
	r.result.Sessions = nil
	for _, session := range r.sessions {
		session.result.Tally = session.board.Tally()
		session.result.Centres = nil
		for _, centre := range session.centres {
			session.result.Centres = append(session.result.Centres, *centre.result)
		}
		for event, count := range session.result.Tally {
			r.result.Tally[event] += count
		}
		r.result.Sessions = append(r.result.Sessions, *session.result)
	}
	r.result.Centres = nil
	for _, centre := range r.centres {
		r.result.Centres = append(r.result.Centres, *centre.result)
	}
	r.result.Metrics = r.recorder.Snapshot()
	r.result.Checks = append(r.result.Checks, r.thresholdChecks()...)
	passed := failure == nil
	for _, check := range r.result.Checks {
		passed = passed && check.OK
	}
	r.result.Passed = passed
	if errors.Is(failure, context.Canceled) {
		r.result.StopReason = "stopped by user"
	}
}

func (r *Runner) writeOutputs() error {
	raw, err := json.MarshalIndent(r.result, "", "  ")
	if err != nil {
		return err
	}
	resultPath := filepath.Join(r.dir, "result.json")
	if err := os.WriteFile(resultPath, raw, 0o644); err != nil {
		return err
	}
	reportPath := filepath.Join(r.dir, "report.html")
	page, err := report.Render(r.result)
	if err != nil {
		return err
	}
	if err := os.WriteFile(reportPath, page, 0o644); err != nil {
		return err
	}
	r.result.Files["result"] = resultPath
	r.result.Files["report"] = reportPath

	verdict := "PASSED"
	if !r.result.Passed {
		verdict = "FAILED"
	}
	r.logf("== %s in %s", verdict, r.result.FinishedAt.Sub(r.result.StartedAt).Round(time.Second))
	for _, check := range r.result.Checks {
		if !check.OK {
			r.logf("   check failed: %s (expected %s, got %s)", check.Name, check.Expected, check.Actual)
		}
	}
	r.logf("Report: %s", reportPath)
	return nil
}

func (r *Runner) logf(format string, args ...any) {
	elapsed := time.Duration(r.recorder.Since() * float64(time.Second)).Round(time.Second)
	fmt.Fprintf(r.out, "[%8s] %s\n", elapsed, fmt.Sprintf(format, args...))
}

func (r *Runner) writeFile(name string, content []byte) (string, error) {
	path := filepath.Join(r.dir, name)
	return path, os.WriteFile(path, content, 0o600)
}

func runTag() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 4)
	rand.Read(b)
	var tag strings.Builder
	for _, value := range b {
		tag.WriteByte(alphabet[int(value)%len(alphabet)])
	}
	return tag.String()
}
