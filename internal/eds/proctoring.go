package eds

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
)

type ProctoringConfig struct {
	Enabled                 bool `json:"enabled"`
	SnapshotIntervalSeconds int  `json:"snapshotIntervalSeconds"`
}

type ProctoringEvent struct {
	EventID    string         `json:"eventId"`
	Type       string         `json:"type"`
	ClientSeq  int            `json:"clientSeq"`
	OccurredAt string         `json:"occurredAt"`
	ElapsedMs  int64          `json:"elapsedMs"`
	DurationMs *int64         `json:"durationMs,omitempty"`
	QuestionID string         `json:"questionId,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
}

type SnapshotMeta struct {
	SnapshotID string  `json:"snapshotId"`
	CapturedAt string  `json:"capturedAt"`
	ElapsedMs  int64   `json:"elapsedMs"`
	Trigger    string  `json:"trigger"`
	FaceCount  int     `json:"faceCount"`
	Confidence float64 `json:"confidence"`
	Status     string  `json:"status"`
	Reason     string  `json:"reason,omitempty"`
}

func (c *Candidate) ProctoringConfig(ctx context.Context) (ProctoringConfig, error) {
	var config ProctoringConfig
	_, err := c.api.JSON(ctx, "eds.proctoring.config", http.MethodGet, "/proctoring/config", nil, &config)
	return config, err
}

func (c *Candidate) SendProctoringEvents(ctx context.Context, events []ProctoringEvent) error {
	_, err := c.api.JSON(ctx, "eds.proctoring.events", http.MethodPost, "/proctoring/events", map[string]any{"events": events}, nil)
	return err
}

func (c *Candidate) SendSnapshot(ctx context.Context, meta SnapshotMeta, jpeg []byte) error {
	encoded, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("meta", string(encoded)); err != nil {
		return err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image"; filename="%s.jpg"`, meta.SnapshotID))
	header.Set("Content-Type", "image/jpeg")
	part, err := form.CreatePart(header)
	if err != nil {
		return err
	}
	part.Write(jpeg)
	if err := form.Close(); err != nil {
		return err
	}
	_, err = c.api.Send(ctx, "eds.proctoring.snapshot", http.MethodPost, "/proctoring/snapshots", form.FormDataContentType(), body.Bytes(), nil, nil)
	return err
}

func (a *Admin) UploadProctoring(ctx context.Context, sessionID string) error {
	_, err := a.api.JSON(ctx, "eds.proctoring.upload", http.MethodPost, "/sync/sessions/"+sessionID+"/proctoring/sync",
		map[string]string{"centerPassword": a.password}, nil)
	return err
}
