package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/runner"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
)

var version = "dev"

const usage = `examsim runs a complete simulated exam day against ECS and EDS.

Usage:
  examsim run <scenario.yaml> [--confirm-remote]
  examsim validate <scenario.yaml>
  examsim version

run        Sets up the exam in ECS, downloads it to EDS, sits every candidate,
           ends the sessions, uploads results and checks them in ECS. Writes
           result.json and report.html to the scenario's outputDir.
           Servers other than localhost need --confirm-remote, because the run
           creates real exams, centres and candidates there.
           With mode: upload it skips EDS: it builds each centre's finished
           results from the ECS download, uploads them as EDS does and times
           ECS until every package is graded.
validate   Checks the scenario file and prints what a run would do.

Exit codes: 0 passed, 1 a check or phase failed, 2 the scenario or command is wrong.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		os.Exit(run(os.Args[2:]))
	case "validate":
		os.Exit(validate(os.Args[2:]))
	case "version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

func load(command string, args []string, extra func(*flag.FlagSet)) (*scenario.Scenario, bool) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	if extra != nil {
		extra(flags)
	}
	var path string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	if err := flags.Parse(args); err != nil {
		return nil, false
	}
	if path == "" && flags.NArg() > 0 {
		path = flags.Arg(0)
	}
	if path == "" {
		fmt.Fprintf(os.Stderr, "examsim %s: give a scenario file\n", command)
		return nil, false
	}
	s, err := scenario.Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scenario is not valid: %v\n", err)
		return nil, false
	}
	return s, true
}

func run(args []string) int {
	confirmRemote := false
	s, ok := load("run", args, func(flags *flag.FlagSet) {
		flags.BoolVar(&confirmRemote, "confirm-remote", false, "allow a run against servers other than localhost")
	})
	if !ok {
		return 2
	}
	if remote := s.RemoteHosts(); len(remote) > 0 && !confirmRemote {
		fmt.Fprintf(os.Stderr, "This run would create exams, centres and candidates on %s.\nRerun with --confirm-remote if that is intended.\n", strings.Join(remote, ", "))
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		fmt.Fprintln(os.Stderr, "\nStopping: finishing the report. Press Ctrl+C again to quit at once.")
		stop()
	}()

	result, err := runner.New(s, os.Stdout).Run(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not write the run output: %v\n", err)
		return 1
	}
	if !result.Passed {
		return 1
	}
	return 0
}

func validate(args []string) int {
	s, ok := load("validate", args, nil)
	if !ok {
		return 2
	}
	centres := s.CentreCodes("XXXX")
	fmt.Printf("Scenario:   %s\n", s.Name)
	fmt.Printf("ECS:        %s (as %s)\n", s.ECS.URL, s.ECS.Email)
	if s.Mode == scenario.ModeUpload {
		pattern := "all centres at once"
		if s.Upload.SpreadMinutes > 0 {
			pattern = fmt.Sprintf("spread over %.0f min", s.Upload.SpreadMinutes)
		}
		concurrency := "no limit"
		if s.Upload.Concurrency > 0 {
			concurrency = fmt.Sprint(s.Upload.Concurrency)
		}
		fmt.Printf("Mode:       upload only (no EDS), %s, centres uploading at once: %s, %d candidates per part\n", pattern, concurrency, s.Upload.PartSize)
	}
	for _, server := range s.EDS {
		listed := "every other centre"
		if len(server.Centres) > 0 {
			listed = strings.Join(server.Centres, ", ")
		}
		fmt.Printf("EDS:        %s → %s\n", server.URL, listed)
	}
	fmt.Printf("Exam:       %s, %s, %s, time trap %d min\n", s.Exam.Name, s.Exam.Format, s.Exam.DeliveryMethod, s.Exam.TimeTrapMinutes)
	papers := map[string]scenario.Paper{}
	for _, paper := range s.Exam.Papers {
		papers[paper.Code] = paper
	}
	slots, scheduleErr := s.Schedule(time.Now())
	for i, session := range s.Exam.Sessions {
		when := "back to back from the run start"
		if scheduleErr == nil {
			when = fmt.Sprintf("%s %s–%s", slots[i].Start.Format("Mon 2 Jan"), slots[i].Start.Format("15:04"), slots[i].End.Format("15:04"))
		}
		fmt.Printf("Session:    %s, %d min, %s\n", session.Name, session.DurationMinutes, when)
		for _, code := range session.Papers {
			fmt.Printf("              %s %s: %s\n", code, papers[code].Name, papers[code].Source())
		}
	}
	for _, combination := range s.Candidates.Combinations {
		fmt.Printf("Takes:      %s (share %.2f)\n", strings.Join(combination.Papers, ", "), combination.Share)
	}
	fmt.Printf("Centres:    %d (%d new, %d existing)\n", len(centres), s.Centres.Generate, len(s.Centres.Existing))
	fmt.Printf("Candidates: %d per centre, %d in total, sitting over %.0f min\n",
		s.Candidates.PerCentre, s.Candidates.PerCentre*len(centres), s.Behaviour.PaceMinutes)
	var mix []string
	for _, profile := range scenario.Profiles {
		if share := s.Behaviour.Mix[profile]; share > 0 {
			mix = append(mix, fmt.Sprintf("%s %.0f%%", profile, share*100))
		}
	}
	fmt.Printf("Behaviour:  %s\n", strings.Join(mix, ", "))
	fmt.Printf("Output:     %s\n", s.OutputDir)
	if scheduleErr != nil {
		fmt.Printf("\nSchedule problem: %v\n", scheduleErr)
		return 2
	}
	if remote := s.RemoteHosts(); len(remote) > 0 {
		fmt.Printf("\nRemote servers (%s): run needs --confirm-remote.\n", strings.Join(remote, ", "))
	}
	return 0
}
