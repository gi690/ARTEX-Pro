# ARTEX-Pro Agent Tool Short Notes

> Purpose: a practical reference for agents and maintainers. It explains what each tool is for, when an agent should call it, the information it should provide, and how to interpret the result. Tool availability depends on the selected agent, task context, feature switches, and administrator configuration. The live tool description and JSON schema shown to the model are authoritative.

## 1. How the tool system works

ARTEX-Pro exposes tools to agents through several layers:

1. **Built-in domain tools** are implemented in the Go backend. They read or write the task's exploration graph, shared asset graph, findings, goals, constraints, and worker activity.
2. **General agent tools** come from the underlying agent SDK. Common examples include reading, writing, editing, listing, searching files, and Bash. Their exact availability and permissions depend on the agent runtime.
3. **MCP tools** are provided by configured MCP servers. The bundled ZAP integration is one example; administrators may connect other MCP services.
4. **Skills** provide task-specific guidance and workflows. A skill is not itself necessarily a callable tool; it can guide the agent to use tools already available.
5. **Custom tools** are administrator-defined command, script, or HTTP integrations. They are only available when configured and assigned.

A tool call has three parts:

- **Name**: the stable tool identifier. Do not invent or rename it.
- **Description and input schema**: explain the intended purpose and required JSON fields. Follow the schema exactly; do not guess field names or IDs.
- **Result**: the actual output or error. Treat it as evidence. Do not claim an action succeeded unless the result confirms it.

The server can filter built-in tools by agent assignment and enabled state. For built-in domain tools, the database may override the model-facing description and scalar defaults, but it does not replace the Go handler or change what the tool actually does. MCP, skill, and host-provided tools can be supplied through their own integrations.

## 2. Agent roles and tool selection

| Agent | Main responsibility | Typical tool use |
| --- | --- | --- |
| **goals** | Turn the user's task into clear, verifiable goals and explicit operating constraints | `set_goals`, `set_constraints` |
| **planner** | Understand task state, select the next useful direction, coordinate work, and decide whether goals are met | Graph/finding/asset reads, intent creation, goal verification, worker coordination |
| **worker** | Execute one assigned intent and record the new facts, assets, and confirmed findings | Asset reads/writes, worker-trace reads, `record_fact`, `report_finding` |
| **mainagent** | Human-facing task assistant; inspect progress and accept steering or additional goals/constraints | Read task state, add hints/intents, steer work, manage task scope |
| **auto** | Operate the ARTEX-Pro platform and its configured integrations on the user's behalf | Task management, skills, custom tools, MCP management, plus explicitly assigned domain tools |
| **pentest** | Standalone agent for an explicitly authorized assessment | Its assigned asset and finding tools, plus approved runtime tools |

**Role discipline**

- The planner should inspect current graph state before assigning more work. It should avoid duplicating an existing intent.
- A worker should stay focused on its assigned intent. It should record concise results and stop when that intent is complete.
- The mainagent should clarify or update the task through goals, constraints, hints, and steering tools rather than silently changing the scope.
- The goals agent should write outcomes the user can verify, not a list of commands or speculative actions.
- Auto should inspect the current platform state before making configuration changes.
- A tool being present in the global catalog does not mean every agent can call it. Check the actual tools supplied to the current agent.

## 3. Built-in domain tools

### Task graph and exploration state

| Tool | What it does | When to use / input guidance |
| --- | --- | --- |
| `graph_overview` | Returns a compact overview of the task's exploration graph, goals, intents, facts, findings, and related task context. | Planner/mainagent use it first to understand what is already known and what remains. Use the returned IDs; never make them up. |
| `list_goals` | Lists the task's goals and their current state. | Use before adding or verifying goals, to avoid duplicates and understand which outcomes remain open. |
| `list_facts` | Lists recorded facts/conclusions in the task. | Use when the planner needs prior observations or a worker needs to avoid repeating already recorded work. |
| `node_detail` | Reads the full detail of a graph node when given its actual node ID. | Use after an overview/list returns a relevant ID and the summary is insufficient. |
| `expand_digest` | Expands a compacted/digested graph section to recover its underlying details. | Use when an overview indicates that details have been folded into a digest and the underlying records are needed. |
| `add_intent` | Adds a work direction/intent to the task for a worker to claim. | Planner only in normal orchestration. Describe one bounded, actionable direction and associate the relevant asset IDs when known. |
| `prove_goal` | Records evidence that a particular task goal has been met. | Use only after the goal's actual acceptance condition has been checked against task evidence. Supply the correct goal ID and supporting explanation required by the live schema. |
| `goal_met` | Marks the overall task complete through a global completion signal. | High-impact and intentionally unbound by default. Do not use as a shortcut; prefer verifying goals individually with `prove_goal`. Only use if an administrator explicitly enables it and its global-completion meaning is appropriate. |
| `add_hint` | Adds human-provided strategic context or a clarification to the task. | Mainagent uses it to pass new user context to the planner. Keep the hint specific; include asset IDs only when they are real IDs returned by the system. |

### Worker coordination and trace review

| Tool | What it does | When to use / input guidance |
| --- | --- | --- |
| `list_worker_traces` | Lists worker execution traces for the task. | Planner/mainagent use it to see which work has already run and where useful evidence may exist. |
| `search_all_worker_traces` | Searches other workers' recorded execution steps by a text query. | Use when a keyword or observation may already exist in another work. It searches across other work and excludes the current intent's own steps. |
| `get_worker_trace` | Retrieves selected steps or full trace details for a worker intent. | First identify the intent using trace listings/search results, then pass the exact intent/step IDs returned. |
| `get_worker_output` | Retrieves a worker's output for review. | Use when a summary is not enough to understand what the worker actually returned. |
| `kill_work` | Stops a running work item associated with an intent. | Planner uses only when the work must be stopped; provide the exact running intent ID. This is a state-changing action. |
| `steer_work` | Sends a course-correction to a running worker without discarding its progress. | Mainagent/planner use when the current work needs a clear correction. Identify the exact intent and provide a concise instruction. |

### Assets and scope

| Tool | What it does | When to use / input guidance |
| --- | --- | --- |
| `list_companies` | Lists companies and their associated scope/asset counts. | Use to identify the correct company record and obtain a real company ID before changing company scope. |
| `list_assets` | Searches the shared asset inventory using the tool's supported filters/query format. | Use to check whether an asset is already known and to retrieve its actual ID. Follow the live schema for filters and pagination. |
| `insert_assets` | Adds or updates structured asset records in the shared asset graph. | Use only for assets actually observed or supplied by the user. Provide structured type/identity/properties as required by the schema; check for duplicates first. |
| `add_company_scope` | Adds domain/IP/range or other supported scope to a company. | Planner/mainagent/Auto use only when the user or administrator has explicitly authorized that scope. Confirm the company ID and exact scope. |
| `add_task_scope` | Adds assets or ranges to the current task's scope boundary. | Planner/mainagent use only to reflect the explicitly authorized task scope. It changes what the task treats as in-scope. |
| `list_untested_assets` | Lists assets in the current task scope that have not yet been covered, with supported filtering/pagination. | Planner uses it to identify coverage gaps. It is a coverage view, not permission to expand the authorized scope. |

### Facts, findings, goals, and constraints

| Tool | What it does | When to use / input guidance |
| --- | --- | --- |
| `record_fact` | Stores a task observation or conclusion in the exploration graph. | Worker records concise positive or negative observations. Use `summary` for the conclusion, `detail` for supporting context, `evidence` for a short real observation, and `confidence` as `observed` or `inferred`. Batch only genuinely distinct facts; avoid fragmenting one observation into many nodes. |
| `report_finding` | Stores a confirmed vulnerability/finding with severity, affected assets, and evidence. | Use only when the task has actual, reproducible evidence. Include required fields from the live schema. Do not report a version match, suspicion, or unverified possibility as a confirmed finding. Avoid duplicate reports by checking `list_findings` first. |
| `list_findings` | Lists findings already recorded for the task. | Check before reporting to avoid duplicate findings and to review current status. |
| `set_goals` | Adds one or more verifiable goals to the task. | Goals agent/mainagent use it to define the intended outcomes. Prefer the `goals` array for multiple independent goals; each goal should describe a result, not a sequence of commands. |
| `set_constraints` | Adds operating constraints to the task. | Use `allow` for explicitly permitted actions and `deny` for prohibited actions. Record only constraints grounded in the user's instructions or approved scope. If uncertain, do not broaden permissions. |

### Tool-call examples (shape only)

The following are conceptual JSON shapes, not guaranteed complete requests. The live schema may require additional fields or different optional fields.

```json
{
  "tool": "record_fact",
  "arguments": {
    "summary": "A concise observed conclusion",
    "detail": "Relevant context from the actual tool output",
    "evidence": "One short line showing the supporting observation",
    "confidence": "observed",
    "intent_id": 123,
    "asset_ids": [45]
  }
}
```

```json
{
  "tool": "set_constraints",
  "arguments": {
    "constraints": [
      {"type": "allow", "text": "Only perform the explicitly approved checks"},
      {"type": "deny", "text": "Do not access assets outside the approved scope"}
    ]
  }
}
```

Use real IDs from tool results. These examples do not authorize any target or action.

## 4. General tools supplied by the agent runtime

The underlying SDK may provide general-purpose tools such as:

| Tool family | Purpose | Good agent behavior |
| --- | --- | --- |
| `Read` | Read a file or selected content. | Read before editing; request only the relevant range when files are large. |
| `Write` | Create or replace a file. | Confirm the destination and preserve existing user data. |
| `Edit` | Make a targeted text change. | Prefer small, focused edits over replacing an entire file. |
| `MultiEdit` | Apply multiple targeted edits. | Use only when the changes are independent and all target text is verified. |
| `LS` | List directory contents. | Inspect the project structure before assuming a path exists. |
| `Glob` | Find files by path pattern. | Use for locating likely source/config/test files. |
| `Grep` | Search file contents. | Search for symbols, configuration keys, and call sites before changing behavior. |
| `Bash` | Run shell commands. | Prefer read-only inspection first. Explain potentially destructive commands and never run them without authorization. |

The exact SDK tool names, arguments, permissions, and available commands are runtime-dependent. Do not assume every item above is enabled for every agent.

## 5. MCP, Skills, and custom integrations

### MCP

MCP servers expose their own tools and schemas to an agent. Examples in this project include the bundled OWASP ZAP integration and any external MCP server configured by the administrator.

Agent procedure:

1. Check which MCP server is connected and which tools it actually exposes.
2. Read the tool's description and required input schema.
3. Confirm the selected task and its authorized scope before using tools that interact with external systems.
4. Pass only required, verified parameters.
5. Inspect the returned result and record relevant evidence.
6. If the server is unavailable, report that clearly; do not pretend the tool ran.

Do not assume every ZAP or third-party MCP function is present in every deployment. Optional browser support and external MCP services depend on installation and configuration.

### Skills

Skills are reusable instructions/workflows. Use the skill that matches the user's task, but do not treat a skill as proof that a tool exists. Follow the actual tool catalog and runtime permissions.

### Custom tools

Custom tools may be defined as command, script, or HTTP integrations. Before use, inspect their configured description, input schema, permissions, and destination. Do not expose secrets in arguments, logs, tool output, or reports. A custom tool should be used only for its documented purpose and within the user's authorization.

## 6. Recommended agent tool-call loop

1. **Understand** — restate the requested outcome and identify the current task/agent role.
2. **Check availability** — inspect the tools actually provided to this agent. Do not call a tool based only on this document.
3. **Read first** — use overview/list/read tools to establish current state and avoid duplicate work.
4. **Check scope and constraints** — confirm the authorized assets, allowed actions, and exclusions. If unclear, ask the user rather than guessing.
5. **Choose the smallest useful call** — use one tool that directly advances the task. Avoid unnecessary calls and large repeated outputs.
6. **Validate inputs** — use exact IDs and values returned by prior tool calls; conform to the JSON schema.
7. **Inspect the result** — distinguish success, partial success, empty results, and errors. A tool call is not successful merely because it was issued.
8. **Persist only useful information** — record concise, evidence-backed facts; do not store guesses as observations.
9. **Verify state changes** — after writes or configuration changes, read the affected record/state again when practical.
10. **Report honestly** — summarize what changed, what was verified, what failed, and what remains uncertain.

## 7. Reliability, token use, and error handling

- Prefer one focused query over repeated broad queries.
- Read summaries first; fetch full trace/node details only when needed.
- Avoid copying large command output into facts or prompts. Keep a short evidence excerpt and retain the full trace in its proper place.
- Batch independent goals, constraints, or facts only when the tool schema supports batching.
- Do not retry the same failed call unchanged. Read the error, correct the parameter or wait for a transient service issue.
- Treat rate-limit/quota errors differently from invalid-parameter or permission errors. Do not create rapid retry loops.
- Use the actual usage returned by the provider when available; character counts are not token counts.
- Never add cached-read tokens a second time when calculating total input-plus-output usage if the provider reports them as a subset of input tokens.

## 8. Safety and authorization rules

ARTEX-Pro is a security-testing platform. Use it only for assets the user owns or is explicitly authorized to assess.

- Keep every action inside the approved scope and time window.
- Do not infer permission from a domain name, IP address, company name, or the fact that a tool is available.
- Do not expand company or task scope without explicit authorization.
- Respect deny constraints, exclusions, rate limits, and stop requests.
- Do not use tools to access accounts, systems, or data without permission.
- Do not store passwords, API keys, session cookies, or other secrets in facts, findings, hints, or reports.
- If authorization or scope is unclear, pause and ask for clarification.

## 9. Source of truth and maintenance

This document is a human-readable guide, not a replacement for the implementation. The current source of truth is:

- Built-in domain tool catalog and agent assignments: `agent/toolcatalog.go`
- Domain tool handlers and schemas: `agent/tools.go` and `agent/tools_insert.go`
- Agent default prompts and role guidance: `agent/promptcatalog.go`, `agent/planner.go`, `agent/worker.go`
- Tool resolution and database overrides: `agent/toolcatalog.go` and the server assembly/configuration code
- General SDK tools: the version of the underlying `norma` SDK included by the build
- MCP/custom tools: the connected server and administrator configuration

When a tool is added, removed, renamed, or its schema changes, update this guide and verify the live tool catalog. Do not document an unimplemented tool as available.
