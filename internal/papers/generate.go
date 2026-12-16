package papers

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"

	"github.com/MorgenExamV2/exam-simulator/internal/ecs"
)

var letters = []string{"A", "B", "C", "D", "E"}

type generator struct {
	name   string
	maths  bool
	random *rand.Rand
}

func Generate(name string, counts map[string]int, style string, seed int64) ([]ecs.QuestionGroup, int) {
	g := &generator{name: name, maths: style == "maths", random: rand.New(rand.NewPCG(uint64(seed), 11))}
	var group ecs.QuestionGroup
	order := 0
	for _, kind := range []string{"MCQ", "TRUE_FALSE", "MULTIPLE_RESPONSE", "FILL_IN_THE_BLANK", "MATCHING", "DRAG_AND_DROP"} {
		for range counts[kind] {
			order++
			group.Objective = append(group.Objective, g.objective(kind, order))
		}
	}
	for range counts["ESSAY"] {
		order++
		group.Theory = append(group.Theory, ecs.TheoryQuestion{
			Order:    order,
			Question: fmt.Sprintf("<p>%s essay question %d (simulated): discuss the main causes and effects, with examples.</p>", name, order),
			Mark:     10,
		})
	}
	return []ecs.QuestionGroup{group}, order
}

func (g *generator) objective(kind string, order int) ecs.ObjectiveQuestion {
	q := ecs.ObjectiveQuestion{Order: order, Type: kind}
	switch kind {
	case "MCQ":
		if g.maths {
			q.Question, q.Options, q.Answer = g.mathsChoice(order)
			break
		}
		q.Question = fmt.Sprintf("%s question %d (simulated): which statement is correct?", g.name, order)
		q.Options = g.statements(4, order)
		q.Answer = letters[g.random.IntN(4)]
	case "TRUE_FALSE":
		q.Question = fmt.Sprintf("%s statement %d (simulated) is true.", g.name, order)
		q.Answer = []string{"T", "F"}[g.random.IntN(2)]
	case "MULTIPLE_RESPONSE":
		q.Question = fmt.Sprintf("%s question %d (simulated): select all the statements that are correct.", g.name, order)
		q.Options = g.statements(5, order)
		picked := g.random.Perm(5)[:2]
		slices.Sort(picked)
		q.Answer = []string{letters[picked[0]], letters[picked[1]]}
	case "FILL_IN_THE_BLANK":
		if g.maths {
			a, b := 3+g.random.IntN(9), 3+g.random.IntN(9)
			q.Question = fmt.Sprintf("Evaluate %d &times; %d = ____", a, b)
			q.Answer = strconv.Itoa(a * b)
			break
		}
		q.Question = fmt.Sprintf("%s question %d (simulated): the capital of Nigeria is ____.", g.name, order)
		q.Answer = "Abuja"
		q.AcceptedAnswers = []string{"abuja", "ABUJA"}
	case "MATCHING":
		q.Question = fmt.Sprintf("%s question %d (simulated): choose the term that matches the definition.", g.name, order)
		q.InteractionFormat = "dropdown"
		q.Options = g.statements(4, order)
		q.Answer = letters[g.random.IntN(4)]
	case "DRAG_AND_DROP":
		q.Question = fmt.Sprintf("%s question %d (simulated): drag each term to its description.", g.name, order)
		answer := map[string]string{}
		for i, target := range g.random.Perm(4) {
			id := strconv.Itoa(i + 1)
			q.Slots = append(q.Slots, ecs.Slot{ID: id, Text: fmt.Sprintf("Description %d", i+1)})
			q.Labels = append(q.Labels, ecs.Label{ID: letters[i], Text: fmt.Sprintf("Term %s", letters[i])})
			answer[id] = letters[target]
		}
		q.Answer = answer
	}
	return q
}

func (g *generator) statements(count, order int) []ecs.Option {
	options := make([]ecs.Option, count)
	for i := range options {
		options[i] = ecs.Option{Option: fmt.Sprintf("Statement %s for question %d", letters[i], order), ReturnValue: letters[i]}
	}
	return options
}

func (g *generator) mathsChoice(order int) (string, []ecs.Option, string) {
	r := g.random
	var question string
	var correct int
	switch order % 5 {
	case 0:
		a, x := 2+r.IntN(8), 1+r.IntN(12)
		b := 1 + r.IntN(20)
		question = fmt.Sprintf("Solve for x: %dx + %d = %d", a, b, a*x+b)
		correct = x
	case 1:
		a, b := 2+r.IntN(3), 2+r.IntN(3)
		question = fmt.Sprintf("Evaluate 2<sup>%d</sup> &minus; %d<sup>2</sup>", a+3, b)
		correct = 1<<(a+3) - b*b
	case 2:
		k := 2 + r.IntN(5)
		question = fmt.Sprintf("If log<sub>2</sub> y = %d, find y", k)
		correct = 1 << k
	case 3:
		a, n := 2+r.IntN(6), 2+r.IntN(3)
		question = fmt.Sprintf("Find dy/dx at x = 1 when y = %dx<sup>%d</sup>", a, n)
		correct = a * n
	default:
		a, b := 2+r.IntN(9), 2+r.IntN(9)
		question = fmt.Sprintf("Find the sum of the roots of x<sup>2</sup> &minus; %dx + %d = 0", a+b, a*b)
		correct = a + b
	}
	values := []int{correct}
	for len(values) < 4 {
		candidate := correct + r.IntN(11) - 5
		if !slices.Contains(values, candidate) {
			values = append(values, candidate)
		}
	}
	r.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
	options := make([]ecs.Option, 4)
	answer := ""
	for i, value := range values {
		options[i] = ecs.Option{Option: strconv.Itoa(value), ReturnValue: letters[i]}
		if value == correct {
			answer = letters[i]
		}
	}
	return question, options, answer
}
