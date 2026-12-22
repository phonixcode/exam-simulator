package scenario

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scenario.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimal = `
ecs: { url: http://localhost:3003/api, email: a@b.c, password: ${SIM_TEST_PASSWORD} }
eds: [{ url: http://localhost:3002 }]
exam: { papers: [{ code: GOV, name: Government }] }
centres: { generate: 2 }
`

func TestLoadsWithDefaultsAndEnvironmentSecrets(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "secret$1")
	s, err := Load(write(t, minimal))
	if err != nil {
		t.Fatal(err)
	}
	if s.ECS.Password != "secret$1" || s.Exam.DurationMinutes != 60 || s.Candidates.PerCentre != 50 || s.Exam.Papers[0].Generate["MCQ"] != 50 {
		t.Fatalf("defaults not applied: %+v", s)
	}
	if got := s.CentreCodes("AB12"); len(got) != 2 || got[0] != "SIM-AB12-01" {
		t.Fatalf("centre codes %v", got)
	}
	if s.EDSFor("SIM-AB12-02") != "http://localhost:3002" {
		t.Fatal("catch-all EDS not used")
	}
	if len(s.RemoteHosts()) != 0 {
		t.Fatal("localhost reported as remote")
	}
}

func TestNamesMissingEnvironmentVariables(t *testing.T) {
	os.Unsetenv("SIM_TEST_PASSWORD")
	_, err := Load(write(t, minimal))
	if err == nil || !strings.Contains(err.Error(), "SIM_TEST_PASSWORD") {
		t.Fatalf("got %v", err)
	}
}

func TestRejectsUnknownFieldsAndBadValues(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "x")
	_, err := Load(write(t, minimal+"behaviour: { mix: { absent: 0.7, teleport: 0.5 } }\n"))
	if err == nil || !strings.Contains(err.Error(), "teleport") || !strings.Contains(err.Error(), "add up to") {
		t.Fatalf("got %v", err)
	}
	_, err = Load(write(t, minimal+"surprise: true\n"))
	if err == nil || !strings.Contains(err.Error(), "surprise") {
		t.Fatalf("unknown field accepted: %v", err)
	}
}

func TestChromeProfilesNeedSecureBrowserExam(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "x")
	_, err := Load(write(t, minimal+"behaviour: { mix: { chrome: 0.1, browser-crash: 0.1 } }\n"))
	if err == nil || !strings.Contains(err.Error(), "mix.chrome needs") || !strings.Contains(err.Error(), "mix.browser-crash needs") {
		t.Fatalf("got %v", err)
	}
	secure := strings.Replace(minimal, "exam: {", "exam: { deliveryMethod: SECURE_BROWSER_CBT,", 1)
	if _, err := Load(write(t, secure+"behaviour: { mix: { chrome: 0.1, browser-crash: 0.1 } }\n")); err != nil {
		t.Fatal(err)
	}
}

func TestProctoringDefaultsAndLimits(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "x")
	proctored := strings.Replace(minimal, "exam: {", "exam: { proctoring: { enabled: true, suspiciousShare: 0.2 },", 1)
	s, err := Load(write(t, proctored))
	if err != nil {
		t.Fatal(err)
	}
	if s.Exam.Proctoring.SnapshotSeconds != 60 {
		t.Fatalf("snapshot interval %d", s.Exam.Proctoring.SnapshotSeconds)
	}
	bad := strings.Replace(minimal, "exam: {", "exam: { deliveryMethod: OFFLINE_CBT, proctoring: { enabled: true, snapshotSeconds: 30, suspiciousShare: 2 },", 1)
	_, err = Load(write(t, bad))
	for _, want := range []string{"needs exam.deliveryMethod", "snapshotSeconds must be", "suspiciousShare must be"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in %v", want, err)
		}
	}
}

func TestFlagsRemoteServers(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "x")
	body := strings.Replace(minimal, "http://localhost:3003/api", "https://ecs.staging.example.com/api", 1)
	s, err := Load(write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if hosts := s.RemoteHosts(); len(hosts) != 1 || hosts[0] != "ecs.staging.example.com" {
		t.Fatalf("remote hosts %v", hosts)
	}
}

const threePapers = `
ecs: { url: http://localhost:3003/api, email: a@b.c, password: x }
eds: [{ url: http://localhost:3002 }]
centres: { generate: 1 }
behaviour: { paceMinutes: 5 }
`

func TestSingleFormatGetsASessionPerPaperByDefault(t *testing.T) {
	s, err := Load(write(t, threePapers+`exam:
  format: SINGLE
  durationMinutes: 20
  papers: [{ code: A, name: A }, { code: B, name: B }, { code: C, name: C }]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Exam.Sessions) != 3 || s.Exam.Sessions[1].Papers[0] != "B" || s.Exam.Sessions[2].DurationMinutes != 20 {
		t.Fatalf("sessions %+v", s.Exam.Sessions)
	}
	now := time.Date(2026, 8, 3, 9, 0, 30, 0, s.Location)
	slots, err := s.Schedule(now)
	if err != nil {
		t.Fatal(err)
	}
	if got := slots[0].Start.Format("15:04"); got != "09:03" {
		t.Fatalf("first session starts %s", got)
	}
	if got := slots[1].Start.Format("15:04"); got != "09:24" {
		t.Fatalf("second session starts %s", got)
	}
}

func TestRejectsBadSessionLayouts(t *testing.T) {
	_, err := Load(write(t, threePapers+`exam:
  format: SINGLE
  papers: [{ code: A, name: A }, { code: B, name: B }, { code: C, name: C }]
  sessions:
    - { name: Morning, papers: [A, B] }
    - { name: Afternoon, papers: [A, Z] }
candidates:
  combinations: [{ papers: [A, Q], share: 1 }]
`))
	for _, want := range []string{"one paper per session", `"A" is already in Morning`, `"Z" is not in exam.papers`, `"C" is not in any session`, `paper "Q"`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("missing %q in %v", want, err)
		}
	}
}

func TestTimedSessionsMustNotOverlap(t *testing.T) {
	_, err := Load(write(t, threePapers+`exam:
  durationMinutes: 60
  papers: [{ code: A, name: A }, { code: B, name: B }]
  sessions:
    - { name: Morning, date: 2026-08-03, start: "09:00", papers: [A] }
    - { name: Late morning, date: 2026-08-03, start: "09:30", papers: [B] }
`))
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("got %v", err)
	}
}

func TestUploadModeNeedsNoEDSAndRunsToday(t *testing.T) {
	t.Setenv("SIM_TEST_PASSWORD", "x")
	upload := `
mode: upload
ecs: { url: http://localhost:3003/api, email: a@b.c, password: ${SIM_TEST_PASSWORD} }
exam: { papers: [{ code: GOV, name: Government }] }
centres: { generate: 2 }
`
	s, err := Load(write(t, upload))
	if err != nil {
		t.Fatal(err)
	}
	if s.Upload.PartSize != 50 || s.Upload.GradeTimeoutMinutes != 120 {
		t.Fatalf("upload defaults not applied: %+v", s.Upload)
	}
	dated := strings.Replace(upload, "papers: [{ code: GOV, name: Government }] }", "papers: [{ code: GOV, name: Government }], sessions: [{ name: S1, date: 2099-01-01, start: '09:00', papers: [GOV] }] }", 1)
	if _, err := Load(write(t, dated)); err == nil || !strings.Contains(err.Error(), "runs today") {
		t.Fatalf("got %v", err)
	}
	if _, err := Load(write(t, strings.Replace(upload, "mode: upload", "mode: teleport", 1))); err == nil || !strings.Contains(err.Error(), "mode must be") {
		t.Fatalf("got %v", err)
	}
}
