---
name: pr
description: Create a pull request for work done on a Linear issue, and keep it green. Use when hopper says "Use the `pr` skill", or when asked to create a PR.
---

# Create a pull request

Push the work on the issue hopper named and open a well-described PR, then keep it green. hopper's message says which situation you're in:
- **Ben approved the diff**, or **the branch has no open pull request:** steps 1–4, then 8.
- **CI failed on PR #N**, with the failing checks: step 5, then 8.
- **It now has merge conflicts:** step 6, then 8.
- **Ben sent you comments on the PR:** step 7, then 8.

### 1. Check the diff
Read the diff and the ticket (`hopper ticket`). Re-run the tests and linters for the exact current diff: Ben or another process may have edited the worktree since.

### 2. Commit
One commit. After staging, run `git diff --cached --check` (it also catches untracked files) and fix what it finds. The message names the change, not the package: "refactor payment ops store", not "[paymentops] refactor payment ops store".

### 3. Push
Push with an upstream. After force-pushing, rebasing, or retargeting a PR, verify `gh pr checks <pr>` is attached to the current head SHA. If expected pull-request workflows are missing, push a harmless empty commit (`git commit --allow-empty -m "retrigger CI"`) rather than relying on a PR comment to trigger normal `pull_request:synchronize` workflows.

### 4. Open the pull request
`gh pr create --title "<topic>: <commit message>" --body-file <file>`, for example `paymentops: refactor payment ops store` (topics such as ach, wires, migrations, swift). Write the body to a temp file outside the repo, which avoids escaping bugs, and remove it afterwards. Don't assign to zsh's readonly `status` in a snippet; use `rc`.

If the PR includes Terraform changes:
- Fresh worktrees have no `.terraform` in the changed root. Instead of a full provider download, seed a cache from the main checkout: `export TF_PLUGIN_CACHE_DIR=$(mktemp -d) && cp -R <main-checkout>/<root>/.terraform/providers/registry.terraform.io "$TF_PLUGIN_CACHE_DIR/"`, then run `terraform init -backend=false` for validate-only work or a full `terraform init` when a plan is needed; only missing/newer providers from the lock file get downloaded. Do not symlink or reuse the main checkout's `.terraform` directly — its module/provider metadata can be stale for the worktree's config.
- Run `terraform fmt -check` and `terraform validate` for the changed Terraform root.
- Run `terraform plan -no-color` for the changed Terraform root when credentials/backend access are available. Always run the regular untargeted plan first; do not open with `-target`. Only fall back to a targeted plan if the untargeted plan surfaces unrelated drift or cannot cleanly complete (see below).
- Add a PR comment with the `terraform plan -no-color` resource-level diff for the changed resources.
- If the full plan is very large, include the `Plan: ...` summary, every changed resource address, and the relevant attribute-level diff for each changed resource; do not post only the summary and resource list.
- If a plan cannot be run, state the blocker explicitly in the PR body.
- If an untargeted Terraform plan includes unrelated drift or cannot cleanly complete because of unrelated provider/profile access, run and post a supplemental targeted plan for only the changed resources. Clearly label it as targeted and keep the full-plan blocker or unrelated drift documented.
- When giving apply guidance after targeted planning, prefer saving plan files with `terraform plan -out=...` and applying the saved plan file instead of recommending `terraform apply -target=...`.

If the PR includes deploy Helm config changes in the column monorepo (any `deploy/<service>/helm/config/**`, `secrets.yaml`, or `values-*.yaml`):
- Regenerate the checked-in K8s manifests with `columnctl releases generate-k8s-manifests --skip-confirmation` and commit the result.
- The generator shells out to `helm` from `PATH`, and the Helm major version matters: CI's runner uses Helm **v3**, but Homebrew's current `helm` is **v4**, which appends a trailing blank line after every `---` and rewrites *every* service's `generated/` manifest — churn that fails CI's `validate-deployment-compatibility`. Regenerate with a v3 binary (e.g. a checksum-verified release from `get.helm.sh`, kept off your global `PATH`) and confirm `git status` shows only the manifests for the service you actually changed.
- Add/update encrypted `secrets.yaml` values with `columnctl secrets set -e <env> -m <mode> -s <service> -k <dotted.key>` (needs an SSO session for that env's AWS profile, e.g. `internal-tools`). It prompts for the value, so Ben runs it.
- Skipping regeneration makes CI's `validate-deployment-compatibility` check fail on a stale generated manifest.
- After rebasing or syncing the branch over upstream chart/template changes, regenerate instead of trusting git's textual auto-merge of `generated/` files — an auto-merge can "succeed" against a restructured chart (e.g. a Deployment→StatefulSet rewrite) and leave semantically stale output.

#### The body
- 2 to 5 sentences in all, Screenshots aside: a one- or two-line summary of the change ("This change adds…"), then a Testing Guide. Add a Review Guide sentence only when a reviewer would otherwise look in the wrong place.
- Leave out what the diff shows (file lists, restated comments), how the branch evolved, and why the work is right (investigation, rejected options, risks cleared): those go in the ticket or a PR comment. State each point once.
- Format database models as code (`wire_message`), with plain unescaped backticks.
- `### Testing Guide`: one code block with the fewest commands that exercise the change, usually one, runnable from the repo root (`(cd web && npm run build:check)` for a subdirectory), without `ENV=` or `-v`, and none that would pass the same on main:
```
go test ./pkg/swift/common/...
```

#### Screenshots

If `hopper images` lists any, end the body with a `### Screenshots (in hopper)` section: one bullet per image with its title. The images stay in hopper, where Ben sees them. Never commit, push or upload the images anywhere: they can show live data.

#### Before you publish

Count the sentences in the body file above Screenshots, every section included:

```
sed '/^### Screenshots (in hopper)/,$d' <body-file> | grep -v '^```' | grep -o '[.!?]\( \|$\)' | wc -l
```

Over five, cut and count again, and report the final number. Every later `gh pr edit` is a rewrite and gets the same count.

### 5. Triage CI failures
hopper watches the PR's checks, reviews and merge, and wakes you when something needs you, such as a failing check, with the failing checks and their links. Never poll or sleep waiting on them: end your turn, and the task shows as waiting, below working in Ben's queue, until hopper wakes you. Read the logs (`gh pr checks <pr>`, `gh run view --log-failed`) and triage by the failure's cause:
- **Flake / transient infra** (e.g. a `go mod vendor` proxy `stream error ... INTERNAL_ERROR`, network timeouts, ECR/registry hiccups): rerun the failed job once. This box can't rerun or trigger workflows, so raise a `laptop` run that reruns the failed jobs (see `references/runs.md` in the `hopper` skill). Prefer this over an empty commit when the workflow ran but failed transiently; reserve the empty-commit retrigger (step 3) for workflows that did not attach at all.
- **Caused by your change and small** (a broken assertion, a lint nit, a missing regenerated file): fix it directly and push.
- **Unrelated to your change**: before treating it as a flake, check whether the same job fails on main's own CI runs (`gh run list --branch main --workflow <workflow>` and inspect the failed job's tests). If main is broken, do not keep rerunning — find the upstream fix PR (search open PRs touching the failing package), tell Ben in the brief, and once it merges rebase onto main (or rerun the failed job) so CI runs against the fixed merge ref.
- **Large, unrelated, or unclear and not a flake**: stop and ask Ben (`hopper ask`) with the specific failure and a link, rather than guessing.

### 6. Resolve merge conflicts
Fetch the base branch (`gh pr view --json baseRefName`) and rebase onto it, keeping the intent of both sides. Re-run the tests for the conflicted files, then `git push --force-with-lease` and check `gh pr checks` as in step 3. If a conflict needs a decision you can't make confidently, such as both sides changing behavior in incompatible ways, run `git rebase --abort`, do not push, and ask Ben (`hopper ask`).

### 7. Answer PR comments
For each comment in hopper's message: change the code, commit and push, or answer it on GitHub with `gh`.

### 8. All done
Rewrite the brief (`hopper brief set`), then end your turn. hopper's page shows the PR, its CI and its reviews by itself, so the status says only what it doesn't: what's left, and anything Ben should know before he merges. Don't do anything else.

Keep replies short: the answer first, caveats brief.
