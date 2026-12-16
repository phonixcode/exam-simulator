package results

import (
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
)

type Result struct {
	Scenario      string            `json:"scenario"`
	RunTag        string            `json:"runTag"`
	StartedAt     time.Time         `json:"startedAt"`
	FinishedAt    time.Time         `json:"finishedAt"`
	Passed        bool              `json:"passed"`
	ECSURL        string            `json:"ecsUrl"`
	ExamID        string            `json:"examId,omitempty"`
	ExamName      string            `json:"examName,omitempty"`
	Format        string            `json:"format"`
	Delivery      string            `json:"delivery"`
	TimeTrap      int               `json:"timeTrapMinutes"`
	Sessions      []SessionResult   `json:"sessions"`
	Phases        []Phase           `json:"phases"`
	Centres       []CentreResult    `json:"centres"`
	Planned       map[string]int    `json:"plannedProfiles"`
	Tally         map[string]int    `json:"tally"`
	Checks        []Check           `json:"checks"`
	ECSOverview   map[string]any    `json:"ecsOverview,omitempty"`
	Metrics       metrics.Snapshot  `json:"metrics"`
	Files         map[string]string `json:"files"`
	StopReason    string            `json:"stopReason,omitempty"`
	AnswerOptions int               `json:"correctOptionsLoaded"`
}

type Phase struct {
	Name    string  `json:"name"`
	At      float64 `json:"at"`
	Seconds float64 `json:"seconds"`
	OK      bool    `json:"ok"`
	Error   string  `json:"error,omitempty"`
}

type SessionResult struct {
	Name       string          `json:"name"`
	Code       string          `json:"code"`
	Date       string          `json:"date"`
	Start      string          `json:"start"`
	End        string          `json:"end"`
	Papers     []PaperResult   `json:"papers"`
	Candidates int             `json:"candidates"`
	Planned    map[string]int  `json:"plannedProfiles"`
	Tally      map[string]int  `json:"tally"`
	Centres    []SessionCentre `json:"centres"`
}

type PaperResult struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Questions int    `json:"questions"`
}

type SessionCentre struct {
	Code          string         `json:"code"`
	Candidates    int            `json:"candidates"`
	Profiles      map[string]int `json:"profiles"`
	SessionStatus string         `json:"sessionStatus,omitempty"`
	Upload        string         `json:"upload,omitempty"`
}

type CentreResult struct {
	Code          string `json:"code"`
	EDS           string `json:"eds"`
	Created       bool   `json:"created"`
	Candidates    int    `json:"candidates"`
	ECSDownloaded bool   `json:"ecsDownloaded"`
	ECSUploaded   bool   `json:"ecsUploaded"`
	ECSReported   *int   `json:"ecsReported,omitempty"`
}

type Check struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	OK       bool   `json:"ok"`
}
