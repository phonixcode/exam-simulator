package scenario

import (
	"fmt"
	"sort"
	"time"
)

type Slot struct {
	Start time.Time
	End   time.Time
}

func (s *Scenario) Timed() bool {
	for _, session := range s.Exam.Sessions {
		if session.Start != "" || session.Date != "" {
			return true
		}
	}
	return false
}

func (s *Scenario) validateSessions(papers map[string]bool) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	owner := map[string]string{}
	for i, session := range s.Exam.Sessions {
		label := fmt.Sprintf("exam.sessions[%d] (%s)", i, session.Name)
		if len(session.Papers) == 0 {
			add("%s: list at least one paper", label)
		}
		if s.Exam.Format == FormatSingle && len(session.Papers) > 1 {
			add("%s: a SINGLE exam allows one paper per session; use COMBINED for several", label)
		}
		if session.DurationMinutes < 1 {
			add("%s: durationMinutes must be at least 1", label)
		}
		for _, code := range session.Papers {
			if !papers[code] {
				add("%s: paper %q is not in exam.papers", label, code)
			}
			if previous, taken := owner[code]; taken {
				add("%s: paper %q is already in %s", label, code, previous)
			}
			owner[code] = session.Name
		}
	}
	for code := range papers {
		if _, placed := owner[code]; !placed && len(s.Exam.Sessions) > 0 {
			add("exam.papers: %q is not in any session", code)
		}
	}

	if !s.Timed() || s.Location == nil {
		return problems
	}
	var slots []Slot
	var names []string
	for i, session := range s.Exam.Sessions {
		start, err := time.ParseInLocation("2006-01-02 15:04", session.Date+" "+session.Start, s.Location)
		if err != nil {
			add("exam.sessions[%d] (%s): give date as YYYY-MM-DD and start as HH:MM on every session, or on none", i, session.Name)
			continue
		}
		end := start.Add(time.Duration(session.DurationMinutes) * time.Minute)
		if end.YearDay() != start.YearDay() {
			add("exam.sessions[%d] (%s): runs past midnight", i, session.Name)
		}
		slots = append(slots, Slot{start, end})
		names = append(names, session.Name)
	}
	order := make([]int, len(slots))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return slots[order[a]].Start.Before(slots[order[b]].Start) })
	for k := 1; k < len(order); k++ {
		previous, current := order[k-1], order[k]
		if slots[current].Start.Before(slots[previous].End) {
			add("sessions %s and %s overlap; ECS does not allow that", names[previous], names[current])
		}
	}
	return problems
}

func (s *Scenario) Schedule(now time.Time) ([]Slot, error) {
	now = now.In(s.Location)
	slots := make([]Slot, len(s.Exam.Sessions))
	if s.Timed() {
		for i, session := range s.Exam.Sessions {
			start, err := time.ParseInLocation("2006-01-02 15:04", session.Date+" "+session.Start, s.Location)
			if err != nil {
				return nil, err
			}
			if !start.After(now) {
				return nil, fmt.Errorf("session %s starts at %s, which has passed", session.Name, start.Format("2006-01-02 15:04"))
			}
			slots[i] = Slot{start, start.Add(time.Duration(session.DurationMinutes) * time.Minute)}
		}
		return slots, nil
	}

	start := now.Add(time.Duration(s.Exam.StartLeadMinutes) * time.Minute).Truncate(time.Minute).Add(time.Minute)
	for i, session := range s.Exam.Sessions {
		end := start.Add(time.Duration(session.DurationMinutes) * time.Minute)
		if end.YearDay() != now.YearDay() {
			return nil, fmt.Errorf("back-to-back sessions would run past midnight (session %s ends %s); start earlier, shorten durations, or give each session a date and start", session.Name, end.Format("2006-01-02 15:04"))
		}
		slots[i] = Slot{start, end}
		start = end.Add(time.Minute)
	}
	return slots, nil
}
