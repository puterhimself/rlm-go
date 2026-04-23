# RLM-Go Minimal Binary Integration for Pi

## Goal

Keep Pi as the operator-facing harness and use `rlm-go` as the focused recursive reasoning/runtime engine.

This means:

- **Pi owns** UI, session UX, workspace, extension lifecycle, package distribution, and permission/approval policy.
- **RLM owns** bounded recursive reasoning, iterative decomposition, chunk-and-aggregate execution, and REPL-backed analysis.
- **Do not** turn `rlm-go` into a full persistent harness, branch store, or UI platform in this pass.

## Current Best Integration Seam

The best seam is already present, but incomplete:

- `pkg/rlm/rlm.go`
  - owns the iterative RLM loop
  - already has `REPLSetup` for host injection
- `pkg/repl/repl.go`
  - already supports `InjectSymbols(...)`
  - already exposes `LoadContext`, `Execute`, `GetVariable`, `GetLocals`
- `pkg/repl/recursive.go` and `pkg/rlm/recursive_client.go`
  - already support nested recursive calls
- `pkg/rlm/sandbox_adapter.go`
  - already abstracts execution through `ExecutionEnvironment`

### Why this seam is the right one

It lets us keep the core RLM loop intact while adding just enough host integration for a coding harness.

### What is missing today

The current seam is not yet enough for clean binary integration because:

1. `RLM.Complete(...)` owns REPL creation internally.
2. `REPLSetup` only works cleanly for the standard REPL path.
3. REPL state is string-oriented (`GetVariable`) rather than structured.
4. completion is plain `FINAL(...)` text, not a structured host contract.
5. the CLI only supports `-context/-query`, not harness-style JSON RPC / stdio integration.
6. there is no generic host-call bridge for tools, approvals, or runtime helpers.

## Recommendation

Treat `rlm-go` as an **episode runner with a host bridge**, not as the harness.

Add two small layers:

1. **Library integration layer** in `pkg/rlm`
   - host-managed episode API
   - structured state import/export
   - normalized completion
   - generic host call bridge

2. **Binary integration layer** in `cmd/rlm`
   - stdio JSON protocol for one episode
   - optional host callbacks over the same stdio channel
   - event streaming for progress/trace

That gives Pi extensions a clean way to spawn `rlm` as a subprocess without hardwiring `rlm-go` to Pi.

---

## Proposed RLM-Go Changes

## 1. Add a host-managed episode API

Keep `Complete(...)` for backwards compatibility, but refactor the loop into a reusable episode runner.

### Proposed API

```go
type EpisodeRequest struct {
    Query   string
    Context any
    State   map[string]any
    Limits  EpisodeLimits
}

type EpisodeLimits struct {
    MaxIterations int
    MaxTokens     int
    Timeout       time.Duration
    MaxDepth      int
}

type EpisodeResult struct {
    OutputMessage string
    OutputData    map[string]any
    State         map[string]any
    Iterations    int
    Usage         core.UsageStats
    Termination   string
}

type Host interface {
    Call(ctx context.Context, name string, input map[string]any) (map[string]any, error)
}

func (r *RLM) RunEpisode(ctx context.Context, req EpisodeRequest, host Host) (*EpisodeResult, error)
```

### Why

This keeps the current library ergonomics while exposing a harness-friendly entrypoint.

`Complete(...)` can remain a convenience wrapper:

```go
func (r *RLM) Complete(ctx context.Context, contextPayload any, query string) (*core.CompletionResult, error)
```

but internally it should call the new episode runner with a default ephemeral REPL and no host bridge.

## 2. Add structured REPL state helpers

Current REPL state access is too string-centric for harness reuse.

### Add to `pkg/repl/repl.go`

```go
func (r *REPL) GetValue(name string) (any, error)
func (r *REPL) SetValue(name string, value any) error
func (r *REPL) ExportState(names ...string) (map[string]any, error)
func (r *REPL) ImportState(state map[string]any) error
```

### Canonical runtime variables for integration

These should be treated as conventional, not a full runtime platform:

- `messages`
- `task`
- `shared`
- `branch_local`
- `done`
- `output_message`
- `output_data`
- `artifacts`
- `episode`

### Why

Pi can persist this state in its own session/custom entries without `rlm-go` owning a full branch/checkpoint store.

## 3. Add normalized completion

Current completion is centered on `FINAL(...)` and `FINAL_VAR(...)`.
For harness integration, add a structured completion path.

### Proposed REPL builtins

```go
SUBMIT(map[string]any{
  "output_message": "...",
  "output_data": map[string]any{...},
})
```

Still accept:

- `FINAL("...")`
- `FINAL_VAR(x)`

But normalize them into:

```go
type NormalizedCompletion struct {
    Done          bool
    OutputMessage string
    OutputData    map[string]any
}
```

### Why

Pi extensions need a stable contract for:

- assistant-visible text
- optional structured metadata
- termination reason

## 4. Add a generic host-call bridge

Do not bake Pi tool names into `rlm-go`.
Expose a generic callback surface instead.

### Proposed builtin

```go
HostCall(name string, input map[string]any) map[string]any
```

Examples:

- `HostCall("tool.call", {...})`
- `HostCall("messages.read", {...})`
- `HostCall("artifacts.put", {...})`
- `HostCall("approval.request", {...})`

### Why

This keeps `rlm-go` harness-agnostic.
Pi can map these names to its own extension behavior.
Another harness can map them differently.

## 5. Generalize execution environment setup

Today `REPLSetup` is tied to the standard REPL path.
For binary integration we should allow host setup against any execution environment that supports symbol injection.

### Suggested refactor

Add a narrow interface:

```go
type SymbolInjector interface {
    InjectSymbols(symbols map[string]reflect.Value) error
}
```

Then let the episode runner apply host setup through this interface where supported.

### Why

This keeps the REPL hook, but avoids making integration depend on concrete `*repl.REPL` ownership.

## 6. Add a machine-facing CLI mode

Keep the current human CLI unchanged.
Add a new integration subcommand.

### Proposed command

```bash
rlm episode --stdio
```

### Protocol shape

Use JSONL over stdin/stdout.

#### Host -> RLM start

```json
{
  "type": "start",
  "protocol": "rlm-host-v1",
  "request": {
    "query": "Analyze these files and propose a refactor plan",
    "context": {"files": [...]},
    "state": {"shared": {}, "messages": []},
    "limits": {
      "max_iterations": 12,
      "max_tokens": 20000,
      "timeout_ms": 45000,
      "max_depth": 2
    }
  }
}
```

#### RLM -> Host callback

```json
{
  "type": "host_call",
  "id": "call-1",
  "name": "tool.call",
  "input": {
    "tool": "read",
    "arguments": {"path": "pkg/rlm/rlm.go"}
  }
}
```

#### Host -> RLM callback result

```json
{
  "type": "host_result",
  "id": "call-1",
  "ok": true,
  "output": {
    "content": "..."
  }
}
```

#### RLM -> Host progress event

```json
{
  "type": "event",
  "event": "iteration_complete",
  "iteration": 3,
  "max_iterations": 12,
  "usage": {
    "prompt_tokens": 1400,
    "completion_tokens": 320
  }
}
```

#### RLM -> Host final result

```json
{
  "type": "result",
  "result": {
    "output_message": "I found three refactor targets...",
    "output_data": {"targets": 3},
    "state": {"shared": {...}},
    "iterations": 4,
    "termination": "submit",
    "usage": {
      "prompt_tokens": 5800,
      "completion_tokens": 1200,
      "total_tokens": 7000
    }
  }
}
```

### Why stdio JSONL

- easy for Pi extensions to spawn
- easy to debug
- easy to port to other harnesses
- no network daemon required

---

## What NOT to add in RLM-Go right now

Do **not** add these in this pass:

- full session store
- branch tree persistence
- checkpoint/journal/recovery product layer
- UI/TUI
- approvals UX
- file/workspace ownership
- Pi-specific assumptions

If Pi wants branching, summaries, or extension persistence, Pi should own that layer.

---

## Pi Extension Architecture

## Recommended Pi integration shape

Use a **Pi extension package** that provides:

1. a custom tool that delegates selected tasks to `rlm`
2. prompt/system guidance for when the agent should use that tool
3. optional commands/UI for inspecting RLM episodes
4. session persistence for RLM snapshots and metadata

### Why this is the safest v1

It matches the product direction:

- Pi remains the harness
- RLM is invoked only when deep recursive/runtime behavior is needed
- we do not replace Pi's entire chat agent loop in one step

## Extension package layout

```text
.pi/extensions/rlm-runtime/
  package.json
  src/index.ts
  src/rlm-process.ts
  src/rlm-session.ts
  src/rlm-render.ts
  src/tool-bridge.ts
  src/prompting.ts
```

or as a shareable package:

```json
{
  "name": "@your-org/pi-rlm-runtime",
  "keywords": ["pi-package"],
  "dependencies": {
    "typebox": "^0.34.0"
  },
  "peerDependencies": {
    "@mariozechner/pi-coding-agent": "*",
    "@mariozechner/pi-agent-core": "*",
    "@mariozechner/pi-ai": "*",
    "@mariozechner/pi-tui": "*",
    "typebox": "*"
  },
  "pi": {
    "extensions": ["./src/index.ts"]
  }
}
```

## Pi extension responsibilities

### 1. Register an `rlm_run` tool

The tool should:

- accept task/query + mode + limits
- collect the working set from Pi/session/workspace
- spawn `rlm episode --stdio`
- answer host callbacks
- return final result to Pi

### Suggested tool shape

```ts
pi.registerTool({
  name: "rlm_run",
  label: "RLM Run",
  description: "Run a bounded recursive reasoning episode using the external rlm binary.",
  promptSnippet: "Use rlm_run for large-context analysis, recursive decomposition, or chunk-and-aggregate reasoning.",
  promptGuidelines: [
    "Use rlm_run when the task needs deep recursive analysis over large context or when direct single-pass reasoning is likely to be weak.",
  ],
  parameters: Type.Object({
    task: Type.String(),
    mode: Type.Optional(StringEnum(["analyze", "decompose", "aggregate"] as const)),
    contextFiles: Type.Optional(Type.Array(Type.String())),
    maxIterations: Type.Optional(Type.Number()),
    maxDepth: Type.Optional(Type.Number()),
  }),
  async execute(toolCallId, params, signal, onUpdate, ctx) {
    // spawn rlm, bridge callbacks, stream progress
    return {
      content: [{ type: "text", text: final.outputMessage }],
      details: final,
    };
  },
});
```

### 2. Add prompt customization

Use `before_agent_start` to teach Pi when to use `rlm_run`.

Good default policy:

- use normal Pi reasoning for ordinary coding tasks
- use `rlm_run` for:
  - large-context file sets
  - multi-file synthesis
  - recursive decomposition
  - bounded deep analysis
  - chunk-and-aggregate workflows

### 3. Persist RLM metadata in the Pi session

Use one of these patterns from Pi docs:

- tool result `details` for branch-aware reconstruction
- `pi.appendEntry("rlm-state", ...)` for explicit state records

Suggested persisted data:

- last episode request
- last episode result
- exported RLM state snapshot
- per-session defaults
- optional artifact references

### 4. Provide commands/UI

Useful first commands:

- `/rlm-status`
- `/rlm-last`
- `/rlm-reset`
- `/rlm-config`

Useful UI surfaces:

- `ctx.ui.setStatus("rlm", "RLM: running iteration 2/8")`
- custom tool renderer showing episode progress and final artifacts

## Pi-side tool bridge

Inside the extension, map host calls from `rlm` to Pi-owned behavior.

### Suggested host call mapping

| RLM host call | Pi extension action |
|---|---|
| `tool.call` | invoke Pi tool implementation or extension-owned wrapper |
| `messages.read` | read from `ctx.sessionManager` |
| `artifacts.put` | save artifact file under project or temp dir |
| `approval.request` | `ctx.ui.confirm(...)` |
| `status.update` | `ctx.ui.setStatus(...)` |

### Important implementation note

Pi extensions cannot rely on `rlm-go` for permissions.
The extension should own approval/policy decisions.
That is aligned with Pi's extension model.

---

## Recommended Rollout With Pi

## Phase 1: selective delegation

Do this first.

- register `rlm_run`
- teach Pi when to use it
- pass context in
- get structured result back
- no persistent RLM runtime between turns yet
- no host tool callbacks yet, or keep them read-only

This is the smallest correct integration.

### Best use cases for Phase 1

- summarize many files
- compare implementations across a repo
- deep analyze logs or traces
- decompose a complex coding problem into a plan

## Phase 2: session-backed exported state

Add:

- `ExportState/ImportState`
- persist `shared/messages/output_data` in Pi session entries
- let follow-up `rlm_run` calls reuse prior RLM state

Still avoid full checkpoint/branch runtime ambitions.

## Phase 3: host callbacks for tool execution

Add:

- `HostCall("tool.call", ...)`
- Pi extension answers host calls
- approvals stay in Pi extension
- RLM can perform targeted runtime-style processing with real host capabilities

## Phase 4: optional long-lived subprocess

Only if startup cost matters.

Add later:

```bash
rlm serve --stdio
```

so Pi can keep one warm subprocess per session.

This is an optimization, not a v1 requirement.

---

## Example Invocation From a Pi Extension

## Simple selective analysis

```ts
const child = spawn("rlm", ["episode", "--stdio"], {
  cwd: ctx.cwd,
  stdio: ["pipe", "pipe", "pipe"],
});

child.stdin.write(JSON.stringify({
  type: "start",
  protocol: "rlm-host-v1",
  request: {
    query: params.task,
    context: {
      files: collectedFiles,
      sessionSummary: summarizeBranch(ctx.sessionManager.getBranch()),
    },
    state: lastState ?? {},
    limits: {
      max_iterations: params.maxIterations ?? 8,
      timeout_ms: 30000,
      max_depth: params.maxDepth ?? 1,
    },
  },
}) + "\n");
```

Handle output lines:

```ts
if (msg.type === "event") {
  ctx.ui.setStatus("rlm", `RLM: iter ${msg.iteration}/${msg.max_iterations}`);
}

if (msg.type === "host_call" && msg.name === "approval.request") {
  const ok = await ctx.ui.confirm("Allow action?", JSON.stringify(msg.input, null, 2));
  child.stdin.write(JSON.stringify({
    type: "host_result",
    id: msg.id,
    ok: true,
    output: { approved: ok },
  }) + "\n");
}

if (msg.type === "result") {
  finalResult = msg.result;
}
```

## Tool result returned to Pi

```ts
return {
  content: [{ type: "text", text: finalResult.output_message }],
  details: finalResult,
};
```

---

## Summary Architecture

## RLM-Go

Should become:

- a reusable recursive episode runner
- with structured REPL state
- normalized completion
- a generic host-call bridge
- a stdio JSON integration mode

## Pi

Should provide:

- extension package for orchestration
- tool/permission/approval policy
- session persistence of exported RLM state
- prompt guidance for when to use RLM
- operator-facing rendering and commands

This preserves the intended ownership split:

- **Pi = harness**
- **RLM = specialized recursive engine**

---

## Gaps / Future Extensions

These are intentionally deferred:

### Not in v1

- persistent arbitrary Yaegi heap serialization
- RLM-native branch tree UX
- checkpoint/journal/recovery inside `rlm-go`
- automatic merge/publish semantics
- Pi-specific bindings inside `rlm-go`
- replacing Pi's whole agent loop by default

### Good future additions

- warm daemon mode (`rlm serve --stdio`)
- richer event schema for traces and subcalls
- artifact persistence helpers
- worker/sub-episode support through host callbacks
- optional in-process Go embedding for non-Pi harnesses

## Bottom line

The smallest correct path is:

1. refactor `rlm-go` into a host-managed episode runner
2. add structured state + normalized completion + stdio JSON bridge
3. build a Pi extension that invokes `rlm` selectively
4. let Pi own the UX, permissions, persistence, and packaging

That gives you a clean Pi + RLM architecture without rebuilding a whole agent platform inside `rlm-go`.
