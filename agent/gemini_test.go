package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestGeminiProviderUsesNativeGenerateContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { t.Fatalf("method = %s, want POST", r.Method) }
		if got := r.Header.Get("X-Goog-Api-Key"); got != "test-secret" { t.Fatalf("x-goog-api-key = %q", got) }
		if got := r.Header.Get("Authorization"); got != "" { t.Fatalf("unexpected Authorization header: %q", got) }
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil { t.Fatal(err) }
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1beta/models/gemini-flash-latest:countTokens" {
			countRequest := body["generateContentRequest"].(map[string]any)
			if countRequest["model"] != "models/gemini-flash-latest" { t.Fatalf("countTokens model: %#v", countRequest["model"]) }
			system := countRequest["systemInstruction"].(map[string]any)
			parts := system["parts"].([]any)
			if parts[0].(map[string]any)["text"] != "Be brief." { t.Fatalf("countTokens system instruction: %#v", system) }
			_, _ = w.Write([]byte(`{"totalTokens":12}`))
			return
		}
		if r.URL.Path != "/v1beta/models/gemini-flash-latest:generateContent" { t.Fatalf("path = %s", r.URL.Path) }
		system := body["systemInstruction"].(map[string]any)
		parts := system["parts"].([]any)
		if parts[0].(map[string]any)["text"] != "Be brief." { t.Fatalf("system instruction: %#v", system) }
		contents := body["contents"].([]any)
		if contents[0].(map[string]any)["role"] != "user" { t.Fatalf("contents: %#v", contents) }
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":2}}`))
	}))
	defer server.Close()

	cfg := ConfigFrom("gemini", "gemini-flash-latest", server.URL+"/v1beta", "test-secret", "")
	provider, err := cfg.NewProvider()
	if err != nil { t.Fatal(err) }
	message, stop, usage, err := provider.Complete(context.Background(), llm.CompletionRequest{
		System: []string{"Be brief."}, Messages: []llm.Message{llm.UserText("Say OK")}, MaxTokens: 32,
	})
	if err != nil { t.Fatal(err) }
	if message.Text() != "OK" || stop != "end_turn" { t.Fatalf("message=%q stop=%q", message.Text(), stop) }
	if usage.InputTokens != 12 || usage.OutputTokens != 2 { t.Fatalf("usage=%+v", usage) }
}

func TestGeminiProviderMapsFunctionCalls(t *testing.T) {
	raw := []byte("{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"id\":\"call-1\",\"name\":\"lookup\",\"args\":{\"query\":\"status\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":3}}")
	message, stop, _, err := parseGeminiResponse(raw)
	if err != nil { t.Fatal(err) }
	calls := message.ToolUses()
	if len(calls) != 1 || calls[0].Name != "lookup" || calls[0].ID != "call-1" { t.Fatalf("tool calls: %+v", calls) }
	if stop != "tool_use" { t.Fatalf("stop = %q, want tool_use", stop) }
	if !strings.Contains(string(calls[0].Input), "status") { t.Fatalf("function arguments: %s", calls[0].Input) }
}

func TestGeminiConfigDefaultsAndFullEndpoint(t *testing.T) {
	cfg := ConfigFrom("gemini", "", "https://generativelanguage.googleapis.com/v1beta/models/gemini-flash-latest:generateContent", "key", "")
	if cfg.Format != geminiFormat { t.Fatalf("format = %q", cfg.Format) }
	if cfg.Model != "gemini-flash-latest" { t.Fatalf("model = %q", cfg.Model) }
	if cfg.BaseURL != "https://generativelanguage.googleapis.com/v1beta" { t.Fatalf("base URL = %q", cfg.BaseURL) }
}


func TestParseGeminiPromptProhibitedContentExplainsPromptBlock(t *testing.T) {
	raw := []byte(`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"NEGLIGIBLE","blocked":false}]},"usageMetadata":{"promptTokenCount":57313,"candidatesTokenCount":0}}`)
	_, _, usage, err := parseGeminiResponse(raw)
	if err == nil || !strings.Contains(err.Error(), "prompt blocked (PROHIBITED_CONTENT)") || !strings.Contains(err.Error(), "system instruction") {
		t.Fatalf("expected actionable prompt-block diagnostic, got %v", err)
	}
	if usage.InputTokens != 57313 { t.Fatalf("blocked prompt usage lost: %+v", usage) }
}

func TestParseGeminiCandidateProhibitedContentExplainsResponseBlock(t *testing.T) {
	raw := []byte(`{"candidates":[{"content":{"parts":[]},"finishReason":"PROHIBITED_CONTENT","safetyRatings":[{"category":"HARM_CATEGORY_DANGEROUS_CONTENT","probability":"NEGLIGIBLE","blocked":false}]}]}`)
	_, _, _, err := parseGeminiResponse(raw)
	if err == nil || !strings.Contains(err.Error(), "response blocked (PROHIBITED_CONTENT)") {
		t.Fatalf("expected actionable response-block diagnostic, got %v", err)
	}
}


func TestGeminiProviderRejectsOverLimitBeforeGeneration(t *testing.T) {
	var generateCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1beta/models/gemini-flash-latest:countTokens":
			_, _ = w.Write([]byte(`{"totalTokens":8001}`))
		case "/v1beta/models/gemini-flash-latest:generateContent":
			generateCalls++
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"should not run"}]},"finishReason":"STOP"}]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	cfg := ConfigFrom("gemini", "gemini-flash-latest", server.URL+"/v1beta", "test-secret", "")
	provider, err := cfg.NewProvider()
	if err != nil { t.Fatal(err) }
	_, _, _, err = provider.Complete(context.Background(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("Say OK")}})
	if err == nil || !strings.Contains(err.Error(), "input token limit exceeded") {
		t.Fatalf("expected input token limit error, got %v", err)
	}
	if generateCalls != 0 { t.Fatalf("generateContent calls = %d, want 0 when input is over the cap", generateCalls) }
}
