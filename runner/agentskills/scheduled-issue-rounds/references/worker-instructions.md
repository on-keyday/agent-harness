# Worker instructions (a template)

A dispatcher's `issue decide --text` holds 1000 characters; these items do not
fit. Keep this file where the repository keeps instructions for its workers, fill
the angle brackets with the owner's choices, and let `--text` say: "Read
<this file> in full and follow it. For this issue: <what is specific>."

The worker starts without your context and nobody answers its questions.

1. Rebase onto the current trunk first. A worker's branch is cut once and goes
   stale; a reused worker may still carry an earlier issue's work, so sync to the
   trunk first, and if an earlier issue's unlanded commit is on the branch, do not
   touch it: file that work again and end.
2. Say what you will build and which files you read before you build it.
3. **Question the issue's framing before adopting a proposal.** Another route is
   allowed: say so in the report and say why. A proposal is the filer's view of
   the problem before anyone measured it.
4. Verify with the issue's own completion command and put its result in the
   report. Where a unit test cannot reach (argv, keystrokes, clicks), run it live
   in the exact spelling the help prints.
5. Add the missing tests in the same change wherever a test can check the
   behaviour: a positive control beside each refusal, a negative control when it
   is cheap. Never weaken, skip or delete a test or a verification script to make
   a change pass; if one has to change, name it and say why in the report.
6. Record design decisions in the commit message: the options compared, why, what
   was checked, the sources read.
7. Before the commit, have one review given only the diff, and do not skip it
   because the tests pass: it looks for what the tests were not written to catch.
   Use a subagent of your own runtime or a fresh session given the diff and
   nothing else. If you cannot start one, say so in the report instead of
   skipping it silently.
8. End in exactly one of three ways: a finished commit; a `WIP:` commit (what was
   done, what remains, what was decided) with the issue id as a trailer; or a new
   issue for what needs a human. Leave nothing uncommitted: under `--deliver
   commit` an uncommitted tree closes the issue `unfinished`.
9. Nobody is there to answer: do not ask. Decide, and record the decision and its
   reason. Forbidden operations: <the owner's list: production side effects,
   credentials, network or router settings, the owner's own documents, anything
   irreversible>. When the work needs one of them, file an issue for a human and
   end.
10. Run <the repository's full test command> to a zero exit (per package when the
    machine is loaded).
11. Report to <where the dispatcher or owner reads>: changes; decisions and their
    reasons; verification commands and results; what is unresolved; the commit.
    **Do not land**: <who lands, and how, in this repository>.
