package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/eds"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

const (
	retryEvery   = 15 * time.Second
	downloadLead = 30 * time.Minute
)

func eachCentre(ctx context.Context, centres []*sittingCentre, fn func(context.Context, *sittingCentre) error) error {
	var wg sync.WaitGroup
	errs := make([]error, len(centres))
	for i, centre := range centres {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx, centre); err != nil {
				errs[i] = fmt.Errorf("%s: %w", centre.Code, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// ECS hands a centre only today's exam day, so each day is downloaded on that day.
func (r *Runner) downloadDay(ctx context.Context, date string) error {
	day := r.sessionsOn(date)
	first := day[0].slot.Start
	at := first.Add(-downloadLead)
	if midnight := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, first.Location()); at.Before(midnight) {
		at = midnight
	}
	if wait := time.Until(at); wait > 0 {
		r.logf("   %s is downloaded at %s; waiting %s", date, at.Format("2006-01-02 15:04"), wait.Round(time.Second))
	}
	if err := waitUntil(ctx, at); err != nil {
		return err
	}
	for _, centre := range r.centres {
		if err := eds.DownloadExam(ctx, centre.serverURL, centre.code, centre.password, r.recorder); err != nil {
			return fmt.Errorf("download for %s: %w", centre.code, err)
		}
		r.logf("   %s: exam downloaded to %s", centre.code, centre.serverURL)
	}
	codesLoaded := map[string]bool{}
	for i, centre := range r.centres {
		admin, err := eds.NewAdmin(ctx, centre.serverURL, centre.code, centre.password, r.recorder)
		if err != nil {
			return err
		}
		centre.admin = admin
		if !codesLoaded[centre.serverURL] {
			if err := admin.DownloadOperationCodes(ctx); err != nil {
				return fmt.Errorf("operation codes on %s: %w", centre.serverURL, err)
			}
			codesLoaded[centre.serverURL] = true
			r.logf("   operation codes downloaded to %s", centre.serverURL)
		}
		for _, session := range day {
			found, err := admin.FindSession(ctx, session.code)
			if err != nil {
				return err
			}
			if found == nil {
				return fmt.Errorf("session %s is not on %s for %s after download", session.code, centre.serverURL, centre.code)
			}
			sitting := session.centres[i]
			sitting.Admin = admin
			sitting.SessionID = found.ID
			sitting.result.SessionStatus = found.Status
		}
	}
	return nil
}

func (r *Runner) sessionsOn(date string) []*sessionRun {
	var day []*sessionRun
	for _, session := range r.sessions {
		if session.result.Date == date {
			day = append(day, session)
		}
	}
	return day
}

func (r *Runner) openSession(ctx context.Context, session *sessionRun) error {
	deadline := session.slot.Start.Add(30 * time.Minute)
	if wait := time.Until(session.slot.Start); wait > 0 {
		r.logf("   %s starts at %s %s; waiting %s", session.spec.Name, session.result.Date, session.result.Start, wait.Round(time.Second))
	}
	if err := waitUntil(ctx, session.slot.Start); err != nil {
		return err
	}
	return eachCentre(ctx, session.centres, func(ctx context.Context, centre *sittingCentre) error {
		status := centre.result.SessionStatus
		if status == "NOT_STARTED" {
			if err := r.retry(ctx, deadline, centre.Code+" activate", func() error { return centre.Admin.Activate(ctx, centre.SessionID) }); err != nil {
				return err
			}
			status = "ACTIVATED"
		}
		if status != "IN_PROGRESS" {
			if err := r.retry(ctx, deadline, centre.Code+" start", func() error { return centre.Admin.Start(ctx, centre.SessionID, r.startCode) }); err != nil {
				return err
			}
		}
		centre.result.SessionStatus = "IN_PROGRESS"
		r.logf("   %s: %s started", centre.Code, session.code)

		codes, err := centre.Admin.OperationCodes(ctx, centre.SessionID)
		if err != nil {
			return fmt.Errorf("operation codes: %w", err)
		}
		if len(codes.Malpractices) == 0 || len(codes.Reschedules) == 0 {
			return errors.New("EDS has no malpractice or reschedule codes")
		}
		centre.MalpracticeCode = pickCode(codes.Malpractices, "J")
		centre.RescheduleCode = pickCode(codes.Reschedules, "CENTER_COMPUTERS")
		return nil
	})
}

func pickCode(codes []eds.OperationCode, preferred string) string {
	for _, code := range codes {
		if code.Code == preferred {
			return code.ID
		}
	}
	return codes[0].ID
}

func waitUntil(ctx context.Context, at time.Time) error {
	// Timers stop while the computer sleeps, so the wall clock is checked again after each nap.
	for {
		left := time.Until(at.Round(0))
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, 30*time.Second)):
		}
	}
}

func (r *Runner) retry(ctx context.Context, deadline time.Time, label string, call func() error) error {
	lastMessage := ""
	for {
		err := call()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: %w", label, err)
		}
		if message := err.Error(); message != lastMessage {
			r.logf("   %s not allowed yet (%s); retrying", label, message)
			lastMessage = message
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryEvery):
		}
	}
}

func (r *Runner) sit(ctx context.Context, session *sessionRun) error {
	env := &sim.Environment{
		Recorder:        r.recorder,
		Board:           session.board,
		Correct:         r.correct,
		SecureBrowser:   r.scenario.SecureBrowser(),
		ClientVersion:   r.scenario.Exam.ClientVersion,
		DisconnectGrace: time.Duration(r.scenario.Behaviour.DisconnectGraceSeconds) * time.Second,
		AllowChrome: func(ctx context.Context, registrationNumber string) error {
			return r.allowChrome(ctx, session.code, registrationNumber, "Simulated: Secure Browser crashed during the exam.")
		},
		Proctoring:      r.scenario.Exam.Proctoring.Enabled,
		SuspiciousShare: r.scenario.Exam.Proctoring.SuspiciousShare,
	}
	stopWatching := r.watch(session.board)
	defer stopWatching()

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, centre := range session.centres {
		for _, plan := range centre.plans {
			switch plan.Profile {
			case scenario.Absent:
				session.board.Enter(sim.StateAbsent)
				continue
			case scenario.Rescheduled:
				if err := reschedule(ctx, centre, plan); err != nil {
					r.recorder.Problem(plan.RegistrationNumber, "reschedule", err)
				} else {
					session.board.Enter(sim.StateRescheduled)
					session.board.Count("rescheduled")
				}
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				socket, err := sim.Sit(ctx, env, &centre.Centre, plan)
				if err == nil && socket != nil {
					mu.Lock()
					session.stillWriting = append(session.stillWriting, socket)
					mu.Unlock()
				}
			}()
		}
	}
	r.logf("   %d candidates sitting across %d centres over about %.0f minutes", session.sitters(), len(session.centres), r.scenario.Behaviour.PaceMinutes)
	wg.Wait()
	return ctx.Err()
}

func reschedule(ctx context.Context, centre *sittingCentre, plan sim.Plan) error {
	id, err := centre.Admin.FindCandidateID(ctx, centre.SessionID, plan.RegistrationNumber)
	if err != nil {
		return err
	}
	return centre.Admin.Reschedule(ctx, centre.SessionID, id, centre.RescheduleCode)
}

func (s *sessionRun) sitters() int {
	total := 0
	for _, centre := range s.centres {
		for _, plan := range centre.plans {
			if plan.Profile != scenario.Absent && plan.Profile != scenario.Rescheduled {
				total++
			}
		}
	}
	return total
}

func (r *Runner) watch(board *sim.Board) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		sample := time.NewTicker(5 * time.Second)
		progress := time.NewTicker(30 * time.Second)
		defer sample.Stop()
		defer progress.Stop()
		for {
			select {
			case <-stop:
				r.recorder.Sample(board.States())
				return
			case <-sample.C:
				r.recorder.Sample(board.States())
			case <-progress.C:
				states := board.States()
				snapshot := r.recorder.Snapshot()
				r.logf("   writing %d · submitted %d · failed %d · waiting %d · requests %d (errors %d)",
					states[sim.StateWriting], states[sim.StateSubmitted], states[sim.StateFailed],
					states[sim.StateWaiting]+states[sim.StateSigningIn], snapshot.Requests, snapshot.Errors)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func (r *Runner) endSession(ctx context.Context, session *sessionRun) error {
	if len(session.stillWriting) > 0 {
		hold := time.Duration(r.scenario.Behaviour.StillWritingHoldSeconds) * time.Second
		r.logf("   %d candidates still writing; ending in %s", len(session.stillWriting), hold)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(hold):
		}
	}
	err := eachCentre(ctx, session.centres, func(ctx context.Context, centre *sittingCentre) error {
		if err := centre.Admin.End(ctx, centre.SessionID); err != nil {
			return fmt.Errorf("end session: %w", err)
		}
		found, err := centre.Admin.FindSession(ctx, session.code)
		if err == nil && found != nil {
			centre.result.SessionStatus = found.Status
		}
		r.logf("   %s: %s ended (%s)", centre.Code, session.code, centre.result.SessionStatus)
		return nil
	})
	time.Sleep(2 * time.Second)
	for _, socket := range session.stillWriting {
		socket.Close()
	}
	return err
}

func (r *Runner) uploadProctoring(ctx context.Context, session *sessionRun, centre *sittingCentre) error {
	if !r.scenario.Exam.Proctoring.Enabled {
		return nil
	}
	label := centre.Code + " proctoring upload"
	if err := r.retry(ctx, time.Now().Add(3*time.Minute), label, func() error { return centre.Admin.UploadProctoring(ctx, centre.SessionID) }); err != nil {
		return err
	}
	r.logf("   %s: %s proctoring data uploaded", centre.Code, session.code)
	return nil
}

var finalUploadStages = []string{"COMPLETED", "PARTIAL", "FAILED", "INTERRUPTED"}

func (r *Runner) upload(ctx context.Context, session *sessionRun) error {
	return eachCentre(ctx, session.centres, func(ctx context.Context, centre *sittingCentre) error {
		startBy := time.Now().Add(3 * time.Minute)
		if err := r.retry(ctx, startBy, centre.Code+" upload", func() error { return centre.Admin.StartUpload(ctx, centre.SessionID) }); err != nil {
			return err
		}
		giveUp := time.Now().Add(20 * time.Minute)
		lastStage := ""
		for {
			upload, err := centre.Admin.UploadStatus(ctx, centre.SessionID)
			if err != nil {
				return fmt.Errorf("upload status: %w", err)
			}
			if upload.Stage != lastStage && slices.Contains(finalUploadStages, upload.Stage) {
				r.logf("   %s: %s upload %s (%d/%d parts)", centre.Code, session.code, upload.Stage, upload.Parts.Acked, upload.Parts.Total)
			}
			lastStage = upload.Stage
			centre.result.Upload = upload.Stage
			if slices.Contains(finalUploadStages, upload.Stage) {
				if upload.Stage != "COMPLETED" {
					return fmt.Errorf("upload ended %s (%d of %d parts acknowledged)", upload.Stage, upload.Parts.Acked, upload.Parts.Total)
				}
				return r.uploadProctoring(ctx, session, centre)
			}
			if time.Now().After(giveUp) {
				return fmt.Errorf("upload still %s after 20 minutes", upload.Stage)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
	})
}
