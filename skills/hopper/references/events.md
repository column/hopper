# Messages from hopper

hopper tells you what happened. What to do next is your call; these are the usual moves.

| Message starts | Usually |
|---|---|
| `` Use the `code` skill for `` | The `code` skill: implement the ticket. |
| `` Use the `review` skill for `` | The `review` skill: review the coder's work and give a verdict. |
| `` Use the `review-loop` skill for … You are the coder agent. `` | The `review-loop` skill: the reviewer's feedback follows; fix what you agree with, say why for the rest, `hopper review-loop ready`. |
| `` Use the `review-loop` skill for … You are the reviewer agent. `` | The `review-loop` skill: re-read the diff (the coder's note follows) and give a verdict. |
| `` Use the `pr` skill for `` | The `pr` skill: Ben approved the diff, the branch has no open pull request, CI failed, the PR has merge conflicts, or Ben sent you comments on it. |
| `` Use the `land` skill for `` | The `land` skill, with the land and deploy commands that follow. |
| `` Use the `retro` skill for `` | The `retro` skill: the work landed or merged; a short look back before Ben's close card. |
| `Ben sent you … from Linear` · `There is a new comment on` | Read it (`hopper ticket`) and weigh it by who wrote it. |
| `Ben reviewed your work` · `Ben commented on your review` · `Ben commented on your docs` | Make the changes he asks for and reply to each thread. |
| `Ben reviewed the diff and sent comments` | Do what he asks. Usually that's changes, then end your turn and hopper reviews again. If he asks for something else, like a commit, push or merge, do that. |
| `The agent review approved, and Ben looks at this ticket on a running dev server` | Start the dev server on the box, leave it running, `hopper link http://localhost:<port>` it, and end your turn: hopper raises Ben's look card. If it can't run, `hopper ask` why. |
| `Ben answered your question` | Do what the answer says. |
| `Ben chose` | Act on the option and his words; usually `hopper ready` again once it's done. |
| `Ben approved your review` · `Ben replied to your review` | Carry on from his reply. |
| `Your run` · `Ben denied your run` · `Ben stopped your run` | See `runs.md`: a denied run needs a change before you raise it again; an unknown step needs a read of the real state first. |
| `Validating:` | The deploy is recorded and these checks are due: run each against what is live, then `hopper validate pass` or `fail` with the evidence. |
| `Checking:` | A done ticket's later check came due: you are its checker, in a scratch worktree at origin/main. Run each check against what is live and report it; change no code. hopper closes the ticket again once they pass. |
| `Ben sent back the failed check` | Back in coding: fix it and ship the fix again; the check runs again after its deploy. |
| `Wait over:` | Your `hopper wait --until` came: do what you waited for, then wait again or carry on. |
| `This chat is now` | The chat is a ticket now; the `code` skill is a good default. |
| `You are taking over as the` · `You were interrupted` | Check the worktree (`git status`, `git log`) against the brief, then carry on. |

## Stop-hook reminder

A turn that ends without rewriting the brief is held once with a reminder to rewrite it (`hopper brief set`).

## A good end of turn

1. `hopper brief set`, and the todos up to date (`hopper todo`).
2. `hopper ask`, `hopper run -f`, `hopper ready`, or `hopper review` for a doc, if you need Ben.
3. End your turn.
