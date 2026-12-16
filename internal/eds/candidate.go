package eds

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/httpx"
	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
	"github.com/MorgenExamV2/exam-simulator/internal/socketio"
)

const browserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type Device struct {
	IP            string
	SecureBrowser bool
	ClientVersion string
}

func (d Device) clientID() string {
	if !d.SecureBrowser {
		return ""
	}
	return "secure-browser/tauri/" + d.ClientVersion
}

func (d Device) header() http.Header {
	header := http.Header{"X-Real-Ip": {d.IP}, "User-Agent": {browserAgent}}
	if d.SecureBrowser {
		header.Set("User-Agent", browserAgent+" EDSSecureBrowser/"+d.ClientVersion)
		header.Set("X-Eds-Client", d.clientID())
	}
	return header
}

type Candidate struct {
	serverURL string
	recorder  *metrics.Recorder
	api       *httpx.Client
	device    Device
	ID        string
}

type Question struct {
	ID      string
	Type    string
	Format  string
	Options []string
	Labels  []string
	Slots   []string
}

func NewCandidate(serverURL string, device Device, recorder *metrics.Recorder) *Candidate {
	return &Candidate{
		serverURL: serverURL,
		recorder:  recorder,
		api:       httpx.New(APIBase(serverURL), recorder).WithHeader(device.header()),
		device:    device,
	}
}

func (c *Candidate) Device() Device {
	return c.device
}

func (c *Candidate) MoveTo(device Device) {
	c.device = device
	c.api = httpx.New(APIBase(c.serverURL), c.recorder).WithHeader(device.header())
}

func (c *Candidate) Login(ctx context.Context, registrationNumber string) error {
	var out struct {
		Auth struct {
			AccessToken string `json:"accessToken"`
		} `json:"auth"`
		Candidate struct {
			ID string `json:"id"`
		} `json:"candidate"`
	}
	if _, err := c.api.JSON(ctx, "eds.candidate.login", http.MethodPost, "/auth/candidate/login",
		map[string]string{"registrationNumber": registrationNumber}, &out); err != nil {
		return err
	}
	c.api.SetToken(out.Auth.AccessToken)
	c.ID = out.Candidate.ID
	return nil
}

func (c *Candidate) StartExam(ctx context.Context) error {
	_, err := c.api.JSON(ctx, "eds.candidate.start", http.MethodPost, "/candidate/exam/start", nil, nil)
	return err
}

func (c *Candidate) Questions(ctx context.Context) ([]Question, error) {
	type ref struct {
		ID    string `json:"id"`
		PinID string `json:"pinId"`
	}
	var paper struct {
		Subjects []struct {
			Questions []struct {
				ID      string `json:"id"`
				Type    string `json:"type"`
				Payload struct {
					Format  string `json:"format"`
					Options []ref  `json:"options"`
					Labels  []ref  `json:"labels"`
					Slots   []ref  `json:"slots"`
					Pins    []ref  `json:"pins"`
				} `json:"payload"`
			} `json:"questions"`
		} `json:"subjects"`
	}
	if _, err := c.api.JSON(ctx, "eds.candidate.questions", http.MethodGet, "/candidate/exam/questions", nil, &paper); err != nil {
		return nil, err
	}
	ids := func(refs []ref, pin bool) []string {
		out := make([]string, 0, len(refs))
		for _, r := range refs {
			if pin {
				out = append(out, r.PinID)
			} else {
				out = append(out, r.ID)
			}
		}
		return out
	}
	var questions []Question
	for _, subject := range paper.Subjects {
		for _, q := range subject.Questions {
			questions = append(questions, Question{
				ID:      q.ID,
				Type:    q.Type,
				Format:  q.Payload.Format,
				Options: ids(q.Payload.Options, false),
				Labels:  ids(q.Payload.Labels, false),
				Slots:   append(ids(q.Payload.Slots, false), ids(q.Payload.Pins, true)...),
			})
		}
	}
	return questions, nil
}

type ExamSocket struct {
	conn     *socketio.Conn
	recorder *metrics.Recorder
	stop     chan struct{}
}

func (c *Candidate) OpenSocket(ctx context.Context, onPaused func(socket *ExamSocket, reason string)) (*ExamSocket, error) {
	auth := map[string]any{"token": c.api.Token()}
	if id := c.device.clientID(); id != "" {
		auth["client"] = id
	}
	var conn *socketio.Conn
	err := c.recorder.Time("ws.connect", func() error {
		var dialErr error
		conn, dialErr = socketio.Dial(ctx, socketio.Options{
			URL:       c.serverURL,
			Namespace: "/exam",
			Auth:      auth,
			Header:    c.device.header(),
		})
		return dialErr
	})
	if err != nil {
		return nil, err
	}
	socket := &ExamSocket{conn: conn, recorder: c.recorder, stop: make(chan struct{})}
	conn.On("attempt.paused", func(raw json.RawMessage) {
		var timer struct {
			Reason string `json:"reason"`
		}
		json.Unmarshal(raw, &timer)
		if onPaused != nil {
			onPaused(socket, timer.Reason)
		}
	})
	if _, err := socket.Command(ctx, "ws.attempt.join", "attempt.join", map[string]any{}, "attempt.resumed", "attempt.auto-submitted"); err != nil {
		conn.Close()
		return nil, err
	}
	go socket.heartbeat()
	return socket, nil
}

func (s *ExamSocket) heartbeat() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-s.conn.Done():
			return
		case <-ticker.C:
			s.conn.Emit("attempt.heartbeat", map[string]any{})
		}
	}
}

func (s *ExamSocket) Command(ctx context.Context, op, event string, payload any, expect ...string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var result json.RawMessage
	err := s.recorder.Time(op, func() error {
		var commandErr error
		result, commandErr = s.conn.Command(ctx, event, payload, expect...)
		return commandErr
	})
	return result, err
}

func (s *ExamSocket) Rejoin() {
	s.conn.Emit("attempt.join", map[string]any{})
}

func (s *ExamSocket) Done() <-chan struct{} {
	return s.conn.Done()
}

func (s *ExamSocket) Close() {
	s.halt()
	s.conn.Close()
}

func (s *ExamSocket) Drop() {
	s.halt()
	s.conn.Drop()
}

func (s *ExamSocket) halt() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
}

func IsRejected(err error) bool {
	var rejected *socketio.RejectedError
	return errors.As(err, &rejected)
}
