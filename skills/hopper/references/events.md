# Messages from hopper

hopper tells you what happened. What to do next is your call; these are the usual moves.

| Message starts | Usually |
|---|---|
| `The reviewer's feedback on round` | Weigh it with the `review-loop` skill: fix what you agree with, say why for the rest, end your turn. |
| `The coder has answered your round` · `Ben asks for your verdict` | Re-read the diff and give a verdict with the `review-loop` skill. |
| `Implement` | The `code` skill. |
| `Review` | The `review` skill. |
| `Ben approved the diff for` · `Your branch for … has no open pull request` | With a land command: the `land` skill. Otherwise the `pr` skill opens the pull request. |
| `CI failed on PR` | The `pr` skill's CI step: fix a real failure, rerun an obvious flake once, ask Ben when stuck. |
| `PR #… now has merge conflicts` | The `pr` skill's rebase step. |
| `Ben sent you … on PR` | Change the code and push, or answer on GitHub with `gh`. |
| `Ben sent you … from Linear` · `There is a new comment on` | Read it (`hopper ticket`) and weigh it by who wrote it. |
| `Ben reviewed your work` · `Ben commented on your review` | Make the changes he asks for and reply to each thread. |
| `Ben reviewed the diff and sent comments` | Do what he asks. Usually that's changes, then end your turn and hopper reviews again. If he asks for something else, like a commit, push or merge, do that. |
| `Ben asks (question` | `hopper answer`, then carry on. |
| `Ben answered your question` | Do what the answer says. |
| `Ben chose` | Act on the option and his words; usually `hopper ready` again once it's done. |
| `Ben approved your review` · `Ben replied to your review` | Carry on from his reply. |
| `Your run` · `Ben denied your run` · `Ben stopped your run` | See `runs.md`: a denied run needs a change before you raise it again; an unknown step needs a read of the real state first. |
| `This chat is now` | The chat is a ticket now; the `code` skill is a good default. |
| `You are taking over as the` · `You were interrupted` | Check the worktree (`git status`, `git log`) against the brief, then carry on. |

## Stop-hook reminders

Some turn ends are held once with a reminder: a brief that was not rewritten, a reviewer turn with no verdict, a question of Ben's or a comment thread with no answer, a question to Ben left in prose. Each says the command that settles it.

## A good end of turn

1. `hopper answer` any question Ben asked you.
2. `hopper brief set`.
3. `hopper ask`, `hopper run -f`, `hopper ready`, or `hopper review` for a doc, if you need Ben.
4. End your turn.
