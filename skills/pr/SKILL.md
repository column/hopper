---
name: pr
description: Create a pull request for work done on a Linear issue, and keep it green. Use when hopper says "Use the `pr` skill", or when asked to create a PR.
---

# Create Pull Request

Create a pull request for the work done on the Linear issue named in hopper's message.

## Overview
- **Input:** Linear Issue ID, or the PR hopper names
- **Goal:** Push the branch, create a well-described pull request

hopper's message says which situation you're in:
- **Ben approved the diff**, or **the branch has no open pull request:** steps 1–4, then 8.
- **CI failed on PR #N**, with the failing checks: step 5, then 8.
- **It now has merge conflicts:** step 6, then 8.
- **Ben sent you comments on the PR:** step 7, then 8.

## Steps
Complete each step sequentially.

### 1. Understand the changes
- Review the git diff to understand what was changed
- Look up the Linear issue with `hopper ticket` for context on the ticket
- Re-run the tests and linters relevant to the exact current diff before staging. Do not rely on earlier verification; Ben or another process
  may have edited the worktree since implementation.

### 2. Commit changes
Stage and commit your changes with one commit.
After staging and before committing, run `git diff --cached --check`; fix any whitespace or patch errors before committing. This catches new/untracked files that plain `git diff --check` does not inspect.

Sample commit message: "refactor payment ops store"
Bad commit message: "[paymentops] refactor payment ops store". Do not reference the package/topic in the commit message.

### 3. Push changes
Push your changes. If no remote branch exists, make sure to set-upstream-origin
- After force-pushing, rebasing, or retargeting a PR, verify `gh pr checks <pr>` is attached to the current head SHA. If expected pull-request workflows are missing, push a harmless empty commit (`git commit --allow-empty -m "retrigger CI"`) rather than relying on a PR comment to trigger normal `pull_request:synchronize` workflows.

### 4. Create the pull request
Open a pull request with an appropriate topic and body.
`gh pr create --title "<topic>: <commit message>" --body "<use body template>"`

When the PR body contains markdown code fences, shell quotes, or multiple test commands, write the body to a temporary markdown file and run `gh pr create --body-file <file>` instead of inline `--body`. This avoids shell escaping bugs such as literal `\n` appearing in the Testing Guide. Write that file under `/tmp` or another non-repo temp location and remove it after PR creation so `gh` does not warn about uncommitted temp files.
When wrapping `gh pr create` in a shell snippet, avoid assigning to zsh special readonly variables such as `status`; use names like `rc` for exit codes.

- Sample PR title: `paymentops: refactor payment ops store`
- Common topics include: ach, wires, migrations, swift, other payment rails, etc.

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

#### Body template for pull request:
At the top you should have a 1-2 line summary of the feature. This SHOULD NOT be simply describing the files you edited; rather, describe the change you made. Be extremely concise. Speak in present or past tense, i.e. "This change adds ..." or "Added ...". Use bullet points for clarity if needed.

Concretely: the entire body is 2-5 sentences. That budget covers everything — prose, Testing Guide, Review Guide, and any other section except Screenshots. Most PRs need only the summary and a Testing Guide; add a Review Guide sentence only when a reviewer would otherwise look in the wrong place, and skip it entirely when the diff speaks for itself.

Leave out anything a reviewer gets from the diff: per-file or per-method enumerations, restatements of code comments you just wrote, and any narration of how the branch evolved (review rounds, findings you fixed, commits you amended). That history belongs in the commits.

State each point once. Before running `gh pr create`, reread the draft and cut every sentence that repeats an earlier one, re-explains background the team already has, or re-hedges a claim you already made. The same budget applies when you edit the body later — an update is a rewrite, not an append.

Resist the pull to justify the work. Investigation you did, alternatives you rejected, risks you checked and cleared, and infrastructure facts you confirmed are all reasons the change is right, not things a reviewer needs in order to review it. Put them in the ticket or a PR comment.

If you reference database models, use proper formatting, i.e. `wire_message` or `swift_transfer`.

All markdown code formatting in the PR body must use regular, unescaped backticks. Use literal single backticks for inline code, and literal triple backticks for fenced code blocks. Do not add backslashes before backticks, and do not render markdown code fences as visible text in the PR body.

List the fewest commands that actually exercise the change — usually one, rarely more than two. Do not enumerate every command you happened to run, and drop any that would pass identically on main. You should output a header called "### Testing Guide" and below a single code block for this section, i.e.
```
go test ./pkg/swift/common/...
```

Do not include `ENV=` or the `-v` verbose flag in this section.

Testing Guide commands should be runnable from the repository root. If a command
must run from a subdirectory, write it with an explicit directory change, for
example `(cd path/to/package && npm run build:check)`.

#### Screenshots

If `hopper images` lists any, end the body with a `### Screenshots (in hopper)` section: one bullet per image with its title. The images stay in hopper, where Ben sees them. Never commit, push or upload the images anywhere: they can show live data.

#### Before you publish

Compose the body in the temp markdown file, not inline in the `gh pr create` call, then gate on the file. Count the sentences in the whole body above the Screenshots section — every section, not just the prose above the first header — and state the number:

```
sed '/^### Screenshots (in hopper)/,$d' <body-file> | grep -v '^```' | grep -o '[.!?]\( \|$\)' | wc -l
```

If the count exceeds five, cut and re-count before publishing, and report the final number. Re-run the gate on every later edit of the body — `gh pr edit` is a rewrite, not an append.

The count enforces length only; it does not prove you cut repetition. Still do the "state each point once" reread.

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

## Response style

Keep responses focused, brief, and concise. Disclaimers and caveats are brief, with most of the response on the main answer; when asked to explain something, give a high-level summary unless an in-depth one is specifically requested.
