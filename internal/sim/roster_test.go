package sim

import (
	"strings"
	"testing"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
)

func TestRegistrationNumbersMatchTheJavaScriptGenerator(t *testing.T) {
	if got := RegistrationNumber(2026, 12345678); got != "202612345678WC" {
		t.Fatalf("got %s", got)
	}
	if got := RegistrationNumber(2026, 1); got != "202600000001AJ" {
		t.Fatalf("got %s", got)
	}
}

func TestRosterGivesEachCandidateARowPerSessionTheySit(t *testing.T) {
	sessions := []RosterSession{
		{Code: "S1", Subjects: map[string]int{"GOV": 1}},
		{Code: "S2", Subjects: map[string]int{"PHY": 2, "CHE": 3}},
		{Code: "S3", Subjects: map[string]int{"HIS": 4}},
	}
	roster := BuildRoster(RosterInput{
		Centres: []string{"C1", "C2"}, PerCentre: 50, Seed: 1, SerialBase: 100, Sessions: sessions,
		Combinations: []Combination{{Papers: []string{"GOV", "HIS"}, Share: 1}, {Papers: []string{"CHE", "PHY", "GOV"}, Share: 1}},
	})
	people := map[string][]Candidate{}
	seats := map[string]bool{}
	for _, row := range roster {
		people[row.RegistrationNumber] = append(people[row.RegistrationNumber], row)
		seat := row.CentreCode + row.SessionCode + row.SeatNumber
		if seats[seat] {
			t.Fatalf("seat %s given twice", seat)
		}
		seats[seat] = true
	}
	if len(people) != 100 {
		t.Fatalf("%d people", len(people))
	}
	for registration, rows := range people {
		got := ""
		for _, row := range rows {
			got += row.SessionCode + ":" + row.Subjects + " "
		}
		if got != "S1:1 S3:4 " && got != "S1:1 S2:2|3 " {
			t.Fatalf("%s sits %q", registration, got)
		}
	}
	csv := string(RosterCSV(roster[:1]))
	if !strings.HasPrefix(csv, "registrationNumber,firstName,") || strings.Count(csv, "\n") != 2 {
		t.Fatalf("csv %q", csv)
	}
}

func TestProfilesFollowTheMix(t *testing.T) {
	roster := BuildRoster(RosterInput{Centres: []string{"C1"}, PerCentre: 200, Seed: 3,
		Sessions:     []RosterSession{{Code: "S1", Subjects: map[string]int{"GOV": 1}}},
		Combinations: []Combination{{Papers: []string{"GOV"}, Share: 1}}})
	plans := AssignProfiles(roster, map[string]float64{scenario.Absent: 0.05, scenario.Late: 0.1}, 10*time.Minute, 9)
	counts := map[string]int{}
	for _, plan := range plans {
		counts[plan.Profile]++
		if plan.StartDelay+plan.Duration > 10*time.Minute {
			t.Fatalf("%s overruns the pace", plan.Profile)
		}
		if plan.Profile == scenario.Late && plan.StartDelay < 2*time.Minute {
			t.Fatalf("late candidate starts after %s", plan.StartDelay)
		}
	}
	if counts[scenario.Absent] != 10 || counts[scenario.Late] != 20 || counts[scenario.Normal] != 170 {
		t.Fatalf("counts %v", counts)
	}
}
