# Branch Protection Policy

Trunk-based development: one long-lived branch (`main`) plus short-lived branches.
Configure under **Repository settings → Branch permissions** in Bitbucket Cloud.

---

## Branch / tag model

| Ref          | Lifetime    | Purpose                                  | Deploys to                              |
|--------------|-------------|------------------------------------------|-----------------------------------------|
| `main`       | permanent   | Trunk. Always green, always releasable.  | dev → staging (auto, every push)        |
| `feature/*`  | hours-days  | New work merged into `main` via PR       | —                                       |
| `bugfix/*`   | hours-days  | Non-urgent fixes merged into `main`      | —                                       |
| `hotfix/*`   | hours       | Urgent prod patches merged into `main`   | —                                       |
| Tag `vX.Y.Z` | permanent   | Final release                            | prod (manual)                           |

There is **no** `develop` or `staging` long-lived branch.

---

## `main` (trunk)

| Setting                                  | Value                                                |
|------------------------------------------|------------------------------------------------------|
| Write access                             | **No one** (PR-only — direct push denied)            |
| Require pull request                     | ✅                                                   |
| Minimum approvals                        | **2**                                                |
| Reset approvals on new commit            | ✅                                                   |
| Require passing builds                   | ✅ (lint + test + sonar must be green)               |
| Require all tasks resolved               | ✅                                                   |
| Prevent changes-requested merges         | ✅                                                   |
| Delete source branch after merge         | ✅                                                   |
| Rewriting history                        | ❌ (no force push)                                   |
| Allowed merge strategies                 | Squash, Merge commit                                 |

## `feature/*`, `bugfix/*`, `hotfix/*`

No permissions configured — anyone can push, anyone can rewrite.
These branches exist only to host an in-flight PR; they're deleted on merge.

## Tag `v*.*.*` (release tags)

| Setting                  | Value                                            |
|--------------------------|--------------------------------------------------|
| Create permission        | Release managers only (named users / group)      |
| Prevent tag deletion     | ✅                                                |
| Prevent tag overwrite    | ✅ (immutable releases — never re-tag a version) |

Final release tags (`vX.Y.Z`) live under this rule.

---

## Default reviewers

Add under **Repository settings → Default reviewers** so PRs into `main` are auto-assigned:
- 1 team lead (covers the 2-approval requirement)
- 1 backend reviewer for changes under `internal/**`, `cmd/**`
- 1 SRE/DevOps reviewer for changes under `scripts/**`, `bitbucket-pipelines.yml`, `docs/PIPELINE.md`

---

## Merge checks

A PR into `main` is mergeable **only when**:

1. The pipeline (lint → test → sonar) is **green** on the source branch HEAD
2. The SonarQube **Quality Gate** is `OK`
3. Coverage on new code is **≥ `COVERAGE_MIN`** (default 70%)
4. 2 approvals on the PR with no outstanding "Changes requested"
5. All PR tasks are resolved

---

## Apply via API (optional automation)

```bash
WORKSPACE=<workspace>
REPO=cicd-pipeline-url-shortener
AUTH="$BB_USER:$BB_APP_PASSWORD"
URL="https://api.bitbucket.org/2.0/repositories/$WORKSPACE/$REPO/branch-restrictions"

# Block direct pushes to main
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"push","pattern":"main","users":[],"groups":[]}'

# Block force-push and branch deletion
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"force","pattern":"main","users":[],"groups":[]}'
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"delete","pattern":"main","users":[],"groups":[]}'

# Require 2 approvals
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"require_approvals_to_merge","pattern":"main","value":2}'

# Reset approvals on new commit
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"reset_pullrequest_approvals_on_change","pattern":"main","value":null}'

# Require passing builds
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"require_passing_builds_to_merge","pattern":"main","value":1}'

# Require all PR tasks resolved
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"require_tasks_to_be_completed","pattern":"main","value":null}'

# Restrict tag creation to release managers
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"push","pattern":"v*.*.*","users":[{"uuid":"<release-manager-uuid>"}],"groups":[]}'

# Prevent tag deletion / overwrite
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"delete","pattern":"v*.*.*","users":[],"groups":[]}'
curl -u "$AUTH" -H 'Content-Type: application/json' -X POST "$URL" \
  -d '{"kind":"force","pattern":"v*.*.*","users":[],"groups":[]}'
```

All available `kind` values: `push`, `force`, `delete`, `require_approvals_to_merge`,
`reset_pullrequest_approvals_on_change`, `require_passing_builds_to_merge`,
`require_tasks_to_be_completed`, `enforce_merge_checks`.
