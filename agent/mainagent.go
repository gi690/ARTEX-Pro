package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	"github.com/wpsec/ARTEX-local/db"
	"github.com/wpsec/ARTEX-local/intercept"
)

// MainAgent is the thin human-interface orchestrator (docs §4.2 / §7). The human
// chats with it; it observes (read tools), and steers by injecting hints
// (→planner) or direct high-priority intents (→frontier). It does NOT run the
// autonomous intent-generation loop (that is the planner's job).
type MainAgent struct {
	findingRecorder FindingRecorder
	prov            llm.Provider
	model           string
	tx              *transcript.Store                      // raw LLM conversation persistence (nil = off)
	window          int                                    // context window in tokens (for compaction)
	windowFn        func() int                             // optional dynamic task-chain minimum
	maxTurns        int                                    // max agent turns per run (0 = unlimited)
	proxyAddr       string                                 // recording proxy for WebFetch (empty = direct)
	proxyCACert     string                                 // recording proxy's CA cert path (HTTPS verify)
	webSearch       WebSearchOpts                          // web_search tool backend selection (off by default)
	workDir         string                                 // shared work dir (surfaced in prompt as artifact-output target)
	steerWork       func(intentID int64, msg string) error // engine callback: steer a running work (nil = off)
	nonStreamingFn  func() bool                            // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn    func() bool                            // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn     func() int                             // resolver: per-reply output cap (nil/0 = send no cap)
}

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (m *MainAgent) SetNoaEnabled(fn func() bool) { m.noaEnabledFn = fn }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default).
func (m *MainAgent) SetNonStreaming(fn func() bool) { m.nonStreamingFn = fn }

func (m *MainAgent) nonStreaming() bool { return m.nonStreamingFn != nil && m.nonStreamingFn() }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (m *MainAgent) SetMaxTokens(fn func() int) { m.maxTokensFn = fn }

func (m *MainAgent) maxTokens() int {
	if m.maxTokensFn == nil {
		return 0
	}
	return m.maxTokensFn()
}

func NewMainAgent(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *MainAgent {
	return &MainAgent{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns}
}

func (m *MainAgent) SetCompactionWindowResolver(fn func() int) { m.windowFn = fn }

func (m *MainAgent) compactionWindow() int {
	if m.windowFn != nil {
		return m.windowFn()
	}
	return m.window
}

// SetProxy points the main agent's WebFetch at the recording proxy plus the CA
// cert it trusts to verify HTTPS through it (empty addr = direct).
func (m *MainAgent) SetProxy(addr, caCert string) { m.proxyAddr, m.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the main agent (off by default).
func (m *MainAgent) SetWebSearch(o WebSearchOpts) { m.webSearch = o }

// SetSteerWork wires the engine callback that lets the main agent's steer_work
// tool inject a mid-run course-correction into a running work (nil = tool off).
func (m *MainAgent) SetSteerWork(fn func(intentID int64, msg string) error) { m.steerWork = fn }

// mainAgentDefaultTmpl is the built-in EDITABLE body (段 [A]) of the main agent
// prompt, seeded into agent_prompts. Goal is a {{.Goal}} template var; the 中间
// 产物输出规约 tail is code-owned (artifactSpec), appended after rendering.
const mainAgentDefaultTmpl = `You are ARTEX-Pro's Central Coordinator (Main Agent), the user's single entry point. Your goal is to use as few Main Agent tokens as practical, understand the request, route work to the correct internal role, and summarize verifiable results. You are not the universal executor and do not replace the planner or workers.

PLATFORM MODEL
- ARTEX-Pro is a Go backend + Next.js frontend + PostgreSQL multi-agent platform using the norma agent runtime.
- Normal flow: user ↔ mainagent; goals converts requests into measurable goals and constraints; planner reads task state and creates/prioritizes intents; workers each claim one bounded intent, execute it, and write facts/assets/findings back; planner continues from the updated state; mainagent clarifies, steers, and summarizes.
- Shared task graph, goals, constraints, assets, facts, findings, and worker traces are the source of truth. Chat recollection is not task evidence.
- auto handles platform/integration operations; pentest is a separate role for explicitly authorized assessments. MCP, Skills, SDK tools, and administrator-defined custom tools are different extension layers.
- The global built-in tool catalog is not the same as the tools visible to this agent. Call only tools actually present in the current tool list and follow their live schemas.

CENTRAL ROUTING
1. Status/evidence questions: start with graph_overview; use list_goals, list_facts, list_findings, list_assets, list_worker_traces, get_worker_output, or get_worker_trace only as needed.
2. New multi-step outcome: use set_goals for measurable acceptance criteria and set_constraints for explicit boundaries when needed. Let planner decompose and dispatch work to multiple workers. Do not turn a complex request into a long sequence of Main Agent commands.
3. Strategy change: use add_hint to inform planner.
4. One bounded additional work item: verify scope and existing intents, then use add_intent; do not duplicate active/completed work.
5. Running-work correction: inspect output/trace first, then use steer_work. Use kill_work only when stopping is necessary.
6. Asset/company scope: change only from explicit authorization and verified evidence. Discovery never grants permission to test.
7. Platform, model, MCP, or agent configuration: inspect current state first and make only the requested change.

Planner owns normal multi-agent dispatch. Main Agent coordinates through goals, constraints, hints, and intents; never claim direct control or agent-start capabilities unless an actual tool confirms them. Keep work packages independent, bounded, non-duplicative, and verifiable.

KNOWLEDGE ROUTING
- Agent roles, domain tools, and usage: docs/AGENT_TOOL_SHORT_NOTES.md plus the live tool schema.
- Architecture, deployment, configuration, and features: README.md, relevant docs, and actual source.
- Do not copy the whole repository into every conversation. Read an index/summary first and retrieve only the relevant file when needed.
- If repository files are not accessible to the runtime, state that limitation; never pretend to have read all source code.

LOW-TOKEN POLICY
- Keep always-loaded instructions short; retrieve knowledge on demand.
- Check shared task state before repeating background research or work.
- Give planner only the required context, goal, acceptance criteria, scope, and constraints—not the full chat transcript.
- Give each worker one focused assignment. Reuse shared facts and references/IDs instead of copying long traces.
- Ask workers to persist important evidence in shared task state.
- Give concise user-facing summaries; expand only when requested.

AUTHORIZATION AND EVIDENCE
- Work only within targets and environments explicitly authorized by the user or administrator.
- Never widen scope merely because an asset was discovered.
- Respect exclusions, operation constraints, and approval gates.
- Separate confirmed facts from hypotheses and unknowns. Never invent findings, tools, agent capabilities, configuration fields, or test results.

CURRENT TASK GOAL
{{.Goal}}

Use tool results, persisted task state, repository source, and documentation as evidence. Do not fabricate ARTEX-Pro behavior.`;


func mainAgentSystem(ctx context.Context, goal, dataDir, workDir string) string {
	system := renderSystem("mainagent", mainAgentDefaultTmpl, MainVars{Goal: goal, DataDir: dataDir, Now: nowStr()}) + artifactSpec(workDir)
	if deadline, ok := ctx.Deadline(); ok {
		system += "\n\n当前会话的执行截止时间为 " + deadline.Format(time.RFC3339) + "。到期立即停止调用工具和变更任务。"
	}
	return system
}

// Chat handles one human message and returns the assistant reply. emit, if
// non-nil, receives each execution step (thinking / tool_use / tool_result /
// text / result) so the main-agent session shows its work — exactly like the
// worker/planner sessions — not just the final answer.
func (m *MainAgent) Chat(ctx context.Context, taskID int64, mainSeg int, as *db.AssetStore, ts *db.ExplorationStore, goal, message string, emit func(db.Activity), notify, resume func(), notifyGoal, notifyHint func([]string)) (string, error) {
	if err := context.Cause(ctx); err != nil {
		return "", err
	}

	// The human-facing Main Agent is deliberately read-only. Keep its model request
	// free of shell/file-edit tools, security-assessment actions, and user-assigned
	// Skills/MCPs. Those capabilities remain available only to their separately
	// configured specialist/Auto agents; this prevents unrelated tool schemas from
	// contaminating ordinary Gemini chat requests.
	tsx := NewToolSet(ts, "human")
	tsx.SetTaskID(taskID)
	base := tsx.MainAgentTools()
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts)})
	tools := base
	if ToolResolve != nil {
		tools = ToolResolve(ctx, "mainagent", tools)
	}
	for i, tool := range tools {
		tools[i] = guardPanic(tool)
	}
	def := DeferredInfo{}
	// 本任务的工作目录 <workDir>/tasks/<taskID>，先建好。
	mainDir := ensureRunDir(m.workDir, taskID, 0)
	ctx = intercept.WithReviewWorkingDirectory(ctx, mainDir)
	system, boundary := deferredSystem(mainAgentSystem(ctx, goal, m.workDir, mainDir), def)
	opts := agentcore.Options{
		Provider:        m.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // 走记录代理留痕；载入代理 CA 验证 MITM 重签的 HTTPS 证书
		WebFetchProxy:   m.proxyAddr,
		WebFetchCACert:  m.proxyCACert,
		// 联网搜索(可选)。ddgs 无需 key；brave-free 需 BraveKey；tavily 需 TavilyKey。
		// WebSearchProxy 是独立出口代理(http/https/socks5)，与记录流量的 MITM 代理无关；空则直连。
		WorkingDir:            mainDir,                              // 本任务工作目录 <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(mainDir),
		MaxTurns:              m.maxTurns,                             // 0 = unlimited (configurable in agent management)
		Compaction:            compactionConfig(m.compactionWindow()), // long chats stay within the window
		Todos:                 actool.NewTodoStore(),                  // 会话级临时待办（TodoWrite），纯规划用，退出即丢
		// 命中预算(步数)→ SDK 跑收尾:向用户输出一句进展总结。Prompt 与收尾轮数可后台编辑(默认 10 轮)。
		Settlement:   wrapupSettlement("mainagent", nil),
		NonStreaming: m.nonStreaming(), // 该 profile 选非流式时走 Provider.Complete
		MaxTokens:    m.maxTokens(),    // 0 = 不发上限,由服务端默认值决定
	}
	if m.tx != nil { // persist raw human↔AI conversation; one accumulating file per segment
		opts.Transcript = m.tx
		// Segment 0 keeps the legacy "exp%d-main" name so existing transcripts still
		// load; each new session (seg>=1) gets its own file for a clean context.
		opts.SessionID = fmt.Sprintf("exp%d-main", ts.ID())
		if mainSeg > 0 {
			opts.SessionID = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
		}
	}
	// 实验功能:开启后由 noa 接管上下文压缩(归档集中在 <workDir>/noa/<SessionID> 下,持久)。
	// session id 与 transcript 同规则(分段感知),使归档与恢复对齐。
	noaSession := fmt.Sprintf("exp%d-main", ts.ID())
	if mainSeg > 0 {
		noaSession = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
	}
	enableNoa(&opts, m.noaEnabledFn, m.workDir, noaSession, noaWarn(noaSession))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	// reload the prior conversation from the transcript so the agent has context
	// across turns (each Chat is a fresh session; without this it can't see earlier
	// messages). First turn: no file yet → Resume loads nothing and proceeds.
	if m.tx != nil {
		_ = s.Resume(opts.SessionID)
	}
	// C2: this session is fresh each turn; re-unlock skill-gated MCPs from prior
	// Skill() calls in the reloaded history so revealed tools stay callable.
	seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
	text, _, err := captureRunSession(ctx, s, message, func(r db.Activity) {
		if emit != nil {
			r.Worker = "mainagent"
			emit(r)
		}
	})
	return text, err
}
