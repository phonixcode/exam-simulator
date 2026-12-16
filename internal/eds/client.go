package eds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/MorgenExamV2/exam-simulator/internal/httpx"
	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
)

type Admin struct {
	api      *httpx.Client
	auth     *httpx.Client
	centre   string
	password string
}

type Session struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Status string `json:"status"`
}

type OperationCode struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

type OperationCodes struct {
	Malpractices []OperationCode `json:"malpractices"`
	Reschedules  []OperationCode `json:"reschedules"`
}

type Upload struct {
	Status string `json:"status"`
	Stage  string `json:"stage"`
	Parts  struct {
		Total  int `json:"total"`
		Acked  int `json:"acked"`
		Failed int `json:"failed"`
	} `json:"parts"`
}

type Health struct {
	MinClientVersion string `json:"minClientVersion"`
}

func APIBase(serverURL string) string {
	return serverURL + "/api"
}

func GetHealth(ctx context.Context, serverURL string, recorder *metrics.Recorder) (Health, error) {
	var health Health
	_, err := httpx.New(APIBase(serverURL), recorder).JSON(ctx, "eds.health", http.MethodGet, "/health", nil, &health)
	return health, err
}

func DownloadExam(ctx context.Context, serverURL, centre, password string, recorder *metrics.Recorder) error {
	_, err := httpx.New(APIBase(serverURL), recorder).JSON(ctx, "eds.exam.download", http.MethodPost, "/exams/download",
		map[string]string{"centerCode": centre, "password": password}, nil)
	return err
}

func NewAdmin(ctx context.Context, serverURL, centre, password string, recorder *metrics.Recorder) (*Admin, error) {
	admin := &Admin{api: httpx.New(APIBase(serverURL), recorder), auth: httpx.New(APIBase(serverURL), recorder), centre: centre, password: password}
	token, err := admin.signIn(ctx)
	if err != nil {
		return nil, err
	}
	admin.api.SetToken(token)
	admin.api.OnUnauthorized(admin.signIn)
	return admin, nil
}

func (a *Admin) signIn(ctx context.Context) (string, error) {
	var out struct {
		Auth struct {
			AccessToken string `json:"accessToken"`
		} `json:"auth"`
	}
	_, err := a.auth.JSON(ctx, "eds.admin.login", http.MethodPost, "/auth/admin/login",
		map[string]string{"centerCode": a.centre, "password": a.password}, &out)
	if err != nil {
		return "", fmt.Errorf("EDS admin login for %s: %w", a.centre, err)
	}
	return out.Auth.AccessToken, nil
}

func (a *Admin) DownloadOperationCodes(ctx context.Context) error {
	_, err := a.api.JSON(ctx, "eds.opcodes.download", http.MethodPost, "/operation-codes/download", map[string]any{}, nil)
	return err
}

func (a *Admin) FindSession(ctx context.Context, code string) (*Session, error) {
	var raw json.RawMessage
	if _, err := a.api.JSON(ctx, "eds.sessions", http.MethodGet, "/sessions?limit=100", nil, &raw); err != nil {
		return nil, err
	}
	var sessions []Session
	if err := decodeList(raw, &sessions, "sessions", "items", "data"); err != nil {
		return nil, err
	}
	for _, session := range sessions {
		if session.Code == code {
			return &session, nil
		}
	}
	return nil, nil
}

func (a *Admin) Activate(ctx context.Context, sessionID string) error {
	_, err := a.api.JSON(ctx, "eds.session.activate", http.MethodPost, "/sessions/"+sessionID+"/activate", nil, nil)
	return err
}

func (a *Admin) Start(ctx context.Context, sessionID, startCode string) error {
	_, err := a.api.JSON(ctx, "eds.session.start", http.MethodPost, "/sessions/"+sessionID+"/start", map[string]string{"passcode": startCode}, nil)
	return err
}

func (a *Admin) End(ctx context.Context, sessionID string) error {
	_, err := a.api.JSON(ctx, "eds.session.end", http.MethodPost, "/sessions/"+sessionID+"/end", nil, nil)
	return err
}

func (a *Admin) OperationCodes(ctx context.Context, sessionID string) (OperationCodes, error) {
	var codes OperationCodes
	_, err := a.api.JSON(ctx, "eds.opcodes", http.MethodGet, "/operation-codes?sessionId="+url.QueryEscape(sessionID), nil, &codes)
	return codes, err
}

func (a *Admin) FindCandidateID(ctx context.Context, sessionID, registrationNumber string) (string, error) {
	var raw json.RawMessage
	path := fmt.Sprintf("/sessions/%s/monitoring/candidates?limit=5&search=%s", sessionID, url.QueryEscape(registrationNumber))
	if _, err := a.api.JSON(ctx, "eds.monitoring.candidates", http.MethodGet, path, nil, &raw); err != nil {
		return "", err
	}
	var rows []struct {
		ID                 string `json:"id"`
		RegistrationNumber string `json:"registrationNumber"`
	}
	if err := decodeList(raw, &rows, "candidates", "items", "data"); err != nil {
		return "", err
	}
	for _, row := range rows {
		if row.RegistrationNumber == registrationNumber {
			return row.ID, nil
		}
	}
	return "", fmt.Errorf("candidate %s not found on EDS", registrationNumber)
}

func (a *Admin) Reschedule(ctx context.Context, sessionID, candidateID, codeID string) error {
	return a.manage(ctx, "eds.manage.reschedule", sessionID, candidateID, "reschedule",
		map[string]any{"rescheduleCodeId": codeID, "centerUsable": true})
}

func (a *Admin) ReleaseIP(ctx context.Context, sessionID, candidateID string) error {
	return a.manage(ctx, "eds.manage.release-ip", sessionID, candidateID, "release-ip", nil)
}

func (a *Admin) AllowRelogin(ctx context.Context, sessionID, candidateID string) error {
	return a.manage(ctx, "eds.manage.allow-relogin", sessionID, candidateID, "allow-relogin", nil)
}

func (a *Admin) ReportMalpractice(ctx context.Context, sessionID, candidateID, codeID, details string) error {
	return a.manage(ctx, "eds.manage.malpractice", sessionID, candidateID, "malpractice",
		map[string]any{"malpracticeCodeId": codeID, "details": details})
}

func (a *Admin) manage(ctx context.Context, op, sessionID, candidateID, action string, body any) error {
	_, err := a.api.JSON(ctx, op, http.MethodPost, fmt.Sprintf("/manage/sessions/%s/candidates/%s/%s", sessionID, candidateID, action), body, nil)
	return err
}

func (a *Admin) SyncCandidates(ctx context.Context, sessionID string) error {
	_, err := a.api.JSON(ctx, "eds.session.sync-candidates", http.MethodPost, "/sessions/"+sessionID+"/sync-candidates",
		map[string]string{"password": a.password}, nil)
	return err
}

func (a *Admin) StartUpload(ctx context.Context, sessionID string) error {
	_, err := a.api.JSON(ctx, "eds.upload.start", http.MethodPost, "/sync/sessions/"+sessionID+"/uploads",
		map[string]string{"centerPassword": a.password}, nil)
	return err
}

func (a *Admin) UploadStatus(ctx context.Context, sessionID string) (Upload, error) {
	var upload Upload
	_, err := a.api.JSON(ctx, "eds.upload.status", http.MethodGet, "/sync/sessions/"+sessionID+"/uploads/current", nil, &upload)
	return upload, err
}

func decodeList(raw json.RawMessage, out any, keys ...string) error {
	if json.Unmarshal(raw, out) == nil {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return fmt.Errorf("unexpected list response: %w", err)
	}
	for _, key := range keys {
		if list, ok := object[key]; ok && json.Unmarshal(list, out) == nil {
			return nil
		}
	}
	return fmt.Errorf("unexpected list response: none of %v", keys)
}
