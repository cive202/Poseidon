# Poseidon: Agent Runtime (Build 1)

> Sources: two design screenshots (Build 1 requirements and entities) and the `omega-main` codebase, imported as the base on 2026-12-31.
> The product is called Poseidon; "omega" is only the name of the imported source.

## Problem
TBD — needs validation via the project owner. The design describes what to build, but not who has the problem or what it costs them.

Working assumption, inferred from the design: a developer who wants an AI agent to work on local files and commands needs to see what it is doing, stop it safely, cap what it spends, and change model vendor without rewriting the agent.

## Evidence
- Assumption — needs validation via user interviews or a comparison with existing agent CLIs.

## Users
- **Primary**: TBD — needs validation via the project owner. Working assumption: a developer running tasks from a terminal in their own project folder.
- **Not for**: TBD — needs validation via the project owner.

## Hypothesis
Draft, to be confirmed:

We believe **a vendor-neutral agent with live output, hard budgets and clean cancellation** will **make local AI task automation observable and controllable** for **developers working in a terminal**.
We'll know we're right when **every Build 1 acceptance check below passes with both model vendors**. This shows the product works as designed; a user-outcome measure is still TBD.

## Success Metrics
| Metric | Target | How measured |
|---|---|---|
| Build 1 requirements met | 6 of 6 | Acceptance checks below |
| Vendor parity | Same task set completes on both vendors, changing only the vendor selection | Shared task set run against each |
| User outcome (time saved, task success rate) | TBD | TBD — needs validation via user trial |

## Scope

**MVP** — the six Build 1 requirements:

| # | Requirement | Acceptance check | State of the imported base |
|---|---|---|---|
| R1 | User runs `agent run <task>` and sees events printed | The command completes a task and prints each event | Partial: takes a task, but has no `run` subcommand |
| R2 | Text streams as it is generated; tool calls and results appear as they happen | Text appears before the response is complete | Partial: tool activity is live; text arrives only at the end |
| R3 | Ctrl-C during a tool shuts down cleanly and reports partial usage | Interrupting a long tool exits promptly, leaves nothing running, and prints usage so far | Partial: cancellation is handled, but usage is not printed |
| R4 | A run stops on completion or when a turn, token, time or cost budget is exceeded | Each limit independently stops a run and is named as the reason | Partial: turn limit only |
| R5 | The same agent works with Anthropic and OpenAI by swapping only the provider | The shared task set passes on both | Partial: Anthropic and OpenRouter adapters exist; only OpenRouter can be selected |
| R6 | Tools: read file, write file, list directory, run shell (with confirmation), HTTP GET | Each works; shell never runs without approval | Partial: read file only |

**Product rules**
- The agent owns the loop, history, tools, budget and a single cancellation source. Providers hold no conversation state.
- User abort and budget exhaustion trigger the same cancellation, which reaches every model call and every tool.
- A response cut off by the output limit must never cause a tool to run.
- Tool call identifiers are returned to the vendor unchanged.
- Tool failures are reported to the model as failures.
- Every interface consumes the same event stream and contains no agent logic.
- File tools cannot reach outside the workspace.

**Out of scope for Build 1**
- Streaming server (SSE) — the design marks it "later"; the event stream must allow for it
- Any further exclusions — TBD, needs validation via the project owner

## Known Gaps in the Base
The base builds and passes `go vet`. It has no automated tests. The first four gaps were reproduced on 2026-12-31; the last was found by reading the code.

| Gap | Breaks |
|---|---|
| With OpenRouter, a cut-off response containing a tool call is treated as a normal tool request | Truncation rule |
| With OpenRouter, a failed tool result carries no failure marker | Failure-reporting rule |
| A link inside the workspace can be used to read a file outside it | Workspace rule |
| With OpenRouter, a tool call with empty arguments ends the run with an error | R6, for tools that take no input |
| With Anthropic, an unreadable success response is reported as an HTTP 200 error, hiding the cause | R5, diagnosability |

`COMMUNITY_QUESTIONS.md` came with the base and lists earlier bugs. Those it describes appear fixed in the imported code.

## Delivery Milestones
<!-- Business outcomes, not engineering tasks. /plan turns each into a plan. -->
<!-- Status: pending | in-progress | complete -->
<!-- The design places streaming at Milestone 4; the other positions are proposed. -->

| # | Milestone | Outcome | Status | Plan |
|---|---|---|---|---|
| 1 | Trustworthy base | `agent run <task>` reliably completes a file-reading task, and the known gaps are closed | pending | — |
| 2 | Useful local tools | The agent can read, write, list, fetch and, with approval, run commands | pending | — |
| 3 | Control and vendor choice | Users can cap turns, tokens, time and cost, interrupt cleanly, and choose the vendor | pending | — |
| 4 | Live output | Users see text as it is generated on both vendors | pending | — |

## Open Questions
- [ ] Who is the primary user, and what do they do today instead?
- [ ] Is this an academic major project? If so, what do the rubric, deadline and originality rules require?
- [ ] May the omega code be reused? The archive contains no licence file, so permission and attribution need to be settled with its author.
- [ ] Which vendors are required? The design says Anthropic and OpenAI, the base has Anthropic and OpenRouter, and the project's `.env` holds a Gemini key.
- [ ] What are the default limits for tokens, time and cost, and where do prices come from?
- [ ] The base describes itself as "sandboxed". Is confirmation before shell commands enough, or is real isolation required?
- [ ] Should HTTP GET be allowed to reach local and private network addresses?

## Risks
| Risk | Likelihood | Impact | Mitigation |
|---|---|---|---|
| No right to reuse the base, or it conflicts with originality rules | Unknown | High | Settle licence and attribution before building further |
| Shell, write or fetch tools cause damage or leak data, including through instructions hidden in content the agent reads | Medium | High | Explicit approval for shell, strict workspace boundary, decision on network access |
| Vendor differences leak into the agent | Medium | Medium | Same acceptance task set on every vendor |
| Runaway spend | Medium | Medium | Enforce all four budgets, with safe defaults |
| Problem is assumed rather than evidenced | High | Medium | Answer the user questions before Milestone 2 |

---
*Status: DRAFT — requirements only. Implementation planning pending via /plan.*
