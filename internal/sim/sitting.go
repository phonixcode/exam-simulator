package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/eds"
	"github.com/MorgenExamV2/exam-simulator/internal/httpx"
	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
)

type Centre struct {
	Code            string
	ServerURL       string
	Admin           *eds.Admin
	SessionID       string
	Network         int
	MalpracticeCode string
	RescheduleCode  string
	syncing         sync.Mutex
}

type Environment struct {
	Recorder        *metrics.Recorder
	Board           *Board
	Correct         map[string]bool
	SecureBrowser   bool
	ClientVersion   string
	DisconnectGrace time.Duration
	AllowChrome     func(ctx context.Context, registrationNumber string) error
	Proctoring      bool
	SuspiciousShare float64
}

type sitting struct {
	env        *Environment
	centre     *Centre
	plan       Plan
	random     *rand.Rand
	odd        *rand.Rand
	candidate  *eds.Candidate
	proctor    *proctor
	suspicious string
	socket     *eds.ExamSocket
}

func Sit(ctx context.Context, env *Environment, centre *Centre, plan Plan) (*eds.ExamSocket, error) {
	s := &sitting{
		env: env, centre: centre, plan: plan,
		random: rand.New(rand.NewPCG(plan.Seed, uint64(plan.Seat))),
		odd:    rand.New(rand.NewPCG(plan.Seed+1, uint64(plan.Seat))),
	}
	env.Board.Enter(StateWaiting)
	state := StateWaiting
	move := func(to string) {
		env.Board.Move(state, to)
		state = to
	}

	if err := pause(ctx, plan.StartDelay); err != nil {
		move(StateFailed)
		return nil, err
	}
	move(StateSigningIn)
	socket, err := s.run(ctx, func() { move(StateWriting) })
	switch {
	case err != nil:
		move(StateFailed)
		env.Recorder.Problem(plan.RegistrationNumber, "sitting", err)
		if s.socket != nil {
			s.socket.Close()
		}
		return nil, err
	case socket != nil:
		move(StateStillWriting)
	default:
		move(StateSubmitted)
	}
	return socket, nil
}

func (s *sitting) device(network int) eds.Device {
	seat := s.plan.Seat
	return eds.Device{
		IP:            fmt.Sprintf("10.%d.%d.%d", network%256, seat/200, seat%200+10),
		SecureBrowser: s.env.SecureBrowser && s.plan.Profile != scenario.Chrome,
		ClientVersion: s.env.ClientVersion,
	}
}

func (s *sitting) run(ctx context.Context, writing func()) (*eds.ExamSocket, error) {
	s.candidate = eds.NewCandidate(s.centre.ServerURL, s.device(s.centre.Network), s.env.Recorder)
	if err := s.signIn(ctx); err != nil {
		return nil, err
	}
	questions, err := s.candidate.Questions(ctx)
	if err != nil {
		return nil, fmt.Errorf("questions: %w", err)
	}
	if err := s.connect(ctx); err != nil {
		return nil, err
	}
	s.env.Board.Count("started")
	writing()
	if s.env.Proctoring {
		s.proctor = s.startProctoring(ctx)
		if s.proctor != nil && s.odd.Float64() < s.env.SuspiciousShare {
			s.suspicious = suspiciousKinds[s.odd.IntN(len(suspiciousKinds))]
			s.env.Board.Count("proctoring: " + s.suspicious)
		}
	}

	share := 0.85 + s.random.Float64()*0.15
	if s.plan.Profile == scenario.StillWriting {
		share = 0.6
	}
	toAnswer := questions[:int(math.Round(float64(len(questions))*share))]
	gap := s.plan.Duration / time.Duration(max(1, len(toAnswer)))
	halfway := len(toAnswer) / 2

	for index, question := range toAnswer {
		s.proctor.enter(question.ID)
		wait := time.Duration(float64(gap) * (0.5 + s.random.Float64()))
		if s.suspicious == Rushed && s.odd.Float64() < 0.7 {
			wait = time.Duration(600+s.odd.IntN(1800)) * time.Millisecond
		}
		if err := pause(ctx, wait); err != nil {
			return nil, err
		}
		if err := s.answer(ctx, question); err != nil {
			return nil, err
		}
		if index == halfway {
			if err := s.disrupt(ctx); err != nil {
				return nil, err
			}
			if err := s.proctor.misbehave(ctx, s.suspicious); err != nil {
				return nil, err
			}
		}
		s.proctor.tick(ctx)
	}
	s.proctor.finish(ctx)

	if s.plan.Profile == scenario.StillWriting {
		s.env.Board.Count("still writing at end")
		return s.socket, nil
	}
	if _, err := s.socket.Command(ctx, "ws.attempt.submit", "attempt.submit", map[string]any{}, "attempt.submitted"); err != nil {
		return nil, fmt.Errorf("submit: %w", err)
	}
	s.env.Board.Count("submitted")
	s.socket.Close()
	return nil, nil
}

func (s *sitting) signIn(ctx context.Context) error {
	if err := s.candidate.Login(ctx, s.plan.RegistrationNumber); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if err := s.candidate.StartExam(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	return nil
}

func (s *sitting) connect(ctx context.Context) error {
	socket, err := s.candidate.OpenSocket(ctx, func(socket *eds.ExamSocket, reason string) {
		if reason != "HEARTBEAT_TIMEOUT" {
			return
		}
		s.env.Board.Count("paused by heartbeat timeout")
		socket.Rejoin()
	})
	if err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	s.socket = socket
	return nil
}

func (s *sitting) answer(ctx context.Context, question eds.Question) error {
	select {
	case <-s.socket.Done():
		s.env.Board.Count("reconnected after drop")
		if err := s.connect(ctx); err != nil {
			return err
		}
	default:
	}
	response, ok := s.response(question)
	if !ok {
		s.env.Recorder.Problem(s.plan.RegistrationNumber, "cannot answer "+question.Type, question.ID)
		return nil
	}
	response["questionId"] = question.ID
	response["revision"] = 1
	response["status"] = "ANSWERED"
	if _, err := s.socket.Command(ctx, "ws.answer.save", "answer.save", response, "answer.saved"); err != nil {
		s.env.Recorder.Problem(s.plan.RegistrationNumber, "answer.save", err)
		return nil
	}
	s.env.Board.Count("answers: " + question.Type)
	return nil
}

func (s *sitting) response(question eds.Question) (map[string]any, bool) {
	knows := s.random.Float64() < s.plan.Ability
	switch {
	case question.Type == "MULTIPLE_RESPONSE":
		if len(question.Options) == 0 {
			return nil, false
		}
		var chosen []string
		for _, option := range question.Options {
			if (knows && s.env.Correct[option]) || (!knows && s.random.Float64() < 0.4) {
				chosen = append(chosen, option)
			}
		}
		if len(chosen) == 0 {
			chosen = []string{question.Options[s.random.IntN(len(question.Options))]}
		}
		return map[string]any{"answerJson": map[string]any{"version": 1, "selectedOptionIds": chosen}}, true
	case question.Type == "FILL_IN_THE_BLANK":
		return map[string]any{"answerText": fillerWords[s.random.IntN(len(fillerWords))]}, true
	case question.Type == "ESSAY":
		return map[string]any{"answerText": s.essay()}, true
	case len(question.Labels) > 0 && len(question.Slots) > 0:
		mapping := map[string]string{}
		for _, slot := range question.Slots {
			mapping[slot] = question.Labels[s.random.IntN(len(question.Labels))]
		}
		return map[string]any{"answerJson": map[string]any{"version": 1, "mapping": mapping}}, true
	case len(question.Options) > 0:
		choice := question.Options[s.random.IntN(len(question.Options))]
		if knows {
			for _, option := range question.Options {
				if s.env.Correct[option] {
					choice = option
					break
				}
			}
		}
		return map[string]any{"selectedOptionId": choice}, true
	}
	return nil, false
}

var fillerWords = []string{"photosynthesis", "democracy", "osmosis", "inflation", "federalism", "velocity", "12", "0.5", "Lagos", "1960"}

func (s *sitting) essay() string {
	sentences := []string{
		"The question raises several points that should be considered in turn.",
		"First, the historical background explains why the situation developed as it did.",
		"Second, the economic factors show the cost and benefit to the people involved.",
		"Third, examples from Nigeria and West Africa support this argument.",
		"In conclusion, the evidence shows that the statement is largely correct.",
	}
	var b strings.Builder
	for range 3 + s.random.IntN(6) {
		b.WriteString(sentences[s.random.IntN(len(sentences))])
		b.WriteByte(' ')
	}
	return strings.TrimSpace(b.String())
}

func (s *sitting) disrupt(ctx context.Context) error {
	admin, session := s.centre.Admin, s.centre.SessionID
	switch s.plan.Profile {
	case scenario.Disconnect:
		s.socket.Drop()
		s.env.Board.Count("disconnected")
		if err := pause(ctx, s.env.DisconnectGrace+12*time.Second); err != nil {
			return err
		}
		if err := s.connect(ctx); err != nil {
			return err
		}
		s.env.Board.Count("resumed after disconnect")
	case scenario.ComputerSwap:
		s.socket.Close()
		if err := admin.ReleaseIP(ctx, session, s.candidate.ID); err != nil {
			return fmt.Errorf("release IP: %w", err)
		}
		s.candidate.MoveTo(s.device(s.centre.Network + 100))
		if err := s.signIn(ctx); err != nil {
			return err
		}
		if err := s.connect(ctx); err != nil {
			return err
		}
		s.env.Board.Count("swapped computer")
	case scenario.Relogin:
		s.socket.Close()
		if err := admin.AllowRelogin(ctx, session, s.candidate.ID); err != nil {
			return fmt.Errorf("allow relogin: %w", err)
		}
		if err := s.signIn(ctx); err != nil {
			return err
		}
		if err := s.connect(ctx); err != nil {
			return err
		}
		s.env.Board.Count("logged in again")
	case scenario.Malpractice:
		if err := admin.ReportMalpractice(ctx, session, s.candidate.ID, s.centre.MalpracticeCode, "Simulated: phone found under the desk."); err != nil {
			return fmt.Errorf("malpractice: %w", err)
		}
		s.env.Board.Count("malpractice reported")
	case scenario.Infraction:
		if _, err := s.socket.Command(ctx, "ws.attempt.infraction", "attempt.infraction", map[string]any{"reason": "FOCUS_LOST"}); err != nil {
			s.env.Recorder.Problem(s.plan.RegistrationNumber, "attempt.infraction", err)
		}
		s.env.Board.Count("infraction")
	case scenario.BrowserCrash:
		return s.continueInChrome(ctx)
	}
	return nil
}

func (s *sitting) continueInChrome(ctx context.Context) error {
	admin, session := s.centre.Admin, s.centre.SessionID
	s.socket.Drop()
	s.env.Board.Count("secure browser crashed")
	chrome := s.candidate.Device()
	chrome.SecureBrowser = false
	s.candidate.MoveTo(chrome)

	var refused *httpx.StatusError
	if err := s.candidate.Login(ctx, s.plan.RegistrationNumber); !errors.As(err, &refused) || refused.Status != http.StatusForbidden {
		return fmt.Errorf("Chrome sign-in before the override: expected 403 Secure Browser required, got %v", err)
	}
	s.env.Board.Count("Chrome refused before override")

	if err := s.env.AllowChrome(ctx, s.plan.RegistrationNumber); err != nil {
		return fmt.Errorf("allow Chrome in ECS: %w", err)
	}
	s.centre.syncing.Lock()
	err := admin.SyncCandidates(ctx, session)
	s.centre.syncing.Unlock()
	if err != nil {
		return fmt.Errorf("sync candidates: %w", err)
	}
	if err := admin.AllowRelogin(ctx, session, s.candidate.ID); err != nil {
		return fmt.Errorf("allow relogin: %w", err)
	}
	if err := s.signIn(ctx); err != nil {
		return err
	}
	if err := s.connect(ctx); err != nil {
		return err
	}
	s.env.Board.Count("continued in Chrome")
	return nil
}

func pause(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
