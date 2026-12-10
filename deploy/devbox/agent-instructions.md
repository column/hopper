# Devbox

This is Ben's devbox, not his laptop. The GitHub token here can push branches and open PRs, and read Actions runs and logs. It cannot trigger, rerun or cancel workflows.

When a task needs a workflow run (`gh workflow run`, `gh run rerun`, `gh run cancel`), do not try it here. Stop and give Ben the exact command, with the repo (`-R column/<repo>`), the ref and every input, so he can paste it on his laptop. After he says it has started, follow it with `gh run watch` or `gh run view --log`.

## Infra reads

AWS profiles and kube contexts have the laptop's names (`aws --profile staging`, `kubectl --context eks-staging`), but they are read-only: each profile is this box's `devbox-readonly` role in that account, with view access on the clusters. Secret values, KMS decrypt (and so SecureString parameters), terraform state objects and Kubernetes secrets are denied on purpose; don't look for a way around them. There is no pci-prod profile. A write, or a read the box can't do, goes to Ben as a command to run on his laptop.

internalapi refuses this box, so skills that call `internalapi-live` directly (`datadog`, `sentry`, `/db/query`) don't work here. Use internalappsproxy: `https://internalappsproxy-service-live.tail3d4e4.ts.net/resources/datadog/...` for the Datadog API, and `mysql -h internalappsproxy-db-live.tail3d4e4.ts.net -P 3306 -u me` for database reads (`internalappsproxy-internalappsdb-live` for internal_apps_db). The proxy sees you as an agent acting for Ben.
