# exam-simulator

`examsim` runs a complete exam day against ECS and EDS, with no manual steps, and
produces a report.

One command does what used to take several scripts and a person watching:

1. Checks that ECS and every EDS server are up.
2. Creates the exam in ECS: settings (time trap, start code), days, sessions,
   papers, centres and candidates. Then publishes it.
3. Loads the answer keys from the ECS API.
4. Downloads each exam day and the operation codes to each EDS server on that day (ECS only hands out today's exam day), up to 30 minutes before its first session.
5. For each session, in order:
   - Activates and starts it at every centre at its start time.
   - Runs every candidate registered for it at the same time. Each has its own
     simulated computer (IP address, browser or secure-browser identity) and
     makes the same REST and Socket.IO calls as the candidate app.
   - Ends the session, uploads each centre's results to ECS, and waits for the
     upload to finish.
6. Checks the outcome in ECS (downloaded, uploaded, candidates reported).
7. Writes `result.json` and a self-contained `report.html`.

## Install

Needs Go 1.24 or newer to build. The result is a single file with no runtime
dependencies.

```bash
go build -o examsim ./cmd/examsim
```

Cross-compile for QA machines:

```bash
GOOS=windows GOARCH=amd64 go build -o dist/examsim.exe ./cmd/examsim
GOOS=linux   GOARCH=amd64 go build -o dist/examsim-linux ./cmd/examsim
GOOS=darwin  GOARCH=arm64 go build -o dist/examsim-mac ./cmd/examsim
```

## Run

```bash
export ECS_EMAIL=admin@local.test
export ECS_PASSWORD='Admin123!'

./examsim validate scenarios/local-quick.yaml   # check the file, show the plan
./examsim run scenarios/local-quick.yaml        # run the exam day
```

Example scenarios:

| File | Shows |
|---|---|
| `local-quick.yaml` | One COMBINED session; each candidate sees only their own papers |
| `local-single-sessions.yaml` | SINGLE format: three sessions, one paper each, back to back |
| `local-question-types.yaml` | Every gradable question type, essays, and a maths-style paper |
| `jupeb-week.yaml` | The JUPEB August 2026 week with the real DOCX/CSV papers |
| `local-chrome-override.yaml` | A 20-minute Secure Browser exam starting in 3 minutes, with both Chrome override flows |
| `grading-load.yaml` | Upload mode: no EDS, times how long ECS takes to ingest and grade many centres' uploads |

Press Ctrl+C once to stop early; the report is still written. Press it again to
quit at once.

Exit code `0` means every phase and check passed, `1` means something failed, and
`2` means the scenario or command is wrong. CI can rely on these codes.

### Other environments

Point `ecs.url` and `eds[].url` at the environment. A run against anything other
than localhost needs `--confirm-remote`, because it creates real exams, centres
and candidates there:

```bash
./examsim run scenarios/staging.yaml --confirm-remote
```

What a run creates on the target:

- **Exam:** named `<exam.name> (<run tag>)`, described as created by the
  simulator.
- **Sessions:** coded `SIM-<run tag>-S1`, `-S2`, and so on.
- **Centres:** new centres coded `SIM-<run tag>-NN`.
- **Candidates:** synthetic candidates with `@example.com` emails.

Existing centres listed under `centres.existing` are only linked to the sessions.
Their name is read from ECS and sent back unchanged, and their password is never
regenerated.

## Scenario file

Secrets come from environment variables written as `${NAME}`; the run stops if
one is missing. Unknown keys are rejected, so typos are caught.

```yaml
name: Local quick exam day
timezone: Africa/Lagos              # session times and exam date

ecs:
  url: http://localhost:3003/api    # ECS API base, including /api
  email: ${ECS_EMAIL}
  password: ${ECS_PASSWORD}

eds:                                # one entry per EDS server
  - url: http://lagos-eds:3002      # EDS server root (API at /api, socket at /socket.io)
    centres: [LAG-02]
  - url: http://localhost:3002      # no centres listed: takes every other centre

exam:
  name: Simulated exam
  format: SINGLE                    # SINGLE: one paper per session | COMBINED: several (default)
  deliveryMethod: WEB_CBT           # WEB_CBT | SECURE_BROWSER_CBT | OFFLINE_CBT
  clientVersion: 1.0.0              # secure-browser version candidates report
  durationMinutes: 60               # default for sessions that don't set one
  startLeadMinutes: 2               # first session starts this long after the run begins
  timeTrapMinutes: 60               # 60, 90 or any custom number
  proctoring:                       # optional; off by default
    enabled: true                   # turns on proctoring for the exam and sends events + snapshots
    snapshotSeconds: 60             # 60-3600, scheduled snapshot interval
    suspiciousShare: 0.2            # share of candidates who rush, switch tabs, look away, show a second face or leave the camera
  sessions:                         # optional; see "Sessions" below
    - { name: Mathematics, papers: [MTH] }
    - { name: Physics, durationMinutes: 90, papers: [PHY] }
  papers:
    - code: MTH                     # generated questions
      name: Mathematics
      style: maths                  # maths-looking stems and computed answers
      generate: { MCQ: 40, FILL_IN_THE_BLANK: 5 }
    - code: PHY                     # a real paper: Word questions + CSV key
      name: Physics
      questionFile: papers/physics.docx
      answerFile: papers/physics.csv
    - code: BIO                     # questions in the ECS JSON import format
      name: Biology
      questionJson: papers/biology.json

centres:
  generate: 3                       # new SIM-<tag>-NN centres
  existing:                         # optional real centres
    - { code: ABI-01, password: ${ABI01_PASSWORD} }

candidates:
  perCentre: 250                    # people per centre
  combinations:                     # which papers each person takes; default: all of them
    - { papers: [MTH, PHY], share: 0.7 }
    - { papers: [BIO], share: 0.3 }

behaviour:
  paceMinutes: 15                   # how long the sitting takes in real time
  seed: 7                           # same seed, same candidates and behaviour
  disconnectGraceSeconds: 15        # EDS CANDIDATE_DISCONNECT_GRACE_SECONDS
  stillWritingHoldSeconds: 60       # wait before ending sessions on candidates still writing
  mix:                              # share of candidates per behaviour; the rest sit normally
    absent: 0.04
    rescheduled: 0.02
    late: 0.10
    disconnect: 0.08
    computer-swap: 0.03
    relogin: 0.03
    malpractice: 0.02
    infraction: 0.03
    still-writing: 0.05

thresholds:                         # failing any of these fails the run
  maxErrorRate: 0.01
  p95Ms:
    eds.candidate.login: 1500
    ws.answer.save: 1000
```

### Sessions

- No `sessions`: a COMBINED exam gets one session with every paper, and a SINGLE
  exam gets one session per paper.
- Every paper belongs to exactly one session. In a SINGLE exam a session holds
  exactly one paper.
- A candidate sits every session that holds at least one of their papers, and
  sees only their own papers in it. The roster has one row per person per
  session.
- Without `date` and `start`, sessions run back to back from the run start, a
  minute apart, so a whole timetable fits in one sitting. Use short
  `durationMinutes` for quick runs.
- To follow a real timetable, give every session a `date` (YYYY-MM-DD) and a
  `start` (HH:MM). The run then waits for each one, overnight if needed.
  Sessions on the same day must not overlap, because ECS rejects that.

### Papers

`generate` takes counts per question type:

| Type | What the candidate sends |
|---|---|
| MCQ | One option |
| TRUE_FALSE | True or False |
| MULTIPLE_RESPONSE | Several options |
| FILL_IN_THE_BLANK | Typed text |
| MATCHING | One option from a dropdown |
| DRAG_AND_DROP | Each label placed on a slot |
| ESSAY | A few sentences of text |

MAPPING (pins on an image) needs an uploaded image, so it can only come from
`questionJson`.

Real papers go through the same ECS import an admin uses: a Word file for the
questions and a CSV for the answers. ECS rejects these, and the run stops at
setup with ECS's own message:

- Word equations.
- EMF/WMF pictures.
- Numbering that isn't `1.` for questions and `A.` for options.

The JUPEB maths papers fail for this reason, so `jupeb-week.yaml` generates
maths in the maths style instead.

### Behaviours

| Profile | What the simulated candidate does |
|---|---|
| normal | Logs in, starts, answers 85–100% of questions, submits |
| absent | Never shows up |
| rescheduled | The centre admin reschedules them before the exam |
| late | Starts 20–45% of the way into the sitting |
| disconnect | Network drops halfway (socket cut, no clean close); comes back after the grace period |
| computer-swap | Admin releases the IP; candidate logs in again from a different machine |
| relogin | Admin allows a relogin; candidate logs in again from the same machine |
| malpractice | Admin reports malpractice halfway through |
| infraction | The client reports a focus-lost infraction |
| still-writing | Answers 60% and is still writing when the session is ended |
| chrome | Secure Browser exams only. An ECS admin allows Chrome before the download; the candidate sits the whole exam in Chrome |
| browser-crash | Secure Browser exams only. The Secure Browser dies halfway; Chrome is refused, then ECS allows Chrome, the centre syncs candidates and allows a relogin, and the candidate carries on in Chrome |

Each candidate gets a behaviour for each session separately. They answer option
questions correctly with a probability set by an "ability" score, using the real
answer keys, so grading and score reports look realistic.

## Setup mode (manual testing)

`mode: setup` only sets the exam up in ECS: papers, sessions, centres with
passwords, and candidates, then publishes it. Nothing is downloaded and no one
sits, so people can test the rest by hand. `credentials.txt` lists every
candidate's registration number with their session and centre. `eds:` may be
left out.

## Upload mode (grading load)

`mode: upload` tests ECS on its own: how fast it ingests and grades results when
many centres upload at once. No EDS server or candidate traffic is involved, so
a laptop can stand in for hundreds of centres.

1. Sets up the exam in ECS as usual (it runs today; sessions take no date).
2. Downloads each centre's package from ECS with the centre's code and
   password, as EDS does.
3. Builds each centre's finished results from it: every present candidate
   SUBMITTED, with MCQ answers chosen from the real option ids (right or wrong
   by the candidate's ability). `behaviour.mix.absent` sets who is absent.
   Only questions with options are answered, so use MCQ papers.
4. Uploads them with EDS's protocol: register the revision, then send the
   gzipped parts one after another.
5. Polls each package's upload status every 5 seconds until its grading run
   ends, and reports upload, ingest and grading times per package.

```yaml
mode: upload
upload:
  spreadMinutes: 0        # 0: every centre starts at once; 30: start times spread over 30 minutes
  concurrency: 0          # most centres uploading at a time; 0: no limit
  partSize: 50            # candidates per part (EDS's ECS_SYNC_CHUNK_SIZE)
  gradeTimeoutMinutes: 120
```

```bash
export ECS_URL=http://localhost:3003/api ECS_EMAIL=admin@local.test ECS_PASSWORD='Admin123!'
CENTRES=20 SPREAD_MINUTES=0 ./examsim run scenarios/grading-load.yaml
```

Ramp `CENTRES` 20 → 50 → 100 → 200 (250 candidates each; 200 is 50,000), and
run each step as a burst and spread. Watch the ECS side as well: grading
worker logs, Postgres connections and CPU.

## Report

Each run writes to `<outputDir>/<date-time>-<run tag>/`:

| File | Contents |
|---|---|
| `report.html` | Pass/fail, checks, sessions (papers, sittings, uploads), candidates over time, traffic, response times per call, phases, centres, behaviour, problems |
| `result.json` | Everything in the report, for comparing runs or feeding dashboards |
| `candidates.csv` | The roster that was imported |
| `credentials.txt` | Exam, sessions, start code, the passwords of centres the run created, and the absent candidates (free to sign in by hand) |

Call names in the report:

- `ecs.*`: the run's calls to ECS.
- `eds.*`: EDS REST calls, from the centre admin and the candidates.
- `ws.*`: Socket.IO commands, timed until the server's result event arrives.

## Client IP addresses

EDS locks each candidate to their machine's IP. Each simulated candidate sends
`X-Real-IP` with its own address (`10.<centre>.x.y`). EDS only honours that header
when the request comes through a proxy listed in its `TRUSTED_PROXIES`. The local
Docker stack trusts the Docker network, so every candidate gets its own address.
Elsewhere, candidates may all appear to come from the machine running `examsim`.
That still works, because EDS doesn't stop two candidates sharing an address, but
it won't test IP locking.

## Development

```bash
go test -race ./...
go vet ./...
```

Layout:

| Package | Role |
|---|---|
| `cmd/examsim` | Command line |
| `internal/scenario` | Scenario file loading and validation |
| `internal/runner` | The exam-day phases |
| `internal/ecs`, `internal/eds` | API clients |
| `internal/socketio` | Minimal Socket.IO v4 client (WebSocket transport) |
| `internal/papers` | Generated question papers |
| `internal/sim` | Rosters, behaviour profiles, the candidate sitting |
| `internal/metrics` | Timings, errors and the candidate timeline |
| `internal/report` | The HTML report |
