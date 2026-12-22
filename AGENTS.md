# Omeluvo Zone — working agreement

Owner instruction (2026-12-22): commit after every completed step, use a new
branch for every phase, push the phase branch, then merge it into `main`.

## Workflow

1. **Every completed step = one commit.** A step is a coherent, verified unit
   of work (a feature slice, a fix, a doc update). Verify first (build/tests/
   smoke test as applicable), then commit with a clear message:
   `Phase N: <step summary>`. Never leave verified work uncommitted.
2. **Every phase = a new branch.** At the start of a phase, create
   `phase-<n>-<short-name>` from the latest `main`
   (e.g. `phase-1-postgres-agent-docker`). All step commits for that phase
   land on the phase branch, not directly on `main`.
3. **Phase complete = push + merge.** When a phase's acceptance criteria are
   met and verified, push the phase branch to GitHub, then merge it into
   `main` (pull request or merge commit), verify `main` on GitHub, and report
   the branch, merge commit and verification evidence to the owner.
4. **No secrets in git.** `.env` stays local; only `.env.example` is tracked.
5. **Report honestly.** A step/phase is only "done" with verification
   evidence; stubs and unverified parts are named explicitly.

Phase 0 landed directly on `main` (snapshot commit `059b13c`) before this
agreement; the branch-per-phase rule applies from Phase 1 onward.
