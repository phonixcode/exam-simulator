# English passage and cloze: local repro

This sets up the Use of English paper from SIB (2026 EXAM, UOE FORM) on your local stack. You can use it to see the empty space above passage and cloze questions in the candidate app, and to check your fix.

## The issue

On QA, candidates writing English saw two problems:

1. **Questions out of order.** "From the passage above" came before the question that holds the passage. **Fixed in eds-api**: grouped questions now keep their order, and only ungrouped questions are shuffled.
2. **Empty space above the question** (cloze questions). **Still to fix in the candidate app.**

Cause of the empty space: the cloze group's passage text from SIB is `<p><br></p>`, an empty line.
- `splitCombinedPrompt` uses the group text as the passage whenever a question has a group: `components/exam-session/objective/combined/types.ts`.
- `CombinedWorkspace` then draws it as a passage block and adds `mt-[34px]` above the question: `themes/default/components/exam-session/objective/combined/CombinedWorkspace.tsx`.
- `HtmlContent` only skips an empty string, so `<p><br></p>` still draws an empty block with `whitespace-pre-wrap` and large line heights.

## 1. Start the local stack

From `workshop/docker`. Add the JAMB theme variables if you want to see the JAMB look the screenshots came from:

```bash
EDS_UI_THEME=jamb CANDIDATE_UI_THEME=jamb docker compose -f docker-compose.local.yml up -d --build
```

Use eds-api with the ordering fix so you only see the empty-space problem. Without it, the order is wrong as well.

## 2. Create the English exam

```bash
python3 setup.py
```

Needs Python 3.9 or newer; nothing to install. The script:
- creates a published exam with one English session that starts in 2 minutes and lasts 2 hours;
- creates one centre and one candidate;
- downloads the exam to the local EDS.

It prints:

```
Session     UOE-REPRO-XXXX, 11:46-13:46 Lagos time
Centre      UOE-REPRO-CXXXX
Password    xxxxxxxxxx   (EDS admin login)
Start code  UOEXXXX
Candidate   2026XXXXXXXXUE
```

Run it before 21:40 Lagos time, because the session can't run past midnight. Run it again whenever you need a fresh candidate: a candidate's question order is saved when they start.

Settings come from environment variables:

| Variable | Default |
|---|---|
| `ECS_URL` | `http://localhost:3003/api` |
| `EDS_URL` | `http://localhost:3002/api` |
| `ECS_EMAIL` | `admin@local.test` |
| `ECS_PASSWORD` | `Admin123!` |

## 3. Start the session

1. Open EDS admin at http://localhost:3000 and sign in with the centre code and password.
2. Once the start time has passed, activate the session, then start it with the start code.

## 4. Sit as the candidate

1. Open http://localhost:3001. Use server address `localhost:3002`.
2. Sign in with the candidate number.
3. Go through the questions:

| Questions | What it is | What you see now |
|---|---|---|
| 1–5 | comprehension; the passage is inside question 1 | no gap (group text is empty) |
| **6–15** | **cloze; group text is `<p><br></p>`** | **empty space above the question** |
| 16–25 | literature passage; group text is a heading | heading, then the question (correct) |
| 26–60 | ungrouped, shuffled | no gap |

## 5. Expected result after the fix

- Questions 6–15 start at the top of the panel with no space above them, like questions 1–5.
- Question 16 onwards still shows the "This question is based on…" heading above the question.
- Group text with no visible content (`<p><br></p>`, `<p>&nbsp;</p>`, whitespace) counts as no passage, so no block is drawn and no `mt-[34px]` is added.

## Files

- `uoe-form-2026.json` — the 60 English questions from the SIB pull. It keeps SIB's groups and group text exactly as delivered, including the empty `<p><br></p>`.
- `setup.py` — creates the exam described above.
