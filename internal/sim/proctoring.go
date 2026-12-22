package sim

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/eds"
)

const (
	Rushed       = "rushed"
	TabSwitching = "tab switching"
	LookedAway   = "looked away"
	SecondFace   = "second face"
	FaceMissing  = "face missing"
)

var suspiciousKinds = []string{Rushed, TabSwitching, LookedAway, SecondFace, FaceMissing}

const (
	flushEvery    = 15 * time.Second
	flushAtEvents = 150
)

type proctor struct {
	sitting       *sitting
	startedAt     time.Time
	snapshotEvery time.Duration
	seq           int
	pending       []eds.ProctoringEvent
	lastFlush     time.Time
	lastSnapshot  time.Time
	question      string
	enteredAt     time.Time
	off           bool
}

func (s *sitting) startProctoring(ctx context.Context) *proctor {
	config, err := s.candidate.ProctoringConfig(ctx)
	if err != nil {
		s.env.Recorder.Problem(s.plan.RegistrationNumber, "proctoring config", err)
		return nil
	}
	if !config.Enabled {
		return nil
	}
	now := time.Now()
	p := &proctor{
		sitting:       s,
		startedAt:     now,
		snapshotEvery: time.Duration(config.SnapshotIntervalSeconds) * time.Second,
		lastFlush:     now,
	}
	p.snapshot(ctx, "SCHEDULED", 1, "OK", "")
	return p
}

func (p *proctor) emit(kind, questionID string, duration time.Duration, payload map[string]any) {
	now := time.Now()
	p.seq++
	event := eds.ProctoringEvent{
		EventID:    newEventID(),
		Type:       kind,
		ClientSeq:  p.seq,
		OccurredAt: now.UTC().Format(time.RFC3339Nano),
		ElapsedMs:  now.Sub(p.startedAt).Milliseconds(),
		QuestionID: questionID,
		Payload:    payload,
	}
	if duration > 0 {
		ms := duration.Milliseconds()
		event.DurationMs = &ms
	}
	p.pending = append(p.pending, event)
}

func (p *proctor) enter(questionID string) {
	if p == nil {
		return
	}
	p.leave()
	p.question, p.enteredAt = questionID, time.Now()
	p.emit("QUESTION_ENTER", questionID, 0, nil)
}

func (p *proctor) leave() {
	if p.question == "" {
		return
	}
	p.emit("QUESTION_LEAVE", p.question, time.Since(p.enteredAt), nil)
	p.question = ""
}

func (p *proctor) tick(ctx context.Context) {
	if p == nil {
		return
	}
	if time.Since(p.lastSnapshot) >= p.snapshotEvery {
		p.snapshot(ctx, "SCHEDULED", 1, "OK", "")
	}
	if len(p.pending) >= flushAtEvents || time.Since(p.lastFlush) >= flushEvery {
		p.flush(ctx)
	}
}

func (p *proctor) finish(ctx context.Context) {
	if p == nil {
		return
	}
	p.leave()
	p.flush(ctx)
}

func (p *proctor) flush(ctx context.Context) {
	p.lastFlush = time.Now()
	if p.off || len(p.pending) == 0 {
		return
	}
	if err := p.sitting.candidate.SendProctoringEvents(ctx, p.pending); err != nil {
		p.stop("proctoring events", err)
		return
	}
	p.sitting.env.Board.Count("proctoring events sent")
	p.pending = nil
}

func (p *proctor) snapshot(ctx context.Context, trigger string, faces int, status, reason string) {
	now := time.Now()
	p.lastSnapshot = now
	if p.off {
		return
	}
	meta := eds.SnapshotMeta{
		SnapshotID: newEventID(),
		CapturedAt: now.UTC().Format(time.RFC3339Nano),
		ElapsedMs:  now.Sub(p.startedAt).Milliseconds(),
		Trigger:    trigger,
		FaceCount:  faces,
		Confidence: 0.92,
		Status:     status,
		Reason:     reason,
	}
	if err := p.sitting.candidate.SendSnapshot(ctx, meta, snapshotImage()); err != nil {
		p.stop("proctoring snapshot", err)
		return
	}
	p.sitting.env.Board.Count("proctoring snapshots sent")
}

func (p *proctor) stop(what string, err error) {
	p.off = true
	p.sitting.env.Recorder.Problem(p.sitting.plan.RegistrationNumber, what, err)
}

func (p *proctor) misbehave(ctx context.Context, kind string) error {
	if p == nil {
		return nil
	}
	random := p.sitting.odd
	switch kind {
	case TabSwitching:
		for range 2 {
			p.emit("FOCUS_LOST", "", 0, nil)
			p.emit("VISIBILITY_HIDDEN", "", 0, nil)
			away := time.Duration(6+random.IntN(15)) * time.Second
			if err := pause(ctx, away); err != nil {
				return err
			}
			p.emit("VISIBILITY_VISIBLE", "", away, nil)
			p.emit("FOCUS_REGAINED", "", away, nil)
		}
	case LookedAway:
		p.snapshot(ctx, "EVENT", 1, "WARN", "LOOK_AWAY")
		p.emit("LOOK_AWAY", p.question, time.Duration(4+random.IntN(12))*time.Second, nil)
	case SecondFace:
		p.snapshot(ctx, "EVENT", 2, "MULTI", "MULTIPLE_FACES")
		p.emit("MULTIPLE_FACES", p.question, time.Duration(3+random.IntN(8))*time.Second, map[string]any{"maxFaces": 2})
	case FaceMissing:
		p.snapshot(ctx, "EVENT", 0, "FAIL", "FACE_NOT_DETECTED")
		p.emit("FACE_NOT_DETECTED", p.question, time.Duration(5+random.IntN(20))*time.Second, nil)
	}
	return nil
}

func newEventID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var snapshotImage = sync.OnceValue(func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	for y := range 120 {
		for x := range 160 {
			dx, dy := float64(x-80)/28, float64(y-58)/36
			c := color.RGBA{96, 104, 112, 255}
			if dx*dx+dy*dy <= 1 {
				c = color.RGBA{176, 126, 96, 255}
			}
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	jpeg.Encode(&out, img, &jpeg.Options{Quality: 70})
	return out.Bytes()
})
