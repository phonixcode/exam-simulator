package sim

import (
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
)

type Plan struct {
	Candidate
	Profile    string
	Ability    float64
	StartDelay time.Duration
	Duration   time.Duration
	Seed       uint64
}

func AssignProfiles(roster []Candidate, mix map[string]float64, pace time.Duration, seed int64) []Plan {
	random := rand.New(rand.NewPCG(uint64(seed), 7))
	shuffled := append([]Candidate(nil), roster...)
	random.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

	var profiles []string
	for _, profile := range scenario.Profiles {
		count := int(math.Round(float64(len(roster)) * mix[profile]))
		for range count {
			profiles = append(profiles, profile)
		}
	}

	plans := make([]Plan, len(shuffled))
	for i, candidate := range shuffled {
		profile := scenario.Normal
		if i < len(profiles) {
			profile = profiles[i]
		}
		delay := time.Duration(float64(pace) * random.Float64() * 0.1)
		if profile == scenario.Late {
			delay = time.Duration(float64(pace) * (0.2 + random.Float64()*0.25))
		}
		plans[i] = Plan{
			Candidate:  candidate,
			Profile:    profile,
			Ability:    math.Min(0.95, math.Max(0.2, 0.35+random.Float64()*0.3+random.Float64()*0.25)),
			StartDelay: delay,
			Duration:   time.Duration(float64(pace-delay) * (0.6 + random.Float64()*0.35)),
			Seed:       random.Uint64(),
		}
	}
	return plans
}

const (
	StateWaiting      = "waiting"
	StateSigningIn    = "signing in"
	StateWriting      = "writing"
	StateSubmitted    = "submitted"
	StateStillWriting = "still writing"
	StateFailed       = "failed"
	StateAbsent       = "absent"
	StateRescheduled  = "rescheduled"
)

var States = []string{StateWaiting, StateSigningIn, StateWriting, StateStillWriting, StateSubmitted, StateFailed, StateAbsent, StateRescheduled}

type Board struct {
	mu     sync.Mutex
	states map[string]int
	tally  map[string]int
}

func NewBoard() *Board {
	return &Board{states: map[string]int{}, tally: map[string]int{}}
}

func (b *Board) Enter(state string) {
	b.mu.Lock()
	b.states[state]++
	b.mu.Unlock()
}

func (b *Board) Move(from, to string) {
	b.mu.Lock()
	b.states[from]--
	b.states[to]++
	b.mu.Unlock()
}

func (b *Board) Count(event string) {
	b.mu.Lock()
	b.tally[event]++
	b.mu.Unlock()
}

func (b *Board) States() map[string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]int, len(b.states))
	for state, count := range b.states {
		out[state] = count
	}
	return out
}

func (b *Board) Tally() map[string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]int, len(b.tally))
	for event, count := range b.tally {
		out[event] = count
	}
	return out
}
