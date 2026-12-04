# P1 — Baseline Deliverables

**Owner:** P1 (Pipeline structure + Validation gates)
**Scope:** Stages 1 + 2 of the pipeline (lint, unit test), the pipeline YAML structure itself, branch protection, and pipeline documentation.
**Total effort:** ~4–5 working days.

Each deliverable below has: **What** it is, **Why** it matters, **Done when** (acceptance criteria), **How** (concrete steps), **Files** touched, **Dependencies** on other people.

---

## D1. Pipeline YAML structure

### What
The overall shape of `bitbucket-pipelines.yml` — the YAML anchors, the trigger blocks, and the parallel groups that decide which steps run when.

### Why
Other workstreams (P2 Sonar, P3 build/deploy) plug into this. If the structure is messy or undocumented, they'll each invent their own.

### Done when
- `pull-requests:` pipeline runs lint + unit-test + commitlint **in parallel** (3 steps simultaneously) followed by sonar (sequential)
- `branches.main:` pipeline runs lint + unit-test in parallel, then sonar, then build, then deploy
- All step definitions use YAML anchors (`&lint`, `&unit-test`, etc.) so PR and main pipelines share the same code
- `image: golang:1.24` at the top — matches `go.mod`
- `caches:` defined for `~/go/pkg/mod` and `~/.cache/golangci-lint`
- The file passes `bitbucket validator` (paste into Bitbucket → Pipelines → Validate)

### How
The current file already has the right structure — verify it matches the table above and remove the `# TODO Fase 2/5` placeholder comments **only after** P2/P3 have replaced the placeholder steps with real ones (not yet — leave them for now).

### Files
[bitbucket-pipelines.yml](../bitbucket-pipelines.yml)

### Dependencies
None.

### Estimate
0.5 day.

---

## D2. Stage 1: Lint (gofmt + golangci-lint)

### What
First validation stage. Rejects code that doesn't pass `gofmt` formatting or any of the linters enabled in `.golangci.yml`.

### Why
Cheapest gate. Catches the most PRs. Runs first to fail fast.

### Done when
- The `lint` step runs `gofmt -l .` and fails if any file is listed
- The `lint` step runs `golangci-lint run ./...` with the version pinned (`v1.61.0`, **not** `latest`)
- Both `~/go/pkg/mod` and `~/.cache/golangci-lint` are cached between runs
- A test PR with deliberate `gofmt` violation (extra spaces in a function signature) → pipeline fails on lint stage with clear error pointing at the bad file
- A test PR with a deliberate `unused` variable → pipeline fails on lint stage citing `unused` linter

### How
The current YAML already does this. **You validate it** by opening a test PR with bad code:

```bash
cat > internal/handler/test_bad.go <<'EOF'
package handler

import (
	"fmt"
	"strings"
)

func BadFunction(  s string  )  string  {
	var unused string
	x := 1
	x = 2
	x = 3
	return fmt.Sprintf("%d", x) + strings.ToUpper(s) + unused
}
EOF
```

Push, open PR, watch lint stage fail. Then delete the file, push fix, watch it go green.

### Files
[bitbucket-pipelines.yml](../bitbucket-pipelines.yml) (already wired), [.golangci.yml](../.golangci.yml) (already wired)

### Dependencies
None.

### Estimate
0.5 day (mostly validation, not building).

---

## D3. Stage 2: Unit test (with race + coverage)

### What
Second validation stage. Runs `go test ./... -race -coverprofile=coverage.out -covermode=atomic` and emits the coverage profile as a Bitbucket artifact for Stage 3 (Sonar) to consume.

### Why
- `-race` catches data races (would otherwise only manifest in prod).
- `-coverprofile` produces the input Sonar needs to enforce coverage thresholds.
- `-covermode=atomic` is required when `-race` is on.

### Done when
- The `unit-test` step runs the exact command above
- A test failure makes the step exit non-zero → pipeline fails red
- A data race (e.g. unsynchronised counter increment in goroutines) is caught
- `coverage.out` is listed in the step's `artifacts:` block
- The step prints the coverage summary at the end (last 5 lines of `go tool cover -func=coverage.out`)
- Pipeline run downstream (the Sonar step in Stage 3, owned by P2) can read `coverage.out` from artifacts

### How
Already wired. Validate via two test PRs:

**Test 1 — failing test blocks:**
```go
// internal/service/test_fail_test.go
package service

import "testing"

func TestPipelineFailure(t *testing.T) {
	t.Fatal("intentional failure — pipeline validation")
}
```

**Test 2 — race detection works:**
```go
// internal/service/test_race_test.go
package service

import (
	"sync"
	"testing"
)

func TestPipelineRace(t *testing.T) {
	var counter int
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			counter++
		}()
	}
	wg.Wait()
}
```

Push each, watch the unit-test stage fail with the expected error.

### Files
[bitbucket-pipelines.yml](../bitbucket-pipelines.yml) (already wired)

### Dependencies
None.

### Estimate
0.5 day (validation).

---

## D4. commitlint — PR-title enforcement

### What
A pipeline step that runs **only on PRs** and checks the PR title against `commitlint.config.js`. Bad titles block the merge.

### Why
The proposal mandates Conventional Commits (`<type>(<scope>): <subject>`). Squash-merge means the PR title becomes the commit message on `main` — that commit message drives SemVer auto-tagging downstream (P3's work). If the title is garbage, the version bump is wrong.

### Done when
- The `commitlint` step is in the `pull-requests:` pipeline (not in `branches.main:` — there's no PR title there)
- Uses `node:20` image (overrides default `golang:1.24`)
- Installs `@commitlint/cli` and `@commitlint/config-conventional` without saving them
- Runs `echo "$BITBUCKET_PR_TITLE" | npx commitlint`
- A PR with title `Update some stuff` → step fails citing `type-enum` and `subject-case`
- A PR with title `feat(http): add /qr endpoint` → step passes

### How
Already wired. Validate with two test PRs (same branch can be reused — just edit the PR title):
1. Title: `Update some stuff` → expect FAIL
2. Title: `ci: test pipeline enforcement` → expect PASS

### Files
[bitbucket-pipelines.yml](../bitbucket-pipelines.yml), [commitlint.config.js](../commitlint.config.js)

### Dependencies
None.

### Estimate
0.25 day.

---

## D5. Branch protection on `main`

### What
Bitbucket UI configuration that prevents anyone from pushing directly to `main`, requires a PR with at least one non-author reviewer, requires the pipeline to be green, and disallows force-push or deletion.

### Why
Without this, the entire CI gate is bypassable. Anyone with write access could push broken code straight to main.

### Done when
- `git push origin main` from a clean clone gets rejected with `remote: error: refusing to update refs`
- A PR cannot be merged until at least 1 non-author reviewer approves
- A PR cannot be merged until the pipeline (lint + unit-test + sonar) is green
- A PR with unresolved comments cannot be merged
- `main` cannot be deleted or force-pushed, even by admins

### How
Walk through [docs/BRANCH_PROTECTION.md](BRANCH_PROTECTION.md) §1 click-by-click. The doc already exists. Then **verify by attempting direct push** per §4.

### Files
Bitbucket UI only. No code changes.

### Dependencies
None.

### Estimate
0.5 day (UI clicks + verification).

---

## D6. Branch rules for `feature/*`, `fix/*`, `chore/*`, `revert/*`

### What
Per [docs/BRANCH_PROTECTION.md](BRANCH_PROTECTION.md) §3 — separate, looser rules for feature-style branches. Allow force-push (so authors can rewrite history before merge) and allow deletion.

### Why
Feature branches are the author's playground. Squash-merge ensures only clean history lands on main. The branch itself is throwaway.

### Done when
- A force-push to `feature/anything` succeeds
- A `git push origin :feature/anything` (delete) succeeds
- The rules apply to all four prefixes: `feature/`, `fix/`, `chore/`, `revert/`

### How
Walk through [docs/BRANCH_PROTECTION.md](BRANCH_PROTECTION.md) §3. Add four separate rules or one combined pattern if Bitbucket supports it.

### Files
Bitbucket UI only.

### Dependencies
D5 (rules on `main` should be set first).

### Estimate
0.25 day.

---

## D7. Merge strategy: squash-only

### What
Force every PR to use squash-merge. Disable regular merge commits and fast-forward.

### Why
Squash-merge means **one commit per PR lands on `main`**. That commit's message is the PR title (which `commitlint` validated). That message drives SemVer auto-tagging downstream (P3's work). If you allow merge commits, the commit graph has multiple new commits per merge → SemVer breaks.

### Done when
- Repository settings → Merge strategies shows:
  - ✅ Squash enabled and **set as default**
  - ❌ Merge commit disabled
  - ❌ Fast-forward disabled
  - ✅ Close source branch on merge (auto-delete branch)
- A PR's "Merge" button shows only one option: "Squash and merge"

### How
[docs/BRANCH_PROTECTION.md](BRANCH_PROTECTION.md) §2.

### Files
Bitbucket UI only.

### Dependencies
None.

### Estimate
0.1 day.

---

## D8. Default reviewers

### What
Auto-add specific teammates as reviewers on every new PR.

### Why
Convenience — no need to remember to add reviewers each time. Doesn't enforce; branch protection (D5) is what blocks merge without approval.

### Done when
- Every new PR opens with the configured reviewers already attached
- The PR author is **not** auto-added (Bitbucket handles this correctly by default)

### How
Repository → Repository settings → Default reviewers → Add teammates.

Recommendation: add both teammates as default reviewers. The author can't approve their own PR; the **other** reviewer fulfills the "1 non-author approval" rule from D5.

### Files
Bitbucket UI only.

### Dependencies
None.

### Estimate
0.1 day.

---

## D9. Pipeline stage documentation — `docs/CICD.md`

### What
A new doc explaining what each pipeline stage does, what fails it, and how to debug failures.

### Why
- Onboards new teammates fast
- When the pipeline fails in CI, the doc tells you what to look at first
- Reference for P2 and P3 (they document their stages here too — you maintain the structure)

### Done when
Document covers **at minimum:**

1. **High-level diagram** — PR pipeline vs main pipeline (which stages run when)
2. **Stage 1: Lint** — tools used, configuration files, common failure modes (gofmt vs unused vs ineffassign), how to fix each locally before pushing
3. **Stage 2: Unit test** — what `-race` catches, what `coverage.out` is, how to add a new test, what counts as a "race"
4. **Stage 3: Sonar** — placeholder section (P2 fills in)
5. **Stage 4: Build** — placeholder section (P3 fills in)
6. **Stage 5: Deploy** — placeholder section (P3 fills in)
7. **commitlint** — what valid PR titles look like, common rejections, link to `commitlint.config.js`
8. **Local-first workflow** — commands to run before pushing so you don't waste pipeline minutes
   ```bash
   gofmt -l .            # should print nothing
   go test ./... -race   # should pass
   ```

### How
Write it from scratch. Use the existing pipeline as the source of truth — don't invent stages that aren't there.

### Files
`docs/CICD.md` (new)

### Dependencies
None for the structure. Sections for Stages 3, 4, 5 can be marked TBD and filled by P2/P3 in their own PRs.

### Estimate
1 day.

---

## D10. Maintain `docs/CONTRACTS.md`

### What
The shared decisions doc. Already scaffolded at [docs/CONTRACTS.md](CONTRACTS.md). Your job: keep it accurate as P2 + P3 fill in their pieces.

### Why
Without one canonical doc, P2 and P3 invent slightly different conventions and have to refactor in week 3.

### Done when
- The doc's `<placeholders>` are filled in via PR as decisions get made
- Anyone on the team can read this doc and know: which EC2s the pipeline targets, the SSH user, the S3 layout, the Bitbucket variable names, the env labels
- It's referenced from each workstream's own docs (CICD.md, SONAR.md, DELIVERY.md)

### How
Review every PR that touches `docs/CONTRACTS.md` from P2 or P3. Reject PRs that fill in placeholders without updating the corresponding code/system.

### Files
[docs/CONTRACTS.md](CONTRACTS.md)

### Dependencies
Ongoing throughout the project.

### Estimate
0.25 day initial scaffold (already done) + ongoing maintenance during P2/P3 work.

---

## Validation suite — Three test PRs

After D1–D9 are wired, validate the whole CI half by opening three test PRs back-to-back. None should be merged — they exist only to prove the gates work.

| Test PR | What it has | Expected outcome |
|---|---|---|
| `chore/test-lint` — bad gofmt + unused var | Bad code in `internal/handler/test_bad.go` | Lint stage FAILS; unit-test PASSES; commitlint depends on title |
| `chore/test-unit` — failing test + race | Tests at §D3 above | Lint PASSES; unit-test FAILS with "intentional failure" AND/OR "DATA RACE" |
| `chore/test-commitlint` — bad PR title | Any innocuous code change; PR title `Update some stuff` | Lint PASSES; unit-test PASSES; commitlint FAILS |

After each PR fails as expected, decline the PR (do not merge) and delete the branch.

---

## Order of operations (what to do first)

```
Day 1     Branch protection (D5 + D6 + D7 + D8)        ─┐
                                                         ├─ Mostly UI clicks, no coding
Day 2     Validation: D2, D3, D4 via test PRs           ─┘  Verify pipeline gates work

Day 3     Write docs/CICD.md (D9)                       ─┐
                                                         ├─ Solo doc work
Day 4     Polish docs/CICD.md + update CONTRACTS.md     ─┘
                                                         
Day 5     E2E test: open one real-looking PR, walk      ─── End-to-end sanity check
          it through every gate, decline at the end
```

---

## Definition of "P1 baseline done"

All of the following are true simultaneously:

1. `git push origin main` from a clean clone is rejected
2. A PR cannot be merged without 1 non-author approval
3. A PR with bad code is rejected at the lint stage
4. A PR with a failing test is rejected at the unit-test stage
5. A PR with a race condition is rejected at the unit-test stage (caught by `-race`)
6. A PR with a bad title is rejected at the commitlint stage
7. The `coverage.out` artifact is reliably handed off to whatever consumes it (P2's Sonar stage when ready)
8. `docs/CICD.md` exists, is accurate, and explains every stage P1 owns
9. `docs/CONTRACTS.md` has all of P1's sections (D5/D6/D7/D8/D9/D10) filled in

When all 9 are true, P1 hands off to P2 for the Sonar gate wiring.
