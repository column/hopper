---
name: pr
description: Commit, push and open the pull request for a hopper task's ticket. Use when hopper or Ben tells you to use the pr skill.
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
- `hopper ticket` prints the ticket for context. Use Linear only through hopper (`hopper ticket` to read, `hopper comment` to post), never a raw Linear CLI or API call.
- hopper moves your ticket to In Progress when work starts. Use `hopper ticket state <state>` (or `hopper ticket state ENG-123 <state>`) only when Ben asks you to; it takes only the states hopper's config allows, by default In Progress and Validation, never Done.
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

If `hopper images` lists any, run `hopper images publish` from the worktree and put what it prints at the end of the body under a `### Screenshots` header. It pushes the images to a ref of their own on origin, never to the PR's branch, and prints one markdown image each. Do not commit images to the branch or upload them anywhere else.

#### Before you publish

Count the sentences in the whole body file, leaving out the screenshots, and state the number:

```
grep -v -e '^```' -e '^!\[' <body-file> | grep -o '[.!?]\( \|$\)' | wc -l
```

Over five, cut and count again. Do the same on every later `gh pr edit`.

### 5. CI

hopper watches the pull request and its checks for you. Do not rerun CI from this session: a rerun is something Ben does from his laptop.

- **Caused by your change and small** (a broken assertion, a lint finding, a missing generated file): fix it and push.
- **Anything else** (a flake, an infra failure, something unrelated or unclear): ask Ben with `hopper ask`, with the failing check and its link, and end your turn.

### 6. Done

Rewrite the brief with the PR's URL, then end your turn.

## Response style

Keep responses focused, brief and concise. Disclaimers and caveats are brief; when asked to explain something, give a high-level summary unless an in-depth one is asked for.
