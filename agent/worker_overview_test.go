package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderWorkerGraphOverviewKeepsOnlyBoundedRelevantContext(t *testing.T) {
	entries := make([]map[string]any, 12)
	for i := range entries {
		entries[i] = map[string]any{"id": i + 1, "summary": strings.Repeat("x", 400)}
	}
	data := map[string]any{
		"task": map[string]any{"description": strings.Repeat("d", 900), "goal": "goal"},
		"goals": entries,
		"hints": entries,
		"running_intents": entries,
		"recent_facts": entries,
		"finding_list": entries,
		"facts": 100,
		"findings_total": 4,
		"coverage": map[string]any{"scope": strings.Repeat("coverage", 1000)},
		"related_tasks": []map[string]any{{"recent_facts": entries}},
		"cold_digests": entries,
		"recent_done_intents": entries,
		"open_intents": entries,
	}
	got := renderWorkerGraphOverview(data)
	if got == "" {
		t.Fatal("expected a compact overview")
	}
	start := strings.Index(got, "{")
	if start < 0 {
		t.Fatalf("overview has no JSON payload: %q", got)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(got[start:]), &payload); err != nil {
		t.Fatalf("decode overview JSON: %v", err)
	}
	for _, key := range []string{"coverage", "related_tasks", "cold_digests", "recent_done_intents", "open_intents"} {
		if _, ok := payload[key]; ok {
			t.Errorf("planner-only or unbounded field %q was included", key)
		}
	}
	for key, max := range map[string]int{"goals": 5, "hints": 5, "running_intents": 5, "recent_facts": 8, "finding_list": 5} {
		rows, ok := payload[key].([]any)
		if !ok || len(rows) > max {
			t.Errorf("%s rows = %#v, want at most %d", key, payload[key], max)
		}
	}
	task := payload["task"].(map[string]any)
	if got := len([]rune(task["description"].(string))); got > 601 {
		t.Errorf("task description length = %d, want <= 601 including ellipsis", got)
	}
	facts, _ := payload["facts"].(float64)
	if facts != 100 {
		t.Errorf("facts count = %v, want 100", facts)
	}
}
