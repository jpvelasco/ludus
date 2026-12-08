# GitHub Repository Settings

These settings are configured outside the repo (GitHub UI or API) and cannot
be enforced by files in the codebase. Re-apply these when setting up a fork
or new instance.

> **Public repos:** all settings below can be applied via `gh api`.
> **GitHub Free private repos:** native rulesets and classic protection require
> a paid plan; the UI cannot bypass the restriction. Fundamentum ships an
> Actions guard for PR discipline, which cannot enforce required checks before
> merge and fails open on API errors. Private secret scanning, push protection,
> and CodeQL require the applicable paid security features and permissions.

---

## Cloud-ID gate enrollment

Review and merge `.github/pii-allowlist.txt` from `fundamentum pii-bootstrap`
before requiring `pii-gate`. Apply ships `.github/workflows/pii-gate.yml` and
`.github/scripts/pii-gate.go` for every CI pack, including `none`. Merge both
assets, then re-apply (or use `--only protect-main`) to enroll the check after
the committed default tree scans clean. A committed valid policy signals
operator review; it cannot prove a human reviewed it. The allowlist remains
operator-owned, and explicit `--require-checks` overrides the defaults.
Do not add a required context before these assets are live.

## Apply via `gh api` (replace `OWNER/REPO`)

Prefer `fundamentum apply OWNER/REPO --dry-run`, then apply the reviewed plan.
These manual examples assume the features are available on your plan. The branch
ruleset example uses team-style CODEOWNERS review; solo operators should disable
that requirement and stale-review dismissal. Ruleset POSTs create new rulesets;
use reconciliation or update existing rulesets rather than creating duplicates.

```bash
# General settings
gh api repos/OWNER/REPO \
  --method PATCH \
  --field delete_branch_on_merge=true \
  --field default_branch=main

# Dependabot
gh api repos/OWNER/REPO/vulnerability-alerts --method PUT
gh api repos/OWNER/REPO/automated-security-fixes --method PUT

# Secret scanning + push protection
gh api repos/OWNER/REPO \
  --method PATCH \
  --header "Content-Type: application/json" \
  --input - <<'EOF'
{
  "security_and_analysis": {
    "secret_scanning": { "status": "enabled" },
    "secret_scanning_push_protection": { "status": "enabled" }
  }
}
EOF

# CodeQL — advanced workflow OR default setup, never both
# If this repo scans via .github/workflows/codeql.yml (the shipped advanced
# workflow), keep default setup DISABLED — GitHub refuses to run both for the
# same languages and the committed workflow's uploads fail with "CodeQL
# analyses from advanced configurations cannot be processed when the default
# setup is enabled". If the repo relies on default setup instead, enable it:
gh api repos/OWNER/REPO/code-scanning/default-setup \
  --method PATCH \
  --input - <<'EOF'
{ "state": "configured", "query_suite": "default" }
EOF

# Branch ruleset: protect-main
gh api repos/OWNER/REPO/rulesets \
  --method POST \
  --header "Content-Type: application/json" \
  --input - <<'EOF'
{
  "name": "protect-main",
  "target": "branch",
  "enforcement": "active",
  "conditions": {
    "ref_name": { "include": ["~DEFAULT_BRANCH"], "exclude": [] }
  },
  "rules": [
    { "type": "deletion" },
    { "type": "non_fast_forward" },
    {
      "type": "pull_request",
      "parameters": {
        "required_approving_review_count": 0,
        "dismiss_stale_reviews_on_push": true,
        "require_code_owner_review": true,
        "require_last_push_approval": false,
        "required_review_thread_resolution": true
      }
    },
    {
      "type": "required_status_checks",
      "parameters": {
        "strict_required_status_checks_policy": true,
        "do_not_enforce_on_create": false,
        "required_status_checks": []
      }
    }
  ]
}
EOF

# Tag ruleset: protect-version-tags
# The creation rule restricts tag creation to bypass actors (the repo admin
# role), so only admins can cut v* tags — a leaked write token cannot push a
# tag that a release workflow would then build and publish.
gh api repos/OWNER/REPO/rulesets \
  --method POST \
  --header "Content-Type: application/json" \
  --input - <<'EOF'
{
  "name": "protect-version-tags",
  "target": "tag",
  "enforcement": "active",
  "conditions": {
    "ref_name": { "include": ["refs/tags/v*"], "exclude": [] }
  },
  "rules": [
    { "type": "creation" },
    { "type": "deletion" },
    { "type": "non_fast_forward" }
  ],
  "bypass_actors": [
    { "actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always" }
  ]
}
EOF
```

> **Note on the `protect-main` required checks:** when Fundamentum adds one of
> the selected CI pack's default checks (Lint, Test, gosec, Trivy, …) to `protect-main`,
> it pins that check to the GitHub Actions app (`integration_id: 15368`) so
> only a real Actions check run with that exact name satisfies it — a
> third-party app posting an identically-named green check cannot. Checks
> supplied via `--require-checks` stay unpinned even if their names match a
> starter workflow (also with `--ci none`), unless explicitly declared in
> `bot_policy_checks`. The managed `pii-gate` is an exception: once eligible, its
> intended check is pinned to Actions even when explicitly requested. An
> incompatible existing gate pin is rejected for operator review. Ordinary
> reconciliation preserves existing pins. With `--bot-managed`, intended shipped checks and baseline
> policy checks already present are re-pinned if their `integration_id` is missing
> or wrong. Unrelated checks keep their existing pins.

> **Note on required status checks:** the `required_status_checks` array above
> is intentionally empty — GitHub only recognises job names after they've run
> once. After the first CI run, update the ruleset via:
> `PATCH /repos/OWNER/REPO/rulesets/{ruleset_id}`

---

## Codacy setup (one-time, outside the repo — public repos only)

> **Public repos only:** Codacy's free Open Source plan covers public repos;
> private repos have no Codacy integration (its files aren't shipped there).
> Skip this section for private repos.

Codacy cannot be fully configured from repo files — these steps are done once
in the Codacy dashboard, then everything runs automatically (PR checks and the
main dashboard update via the integration webhook). The public Go CI pack
provides coverage through the `codacy-upload` job in
`.github/workflows/ci.yml`; other packs need their own coverage integration.

1. **Add the repository to Codacy** (if not already present) so the GitHub
   integration analyzes PRs and posts the `Codacy Static Code Analysis` check.
2. **Repository Settings → Analysis:** leave **cloud analysis** enabled. Do
   NOT enable "Repository analysis on your server" — that requires a CI job to
   upload local results on every commit, and if the job doesn't run on PRs
   (or can't upload), PRs deadlock waiting for a check that never reports.
3. **Repository Settings → Coverage:** copy the project token, then add it as
   an **environment secret** named `CODACY_REPOSITORY_API_TOKEN` on a
   `codacy` environment that is restricted to the default branch — NOT a
   repository secret. In GitHub → Settings → Environments → New environment,
   name it `codacy`, add a **deployment branch** rule limited to the default
   branch (`main`), and add the secret under **Environment secrets**. The
   `codacy-upload` CI job declares `environment: codacy` and runs only on the
   default-branch push, so a repository-secret token would be reachable by any
   job; the environment keeps it scoped to the trusted default branch.
   Validate the upload in the "Test your integration" panel after the next CI
   default-branch run. Codacy receives no PR coverage reports; its PR checks
   cover static analysis. Codecov receives tokenless public-PR reports from
   the test job and computes patch coverage against the default-branch report.
   If migrating from the old forwarder, manually remove
   `.github/workflows/codacy-coverage.yml` after configuring this replacement.
   `apply` updates and creates files; it never deletes existing workflows.
4. **Code patterns:** enable the tools that fit the repo's stack (e.g. Revive
   for Go) and disable noise (e.g. Trivy/Checkov where the repo has no
   container/IaC files). Tools enabled by an org AI Policy cannot be disabled
   per-repo.

---

## Example settings (team profile)

These describe the manual examples above, not a live inspection of the target
repository. Solo defaults disable CODEOWNERS review and stale-review dismissal;
bot-managed mode also restricts merge methods to squash.

### General
- Default branch: `main`
- Auto-delete head branches: enabled

### Branch protection (`main`)
- Require PR before merging: yes
- Required approvals: 0
- Dismiss stale reviews on push: yes
- Require review from code owners: yes
- Require conversation resolution: yes
- Require branch up to date: yes
- Block force pushes: yes
- Allow deletions: no
- Enforce on admins: yes

### Tag protection (`v*`)
- Ruleset name: `protect-version-tags`
- Restrict creations (admins only, via bypass): yes
- Restrict deletions: yes
- Restrict updates: yes

### Security & Analysis
- Secret scanning: enabled
- Push protection: enabled
- CodeQL: enabled — via the committed `.github/workflows/codeql.yml` (advanced) OR default setup, never both at once
- Dependabot alerts: enabled
- Dependabot security updates: enabled

---

## Intentionally **not** required (yet)

These checks run in CI but are **not** in the ruleset required checks, to avoid
deadlocking merges when third-party services are slow or unavailable:

| Check | Why not in ruleset |
|-------|-------------------|
| **Codacy Static Code Analysis** | Third-party; lag/missed webhooks can hard-block merges. Soft-gated via PR template + pr-auto. Revisit after sustained reliability. |
| gosec, Trivy, CodeQL, Lint (Windows) | Run in CI; keep advisory until we want harder gates |
| **`codecov/patch`** | Posted by the **Codecov GitHub App** after CI uploads coverage (not a standalone Actions job). Soft gate: visible on PRs, enforced by `codecov.yml` patch target, but App lag/outage must not deadlock merges. |

---

## Codecov standard (template reference)

Sister repos should match this pattern (see `.github/workflows/ci.yml` Test job):

1. **Auth:** **OIDC** only (`permissions.id-token: write` + `use_oidc: true`); no `CODECOV_TOKEN` secret. Skip the upload steps on fork PRs (OIDC tokens are not issued to forked-repo runs). If a token is ever needed instead, drop `use_oidc` — `codecov-action` documents that `use_oidc: true` **ignores** any token. Do not enable both at once.

2. **Action:** `codecov/codecov-action@v7` (pin full SHA) twice:
   - coverage (every matrix leg): `files: ./coverage.out`, `use_pypi: true`, `fail_ci_if_error: false`
   - test analytics (Linux leg): `report_type: test_results`, `files: ./junit.xml`, `use_pypi: true`, `fail_ci_if_error: false`, `if: ${{ !cancelled() }}`

   `fail_ci_if_error: false` keeps Codecov a soft gate, but it also means a rejected upload still shows a green step. Check the step log for `error -` lines (e.g. "This repository is deactivated") rather than trusting the step conclusion.

3. **Identity (required):** always set
   - `override_commit: ${{ github.event.pull_request.head.sha || github.sha }}`
   - `override_branch: ${{ github.head_ref || github.ref_name }}`
   - `override_pr: ${{ github.event.pull_request.number }}`  
   Without these, **push-to-main** uploads often omit SHA/branch (empty `CC_SHA` / `CC_BRANCH` in logs) and Codecov never stores a usable **base** report → PRs show "Missing base commit" / "Coverage data is unknown".

4. **Checkout:** `fetch-depth: 0` on the Test job so git history/path mapping is complete.

5. **Do not** use deprecated `codecov/test-results-action`.

6. **Coverage generation:** every OS leg runs `go test -coverprofile=coverage.out -covermode=atomic` and uploads; Codecov merges the legs so platform-specific code paths count. Strip CR from `coverage.out` on Windows or Codecov rejects the report. `gotestsum` produces `junit.xml` on the Linux leg only. Repos without platform-specific code can upload from the Linux leg alone.

7. **PR UI:** `codecov/patch` + `codecov[bot]` come from the Codecov GitHub App after both **base (main)** and **head** have processable reports.

8. **Dashboard:** App installed; after each `main` merge, open `https://app.codecov.io/gh/OWNER/REPO/commit/<main-sha>` and confirm a coverage **%** (not "unknown").
