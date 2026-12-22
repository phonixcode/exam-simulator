package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/MorgenExamV2/exam-simulator/internal/ecs"
	"github.com/MorgenExamV2/exam-simulator/internal/eds"
	"github.com/MorgenExamV2/exam-simulator/internal/httpx"
	"github.com/MorgenExamV2/exam-simulator/internal/papers"
	"github.com/MorgenExamV2/exam-simulator/internal/results"
	"github.com/MorgenExamV2/exam-simulator/internal/scenario"
	"github.com/MorgenExamV2/exam-simulator/internal/sim"
)

var generatedStates = []string{"Lagos", "Oyo", "Kano", "Enugu", "Abia", "Rivers", "Kaduna", "Edo", "Bauchi", "Osun"}

var generatedLGAs = map[string][]string{
	"Lagos":  {"Ikeja", "Surulere", "Alimosho"},
	"Oyo":    {"Ibadan North", "Ogbomosho North"},
	"Kano":   {"Nassarawa", "Fagge"},
	"Enugu":  {"Enugu North", "Nsukka"},
	"Abia":   {"Umuahia North", "Aba South"},
	"Rivers": {"Port Harcourt", "Obio/Akpor"},
	"Kaduna": {"Kaduna North", "Zaria"},
	"Edo":    {"Oredo", "Egor"},
	"Bauchi": {"Bauchi", "Katagum"},
	"Osun":   {"Osogbo", "Ife Central"},
}

func (r *Runner) preflight(ctx context.Context) error {
	if err := r.ecs.Health(ctx); err != nil {
		return fmt.Errorf("ECS at %s is not reachable: %w", r.scenario.ECS.URL, err)
	}
	if err := r.ecs.Login(ctx); err != nil {
		return err
	}
	r.logf("   ECS %s: up, signed in", r.scenario.ECS.URL)
	for _, server := range r.scenario.EDS {
		health, err := eds.GetHealth(ctx, server.URL, r.recorder)
		if err != nil {
			return fmt.Errorf("EDS at %s is not reachable: %w", server.URL, err)
		}
		if r.scenario.SecureBrowser() && health.MinClientVersion != "" {
			r.logf("   EDS %s: up, needs secure browser %s or newer (simulating %s)", server.URL, health.MinClientVersion, r.scenario.Exam.ClientVersion)
		} else {
			r.logf("   EDS %s: up", server.URL)
		}
	}
	return nil
}

func (r *Runner) setupExam(ctx context.Context) error {
	s := r.scenario
	slots, err := s.Schedule(time.Now())
	if err != nil {
		return err
	}
	r.startCode = s.Exam.StartCode
	if r.startCode == "" {
		r.startCode = "SIM" + r.runTag
	}
	r.result.ExamName = fmt.Sprintf("%s (%s)", s.Exam.Name, r.runTag)
	first, last := slots[0].Start, slots[0].Start
	for _, slot := range slots {
		if slot.Start.Before(first) {
			first = slot.Start
		}
		if slot.Start.After(last) {
			last = slot.Start
		}
	}

	examID, err := r.ecs.CreateExam(ctx, ecs.ExamInput{
		Name:           r.result.ExamName,
		Description:    "Created by exam-simulator run " + r.runTag + ". Safe to delete.",
		Instruction:    "<p>Answer all questions. Each question carries one mark.</p>",
		StartDate:      first.Format("2006-01-02"),
		EndDate:        last.Format("2006-01-02"),
		Format:         s.Exam.Format,
		DeliveryMethod: s.Exam.DeliveryMethod,
		ShuffleMode:    "BOTH",
		CalculatorType: "SCIENTIFIC",
	})
	if err != nil {
		return fmt.Errorf("create exam: %w", err)
	}
	r.result.ExamID = examID
	r.logf("   %s exam %s (%s)", s.Exam.Format, r.result.ExamName, examID)

	settings := map[string]any{"requireBiometrics": false, "startCode": r.startCode}
	switch s.Exam.TimeTrapMinutes {
	case 60:
		settings["timeTrapMode"] = "SIXTY_MINUTES"
	case 90:
		settings["timeTrapMode"] = "NINETY_MINUTES"
	default:
		settings["timeTrapMode"] = "CUSTOM"
		settings["customTimeTrapMinutes"] = s.Exam.TimeTrapMinutes
	}
	if proctoring := s.Exam.Proctoring; proctoring.Enabled {
		if s.SecureBrowser() {
			settings["proctoringEnabled"] = true
		} else {
			settings["webProctoringEnabled"] = true
		}
		settings["proctoringSnapshotIntervalSeconds"] = proctoring.SnapshotSeconds
		settings["proctoringEventSnapshots"] = true
	}
	if err := r.ecs.UpdateSettings(ctx, examID, settings); err != nil {
		return fmt.Errorf("exam settings: %w", err)
	}

	if err := r.createSessions(ctx, examID, slots); err != nil {
		return err
	}
	if err := r.linkCentres(ctx); err != nil {
		return err
	}
	roster := r.buildRoster()
	if path, err := r.writeFile("candidates.csv", sim.RosterCSV(roster)); err == nil {
		r.result.Files["candidates"] = path
	}
	if err := r.importRoster(ctx, roster); err != nil {
		return err
	}
	r.planCandidates(roster)

	if err := r.ecs.Publish(ctx, examID); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	r.logf("   exam published")
	if err := r.allowChromeBeforeExam(ctx); err != nil {
		return err
	}
	return r.saveCredentials()
}

const importBatchRows = 5000

func (r *Runner) importRoster(ctx context.Context, roster []sim.Candidate) error {
	byCentre := map[string][]sim.Candidate{}
	for _, row := range roster {
		byCentre[row.CentreCode] = append(byCentre[row.CentreCode], row)
	}
	imported := 0
	var batch []sim.Candidate
	for i, centre := range r.centres {
		batch = append(batch, byCentre[centre.code]...)
		if len(batch) < importBatchRows && i < len(r.centres)-1 {
			continue
		}
		result, err := r.ecs.ImportCandidates(ctx, sim.RosterCSV(batch))
		if err != nil {
			return fmt.Errorf("import candidates: %w", err)
		}
		if result.Failed > 0 {
			first := ""
			if len(result.Failures) > 0 {
				first = fmt.Sprintf(" (row %d: %s)", result.Failures[0].Row, result.Failures[0].Message)
			}
			return fmt.Errorf("candidate import: %d of %d rows failed%s", result.Failed, result.Total, first)
		}
		imported += result.Imported
		if len(roster) > importBatchRows {
			r.logf("   %d of %d candidate sittings imported", imported, len(roster))
		}
		batch = nil
	}
	r.logf("   %d candidate sittings imported", imported)
	return nil
}

func (r *Runner) allowChromeBeforeExam(ctx context.Context) error {
	allowed := 0
	for _, session := range r.sessions {
		for _, centre := range session.centres {
			for _, plan := range centre.plans {
				if plan.Profile != scenario.Chrome {
					continue
				}
				if err := r.allowChrome(ctx, session.code, plan.RegistrationNumber, "Simulated: candidate allowed Chrome before the exam."); err != nil {
					return fmt.Errorf("allow Chrome for %s: %w", plan.RegistrationNumber, err)
				}
				allowed++
			}
		}
	}
	if allowed > 0 {
		r.logf("   Chrome allowed in ECS for %d candidate sittings", allowed)
	}
	return nil
}

func (r *Runner) allowChrome(ctx context.Context, sessionCode, registrationNumber, reason string) error {
	candidateID, registrationID, err := r.ecs.FindRegistration(ctx, r.result.ExamID, registrationNumber, sessionCode)
	if err != nil {
		return err
	}
	return r.ecs.AllowChrome(ctx, candidateID, registrationID, reason)
}

func (r *Runner) createSessions(ctx context.Context, examID string, slots []scenario.Slot) error {
	s := r.scenario
	papers := map[string]scenario.Paper{}
	for _, paper := range s.Exam.Papers {
		papers[paper.Code] = paper
	}
	days := map[string]string{}
	perDay := map[string]int{}
	subjectNumber := 0
	for i, spec := range s.Exam.Sessions {
		slot := slots[i]
		date := slot.Start.Format("2006-01-02")
		dayID, known := days[date]
		if !known {
			id, err := r.ecs.CreateDay(ctx, examID, fmt.Sprintf("Day %d", len(days)+1), date, len(days) == 0)
			if err != nil {
				return fmt.Errorf("exam day %s: %w", date, err)
			}
			days[date], dayID = id, id
		}
		perDay[date]++
		session := &sessionRun{
			spec:  spec,
			code:  fmt.Sprintf("SIM-%s-S%d", r.runTag, i+1),
			slot:  slot,
			board: sim.NewBoard(),
		}
		session.result = &results.SessionResult{
			Name: spec.Name, Code: session.code, Date: date,
			Start: slot.Start.Format("15:04"), End: slot.End.Format("15:04"),
		}
		if err := r.ecs.CreateSession(ctx, examID, dayID, ecs.SessionInput{
			Name: spec.Name, Code: session.code, StartTime: session.result.Start, EndTime: session.result.End,
			DurationInMinutes: spec.DurationMinutes, SortOrder: perDay[date],
		}); err != nil {
			return fmt.Errorf("session %s: %w", spec.Name, err)
		}
		r.logf("   session %s %q on %s, %s–%s (%s)", session.code, spec.Name, date, session.result.Start, session.result.End, s.Timezone)

		for _, code := range spec.Papers {
			paper := papers[code]
			subjectNumber++
			examSubjectID, err := r.ecs.CreateSubject(ctx, session.code, subjectNumber, paper.Code, paper.Name)
			if err != nil {
				return fmt.Errorf("subject %s: %w", paper.Code, err)
			}
			count, source, err := r.importPaper(ctx, examSubjectID, paper, subjectNumber)
			if err != nil {
				return fmt.Errorf("questions for %s: %w", paper.Code, err)
			}
			r.examSubjectIDs = append(r.examSubjectIDs, examSubjectID)
			session.result.Papers = append(session.result.Papers, results.PaperResult{Code: paper.Code, Name: paper.Name, Source: source, Questions: count})
			r.subjectNumbers[paper.Code] = subjectNumber
			r.logf("      paper %s %s: %d questions (%s)", paper.Code, paper.Name, count, source)
		}
		r.sessions = append(r.sessions, session)
	}
	r.logf("   start code %s", r.startCode)
	return nil
}

func (r *Runner) importPaper(ctx context.Context, examSubjectID string, paper scenario.Paper, number int) (int, string, error) {
	switch {
	case paper.QuestionFile != "":
		question, err := os.ReadFile(paper.QuestionFile)
		if err != nil {
			return 0, "", err
		}
		answer, err := os.ReadFile(paper.AnswerFile)
		if err != nil {
			return 0, "", err
		}
		count, err := r.ecs.ImportQuestionFiles(ctx, examSubjectID,
			httpx.File{Field: "questionFile", Name: filepath.Base(paper.QuestionFile), Content: question,
				MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
			httpx.File{Field: "answerFile", Name: filepath.Base(paper.AnswerFile), Content: answer, MimeType: "text/csv"})
		return count, paper.Source(), err
	case paper.QuestionJSON != "":
		raw, err := os.ReadFile(paper.QuestionJSON)
		if err != nil {
			return 0, "", err
		}
		var groups []struct {
			Objective []json.RawMessage `json:"objective"`
			Theory    []json.RawMessage `json:"theory"`
		}
		if err := json.Unmarshal(raw, &groups); err != nil {
			return 0, "", fmt.Errorf("%s is not a list of question groups: %w", paper.QuestionJSON, err)
		}
		count := 0
		for _, group := range groups {
			count += len(group.Objective) + len(group.Theory)
		}
		return count, paper.Source(), r.ecs.ImportQuestions(ctx, examSubjectID, json.RawMessage(raw))
	default:
		groups, count := papers.Generate(paper.Name, paper.Generate, paper.Style, r.scenario.Behaviour.Seed+int64(number))
		return count, paper.Source(), r.ecs.ImportQuestions(ctx, examSubjectID, groups)
	}
}

func (r *Runner) linkCentres(ctx context.Context) error {
	s := r.scenario
	for i, code := range s.CentreCodes(r.runTag) {
		password := s.ExistingPassword(code)
		created := password == ""
		input := ecs.CentreInput{Code: code}
		if created {
			state := generatedStates[i%len(generatedStates)]
			input.Name = fmt.Sprintf("Simulated Centre %s", strings.TrimPrefix(code, "SIM-"))
			input.State = state
			input.Address = "Simulated centre, " + state
			input.Capacity = s.Candidates.PerCentre
			input.AdminName = fmt.Sprintf("Centre Manager %d", i+1)
			input.AdminPhone = fmt.Sprintf("0803%07d", 1200000+i*7919)
		} else {
			existing, err := r.ecs.FindCentre(ctx, code)
			if err != nil {
				return fmt.Errorf("look up centre %s: %w", code, err)
			}
			if existing == nil {
				return fmt.Errorf("centre %s is listed under centres.existing but does not exist in ECS", code)
			}
			input.Name = existing.Name
		}
		for _, session := range r.sessions {
			input.SessionCode = session.code
			if err := r.ecs.LinkCentre(ctx, input); err != nil {
				return fmt.Errorf("link centre %s to %s: %w", code, session.code, err)
			}
		}
		if created {
			lgas := generatedLGAs[input.State]
			if err := r.ecs.SetCentreLGA(ctx, code, lgas[(i/len(generatedStates))%len(lgas)]); err != nil {
				return fmt.Errorf("LGA for %s: %w", code, err)
			}
			generated, err := r.ecs.GenerateCentrePassword(ctx, code)
			if err != nil {
				return fmt.Errorf("password for %s: %w", code, err)
			}
			password = generated
		}
		server := s.EDSFor(code)
		r.centres = append(r.centres, &centreRun{
			code:      code,
			serverURL: server,
			network:   20 + i,
			password:  password,
			created:   created,
			result:    &results.CentreResult{Code: code, EDS: server, Created: created},
		})
		verb := "linked existing centre"
		if created {
			verb = "created centre"
		}
		r.logf("   %s %s to %d session(s) (EDS %s)", verb, code, len(r.sessions), server)
	}
	return nil
}

func (r *Runner) buildRoster() []sim.Candidate {
	s := r.scenario
	codes := make([]string, len(r.centres))
	for i, centre := range r.centres {
		codes[i] = centre.code
	}
	sessions := make([]sim.RosterSession, len(r.sessions))
	for i, session := range r.sessions {
		subjects := map[string]int{}
		for _, paper := range session.spec.Papers {
			subjects[paper] = r.subjectNumbers[paper]
		}
		sessions[i] = sim.RosterSession{Code: session.code, Subjects: subjects}
	}
	combinations := make([]sim.Combination, len(s.Candidates.Combinations))
	for i, combination := range s.Candidates.Combinations {
		combinations[i] = sim.Combination{Papers: combination.Papers, Share: combination.Share}
	}
	return sim.BuildRoster(sim.RosterInput{
		Centres:      codes,
		PerCentre:    s.Candidates.PerCentre,
		Sessions:     sessions,
		Combinations: combinations,
		SerialBase:   int(time.Now().UnixMilli()%9000) * 10000,
		Seed:         s.Behaviour.Seed,
	})
}

func (r *Runner) planCandidates(roster []sim.Candidate) {
	rows := map[string][]sim.Candidate{}
	people := map[string]map[string]bool{}
	for _, row := range roster {
		key := row.SessionCode + "/" + row.CentreCode
		rows[key] = append(rows[key], row)
		if people[row.CentreCode] == nil {
			people[row.CentreCode] = map[string]bool{}
		}
		people[row.CentreCode][row.RegistrationNumber] = true
	}
	for _, centre := range r.centres {
		centre.result.Candidates = len(people[centre.code])
	}
	pace := time.Duration(r.scenario.Behaviour.PaceMinutes * float64(time.Minute))
	r.result.Planned = map[string]int{}
	for i, session := range r.sessions {
		session.result.Planned = map[string]int{}
		for j, centre := range r.centres {
			sitting := &sittingCentre{
				Centre: sim.Centre{Code: centre.code, ServerURL: centre.serverURL, Network: centre.network},
				result: &results.SessionCentre{Code: centre.code, Profiles: map[string]int{}},
			}
			seed := r.scenario.Behaviour.Seed + int64(i*1000+j)
			sitting.plans = sim.AssignProfiles(rows[session.code+"/"+centre.code], r.scenario.Behaviour.Mix, pace, seed)
			sitting.result.Candidates = len(sitting.plans)
			for _, plan := range sitting.plans {
				sitting.result.Profiles[plan.Profile]++
				session.result.Planned[plan.Profile]++
				r.result.Planned[plan.Profile]++
			}
			session.result.Candidates += len(sitting.plans)
			session.centres = append(session.centres, sitting)
		}
	}
}

func (r *Runner) saveCredentials() error {
	var b strings.Builder
	fmt.Fprintf(&b, "exam=%s\nstartCode=%s\n", r.result.ExamID, r.startCode)
	for _, session := range r.sessions {
		fmt.Fprintf(&b, "session %s %q %s %s-%s\n", session.code, session.spec.Name, session.result.Date, session.result.Start, session.result.End)
	}
	for _, centre := range r.centres {
		if centre.created {
			fmt.Fprintf(&b, "centre %s password=%s\n", centre.code, centre.password)
		}
	}
	for _, session := range r.sessions {
		for _, centre := range session.centres {
			for _, plan := range centre.plans {
				if plan.Profile == scenario.Absent && r.scenario.Mode != scenario.ModeSetup {
					fmt.Fprintf(&b, "absent %s %s %s\n", session.code, centre.Code, plan.RegistrationNumber)
				}
			}
		}
	}
	if r.scenario.Mode == scenario.ModeSetup {
		for _, session := range r.sessions {
			for _, centre := range session.centres {
				for _, plan := range centre.plans {
					fmt.Fprintf(&b, "candidate %s %s %s\n", session.code, centre.Code, plan.RegistrationNumber)
				}
			}
		}
	}
	path, err := r.writeFile("credentials.txt", []byte(b.String()))
	if err == nil {
		r.result.Files["credentials"] = path
	}
	return err
}

func (r *Runner) loadAnswerKeys(ctx context.Context) error {
	r.correct = map[string]bool{}
	for _, id := range r.examSubjectIDs {
		correct, err := r.ecs.CorrectOptions(ctx, id)
		if err != nil {
			return err
		}
		for option := range correct {
			r.correct[option] = true
		}
	}
	r.result.AnswerOptions = len(r.correct)
	r.logf("   %d correct options loaded from ECS", len(r.correct))
	return nil
}
