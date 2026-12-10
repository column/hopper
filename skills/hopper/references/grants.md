# Grants

A grant lets runs inside a scope execute without Ben approving each one, for a while and up to a number of runs. Ask for one when a change takes several writes of the same kind, such as a blue-green switch (scale green up, watch its rollout, scale blue down) or a nodegroup roll. Do not ask for one for a single run, for reads, or to save Ben one click.

```yaml
reason: Blue-green switch of api in staging, then watch each rollout
duration: 30m        # 1m to 4h
max_runs: 10         # optional; 1 to 100, default 50
scope:
  site: bastion      # laptop or bastion
  tool: kubectl      # aws or kubectl
  context: eks-staging
  namespace: api     # a namespace, or "*" for any
  verbs: [rollout, scale]
  kinds: [deployment]   # required for kubectl
  selectors: false      # optional; true lets a step pick objects by -l, --field-selector or --all
```

```
hopper grant --dry-run -f grant.yaml   # prints the scope in plain words; raises nothing
hopper grant -f grant.yaml             # raises the request; then end your turn
```

- **`scope`** is matched on each step's fields, never its text: the run's site, the step's tool, the context and namespace in its `target` (for `aws`, the account its profile resolves to, given as `account: "123456789012"` in place of `context` and `namespace`), and the verb read from its `args`.
- **A grant covers only what hopper can prove is inside it.** It reads every resource a step names and every flag it passes; anything it cannot read sends the step to Ben.
- **kubectl verbs** a grant can name: `scale`, `delete`, `patch`, `label`, `annotate`, `taint`, `rollout` (or one subcommand, such as `rollout restart`; `rollout` covers `rollout status`), `set image`, `set env`, `set resources` (or `set` for all three), `drain`, `cordon` and `uncordon`. Name resources as `TYPE/NAME` or `TYPE NAME...` (or `TYPE -l selector` under `selectors: true`). Only the flags those commands are known to take are covered. `-f`, `-k`, `--raw`, `-A`, `--all-namespaces`, `--from`, `--patch-file` or a flag hopper does not know makes the step ask. Give each short flag as its own argument (`-l app=api`, not `-lapp=api`). `-o` is covered only as `name`, `json`, `yaml` or `wide`; a template or jsonpath output asks.
- **kinds** is required for kubectl and limits the grant to those kinds (`deployment` also covers `deploy`, `deployments` and `deployments.apps`); every resource the step names must be one of them. Name only the kinds the work touches.
- **selectors**: by default a step must name each object, as `TYPE/NAME` or `TYPE NAME`. A step that picks objects by kind alone, or passes `-l`, `--selector`, `--field-selector` or `--all` (even beside names), asks Ben, unless the grant sets `selectors: true`; Ben sees that on the card. A grant on one namespace covers only kinds that live in a namespace. Nodes, namespaces, cluster roles, CRDs and kinds hopper does not know need `namespace: "*"` with the kind named in `kinds`, such as a node drain: `verbs: [drain, cordon, uncordon]`, `kinds: [node]`. A grant on one namespace does not cover a step that leaves `namespace` out.
- **aws verbs** are `service:operation`, such as `eks:update-nodegroup-version`; the operation may end in `*`, as in `ecs:*`. A grant covers only these operations, each with only its own options passed as `--name value` or `--name=value`: `ecs:update-service`, `autoscaling:set-desired-capacity`, `autoscaling:update-auto-scaling-group`, `eks:update-nodegroup-version` and `sqs:purge-queue`, plus `--output`, `--query` and `--no-cli-pager`. `hopper grant --dry-run` refuses a verb that covers none of them. A step asks if it passes an option not listed, a positional argument, `--cli-input-json`, a JSON or `Key=Value` value, a value naming another account, or an ARN in a region other than the step's.
- **Captured values:** a step whose arguments use a `{{name}}` captured by an earlier step always asks, since the value is not known until that step runs.
- **Never granted:** `site: pci`, `script` and `http` steps, terraform applies, merges, and the kubectl commands that run or copy anything in a container. A grant of only reads is refused: there are no read grants.
- **After Ben approves**, his decision arrives as your next message with the grant's ID, when it expires and its run cap; he may shorten it or lower the cap. Raise each run with `hopper run --wait 5m -f run.yaml`: a run whose **every** step falls inside a live grant runs straight away and its result prints inline. A run with any step outside it waits for Ben like any other.
- A grant ends when it expires, when it has covered `max_runs` runs, or when Ben revokes it. After that each run asks again; ask for a new grant only if the work still needs one.
- Under a grant, `hopper run --wait 5m -f <file>` prints the result inline.
- After Ben denies a grant, change what he objected to before asking again.
