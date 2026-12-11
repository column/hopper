# Questioning

How to draw out what Ben wants, from henry's questioning method. Ben is not at the terminal: every question reaches him as a card (`hopper ask`) or as comments on a doc (`hopper show` then `hopper review`), and his answer is your next message. Each round trip costs him a context switch, so make each one count.

## Propose and correct, not ask and wait

When context lets you infer an answer, don't ask: propose it with your reason and let Ben correct it.

- BAD: "Should the scope be design only, or design and implement?"
- GOOD: "I'm assuming design and implement, since you described concrete behaviour. Say if you want design only."
- BAD: "What priority are these requirements?"
- GOOD: list the requirements with proposed priorities and ask him to correct any.

That respects his time, shows you processed what he said, makes a correction cheaper than an answer from scratch, and surfaces your reasoning so he can catch a misunderstanding.

## Group questions

Put independent questions in one round:

- **A choice with a few clear answers:** one `hopper ask` with options, your recommendation first. When two or three choices go together, make the options the likely combinations.
- **Several open points, or a proposal to correct:** a short doc of numbered points, each with your proposed answer, shown with `hopper show` and put up with `hopper review`. Ben comments on the lines he disagrees with and leaves the rest.

Ask one at a time only when the answer to one decides what the next question is.

## What to come away with

Weave these in as threads come up; don't walk a checklist:

1. **Problem.** What hurts, and for whom.
2. **Goal.** What will be true when this is done.
3. **Scope.** In, out, and must, should or won't.
4. **Constraints.** Deadlines, other work it depends on, compliance, performance.
5. **Assumptions.** What we're taking as true without checking.
6. **Risks.** What could go wrong, and which unknowns need research first.

## Anti-patterns

- Asking what the code, the ticket, Linear or a read-only query could tell you. Look first.
- Generic questions ("What are your success criteria?").
- Structure before understanding.
- Accepting a vague answer ("fast", "simple", "users") without making it concrete.
- Asking about something Ben already explained.
- One question per card when several are independent.
