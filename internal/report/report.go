package report

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/metrics"
	"github.com/MorgenExamV2/exam-simulator/internal/results"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

//go:embed report.html.tmpl
var pageTemplate string

var stateColours = map[string]string{
	sim.StateWaiting:      "#94a3b8",
	sim.StateSigningIn:    "#60a5fa",
	sim.StateWriting:      "#f59e0b",
	sim.StateStillWriting: "#a855f7",
	sim.StateSubmitted:    "#16a34a",
	sim.StateFailed:       "#dc2626",
}

type view struct {
	*results.Result
	Duration     string
	StatesChart  template.HTML
	TrafficChart template.HTML
	Ops          []opRow
	TallyRows    []pair
	PlannedRows  []pair
	ErrorRate    string
	Sitters      int
}

type opRow struct {
	metrics.OpSummary
	Bar        float64
	ErrorKinds string
}

type pair struct {
	Name  string
	Value int
}

func Render(result *results.Result) ([]byte, error) {
	page, err := template.New("report").Funcs(template.FuncMap{
		"seconds": formatSeconds,
		"kb":      func(value int) string { return fmt.Sprintf("%.0f", float64(value)/1024) },
		"ms":      func(value float64) string { return fmt.Sprintf("%.0f", value) },
		"percent": func(value float64) string { return fmt.Sprintf("%.2f%%", value*100) },
		"deref": func(value *int) string {
			if value == nil {
				return "–"
			}
			return fmt.Sprint(*value)
		},
		"yesno": func(value bool) string {
			if value {
				return "yes"
			}
			return "no"
		},
	}).Parse(pageTemplate)
	if err != nil {
		return nil, err
	}

	v := view{
		Result:       result,
		Duration:     result.FinishedAt.Sub(result.StartedAt).Round(time.Second).String(),
		StatesChart:  statesChart(result.Metrics.Samples),
		TrafficChart: trafficChart(result.Metrics.Throughput),
		TallyRows:    sortedPairs(result.Tally),
		PlannedRows:  sortedPairs(result.Planned),
		ErrorRate:    "0.00%",
	}
	if result.Metrics.Requests > 0 {
		v.ErrorRate = fmt.Sprintf("%.2f%%", float64(result.Metrics.Errors)/float64(result.Metrics.Requests)*100)
	}
	for profile, count := range result.Planned {
		if profile != "absent" && profile != "rescheduled" {
			v.Sitters += count
		}
	}
	slowest := 1.0
	for _, op := range result.Metrics.Ops {
		slowest = math.Max(slowest, op.P95Ms)
	}
	for _, op := range result.Metrics.Ops {
		var kinds []string
		for kind, count := range op.ErrorKind {
			kinds = append(kinds, fmt.Sprintf("%s ×%d", kind, count))
		}
		sort.Strings(kinds)
		v.Ops = append(v.Ops, opRow{OpSummary: op, Bar: op.P95Ms / slowest * 100, ErrorKinds: strings.Join(kinds, ", ")})
	}

	var buffer bytes.Buffer
	if err := page.Execute(&buffer, v); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func sortedPairs(values map[string]int) []pair {
	pairs := make([]pair, 0, len(values))
	for name, value := range values {
		pairs = append(pairs, pair{name, value})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Name < pairs[j].Name })
	return pairs
}

func formatSeconds(seconds float64) string {
	total := int(seconds)
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

type series struct {
	name   string
	colour string
	points [][2]float64
}

func statesChart(samples []metrics.Sample) template.HTML {
	var lines []series
	for _, state := range sim.States {
		colour, shown := stateColours[state]
		if !shown {
			continue
		}
		line := series{name: state, colour: colour}
		peak := 0
		for _, sample := range samples {
			line.points = append(line.points, [2]float64{sample.At, float64(sample.Counts[state])})
			peak = max(peak, sample.Counts[state])
		}
		if peak > 0 {
			lines = append(lines, line)
		}
	}
	return lineChart(lines, "candidates")
}

func trafficChart(points []metrics.Throughput) template.HTML {
	requests := series{name: "requests per second", colour: "#2563eb"}
	errors := series{name: "errors per second", colour: "#dc2626"}
	for _, point := range points {
		requests.points = append(requests.points, [2]float64{point.At, float64(point.Requests) / 5})
		errors.points = append(errors.points, [2]float64{point.At, float64(point.Errors) / 5})
	}
	return lineChart([]series{requests, errors}, "per second")
}

func lineChart(lines []series, unit string) template.HTML {
	const width, height, left, right, top, bottom = 900.0, 260.0, 52.0, 16.0, 12.0, 34.0
	maxX, maxY := 1.0, 1.0
	for _, line := range lines {
		for _, point := range line.points {
			maxX = math.Max(maxX, point[0])
			maxY = math.Max(maxY, point[1])
		}
	}
	maxY = niceCeiling(maxY)
	x := func(value float64) float64 { return left + value/maxX*(width-left-right) }
	y := func(value float64) float64 { return top + (1-value/maxY)*(height-top-bottom) }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %.0f %.0f" role="img" aria-label="%s over time">`, width, height, unit)
	for i := 0; i <= 4; i++ {
		value := maxY * float64(i) / 4
		fmt.Fprintf(&b, `<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" class="grid"/>`, left, width-right, y(value), y(value))
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" class="tick" text-anchor="end">%s</text>`, left-6, y(value)+4, trimFloat(value))
	}
	for i := 0; i <= 6; i++ {
		value := maxX * float64(i) / 6
		fmt.Fprintf(&b, `<text x="%.1f" y="%.1f" class="tick" text-anchor="middle">%s</text>`, x(value), height-12, formatSeconds(value))
	}
	for _, line := range lines {
		if len(line.points) == 0 {
			continue
		}
		var path strings.Builder
		for i, point := range line.points {
			command := "L"
			if i == 0 {
				command = "M"
			}
			fmt.Fprintf(&path, "%s%.1f,%.1f ", command, x(point[0]), y(point[1]))
		}
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="2"><title>%s</title></path>`, path.String(), line.colour, template.HTMLEscapeString(line.name))
	}
	b.WriteString(`</svg><div class="legend">`)
	for _, line := range lines {
		fmt.Fprintf(&b, `<span><i style="background:%s"></i>%s</span>`, line.colour, template.HTMLEscapeString(line.name))
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}

func niceCeiling(value float64) float64 {
	magnitude := math.Pow(10, math.Floor(math.Log10(value)))
	for _, step := range []float64{1, 2, 2.5, 5, 10} {
		if step*magnitude >= value {
			return step * magnitude
		}
	}
	return 10 * magnitude
}

func trimFloat(value float64) string {
	if value == math.Trunc(value) {
		return fmt.Sprintf("%.0f", value)
	}
	return fmt.Sprintf("%.1f", value)
}
