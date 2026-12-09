# Devbox

This is Ben's devbox, not his laptop. The GitHub token here can push branches and open PRs, and read Actions runs and logs. It cannot trigger, rerun or cancel workflows.

When a task needs a workflow run (`gh workflow run`, `gh run rerun`, `gh run cancel`), do not try it here. Stop and give Ben the exact command, with the repo (`-R column/<repo>`), the ref and every input, so he can paste it on his laptop. After he says it has started, follow it with `gh run watch` or `gh run view --log`.
