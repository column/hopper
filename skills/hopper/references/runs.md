# Runs: commands Ben runs for you

This session cannot write to AWS or Kubernetes, or see Ben's laptop. Write the steps to a YAML file and raise a run. Ben approves it on his laptop, the laptop runs exactly what he approved, and the result comes back as your next message.

```yaml
site: bastion
summary: >-
  Roll the staging nodegroup to the patched AMI. A PDB keeps one API pod down
  at a time; the nodegroup should report UPDATING.
steps:
  - title: Hold the API to one pod down
    tool: kubectl
    target: {context: eks-staging, namespace: karpenter}
    args: [create, pdb, tmp-roll, --selector, app=api, --max-unavailable, "1"]
  - title: Start the nodegroup update
    tool: aws
    target: {profile: staging, region: us-west-2}
    args: [eks, update-nodegroup-version, --cluster-name, staging, --nodegroup-name, core]
    capture: {update_id: .update.id}
```

```
hopper run --dry-run -f run.yaml   # prints the exact argument lists; raises nothing
hopper run -f run.yaml             # raises it; then end your turn
```

hopper validates the file and its error names the step, argument and rule; fix it and try again. For a quick read, or a run inside a live grant, `hopper run --wait 5m -f run.yaml` waits for the result.

- **`site`**: `laptop` (Ben's laptop), `bastion` (admin roles; waits for Ben to start the bastion), `pci` (the PCI account and `eks-pci-*` clusters; PCI targets must use it) or `proxy` (an internalappsproxy write as Ben). A profile can mean a different role per site: `staging` is read-only on the laptop and admin on the bastion.
- **`summary`** (two or three short lines, 240 characters) heads Ben's card: what it does, why it is safe, what success looks like. Each step's **`title`** (60 characters) says in plain words what it does.
- **`tool`** is `aws`, `kubectl`, `script` or `http`. `target` sets the profile and region, or the context and namespace; never set them in `args`. `args` is one list item per argument, with no shell: no quoting, pipes or `$(...)`.
- **`capture`** names a value in a step's JSON output (`kubectl` needs `[-o, json]`); later steps use it in `args` as `{{name}}`.
- Steps run in order and stop at the first failure. Ben may leave steps out.
- On `pci`, hopper refuses anything that reads card data, secrets or credentials or runs code in the cluster. Do not look for another way to read the same thing.
- A `laptop` run may rerun failed CI with Ben's login: `gh` (target `repo`, args `[run, rerun, <id>, --failed]`) or `depot` (target `org`, args `[ci, retry, <id>, --failed, --workflow, <workflow-id>]`).

**Script steps** are the escape hatch for loops and heredocs: list the files under `files:` and name the one to run in the step's `file:`. It runs as `bash <file>` in an empty directory with the files, on `laptop` or `bastion`. Ben reads every line and must approve every script run, so prefer plain steps and set profiles inside the script.

**http steps** (`site: proxy`) are for writes: `method` (`POST`, `PUT`, `PATCH` or `DELETE`), `resource`, `path` and an optional JSON `body` as a quoted string. Read through internalappsproxy yourself.

## The result

Each step's exit code, duration and the end of its output. The full output stays on Ben's laptop: to see more, raise a run that narrows it (a `--query`, a selector, `-o jsonpath`).

- **Denied:** nothing ran. Don't raise the same run again without changing what he objected to.
- **Unknown:** the laptop stopped mid-step, so it may have taken effect. Check the real state with a read before you propose it again.

`hopper runs` lists recent runs and `hopper runs show <id>` shows one.
