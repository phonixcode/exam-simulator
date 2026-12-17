package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/ecs"
	"github.com/MorgenExamV2/exam-simulator/internal/results"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

const (
	downloadWorkers = 8
	statusEvery     = 5 * time.Second
)

var finalGradingStatuses = []string{"COMPLETED", "PARTIAL", "FAILED", "CANCELLED"}

type loadQuestion struct {
	id      string
	options []string
}

type loadPackage struct {
	centre    *centreRun
	session   *sessionRun
	sitting   *sittingCentre
	syncID    string
	revision  string
	examID    string
	examDayID string
	ecsID     string
	centreID  string
	version   int
	minutes   int
	members   []ecs.PackageCandidate
	result    *results.PackageResult
}

type loadRun struct {
	once      sync.Once
	questions map[string][]loadQuestion
	packages  []*loadPackage
	uploaded  atomic.Int32
	ingested  atomic.Int32
	graded    atomic.Int32
}

func (r *Runner) downloadPackages(ctx context.Context) error {
	r.load = &loadRun{}
	downloads := make([]*ecs.CentrePackage, len(r.centres))
	jobs := make(chan int)
	errs := make([]error, len(r.centres))
	var wg sync.WaitGroup
	for range min(downloadWorkers, len(r.centres)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				centre := r.centres[i]
				pkg, err := r.ecs.DownloadCentre(ctx, centre.code, centre.password)
				if err != nil {
					errs[i] = fmt.Errorf("%s: %w", centre.code, err)
					continue
				}
				r.load.once.Do(func() { r.setQuestions(pkg.Subjects) })
				pkg.Subjects = nil
				downloads[i] = pkg
			}
		}()
	}
	for i := range r.centres {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}

	candidates := 0
	for i, centre := range r.centres {
		pkg := downloads[i]
		for _, session := range r.sessions {
			pkgSession := -1
			for k, s := range pkg.Sessions {
				if s.Code == session.code {
					pkgSession = k
				}
			}
			if pkgSession < 0 {
				return fmt.Errorf("%s: session %s is not in the centre's package", centre.code, session.code)
			}
			s := pkg.Sessions[pkgSession]
			lp := &loadPackage{
				centre: centre, session: session, sitting: session.centres[i],
				syncID:   fmt.Sprintf("eds:%s:%s:%s", centre.code, pkg.Exam.ID, s.ID),
				revision: ecs.NewRevision(),
				examID:   pkg.Exam.ID, examDayID: pkg.ExamDay.ID, ecsID: s.ID, centreID: s.SessionCenterID,
				version: s.ContentVersion, minutes: s.DurationInMinutes,
				result: &results.PackageResult{Centre: centre.code, Session: session.code},
			}
			for _, candidate := range pkg.Candidates {
				if candidate.SessionID == s.ID {
					lp.members = append(lp.members, candidate)
				}
			}
			lp.result.Candidates = len(lp.members)
			candidates += len(lp.members)
			r.load.packages = append(r.load.packages, lp)
		}
	}
	r.logf("   %d centre packages downloaded: %d session packages, %d candidates, %d papers", len(r.centres), len(r.load.packages), candidates, len(r.load.questions))
	return nil
}

func (r *Runner) setQuestions(subjects []ecs.PackageSubject) {
	questions := map[string][]loadQuestion{}
	for _, subject := range subjects {
		for _, question := range subject.Questions {
			if question.DeliveryVisible != nil && !*question.DeliveryVisible {
				continue
			}
			if len(question.QuestionPayload.Options) == 0 {
				continue
			}
			q := loadQuestion{id: question.ID}
			for _, option := range question.QuestionPayload.Options {
				q.options = append(q.options, option.ID)
			}
			questions[subject.ID] = append(questions[subject.ID], q)
		}
	}
	r.load.questions = questions
}

func (r *Runner) uploadAndGrade(ctx context.Context) error {
	settings := r.scenario.Upload
	concurrency := settings.Concurrency
	if concurrency == 0 {
		concurrency = len(r.centres)
	}
	spread := time.Duration(settings.SpreadMinutes * float64(time.Minute))
	random := rand.New(rand.NewPCG(uint64(r.scenario.Behaviour.Seed), 11))
	offsets := make([]time.Duration, len(r.centres))
	for i := range offsets {
		if spread > 0 {
			offsets[i] = time.Duration(random.Float64() * float64(spread))
		}
	}
	pattern := "burst: every centre at once"
	if spread > 0 {
		pattern = fmt.Sprintf("spread over %s", spread)
	}
	r.logf("   %d packages from %d centres, %s, at most %d centres uploading at a time, %d candidates per part", len(r.load.packages), len(r.centres), pattern, concurrency, settings.PartSize)

	byCentre := map[*centreRun][]*loadPackage{}
	for _, lp := range r.load.packages {
		byCentre[lp.centre] = append(byCentre[lp.centre], lp)
	}
	stop := r.watchLoad()
	defer stop()

	slots := make(chan struct{}, concurrency)
	gradeTimeout := time.Duration(settings.GradeTimeoutMinutes) * time.Minute
	started := time.Now()
	var wg sync.WaitGroup
	for i, centre := range r.centres {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := waitUntil(ctx, started.Add(offsets[i])); err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			for _, lp := range byCentre[centre] {
				if err := r.sendPackage(ctx, lp); err != nil {
					lp.result.Error = err.Error()
					r.recorder.Problem(lp.syncID, "upload", err)
				}
			}
			<-slots
			var followers sync.WaitGroup
			for _, lp := range byCentre[centre] {
				if lp.result.Error != "" {
					continue
				}
				followers.Add(1)
				go func() {
					defer followers.Done()
					if err := r.followPackage(ctx, lp, gradeTimeout); err != nil {
						lp.result.Error = err.Error()
						r.recorder.Problem(lp.syncID, "grading", err)
					}
				}()
			}
			followers.Wait()
		}()
	}
	wg.Wait()
	r.summariseLoad(concurrency)
	return ctx.Err()
}

func (r *Runner) sendPackage(ctx context.Context, lp *loadPackage) error {
	parts, manifest, err := r.buildParts(lp)
	if err != nil {
		return err
	}
	lp.result.StartedAt = r.recorder.Since()
	begin := time.Now()
	code, password := lp.centre.code, lp.centre.password
	if err := r.ecs.RegisterUpload(ctx, code, password, lp.syncID, lp.revision, manifest); err != nil {
		return fmt.Errorf("register: %w", err)
	}
	for i, part := range parts {
		if err := r.ecs.PutPart(ctx, code, password, lp.syncID, lp.revision, i+1, part); err != nil {
			return fmt.Errorf("part %d: %w", i+1, err)
		}
	}
	lp.result.UploadSeconds = time.Since(begin).Seconds()
	r.load.uploaded.Add(1)
	return nil
}

func (r *Runner) followPackage(ctx context.Context, lp *loadPackage, timeout time.Duration) error {
	begin := time.Now().Add(-time.Duration(lp.result.UploadSeconds * float64(time.Second)))
	giveUp := time.Now().Add(timeout)
	ingested := false
	for {
		status, err := r.ecs.UploadStatus(ctx, lp.centre.code, lp.centre.password, lp.syncID, lp.revision)
		if err == nil {
			lp.result.UploadStatus = status.Status
			lp.result.Accepted = status.Candidates.Accepted
			lp.result.Rejected = status.Candidates.Rejected
			if status.Final && !ingested {
				ingested = true
				lp.result.IngestSeconds = time.Since(begin).Seconds()
				r.load.ingested.Add(1)
				if status.Status != "INGESTED" && status.Status != "INGESTED_PARTIAL" {
					return fmt.Errorf("upload ended %s: %s", status.Status, status.Error)
				}
			}
			if status.Grading != nil {
				lp.result.GradingStatus = status.Grading.Status
				lp.result.Graded = status.Grading.ProcessedCandidates
				if slices.Contains(finalGradingStatuses, status.Grading.Status) {
					lp.result.GradeSeconds = time.Since(begin).Seconds()
					r.load.graded.Add(1)
					if status.Grading.Status != "COMPLETED" {
						return fmt.Errorf("grading ended %s: %s", status.Grading.Status, status.Grading.Error)
					}
					return nil
				}
			}
		}
		if time.Now().After(giveUp) {
			return fmt.Errorf("not graded after %s (upload %s, grading %s)", timeout, lp.result.UploadStatus, lp.result.GradingStatus)
		}
		if err := waitUntil(ctx, time.Now().Add(statusEvery)); err != nil {
			return err
		}
	}
}

func (r *Runner) watchLoad() func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	total := len(r.load.packages)
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				snapshot := r.recorder.Snapshot()
				r.logf("   uploaded %d/%d · ingested %d · graded %d · requests %d (errors %d)",
					r.load.uploaded.Load(), total, r.load.ingested.Load(), r.load.graded.Load(), snapshot.Requests, snapshot.Errors)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func (r *Runner) summariseLoad(concurrency int) {
	summary := &results.UploadLoad{
		Mode:        "burst",
		Centres:     len(r.centres),
		Concurrency: concurrency,
		PartSize:    r.scenario.Upload.PartSize,
	}
	if r.scenario.Upload.SpreadMinutes > 0 {
		summary.Mode = fmt.Sprintf("spread over %.0f min", r.scenario.Upload.SpreadMinutes)
	}
	var grade []float64
	summary.FirstUploadAt = -1
	for _, lp := range r.load.packages {
		p := lp.result
		summary.Candidates += p.Candidates
		summary.Packages = append(summary.Packages, *p)
		if p.UploadSeconds == 0 {
			continue
		}
		if summary.FirstUploadAt < 0 || p.StartedAt < summary.FirstUploadAt {
			summary.FirstUploadAt = p.StartedAt
		}
		summary.LastUploadedAt = max(summary.LastUploadedAt, p.StartedAt+p.UploadSeconds)
		if p.GradeSeconds > 0 {
			summary.LastGradedAt = max(summary.LastGradedAt, p.StartedAt+p.GradeSeconds)
			grade = append(grade, p.GradeSeconds-p.UploadSeconds)
		}
	}
	summary.FirstUploadAt = max(summary.FirstUploadAt, 0)
	if summary.LastGradedAt > 0 {
		summary.DrainSeconds = summary.LastGradedAt - summary.LastUploadedAt
	}
	sort.Float64s(grade)
	if len(grade) > 0 {
		summary.GradeP50Seconds = grade[len(grade)/2]
		summary.GradeP95Seconds = grade[min(len(grade)-1, len(grade)*95/100)]
		summary.GradeMaxSeconds = grade[len(grade)-1]
	}
	r.result.Uploads = summary

	uploaded, graded, accepted, processed, present := 0, 0, 0, 0, 0
	for _, p := range summary.Packages {
		present += p.Candidates - p.Absent
		if p.UploadSeconds > 0 {
			uploaded++
		}
		if p.GradingStatus == "COMPLETED" {
			graded++
		}
		accepted += p.Accepted
		processed += p.Graded
	}
	total := len(summary.Packages)
	r.result.Checks = append(r.result.Checks,
		count("Packages uploaded", total, uploaded),
		count("Packages graded", total, graded),
		count("Candidates accepted by ECS", summary.Candidates, accepted),
		count("Candidates graded (absent ones are not)", present, processed),
	)
	r.logf("   uploads ran %s–%s; last package graded at %s (%s after the last upload)",
		clock(summary.FirstUploadAt), clock(summary.LastUploadedAt), clock(summary.LastGradedAt), clock(summary.DrainSeconds))
	r.logf("   upload to graded per package: p50 %s · p95 %s · max %s",
		clock(summary.GradeP50Seconds), clock(summary.GradeP95Seconds), clock(summary.GradeMaxSeconds))
}

func clock(seconds float64) string {
	return time.Duration(seconds * float64(time.Second)).Round(time.Second).String()
}

func (r *Runner) buildParts(lp *loadPackage) ([][]byte, ecs.UploadManifest, error) {
	plans := map[string]sim.Plan{}
	for _, plan := range lp.sitting.plans {
		plans[plan.RegistrationNumber] = plan
	}
	now := time.Now().UTC()
	startedAt := now.Add(-time.Duration(lp.minutes) * time.Minute)
	session := map[string]any{
		"edsSessionId":           "sim-" + lp.centreID,
		"ecsSessionId":           lp.ecsID,
		"ecsExamSessionCenterId": lp.centreID,
		"status":                 "COMPLETED",
		"startedAt":              iso(startedAt),
		"completedAt":            iso(now),
		"technicalIssues":        []any{},
	}
	scope := map[string]any{"ecsSessionId": lp.ecsID, "ecsExamSessionCenterId": lp.centreID}
	if lp.version > 0 {
		session["contentVersion"] = lp.version
		scope["contentVersion"] = lp.version
	}
	exam := map[string]any{"ecsExamId": lp.examID, "ecsExamDayId": lp.examDayID}
	manifest := ecs.UploadManifest{
		SourceServerTime:      iso(now),
		Center:                map[string]any{"centerCode": lp.centre.code},
		Exam:                  exam,
		Session:               scope,
		CandidateCount:        len(lp.members),
		PackageCandidateCount: len(lp.members),
	}

	size := r.scenario.Upload.PartSize
	var parts [][]byte
	for start := 0; start == 0 || start < len(lp.members); start += size {
		members := lp.members[start:min(start+size, len(lp.members))]
		candidates := make([]map[string]any, len(members))
		for i, member := range members {
			plan := plans[member.RegistrationNumber]
			if plan.Profile == scenario.Absent {
				lp.result.Absent++
			}
			candidates[i] = r.candidatePayload(member, plan, lp.minutes, startedAt, now)
		}
		document := map[string]any{
			"syncPackageId":         lp.syncID,
			"sourceServerTime":      iso(now),
			"center":                map[string]any{"centerCode": lp.centre.code},
			"exam":                  map[string]any{"ecsExamId": lp.examID, "ecsExamDayId": lp.examDayID, "status": "COMPLETED", "completedAt": iso(now)},
			"session":               session,
			"candidateCount":        len(members),
			"packageCandidateCount": len(lp.members),
			"candidates":            candidates,
		}
		raw, err := json.Marshal(document)
		if err != nil {
			return nil, manifest, err
		}
		var zipped bytes.Buffer
		writer := gzip.NewWriter(&zipped)
		writer.Write(raw)
		if err := writer.Close(); err != nil {
			return nil, manifest, err
		}
		digest := sha256.Sum256(zipped.Bytes())
		parts = append(parts, zipped.Bytes())
		manifest.Parts = append(manifest.Parts, ecs.ManifestPart{
			Index: len(parts), SHA256: hex.EncodeToString(digest[:]), Size: zipped.Len(), CandidateCount: len(members),
		})
		lp.result.Bytes += zipped.Len()
		if len(lp.members) == 0 {
			break
		}
	}
	lp.result.Parts = len(parts)
	return parts, manifest, nil
}

func (r *Runner) candidatePayload(member ecs.PackageCandidate, plan sim.Plan, minutes int, startedAt, now time.Time) map[string]any {
	candidate := map[string]any{
		"edsCandidateId":     "sim-" + member.ID,
		"ecsExamCandidateId": member.ID,
		"registrationNumber": member.RegistrationNumber,
		"status":             "ABSENT",
		"biometricVerified":  false,
		"attempts":           []any{},
		"malpracticeReports": []any{},
		"rescheduleReports":  []any{},
	}
	if plan.Profile == scenario.Absent {
		return candidate
	}
	random := rand.New(rand.NewPCG(plan.Seed, 3))
	ability := plan.Ability
	if ability == 0 {
		ability = 0.6
	}
	answeredShare := 0.85 + random.Float64()*0.15
	var answers []map[string]any
	for _, subject := range member.Subjects {
		for _, question := range r.load.questions[subject.ExamSubjectID] {
			if random.Float64() > answeredShare {
				continue
			}
			answeredAt := iso(startedAt.Add(time.Duration(random.Float64() * float64(minutes) * float64(time.Minute))))
			answers = append(answers, map[string]any{
				"edsAnswerId":      "sim-" + member.ID + "-" + question.id,
				"ecsQuestionId":    question.id,
				"selectedOptionId": r.chooseOption(question, random.Float64() < ability, random),
				"status":           "ANSWERED",
				"revision":         1,
				"answeredAt":       answeredAt,
				"lastSavedAt":      answeredAt,
			})
		}
	}
	allocated := minutes * 60
	spent := int(float64(allocated) * (0.6 + random.Float64()*0.35))
	submittedAt := iso(startedAt.Add(time.Duration(spent) * time.Second))
	candidate["status"] = "SUBMITTED"
	candidate["biometricStatus"] = "UNCONSIDERED"
	candidate["signedInAt"] = iso(startedAt.Add(-2 * time.Minute))
	candidate["startedAt"] = iso(startedAt)
	candidate["submittedAt"] = submittedAt
	candidate["attempts"] = []any{map[string]any{
		"edsAttemptId":       "sim-" + member.ID + "-1",
		"attemptNo":          1,
		"status":             "SUBMITTED",
		"allocatedSeconds":   allocated,
		"remainingSeconds":   allocated - spent,
		"timeSpentInSeconds": spent,
		"totalAnswered":      len(answers),
		"startedAt":          iso(startedAt),
		"submittedAt":        submittedAt,
		"disconnectCount":    0,
		"pauseCount":         0,
		"totalPausedSeconds": 0,
		"reloginCount":       0,
		"ipAddresses":        []string{fmt.Sprintf("10.20.%d.%d", plan.Seat/200, plan.Seat%200+10)},
		"answers":            answers,
	}}
	return candidate
}

func (r *Runner) chooseOption(question loadQuestion, correct bool, random *rand.Rand) string {
	var right, wrong []string
	for _, option := range question.options {
		if r.correct[option] {
			right = append(right, option)
		} else {
			wrong = append(wrong, option)
		}
	}
	if (correct && len(right) > 0) || len(wrong) == 0 {
		return right[random.IntN(len(right))]
	}
	return wrong[random.IntN(len(wrong))]
}

func iso(at time.Time) string {
	return at.UTC().Format(time.RFC3339Nano)
}
