package papers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGeneratesEveryRequestedType(t *testing.T) {
	counts := map[string]int{"MCQ": 3, "TRUE_FALSE": 2, "MULTIPLE_RESPONSE": 2, "FILL_IN_THE_BLANK": 1, "MATCHING": 1, "DRAG_AND_DROP": 1, "ESSAY": 2}
	groups, total := Generate("Biology", counts, "", 4)
	if total != 12 || len(groups[0].Objective) != 10 || len(groups[0].Theory) != 2 {
		t.Fatalf("total %d, objective %d, theory %d", total, len(groups[0].Objective), len(groups[0].Theory))
	}
	seen := map[string]int{}
	for i, q := range groups[0].Objective {
		seen[q.Type]++
		if q.Order != i+1 {
			t.Fatalf("question %d has order %d", i+1, q.Order)
		}
	}
	for kind, want := range counts {
		if kind != "ESSAY" && seen[kind] != want {
			t.Fatalf("%s: got %d, want %d", kind, seen[kind], want)
		}
	}
	raw, _ := json.Marshal(groups)
	if !strings.Contains(string(raw), `"answer":{"1":`) || !strings.Contains(string(raw), `"interactionFormat":"dropdown"`) {
		t.Fatalf("drag/drop or matching shape wrong: %s", raw)
	}
}

func TestMathsQuestionsAreWellFormed(t *testing.T) {
	groups, _ := Generate("Mathematics", map[string]int{"MCQ": 50}, "maths", 9)
	for _, q := range groups[0].Objective {
		if len(q.Options) != 4 || q.Answer == "" {
			t.Fatalf("question %d malformed: %+v", q.Order, q)
		}
	}
	q := groups[0].Objective[0]
	if !strings.Contains(q.Question, "<sup>") {
		t.Fatalf("expected maths markup in %q", q.Question)
	}
}
