package metrics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	bucketSeconds = 5
	problemLimit  = 500
)

type Recorder struct {
	start time.Time

	mu            sync.Mutex
	ops           map[string]*opStats
	buckets       map[int]*Throughput
	samples       []Sample
	problems      []Problem
	problemsTotal int
}

type opStats struct {
	durations []float64
	errors    map[string]int
}

type Throughput struct {
	At       float64 `json:"at"`
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
}

type Sample struct {
	At     float64        `json:"at"`
	Counts map[string]int `json:"counts"`
}

type Problem struct {
	At     float64 `json:"at"`
	Who    string  `json:"who"`
	What   string  `json:"what"`
	Detail string  `json:"detail"`
}

type OpSummary struct {
	Name      string         `json:"name"`
	Count     int            `json:"count"`
	Errors    int            `json:"errors"`
	ErrorRate float64        `json:"errorRate"`
	MeanMs    float64        `json:"meanMs"`
	P50Ms     float64        `json:"p50Ms"`
	P95Ms     float64        `json:"p95Ms"`
	P99Ms     float64        `json:"p99Ms"`
	MaxMs     float64        `json:"maxMs"`
	ErrorKind map[string]int `json:"errorKinds,omitempty"`
}

type Snapshot struct {
	Requests      int          `json:"requests"`
	Errors        int          `json:"errors"`
	Ops           []OpSummary  `json:"ops"`
	Throughput    []Throughput `json:"throughput"`
	Samples       []Sample     `json:"samples"`
	Problems      []Problem    `json:"problems"`
	ProblemsTotal int          `json:"problemsTotal"`
}

type StatusCoder interface {
	StatusCode() int
}

func New() *Recorder {
	return &Recorder{start: time.Now(), ops: map[string]*opStats{}, buckets: map[int]*Throughput{}}
}

func (r *Recorder) Since() float64 {
	return time.Since(r.start).Seconds()
}

func (r *Recorder) Observe(name string, took time.Duration, err error) {
	at := r.Since()
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := r.ops[name]
	if stats == nil {
		stats = &opStats{errors: map[string]int{}}
		r.ops[name] = stats
	}
	stats.durations = append(stats.durations, float64(took.Microseconds())/1000)
	index := int(at) / bucketSeconds
	bucket := r.buckets[index]
	if bucket == nil {
		bucket = &Throughput{At: float64(index * bucketSeconds)}
		r.buckets[index] = bucket
	}
	bucket.Requests++
	if err != nil {
		stats.errors[ErrorKind(err)]++
		bucket.Errors++
	}
}

func (r *Recorder) Time(name string, fn func() error) error {
	started := time.Now()
	err := fn()
	r.Observe(name, time.Since(started), err)
	return err
}

func (r *Recorder) Problem(who, what string, detail any) {
	text := fmt.Sprint(detail)
	if err, ok := detail.(error); ok {
		text = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.problemsTotal++
	if len(r.problems) < problemLimit {
		r.problems = append(r.problems, Problem{At: r.Since(), Who: who, What: what, Detail: truncate(text, 300)})
	}
}

func (r *Recorder) Sample(counts map[string]int) {
	at := r.Since()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, Sample{At: at, Counts: counts})
}

func (r *Recorder) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot := Snapshot{
		Samples:       append([]Sample(nil), r.samples...),
		Problems:      append([]Problem(nil), r.problems...),
		ProblemsTotal: r.problemsTotal,
	}
	for name, stats := range r.ops {
		summary := summarise(name, stats)
		snapshot.Requests += summary.Count
		snapshot.Errors += summary.Errors
		snapshot.Ops = append(snapshot.Ops, summary)
	}
	sort.Slice(snapshot.Ops, func(i, j int) bool { return snapshot.Ops[i].Name < snapshot.Ops[j].Name })
	for _, bucket := range r.buckets {
		snapshot.Throughput = append(snapshot.Throughput, *bucket)
	}
	sort.Slice(snapshot.Throughput, func(i, j int) bool { return snapshot.Throughput[i].At < snapshot.Throughput[j].At })
	return snapshot
}

func summarise(name string, stats *opStats) OpSummary {
	sorted := append([]float64(nil), stats.durations...)
	sort.Float64s(sorted)
	summary := OpSummary{Name: name, Count: len(sorted)}
	for kind, count := range stats.errors {
		summary.Errors += count
		if summary.ErrorKind == nil {
			summary.ErrorKind = map[string]int{}
		}
		summary.ErrorKind[kind] = count
	}
	if len(sorted) == 0 {
		return summary
	}
	total := 0.0
	for _, ms := range sorted {
		total += ms
	}
	summary.ErrorRate = float64(summary.Errors) / float64(len(sorted))
	summary.MeanMs = round(total / float64(len(sorted)))
	summary.P50Ms = percentile(sorted, 50)
	summary.P95Ms = percentile(sorted, 95)
	summary.P99Ms = percentile(sorted, 99)
	summary.MaxMs = round(sorted[len(sorted)-1])
	return summary
}

func percentile(sorted []float64, p float64) float64 {
	rank := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return round(sorted[max(0, min(rank, len(sorted)-1))])
}

func round(value float64) float64 {
	return math.Round(value*10) / 10
}

func ErrorKind(err error) string {
	var coded StatusCoder
	switch {
	case errors.As(err, &coded):
		return fmt.Sprintf("HTTP %d", coded.StatusCode())
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return truncate(err.Error(), 60)
}

func truncate(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
