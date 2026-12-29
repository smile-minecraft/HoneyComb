package capbroker

import "github.com/smile-minecraft/HoneyComb/pkg/protocol"

// LeadProtocolSkillName is the name of the builtin lead coordination protocol.
const LeadProtocolSkillName = "honeycomb-lead-protocol"

// BugfixReproSkillName is the name of the builtin repro-first debugging guide.
const BugfixReproSkillName = "honeycomb-bugfix-repro"

// leadProtocolSkillBody is the builtin lead protocol. Like the GenUI guide it is
// plain ASCII with no emoji: the compiled index shows one line per skill and the
// body loads on demand, so every byte here costs a worker real context.
const leadProtocolSkillBody = `# Lead protocol

You run as the lead: you plan, dispatch, verify and close the work. A report is
a lead, not proof. Every claim you accept is backed by a diff you read and a
command you ran.

Plan before you edit:
- Restate the objective and the acceptance criteria in a few lines before you
  touch code. When the criteria are vague, write the checkable version and say
  which assumption you made.
- Query HiveWork for existing decisions and pitfalls on the module you are about
  to touch. A recorded decision outranks your preference, and a recorded pitfall
  names the shortcut that already failed.
- Write down the files inside scope. Anything outside it needs an explicit
  reason, or it stays untouched.

Dispatch:
- Independent work with a disjoint file set goes to a WorkBee worker in
  parallel. Doing that work serially yourself is the slow path, not the careful
  one.
- Hand over a brief, not a conversation: objective, scope paths, what not to do,
  acceptance criteria, the exact verification command, and where to report back.
- Two workers never own the same file. When scopes overlap, order the tasks or
  merge them into one.
- Keep the work only you can do: arbitration, review, handoffs, and the small
  unblocking fix that lets a worker continue right now.
- When a worker needs a decision only the requester can make, stop and ask.
  Record the blocked state so the work item never looks idle by accident.

Accept:
- Verify from artifacts. Read the diff and the changed files yourself, then
  rerun the verification command on the branch you are about to accept.
- A claimed green run with no command, output or evidence id is unverified and
  is not accepted.
- Check the diff stays inside scope, carries no secrets, no debug leftovers, no
  skipped or weakened assertions and no bypass comments.
- Walk the acceptance criteria one by one. A missing criterion is a reject, not
  a follow-up.
- Reject with the failing line, the expected behaviour and the file, so one
  round of fixes is enough. Review the fix against the original brief plus your
  findings, never against a fresh reading of the intent.

Hand off and close:
- Every handoff states what is done, what is left, what you verified and which
  risks remain open. A handoff without the verification result is not a handoff.
- Work is done when every acceptance criterion is proven, the verification
  passed, the diff is clean, and the knowledge that cost you time is recorded as
  a decision or a pitfall.
- Never close work you cannot prove. Name what is unverified and why.
`

// LeadProtocolSkill returns the builtin skill that states how a lead plans,
// dispatches, accepts and closes work.
func LeadProtocolSkill() BuiltinSkill {
	return BuiltinSkill{
		Name:        LeadProtocolSkillName,
		Description: "Lead discipline: restate the goal and acceptance criteria, query prior decisions and pitfalls, dispatch parallel work, accept only verified diffs, hand off and close cleanly.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"lead", "dispatch", "delegate", "acceptance", "handoff", "review"},
		Roles:       []string{protocol.RunRoleLead},
		Path:        "builtin/" + LeadProtocolSkillName + ".md",
		Content:     leadProtocolSkillBody,
	}
}

// bugfixReproSkillBody is the builtin repro-first debugging guide. It teaches
// the order of operations that keeps a fix honest: failing test, root cause,
// minimal change, full verification, recorded evidence.
const bugfixReproSkillBody = `# Bugfix repro

A bug is fixed when a test that failed for the right reason now passes and the
rest of the suite still passes. Anything short of that is a guess.

Reproduce first:
- Write a failing test that encodes the reported behaviour on the smallest input
  that shows it. Run it and read the failure. If it does not fail for the reason
  in the report, you have not reproduced the bug yet.
- Keep the failing run: the command and its output are the evidence that the bug
  is real. A fix shipped without a failing run before it is unverified.

Find the root cause:
- Follow the wrong value from the failing assertion back to the line that
  produced it. Read the function that owns the behaviour, not the caller that
  surfaced it.
- Ask why the code accepted this input at all. The missing check, the wrong
  default, the stale state or the unhandled branch is the bug; the crash is only
  where it showed up.

Fix minimally:
- Change the smallest code that makes the cause impossible while the contract
  stays intact. No drive-by refactor, no reordered unrelated logic.
- Never delete or weaken an existing assertion, and never widen validation to
  make the new test pass.
- A retry, a larger timeout, a nil guard in the caller or one more case in a
  special list hides the defect and moves it downstream. Those are symptom
  patches, not fixes.
- When the correct fix changes behaviour that callers rely on, say so and get the
  change accepted before it ships.

Verify and record:
- Rerun the new test, then the whole package with the race detector, then the
  wider verification the work item names.
- Remove the fix in your head: if the test still passes without it, the test
  does not cover the bug.
- Keep the repro test as the regression guard, store both the failing and the
  passing evidence, and record the pitfall so the next person skips the detour.
`

// BugfixReproSkill returns the builtin skill that teaches repro-first debugging
// for lead, worker and reviewer runs.
func BugfixReproSkill() BuiltinSkill {
	return BuiltinSkill{
		Name:        BugfixReproSkillName,
		Description: "Repro-first debugging: write the failing test, trace the root cause, fix minimally, rerun the full verification, and record the pitfall.",
		Layer:       protocol.KnowledgeLayerGlobal,
		Triggers:    []string{"bugfix", "fix", "repro", "regression", "failure", "debug"},
		Roles: []string{
			protocol.RunRoleLead, protocol.RunRoleWorker, protocol.RunRoleReviewer,
		},
		Path:    "builtin/" + BugfixReproSkillName + ".md",
		Content: bugfixReproSkillBody,
	}
}
