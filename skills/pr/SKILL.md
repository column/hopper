---
name: pr
description: Commit, push and open the pull request for a hopper task's ticket, and keep it green. Use when hopper says Ben approved the diff (with no land command) or your branch has no open pull request, when CI failed, when the PR has merge conflicts, when Ben sent you comments on PR, or when Ben tells you to use the pr skill.
---

# Create the pull request

Ben has approved the work. Commit it, push the branch and open the pull request.

## Overview

- **Input:** the approved work in this worktree, and the ticket in your brief
- **Goal:** the branch pushed and a well-described pull request

## Steps

Complete each step in order.

### 1. Understand the changes

- Read the diff (`git status --short`, `git diff`) to see what changed.
- `hopper ticket` prints the ticket for context.
- Rerun the tests and linters for the exact current diff before staging. Do not rely on earlier runs: the worktree may have changed since.

### 2. Commit

Stage and commit the change as one commit. After staging and before committing, run `git diff --cached --check` and fix any whitespace or patch errors; it catches new files that plain `git diff --check` misses.

Sample commit message: "refactor payment ops store". Not "[paymentops] refactor payment ops store": do not put the package or topic in the message.

### 3. Push

Push the branch, setting its upstream if origin does not have it. After a force-push, rebase or retarget, check that `gh pr checks <pr>` shows the current head SHA. If the pull-request workflows did not attach at all, push an empty commit (`git commit --allow-empty -m "retrigger CI"`).

### 4. Open the pull request

```
gh pr create --title "<topic>: <commit message>" --body-file <file>
```

Write the body to a file outside the worktree (under `$TMPDIR`), pass it with `--body-file`, and remove it afterwards. In a shell snippet, do not assign to zsh's read-only `status`; use a name like `rc`.

- Sample title: `paymentops: refactor payment ops store`. Common topics: ach, wires, migrations, swift and the other payment rails.

If the PR changes Terraform:

- Run `terraform fmt -check` and `terraform validate` in the changed root (`terraform init -backend=false` first).
- A `terraform plan` needs credentials this session does not have. Say in the PR body that the plan is still to run, and tell Ben in your brief.

If the PR changes Helm config in the Column monorepo (`deploy/<service>/helm/config/**`, `secrets.yaml`, `values-*.yaml`):

- Regenerate the checked-in manifests with `columnctl releases generate-k8s-manifests --skip-confirmation` and commit them. It needs Helm **v3**: Homebrew's v4 rewrites every service's `generated/` manifest, and CI's `validate-deployment-compatibility` fails. Check that `git status` shows only the manifests of the service you changed.
- After a rebase over chart changes, regenerate rather than trusting git's merge of `generated/` files.
- New encrypted values in `secrets.yaml` are set with `columnctl secrets set`, which prompts for the value: Ben runs it.

#### The body

Start with a one- or two-line summary of the change, not a list of files. Present or past tense: "This change adds…" or "Added…".

The whole body is 2 to 5 sentences, every section included. Most PRs need only the summary and a Testing Guide; add a Review Guide sentence only when a reviewer would otherwise look in the wrong place.

Leave out what a reviewer gets from the diff: per-file lists, restated comments, and how the branch evolved (review rounds, fixes, amended commits). State each point once. Do not justify the work: the investigation, rejected options and cleared risks belong in the ticket or a PR comment.

Database tables are formatted as code: `wire_message`, `swift_transfer`. Use plain backticks, never escaped ones.

The Testing Guide is a `### Testing Guide` header and one code block with the fewest commands that exercise the change, usually one. Leave out `ENV=` and `-v`. Commands run from the repo root; for a subdirectory, write `(cd path && npm run build:check)`.

#### Screenshots

If `hopper images` lists any, end the body with a `### Screenshots (in hopper)` section: one bullet per image with its title. The images stay in hopper, where Ben sees them, so attaching them is nobody's todo. Never commit, push or upload the images anywhere: they can show live data.

#### Before you publish

Count the sentences in the body above the Screenshots section and state the number:

```
sed '/^### Screenshots (in hopper)/,$d' <body-file> | grep -v '^```' | grep -o '[.!?]\( \|$\)' | wc -l
```

Over five, cut and count again. Do the same on every later `gh pr edit`.

### 5. CI

hopper watches the pull request and its checks, and tells you when CI fails, with the failing checks and their links. Read the logs (`gh pr checks <pr>`, `gh run view --log-failed`).

- **A real failure:** fix it and push.
- **An obvious flake** (a timeout or infra error in code you did not touch): rerun it once. This box cannot rerun workflows, so raise a `laptop` run that reruns the failed jobs (the `hopper` skill's `references/runs.md`).
- **Stuck or unsure** (it fails again, or the cause is unclear): ask Ben with `hopper ask`, with the check and its link, and end your turn.

### 6. Merge conflicts

When the PR has merge conflicts with its base branch, fetch the base (`gh pr view --json baseRefName`) and rebase onto it, keeping the intent of both sides. Rerun the checks for the conflicted files, then `git push --force-with-lease`. If a conflict needs a decision you can't make confidently, such as both sides changing behavior in incompatible ways, run `git rebase --abort`, do not push, and ask Ben.

### 7. PR comments

For each comment Ben sends you from the PR: change the code and push, or answer it on GitHub with `gh`.

### 8. Done

Rewrite the brief, then end your turn. The page shows the PR, its CI and its reviews by itself, so the status says only what it doesn't: what is left, and anything Ben should know before he merges.

## Response style

Keep responses focused, brief and concise. Disclaimers and caveats are brief; when asked to explain something, give a high-level summary unless an in-depth one is asked for.
