package ecs

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/httpx"
	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
)

type Client struct {
	api      *httpx.Client
	auth     *httpx.Client
	email    string
	password string
}

type ExamInput struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Instruction    string `json:"instruction"`
	StartDate      string `json:"startDate"`
	EndDate        string `json:"endDate"`
	Format         string `json:"format"`
	DeliveryMethod string `json:"deliveryMethod"`
	ShuffleMode    string `json:"shuffleMode"`
	CalculatorType string `json:"calculatorType"`
}

type SessionInput struct {
	Name              string `json:"name"`
	Code              string `json:"code"`
	StartTime         string `json:"startTime"`
	EndTime           string `json:"endTime"`
	DurationInMinutes int    `json:"durationInMinutes"`
	SortOrder         int    `json:"sortOrder"`
}

type CentreInput struct {
	SessionCode string `json:"sessionCode"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	State       string `json:"state,omitempty"`
	Address     string `json:"address,omitempty"`
	Capacity    int    `json:"capacity,omitempty"`
	AdminName   string `json:"adminName,omitempty"`
	AdminPhone  string `json:"adminPhone,omitempty"`
}

type QuestionGroup struct {
	Objective []ObjectiveQuestion `json:"objective,omitempty"`
	Theory    []TheoryQuestion    `json:"theory,omitempty"`
}

type ObjectiveQuestion struct {
	Order             int      `json:"order"`
	Type              string   `json:"type,omitempty"`
	Question          string   `json:"question"`
	Options           []Option `json:"options,omitempty"`
	Answer            any      `json:"answer"`
	AcceptedAnswers   []string `json:"acceptedAnswers,omitempty"`
	InteractionFormat string   `json:"interactionFormat,omitempty"`
	Labels            []Label  `json:"labels,omitempty"`
	Slots             []Slot   `json:"slots,omitempty"`
}

type Label struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type Slot struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type TheoryQuestion struct {
	Order    int    `json:"order"`
	Question string `json:"question"`
	Mark     int    `json:"mark"`
}

type Option struct {
	Option      string `json:"option"`
	ReturnValue string `json:"returnValue"`
}

type CandidateImport struct {
	Imported int `json:"imported"`
	Total    int `json:"total"`
	Failed   int `json:"failed"`
	Failures []struct {
		Row     int    `json:"row"`
		Message string `json:"message"`
	} `json:"failures"`
}

type CentreStatus struct {
	Centre struct {
		Code string `json:"code"`
	} `json:"center"`
	Downloaded         bool   `json:"downloaded"`
	Uploaded           bool   `json:"uploaded"`
	AssignedCandidates int    `json:"assignedCandidates"`
	BoardStatus        string `json:"boardStatus"`
	SubmissionRate     *struct {
		Numerator   int `json:"numerator"`
		Denominator int `json:"denominator"`
	} `json:"submissionRate"`
}

func New(baseURL, email, password string, recorder *metrics.Recorder) *Client {
	client := &Client{api: httpx.New(baseURL, recorder), auth: httpx.New(baseURL, recorder), email: email, password: password}
	client.api.OnUnauthorized(client.signIn)
	return client
}

func (c *Client) Health(ctx context.Context) error {
	_, err := c.api.JSON(ctx, "ecs.health", http.MethodGet, "/health", nil, nil)
	return err
}

func (c *Client) Login(ctx context.Context) error {
	token, err := c.signIn(ctx)
	if err == nil {
		c.api.SetToken(token)
	}
	return err
}

func (c *Client) signIn(ctx context.Context) (string, error) {
	var out struct {
		Tokens struct {
			AccessToken string `json:"accessToken"`
		} `json:"tokens"`
		AccessToken string `json:"accessToken"`
	}
	_, err := c.auth.JSON(ctx, "ecs.login", http.MethodPost, "/auth/login", map[string]string{"email": c.email, "password": c.password}, &out)
	if err != nil {
		return "", fmt.Errorf("ECS login: %w", err)
	}
	if out.Tokens.AccessToken != "" {
		return out.Tokens.AccessToken, nil
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("ECS login: no access token in the response")
	}
	return out.AccessToken, nil
}

func (c *Client) CreateExam(ctx context.Context, input ExamInput) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	_, err := c.api.JSON(ctx, "ecs.exam.create", http.MethodPost, "/exams", input, &out)
	return out.ID, err
}

func (c *Client) UpdateSettings(ctx context.Context, examID string, settings map[string]any) error {
	_, err := c.api.JSON(ctx, "ecs.exam.settings", http.MethodPatch, "/exams/"+examID+"/settings", settings, nil)
	return err
}

func (c *Client) CreateDay(ctx context.Context, examID, name, date string, isDefault bool) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	_, err := c.api.JSON(ctx, "ecs.exam.day", http.MethodPost, "/exams/"+examID+"/days",
		map[string]any{"name": name, "date": date, "isDefault": isDefault}, &out)
	return out.ID, err
}

func (c *Client) CreateSession(ctx context.Context, examID, dayID string, input SessionInput) error {
	_, err := c.api.JSON(ctx, "ecs.exam.session", http.MethodPost, "/exams/"+examID+"/days/"+dayID+"/sessions", input, nil)
	return err
}

func (c *Client) CreateSubject(ctx context.Context, sessionCode string, number int, code, name string) (string, error) {
	var out struct {
		ExamSubjectID string `json:"examSubjectId"`
	}
	_, err := c.api.JSON(ctx, "ecs.subject.create", http.MethodPost, "/subjects",
		map[string]any{"sessionCode": sessionCode, "subjectNumber": number, "code": code, "name": name}, &out)
	if err == nil && out.ExamSubjectID == "" {
		err = fmt.Errorf("subject %s: no examSubjectId in the response", code)
	}
	return out.ExamSubjectID, err
}

func (c *Client) ImportQuestions(ctx context.Context, examSubjectID string, groups any) error {
	_, err := c.api.JSON(ctx, "ecs.questions.import", http.MethodPost, "/questions/exam-subjects/"+examSubjectID+"/import", groups, nil)
	return err
}

func (c *Client) ImportQuestionFiles(ctx context.Context, examSubjectID string, question, answer httpx.File) (int, error) {
	route := "/questions/exam-subjects/" + examSubjectID + "/form-imports"
	var created struct {
		ID string `json:"id"`
	}
	if _, err := c.api.Multipart(ctx, "ecs.questions.upload", route, []httpx.File{question, answer}, &created); err != nil {
		return 0, err
	}
	route += "/" + created.ID
	count, err := c.commitFormImport(ctx, route)
	if err != nil {
		c.api.JSON(context.WithoutCancel(ctx), "ecs.questions.cancel", http.MethodDelete, route, nil, nil)
	}
	return count, err
}

func (c *Client) commitFormImport(ctx context.Context, route string) (int, error) {
	var preview struct {
		Status   string `json:"status"`
		Revision string `json:"revision"`
		Stats    struct {
			Questions int `json:"questions"`
		} `json:"stats"`
		Diagnostics []struct {
			Severity string `json:"severity"`
			Code     string `json:"code"`
			Message  string `json:"message"`
		} `json:"diagnostics"`
	}
	for attempt := 0; ; attempt++ {
		if _, err := c.api.JSON(ctx, "ecs.questions.preview", http.MethodGet, route+"?limit=1", nil, &preview); err != nil {
			return 0, err
		}
		if preview.Status != "UPLOADED" && preview.Status != "PROCESSING" {
			break
		}
		if attempt == 180 {
			return 0, fmt.Errorf("question import still %s after 3 minutes", preview.Status)
		}
		if err := sleep(ctx, time.Second); err != nil {
			return 0, err
		}
	}
	if preview.Status != "READY" {
		detail := ""
		for _, d := range preview.Diagnostics {
			if d.Severity == "error" {
				detail += fmt.Sprintf("\n    %s %s", d.Code, d.Message)
			}
		}
		return 0, fmt.Errorf("question import is %s%s", preview.Status, detail)
	}

	body, _ := json.Marshal(map[string]any{"mode": "replace", "revision": preview.Revision})
	header := http.Header{"Idempotency-Key": {randomID()}}
	_, err := c.api.Send(ctx, "ecs.questions.commit", http.MethodPost, route+"/commit", "application/json", body, header, nil)
	return preview.Stats.Questions, err
}

type Centre struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func (c *Client) FindCentre(ctx context.Context, code string) (*Centre, error) {
	var centres []Centre
	if _, err := c.api.JSON(ctx, "ecs.centres.search", http.MethodGet, "/centres?limit=50&search="+url.QueryEscape(code), nil, &centres); err != nil {
		return nil, err
	}
	for _, centre := range centres {
		if centre.Code == code {
			return &centre, nil
		}
	}
	return nil, nil
}

func (c *Client) LinkCentre(ctx context.Context, input CentreInput) error {
	_, err := c.api.JSON(ctx, "ecs.centres.link", http.MethodPost, "/centres", input, nil)
	return err
}

func (c *Client) SetCentreLGA(ctx context.Context, code, lga string) error {
	_, err := c.api.JSON(ctx, "ecs.centres.update", http.MethodPatch, "/centres/"+url.PathEscape(code), map[string]string{"lga": lga}, nil)
	return err
}

func (c *Client) GenerateCentrePassword(ctx context.Context, code string) (string, error) {
	var out struct {
		Password string `json:"password"`
	}
	_, err := c.api.JSON(ctx, "ecs.centres.password", http.MethodPost, "/centres/"+url.PathEscape(code)+"/passwords/generate", nil, &out)
	return out.Password, err
}

func (c *Client) ImportCandidates(ctx context.Context, csv []byte) (CandidateImport, error) {
	var out CandidateImport
	_, err := c.api.Multipart(ctx, "ecs.candidates.import", "/candidates/import",
		[]httpx.File{{Field: "file", Name: "candidates.csv", Content: csv, MimeType: "text/csv"}}, &out)
	return out, err
}

func (c *Client) FindRegistration(ctx context.Context, examID, registrationNumber, sessionCode string) (candidateID, registrationID string, err error) {
	var candidates []struct {
		ID             string `json:"id"`
		RegistrationNo string `json:"registrationNo"`
		Exams          []struct {
			ID                string `json:"id"`
			ExamID            string `json:"examId"`
			ExamSessionCenter struct {
				Session struct {
					Code string `json:"code"`
				} `json:"session"`
			} `json:"examSessionCenter"`
		} `json:"exams"`
	}
	path := "/candidates?limit=5&examId=" + url.QueryEscape(examID) + "&search=" + url.QueryEscape(registrationNumber)
	if _, err := c.api.JSON(ctx, "ecs.candidates.search", http.MethodGet, path, nil, &candidates); err != nil {
		return "", "", err
	}
	for _, candidate := range candidates {
		if candidate.RegistrationNo != registrationNumber {
			continue
		}
		for _, registration := range candidate.Exams {
			if registration.ExamID == examID && registration.ExamSessionCenter.Session.Code == sessionCode {
				return candidate.ID, registration.ID, nil
			}
		}
	}
	return "", "", fmt.Errorf("candidate %s has no %s registration in ECS", registrationNumber, sessionCode)
}

func (c *Client) AllowChrome(ctx context.Context, candidateID, registrationID, reason string) error {
	path := fmt.Sprintf("/candidates/%s/registrations/%s/chrome-override", candidateID, registrationID)
	_, err := c.api.JSON(ctx, "ecs.candidate.allow-chrome", http.MethodPut, path, map[string]any{"allowed": true, "reason": reason}, nil)
	return err
}

func (c *Client) Publish(ctx context.Context, examID string) error {
	_, err := c.api.JSON(ctx, "ecs.exam.publish", http.MethodPost, "/exams/"+examID+"/publish", nil, nil)
	return err
}

func (c *Client) CorrectOptions(ctx context.Context, examSubjectID string) (map[string]bool, error) {
	correct := map[string]bool{}
	for page := 1; ; page++ {
		var questions []struct {
			Options []struct {
				ID        string `json:"id"`
				IsCorrect bool   `json:"isCorrect"`
			} `json:"options"`
		}
		envelope, err := c.api.JSON(ctx, "ecs.questions.list", http.MethodGet,
			fmt.Sprintf("/questions/exam-subjects/%s?limit=100&page=%d", examSubjectID, page), nil, &questions)
		if err != nil {
			return nil, err
		}
		for _, question := range questions {
			for _, option := range question.Options {
				if option.IsCorrect {
					correct[option.ID] = true
				}
			}
		}
		if envelope.Meta == nil || !envelope.Meta.HasNextPage {
			return correct, nil
		}
	}
}

func (c *Client) ExamCentres(ctx context.Context, examID string) ([]CentreStatus, error) {
	var all []CentreStatus
	for page := 1; ; page++ {
		var centres []CentreStatus
		envelope, err := c.api.JSON(ctx, "ecs.monitoring.centres", http.MethodGet,
			fmt.Sprintf("/monitoring/exams/%s/centers?limit=100&page=%d", examID, page), nil, &centres)
		if err != nil {
			return nil, err
		}
		all = append(all, centres...)
		if envelope.Meta == nil || !envelope.Meta.HasNextPage {
			return all, nil
		}
	}
}

func (c *Client) ExamOverview(ctx context.Context, examID string) (map[string]any, error) {
	var overview map[string]any
	_, err := c.api.JSON(ctx, "ecs.monitoring.overview", http.MethodGet, "/monitoring/exams/"+examID+"/overview", nil, &overview)
	return overview, err
}

type ProctoringStatus struct {
	ExpectedSessions int `json:"expectedSessions"`
	UploadedSessions int `json:"uploadedSessions"`
	Packages         struct {
		Receiving int `json:"receiving"`
		Received  int `json:"received"`
		Extracted int `json:"extracted"`
		Failed    int `json:"failed"`
	} `json:"packages"`
	Analysis struct {
		Queued          int     `json:"queued"`
		Running         int     `json:"running"`
		LastCompletedAt *string `json:"lastCompletedAt"`
	} `json:"analysis"`
}

func (c *Client) ProctoringStatus(ctx context.Context, examID string) (ProctoringStatus, error) {
	var status ProctoringStatus
	_, err := c.api.JSON(ctx, "ecs.proctoring.status", http.MethodGet, "/report-analysis/proctoring/analysis/status?examIds="+url.QueryEscape(examID), nil, &status)
	return status, err
}

func randomID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
