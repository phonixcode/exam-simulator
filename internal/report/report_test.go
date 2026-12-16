package report

import (
	"strings"
	"testing"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/results"
)

func TestRendersSessions(t *testing.T) {
	page, err := Render(&results.Result{
		Scenario:   "Week",
		StartedAt:  time.Now(),
		FinishedAt: time.Now(),
		ExamID:     "x",
		Format:     "SINGLE",
		Sessions: []results.SessionResult{{
			Name: "Monday morning", Code: "SIM-AB-S1", Papers: []results.PaperResult{{Code: "MTH", Name: "Maths", Questions: 40, Source: "generated 40 MCQ"}},
			Tally: map[string]int{"started": 3}, Centres: []results.SessionCentre{{Code: "C1", Upload: "COMPLETED"}},
		}},
		Tally:   map[string]int{},
		Planned: map[string]int{"normal": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Monday morning", "SIM-AB-S1", "generated 40 MCQ", "C1:  · COMPLETED", "SINGLE"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("report is missing %q", want)
		}
	}
}
