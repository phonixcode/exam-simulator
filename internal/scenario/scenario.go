package scenario

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"gopkg.in/yaml.v3"
)

type Scenario struct {
	Name       string      `yaml:"name"`
	Mode       string      `yaml:"mode"`
	Timezone   string      `yaml:"timezone"`
	OutputDir  string      `yaml:"outputDir"`
	ECS        ECS         `yaml:"ecs"`
	EDS        []EDSServer `yaml:"eds"`
	Exam       Exam        `yaml:"exam"`
	Centres    Centres     `yaml:"centres"`
	Candidates Candidates  `yaml:"candidates"`
	Behaviour  Behaviour   `yaml:"behaviour"`
	Thresholds Thresholds  `yaml:"thresholds"`
	Upload     Upload      `yaml:"upload"`

	Dir      string         `yaml:"-"`
	Location *time.Location `yaml:"-"`
}

type ECS struct {
	URL      string `yaml:"url"`
	Email    string `yaml:"email"`
	Password string `yaml:"password"`
}

type EDSServer struct {
	URL     string   `yaml:"url"`
	Centres []string `yaml:"centres"`
}

type Exam struct {
	Name             string     `yaml:"name"`
	Format           string     `yaml:"format"`
	DeliveryMethod   string     `yaml:"deliveryMethod"`
	ClientVersion    string     `yaml:"clientVersion"`
	DurationMinutes  int        `yaml:"durationMinutes"`
	StartLeadMinutes int        `yaml:"startLeadMinutes"`
	TimeTrapMinutes  int        `yaml:"timeTrapMinutes"`
	StartCode        string     `yaml:"startCode"`
	Proctoring       Proctoring `yaml:"proctoring"`
	Sessions         []Session  `yaml:"sessions"`
	Papers           []Paper    `yaml:"papers"`
}

type Proctoring struct {
	Enabled         bool    `yaml:"enabled"`
	SnapshotSeconds int     `yaml:"snapshotSeconds"`
	SuspiciousShare float64 `yaml:"suspiciousShare"`
}

type Session struct {
	Name            string   `yaml:"name"`
	Date            string   `yaml:"date"`
	Start           string   `yaml:"start"`
	DurationMinutes int      `yaml:"durationMinutes"`
	Papers          []string `yaml:"papers"`
}

type Paper struct {
	Code         string         `yaml:"code"`
	Name         string         `yaml:"name"`
	QuestionFile string         `yaml:"questionFile"`
	AnswerFile   string         `yaml:"answerFile"`
	QuestionJSON string         `yaml:"questionJson"`
	Generate     map[string]int `yaml:"generate"`
	Style        string         `yaml:"style"`
}

func (p Paper) Generated() bool {
	return p.QuestionFile == "" && p.QuestionJSON == ""
}

func (p Paper) Source() string {
	switch {
	case p.QuestionFile != "":
		return filepath.Base(p.QuestionFile)
	case p.QuestionJSON != "":
		return filepath.Base(p.QuestionJSON)
	}
	var parts []string
	for _, kind := range QuestionTypes {
		if count := p.Generate[kind]; count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, kind))
		}
	}
	if p.Style != "" {
		parts = append(parts, p.Style+" style")
	}
	return "generated " + strings.Join(parts, ", ")
}

type Centres struct {
	Generate int              `yaml:"generate"`
	Existing []ExistingCentre `yaml:"existing"`
}

type ExistingCentre struct {
	Code     string `yaml:"code"`
	Password string `yaml:"password"`
}

type Candidates struct {
	PerCentre    int           `yaml:"perCentre"`
	Combinations []Combination `yaml:"combinations"`
}

type Combination struct {
	Papers []string `yaml:"papers"`
	Share  float64  `yaml:"share"`
}

type Behaviour struct {
	PaceMinutes             float64            `yaml:"paceMinutes"`
	Seed                    int64              `yaml:"seed"`
	DisconnectGraceSeconds  int                `yaml:"disconnectGraceSeconds"`
	StillWritingHoldSeconds int                `yaml:"stillWritingHoldSeconds"`
	Mix                     map[string]float64 `yaml:"mix"`
}

type Upload struct {
	SpreadMinutes       float64 `yaml:"spreadMinutes"`
	Concurrency         int     `yaml:"concurrency"`
	PartSize            int     `yaml:"partSize"`
	GradeTimeoutMinutes int     `yaml:"gradeTimeoutMinutes"`
}

type Thresholds struct {
	MaxErrorRate float64        `yaml:"maxErrorRate"`
	P95Ms        map[string]int `yaml:"p95Ms"`
}

const (
	Absent       = "absent"
	Rescheduled  = "rescheduled"
	Late         = "late"
	Disconnect   = "disconnect"
	ComputerSwap = "computer-swap"
	Relogin      = "relogin"
	Malpractice  = "malpractice"
	Infraction   = "infraction"
	StillWriting = "still-writing"
	Chrome       = "chrome"
	BrowserCrash = "browser-crash"
	Normal       = "normal"
)

var Profiles = []string{Absent, Rescheduled, Late, Disconnect, ComputerSwap, Relogin, Malpractice, Infraction, StillWriting, Chrome, BrowserCrash}

var defaultMix = map[string]float64{
	Absent: 0.04, Rescheduled: 0.02, Late: 0.10, Disconnect: 0.08, ComputerSwap: 0.03,
	Relogin: 0.03, Malpractice: 0.02, Infraction: 0.03, StillWriting: 0.05,
}

var deliveryMethods = []string{"WEB_CBT", "SECURE_BROWSER_CBT", "OFFLINE_CBT"}

const (
	ModeExam   = "exam"
	ModeUpload = "upload"
	ModeSetup  = "setup"
)

const (
	FormatSingle   = "SINGLE"
	FormatCombined = "COMBINED"
)

var QuestionTypes = []string{"MCQ", "TRUE_FALSE", "MULTIPLE_RESPONSE", "FILL_IN_THE_BLANK", "MATCHING", "DRAG_AND_DROP", "ESSAY"}

var styles = []string{"", "maths"}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func Load(path string) (*Scenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var missing []string
	expanded := envRef.ReplaceAllStringFunc(string(raw), func(ref string) string {
		name := envRef.FindStringSubmatch(ref)[1]
		value, ok := os.LookupEnv(name)
		if !ok {
			missing = append(missing, name)
		}
		return value
	})
	if len(missing) > 0 {
		return nil, fmt.Errorf("set these environment variables first: %s", strings.Join(missing, ", "))
	}

	var s Scenario
	decoder := yaml.NewDecoder(strings.NewReader(expanded))
	decoder.KnownFields(true)
	if err := decoder.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	s.Dir = filepath.Dir(abs)
	s.applyDefaults()
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

func (s *Scenario) applyDefaults() {
	if s.Name == "" {
		s.Name = "Simulated exam"
	}
	if s.Mode == "" {
		s.Mode = ModeExam
	}
	if s.Timezone == "" {
		s.Timezone = "Africa/Lagos"
	}
	if s.OutputDir == "" {
		s.OutputDir = "runs"
	}
	if !filepath.IsAbs(s.OutputDir) {
		s.OutputDir = filepath.Join(s.Dir, s.OutputDir)
	}
	if s.Exam.Name == "" {
		s.Exam.Name = s.Name
	}
	if s.Exam.Format == "" {
		s.Exam.Format = FormatCombined
	}
	if s.Exam.DeliveryMethod == "" {
		s.Exam.DeliveryMethod = "WEB_CBT"
	}
	if s.Exam.ClientVersion == "" {
		s.Exam.ClientVersion = "1.0.0"
	}
	if s.Exam.DurationMinutes == 0 {
		s.Exam.DurationMinutes = 60
	}
	if s.Exam.StartLeadMinutes == 0 {
		s.Exam.StartLeadMinutes = 2
	}
	if s.Exam.TimeTrapMinutes == 0 {
		s.Exam.TimeTrapMinutes = 60
	}
	if s.Exam.Proctoring.Enabled && s.Exam.Proctoring.SnapshotSeconds == 0 {
		s.Exam.Proctoring.SnapshotSeconds = 60
	}
	codes := make([]string, len(s.Exam.Papers))
	for i := range s.Exam.Papers {
		paper := &s.Exam.Papers[i]
		codes[i] = paper.Code
		if paper.Generated() && len(paper.Generate) == 0 {
			paper.Generate = map[string]int{"MCQ": 50}
		}
		for _, file := range []*string{&paper.QuestionFile, &paper.AnswerFile, &paper.QuestionJSON} {
			if *file != "" && !filepath.IsAbs(*file) {
				*file = filepath.Join(s.Dir, *file)
			}
		}
	}
	if len(s.Exam.Sessions) == 0 {
		if s.Exam.Format == FormatSingle {
			for i, code := range codes {
				s.Exam.Sessions = append(s.Exam.Sessions, Session{Name: fmt.Sprintf("Session %d", i+1), Papers: []string{code}})
			}
		} else {
			s.Exam.Sessions = []Session{{Name: "Session 1", Papers: codes}}
		}
	}
	for i := range s.Exam.Sessions {
		session := &s.Exam.Sessions[i]
		if session.Name == "" {
			session.Name = fmt.Sprintf("Session %d", i+1)
		}
		if session.DurationMinutes == 0 {
			session.DurationMinutes = s.Exam.DurationMinutes
		}
	}
	if s.Candidates.PerCentre == 0 {
		s.Candidates.PerCentre = 50
	}
	if len(s.Candidates.Combinations) == 0 {
		s.Candidates.Combinations = []Combination{{Papers: codes, Share: 1}}
	}
	if s.Behaviour.PaceMinutes == 0 {
		s.Behaviour.PaceMinutes = 15
	}
	if s.Behaviour.Seed == 0 {
		s.Behaviour.Seed = 7
	}
	if s.Behaviour.DisconnectGraceSeconds == 0 {
		s.Behaviour.DisconnectGraceSeconds = 15
	}
	if s.Behaviour.StillWritingHoldSeconds == 0 {
		s.Behaviour.StillWritingHoldSeconds = 60
	}
	if s.Behaviour.Mix == nil {
		s.Behaviour.Mix = defaultMix
	}
	if s.Thresholds.MaxErrorRate == 0 {
		s.Thresholds.MaxErrorRate = 0.01
	}
	if s.Upload.PartSize == 0 {
		s.Upload.PartSize = 50
	}
	if s.Upload.GradeTimeoutMinutes == 0 {
		s.Upload.GradeTimeoutMinutes = 120
	}
}

func (s *Scenario) validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	location, err := time.LoadLocation(s.Timezone)
	if err != nil {
		add("timezone %q is not a known time zone", s.Timezone)
	}
	s.Location = location

	if _, err := parseBaseURL(s.ECS.URL); err != nil {
		add("ecs.url: %v", err)
	}
	if s.ECS.Email == "" || s.ECS.Password == "" {
		add("ecs.email and ecs.password are required")
	}
	if s.Mode != ModeExam && s.Mode != ModeUpload && s.Mode != ModeSetup {
		add("mode must be %s, %s or %s", ModeExam, ModeUpload, ModeSetup)
	}
	if s.Mode == ModeExam && len(s.EDS) == 0 {
		add("eds: list at least one EDS server")
	}
	if s.Mode == ModeUpload {
		if s.Timed() {
			add("mode upload runs today: leave out the sessions' date and start")
		}
		if s.Upload.SpreadMinutes < 0 || s.Upload.Concurrency < 0 || s.Upload.PartSize < 1 || s.Upload.GradeTimeoutMinutes < 1 {
			add("upload: spreadMinutes and concurrency must not be negative; partSize and gradeTimeoutMinutes must be at least 1")
		}
	}
	catchAll := 0
	for i, server := range s.EDS {
		if _, err := parseBaseURL(server.URL); err != nil {
			add("eds[%d].url: %v", i, err)
		}
		if len(server.Centres) == 0 {
			catchAll++
		}
	}
	if catchAll > 1 {
		add("eds: only one server may leave centres empty (it takes every centre not listed elsewhere)")
	}

	if !slices.Contains(deliveryMethods, s.Exam.DeliveryMethod) {
		add("exam.deliveryMethod must be one of %s", strings.Join(deliveryMethods, ", "))
	}
	if proctoring := s.Exam.Proctoring; proctoring.Enabled {
		if s.Exam.DeliveryMethod == "OFFLINE_CBT" {
			add("exam.proctoring needs exam.deliveryMethod WEB_CBT or SECURE_BROWSER_CBT")
		}
		if proctoring.SnapshotSeconds < 60 || proctoring.SnapshotSeconds > 3600 {
			add("exam.proctoring.snapshotSeconds must be 60 to 3600")
		}
		if proctoring.SuspiciousShare < 0 || proctoring.SuspiciousShare > 1 {
			add("exam.proctoring.suspiciousShare must be 0 to 1")
		}
	}
	if s.Exam.Format != FormatSingle && s.Exam.Format != FormatCombined {
		add("exam.format must be %s or %s", FormatSingle, FormatCombined)
	}
	if s.Exam.DurationMinutes < 1 {
		add("exam.durationMinutes must be at least 1")
	}
	if s.Exam.TimeTrapMinutes < 1 {
		add("exam.timeTrapMinutes must be at least 1")
	}
	if len(s.Exam.Papers) == 0 {
		add("exam.papers: list at least one paper")
	}
	codes := map[string]bool{}
	for i, paper := range s.Exam.Papers {
		if paper.Code == "" || paper.Name == "" {
			add("exam.papers[%d]: code and name are required", i)
		}
		if codes[paper.Code] {
			add("exam.papers[%d]: code %q is used twice", i, paper.Code)
		}
		codes[paper.Code] = true
		if (paper.QuestionFile == "") != (paper.AnswerFile == "") {
			add("exam.papers[%d]: give both questionFile (DOCX) and answerFile (CSV)", i)
		}
		if paper.QuestionFile != "" && paper.QuestionJSON != "" {
			add("exam.papers[%d]: use questionFile/answerFile or questionJson, not both", i)
		}
		if !paper.Generated() && len(paper.Generate) > 0 {
			add("exam.papers[%d]: generate is only for papers without question files", i)
		}
		for kind, count := range paper.Generate {
			if !slices.Contains(QuestionTypes, kind) {
				add("exam.papers[%d].generate.%s is not a question type (%s)", i, kind, strings.Join(QuestionTypes, ", "))
			}
			if count < 0 {
				add("exam.papers[%d].generate.%s must not be negative", i, kind)
			}
		}
		if !slices.Contains(styles, paper.Style) {
			add("exam.papers[%d].style must be empty or maths", i)
		}
		for _, file := range []string{paper.QuestionFile, paper.AnswerFile, paper.QuestionJSON} {
			if file == "" {
				continue
			}
			if _, err := os.Stat(file); err != nil {
				add("exam.papers[%d]: %s not found", i, file)
			}
		}
	}

	problems = append(problems, s.validateSessions(codes)...)

	if s.Centres.Generate < 0 || s.Centres.Generate+len(s.Centres.Existing) == 0 {
		add("centres: generate at least one centre or list existing ones")
	}
	for i, centre := range s.Centres.Existing {
		if centre.Code == "" || centre.Password == "" {
			add("centres.existing[%d]: code and password are required", i)
		}
	}
	for _, code := range s.CentreCodes("X") {
		if s.Mode == ModeExam && s.EDSFor(code) == "" {
			add("centre %s has no EDS server (list it under eds[].centres or leave one server's centres empty)", code)
		}
	}

	if s.Candidates.PerCentre < 1 {
		add("candidates.perCentre must be at least 1")
	}
	shares := 0.0
	for i, combination := range s.Candidates.Combinations {
		if len(combination.Papers) == 0 {
			add("candidates.combinations[%d]: list at least one paper", i)
		}
		for _, code := range combination.Papers {
			if !codes[code] {
				add("candidates.combinations[%d]: paper %q is not in exam.papers", i, code)
			}
		}
		if combination.Share < 0 {
			add("candidates.combinations[%d].share must not be negative", i)
		}
		shares += combination.Share
	}
	if shares <= 0 {
		add("candidates.combinations: at least one share must be above 0")
	}

	total := 0.0
	for profile, share := range s.Behaviour.Mix {
		if !slices.Contains(Profiles, profile) {
			add("behaviour.mix.%s is not a known profile (%s)", profile, strings.Join(Profiles, ", "))
		}
		if share < 0 {
			add("behaviour.mix.%s must not be negative", profile)
		}
		if (profile == Chrome || profile == BrowserCrash) && share > 0 && !s.SecureBrowser() {
			add("behaviour.mix.%s needs exam.deliveryMethod SECURE_BROWSER_CBT", profile)
		}
		total += share
	}
	if total > 1 {
		add("behaviour.mix shares add up to %.2f; they must be at most 1 (the rest sit normally)", total)
	}
	shortest := s.Exam.DurationMinutes
	for _, session := range s.Exam.Sessions {
		shortest = min(shortest, session.DurationMinutes)
	}
	if s.Behaviour.PaceMinutes <= 0 || s.Behaviour.PaceMinutes > float64(shortest) {
		add("behaviour.paceMinutes must be above 0 and at most the shortest session (%d minutes)", shortest)
	}

	if len(problems) > 0 {
		return errors.New("\n  - " + strings.Join(problems, "\n  - "))
	}
	return nil
}

func (s *Scenario) CentreCodes(runTag string) []string {
	var codes []string
	for _, centre := range s.Centres.Existing {
		codes = append(codes, centre.Code)
	}
	for i := 1; i <= s.Centres.Generate; i++ {
		codes = append(codes, GeneratedCentreCode(runTag, i))
	}
	return codes
}

func GeneratedCentreCode(runTag string, index int) string {
	return fmt.Sprintf("SIM-%s-%02d", runTag, index)
}

func (s *Scenario) EDSFor(centreCode string) string {
	fallback := ""
	for _, server := range s.EDS {
		if len(server.Centres) == 0 {
			fallback = server.URL
			continue
		}
		if slices.Contains(server.Centres, centreCode) {
			return server.URL
		}
	}
	return fallback
}

func (s *Scenario) ExistingPassword(code string) string {
	for _, centre := range s.Centres.Existing {
		if centre.Code == code {
			return centre.Password
		}
	}
	return ""
}

func (s *Scenario) SecureBrowser() bool {
	return s.Exam.DeliveryMethod == "SECURE_BROWSER_CBT"
}

func (s *Scenario) RemoteHosts() []string {
	var hosts []string
	urls := []string{s.ECS.URL}
	for _, server := range s.EDS {
		urls = append(urls, server.URL)
	}
	for _, raw := range urls {
		u, err := parseBaseURL(raw)
		if err != nil {
			continue
		}
		host := u.Hostname()
		if !slices.Contains([]string{"localhost", "127.0.0.1", "::1", "host.docker.internal"}, host) && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func parseBaseURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q must be a full http(s) URL, for example http://localhost:3003", raw)
	}
	return u, nil
}
