package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
)

const geminiFormat llm.Format = "gemini"

type geminiProvider struct {
	cfg Config
	client *http.Client
	limiter *geminiRateLimiter
}

type geminiRateLimiter struct {
	mu sync.Mutex
	nextSecond, nextMinute time.Time
	secondInterval, minuteInterval time.Duration
}

func newGeminiRateLimiter(rps, rpm float64) *geminiRateLimiter {
	l := &geminiRateLimiter{}
	if rps > 0 { l.secondInterval = time.Duration(float64(time.Second)/rps); if l.secondInterval < time.Nanosecond { l.secondInterval = time.Nanosecond } }
	if rpm > 0 { l.minuteInterval = time.Duration(float64(time.Minute)/rpm); if l.minuteInterval < time.Nanosecond { l.minuteInterval = time.Nanosecond } }
	if l.secondInterval == 0 && l.minuteInterval == 0 { return nil }
	return l
}

func (l *geminiRateLimiter) wait(ctx context.Context) error {
	if l == nil { return nil }
	l.mu.Lock()
	start := time.Now()
	if l.nextSecond.After(start) { start = l.nextSecond }
	if l.nextMinute.After(start) { start = l.nextMinute }
	if l.secondInterval > 0 { l.nextSecond = start.Add(l.secondInterval) }
	if l.minuteInterval > 0 { l.nextMinute = start.Add(l.minuteInterval) }
	l.mu.Unlock()
	if delay := time.Until(start); delay > 0 {
		timer := time.NewTimer(delay); defer timer.Stop()
		select { case <-ctx.Done(): return ctx.Err(); case <-timer.C: }
	}
	return nil
}

type geminiRequest struct {
	SystemInstruction *geminiContent `json:"systemInstruction,omitempty"`
	Contents []geminiContent `json:"contents"`
	Tools []geminiTool `json:"tools,omitempty"`
	GenerationConfig geminiGenerationConfig `json:"generationConfig,omitempty"`
}
type geminiContent struct { Role string `json:"role,omitempty"`; Parts []geminiPart `json:"parts"` }
type geminiPart struct {
	Text string `json:"text,omitempty"`
	Thought bool `json:"thought,omitempty"`
	ThoughtSignature string `json:"thoughtSignature,omitempty"`
	FunctionCall *geminiFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}
type geminiFunctionCall struct { ID string `json:"id,omitempty"`; Name string `json:"name"`; Args map[string]any `json:"args,omitempty"` }
type geminiFunctionResponse struct { ID string `json:"id,omitempty"`; Name string `json:"name"`; Response map[string]any `json:"response"` }
type geminiTool struct { FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations,omitempty"` }
type geminiFunctionDeclaration struct { Name string `json:"name"`; Description string `json:"description,omitempty"`; Parameters map[string]any `json:"parameters,omitempty"` }
type geminiGenerationConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	StopSequences []string `json:"stopSequences,omitempty"`
}

// Gemini input is capped before generateContent is called. countTokens is a
// free preflight API; the limit includes system instructions, history and tools.
const geminiMaxInputTokens = 32768
const geminiInputTokenSafetyMargin = 1024

type geminiCountRequest struct {
	GenerateContentRequest geminiCountInput `json:"generateContentRequest"`
}

type geminiCountInput struct {
	Model string `json:"model"`
	SystemInstruction *geminiContent `json:"systemInstruction,omitempty"`
	Contents []geminiContent `json:"contents"`
	Tools []geminiTool `json:"tools,omitempty"`
}

// fitGeminiInputToBudget preserves the full system instruction and newest turn,
// dropping stale transcript messages first. If a single oversized old message
// remains, it is shortened from the beginning. The task mandate stays in system.
func (p *geminiProvider) fitInputToBudget(ctx context.Context, request geminiRequest) (geminiRequest, int, error) {
	limit := geminiMaxInputTokens - geminiInputTokenSafetyMargin
	count, err := p.countInputTokens(ctx, request)
	if err != nil { return request, 0, err }
	if count <= limit { return request, count, nil }
	original := count
	for len(request.Contents) > 1 && count > limit {
		request.Contents = append([]geminiContent(nil), request.Contents[1:]...)
		count, err = p.countInputTokens(ctx, request)
		if err != nil { return request, 0, err }
	}
	// A first-turn global overview or a single pasted transcript can itself be
	// oversized. Keep the newest tail, which contains the latest instruction.
	for count > limit && len(request.Contents) == 1 {
		content := &request.Contents[0]
		changed := false
		for i := range content.Parts {
			part := &content.Parts[i]
			if part.Text == "" { continue }
			runes := []rune(part.Text)
			if len(runes) <= 256 { continue }
			part.Text = string(runes[len(runes)/2:])
			changed = true
			break
		}
		if !changed { break }
		count, err = p.countInputTokens(ctx, request)
		if err != nil { return request, 0, err }
	}
	// Tool names and parameter structure are preserved, but verbose prose in
	// tool descriptions/schema descriptions is compacted as a Gemini-only
	// transport optimization. This keeps every registered tool available while
	// reducing declaration overhead counted against Gemini's input budget.
	if count > limit && len(request.Tools) > 0 {
		request.Tools = compactGeminiToolDescriptions(request.Tools)
		count, err = p.countInputTokens(ctx, request)
		if err != nil { return request, 0, err }
	}
	if count > limit {
		return request, count, fmt.Errorf(
			"gemini: system prompt plus tool definitions and newest request still exceed the safe input budget: %d tokens remain after history and tool-description compaction; cutoff is %d. Worker role rules and operation constraints were retained",
			count, limit,
		)
	}
	return request, original, nil
}

// compactGeminiToolDescriptions keeps every function name and JSON parameter
// shape intact while removing verbose prose that otherwise consumes Gemini's
// shared prompt/tool input budget. It operates on the request copy, not the
// provider's registered tools or any other LLM provider.
func compactGeminiToolDescriptions(tools []geminiTool) []geminiTool {
	out := make([]geminiTool, len(tools))
	for i, tool := range tools {
		out[i] = tool
		out[i].FunctionDeclarations = make([]geminiFunctionDeclaration, len(tool.FunctionDeclarations))
		for j, declaration := range tool.FunctionDeclarations {
			d := declaration
			if len([]rune(d.Description)) > 160 {
				runes := []rune(d.Description)
				d.Description = string(runes[:157]) + "..."
			}
			d.Parameters = compactGeminiSchemaDescriptions(d.Parameters)
			out[i].FunctionDeclarations[j] = d
		}
	}
	return out
}

func compactGeminiSchemaDescriptions(schema map[string]any) map[string]any {
	if len(schema) == 0 { return schema }
	out := make(map[string]any, len(schema))
	for key, value := range schema {
		if key == "description" {
			if description, ok := value.(string); ok {
				runes := []rune(description)
				if len(runes) > 96 { value = string(runes[:93]) + "..." }
			}
			out[key] = value
			continue
		}
		switch item := value.(type) {
		case map[string]any:
			out[key] = compactGeminiSchemaDescriptions(item)
		case []any:
			items := make([]any, len(item))
			for i, child := range item {
				if nested, ok := child.(map[string]any); ok {
					items[i] = compactGeminiSchemaDescriptions(nested)
				} else { items[i] = child }
			}
			out[key] = items
		default:
			out[key] = value
		}
	}
	return out
}

func (p *geminiProvider) countInputTokens(ctx context.Context, request geminiRequest) (int, error) {
	model := strings.TrimPrefix(strings.TrimSpace(p.cfg.Model), "models/")
	body, err := json.Marshal(geminiCountRequest{GenerateContentRequest: geminiCountInput{
		Model: "models/" + model,
		SystemInstruction: request.SystemInstruction,
		Contents: request.Contents,
		Tools: request.Tools,
	}})
	if err != nil { return 0, fmt.Errorf("gemini: encode countTokens request: %w", err) }
	endpoint := strings.TrimSuffix(p.endpoint(), ":generateContent") + ":countTokens"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil { return 0, fmt.Errorf("gemini: build countTokens request: %w", err) }
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("X-Goog-Api-Key", p.cfg.APIKey)
	resp, err := p.client.Do(httpReq)
	if err != nil { return 0, fmt.Errorf("gemini: countTokens preflight failed; generation was not sent: %w", err) }
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil { return 0, fmt.Errorf("gemini: read countTokens response: %w", err) }
	var result struct {
		TotalTokens int `json:"totalTokens"`
		Error struct {
			Message string `json:"message"`
			Status string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &result); err != nil { return 0, fmt.Errorf("gemini: decode countTokens response: %w", err) }
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(result.Error.Message)
		if message == "" { message = strings.TrimSpace(string(raw)) }
		if len(message) > 1000 { message = message[:1000] + "…" }
		return 0, fmt.Errorf("gemini: countTokens preflight failed (HTTP %d %s): %s; generation was not sent", resp.StatusCode, result.Error.Status, message)
	}
	if result.TotalTokens < 0 { return 0, fmt.Errorf("gemini: countTokens returned an invalid token count") }
	return result.TotalTokens, nil
}


func (p *geminiProvider) endpoint() string {
	return strings.TrimRight(p.cfg.BaseURL, "/") + "/models/" + url.PathEscape(p.cfg.Model) + ":generateContent"
}

func (p *geminiProvider) buildRequest(req llm.CompletionRequest) geminiRequest {
	out := geminiRequest{
		Contents: make([]geminiContent, 0, len(req.Messages)),
		GenerationConfig: geminiGenerationConfig{MaxOutputTokens:req.MaxTokens, Temperature:req.Temperature, StopSequences:req.Stop},
	}
	var system []string
	for _, s := range req.System { if s = strings.TrimSpace(s); s != "" { system = append(system, s) } }
	if len(system)>0 { out.SystemInstruction = &geminiContent{Parts:[]geminiPart{{Text:strings.Join(system,"\n\n")}}} }

	toolNames := map[string]string{}
	for _, m := range req.Messages { if m.Role == llm.RoleAssistant { for _, b := range m.Content {
		if b.Type == llm.BlockToolUse && b.ID != "" { toolNames[b.ID] = b.Name }
	} } }
	for _, m := range req.Messages {
		role := "user"; if m.Role == llm.RoleAssistant { role = "model" }
		content := geminiContent{Role:role}
		for _, b := range m.Content {
			switch b.Type {
			case llm.BlockText:
				if b.Text != "" { content.Parts = append(content.Parts, geminiPart{Text:b.Text, ThoughtSignature:b.Signature}) }
			case llm.BlockThinking:
				if b.Thinking != "" { content.Parts = append(content.Parts, geminiPart{Text:b.Thinking, Thought:true, ThoughtSignature:b.Signature}) }
			case llm.BlockToolUse:
				args := map[string]any{}
				if len(b.Input)>0 { _ = json.Unmarshal(b.Input,&args) }; if args == nil { args = map[string]any{} }
				content.Parts = append(content.Parts,geminiPart{FunctionCall:&geminiFunctionCall{ID:b.ID,Name:b.Name,Args:args},ThoughtSignature:b.Signature})
			case llm.BlockToolResult:
				name := toolNames[b.ToolUseID]; if name=="" { name="unknown_function" }
				response := map[string]any{"content":geminiFlattenBlocks(b.Content)}
				if b.IsError { response["is_error"]=true }
				content.Parts = append(content.Parts,geminiPart{FunctionResponse:&geminiFunctionResponse{ID:b.ToolUseID,Name:name,Response:response}})
			}
		}
		if len(content.Parts)>0 { out.Contents = append(out.Contents,content) }
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools,geminiTool{FunctionDeclarations:[]geminiFunctionDeclaration{{
			Name:t.Name,Description:t.Description,Parameters:sanitizeGeminiSchema(t.InputSchema),
		}}})
	}
	return out
}

func geminiFlattenBlocks(blocks []llm.ContentBlock) string {
	var b strings.Builder
	for _, block := range blocks {
		switch block.Type {
		case llm.BlockText: b.WriteString(block.Text)
		case llm.BlockThinking: b.WriteString(block.Thinking)
		case llm.BlockToolUse: b.Write(block.Input)
		}
	}
	return b.String()
}

func sanitizeGeminiSchema(schema map[string]any) map[string]any {
	if len(schema)==0 { return nil }
	allowed:=map[string]bool{"type":true,"format":true,"description":true,"nullable":true,"enum":true,"items":true,"properties":true,"required":true,"minItems":true,"maxItems":true,"minLength":true,"maxLength":true,"pattern":true,"minimum":true,"maximum":true,"default":true,"propertyOrdering":true,"anyOf":true}
	out:=map[string]any{}
	for k,v:=range schema {
		if !allowed[k] { continue }
		switch x:=v.(type) {
		case map[string]any:
			if k=="properties" {
				props:=map[string]any{}
				for name,item:=range x { if nested,ok:=item.(map[string]any); ok { props[name]=sanitizeGeminiSchema(nested) } }
				out[k]=props
			} else { out[k]=sanitizeGeminiSchema(x) }
		case []any:
			items:=make([]any,0,len(x))
			for _,item:=range x { if nested,ok:=item.(map[string]any); ok { items=append(items,sanitizeGeminiSchema(nested)) } else { items=append(items,item) } }
			out[k]=items
		default: out[k]=v
		}
	}
	return out
}

func (p *geminiProvider) generate(ctx context.Context, req llm.CompletionRequest) (llm.Message,string,llm.Usage,error) {
	if strings.TrimSpace(p.cfg.APIKey)=="" { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: API Key is required") }
	if err:=p.limiter.wait(ctx); err!=nil { return llm.Message{},"",llm.Usage{},err }
	generationRequest := p.buildRequest(req)
	generationRequest, inputTokens, err := p.fitInputToBudget(ctx, generationRequest)
	if err != nil {
		return llm.Message{}, "", llm.Usage{}, err
	}
	_ = inputTokens // retained for diagnostics and future usage reporting
	payload,err:=json.Marshal(generationRequest); if err!=nil { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: encode request: %w",err) }
	httpReq,err:=http.NewRequestWithContext(ctx,http.MethodPost,p.endpoint(),bytes.NewReader(payload))
	if err!=nil { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: build request: %w",err) }
	httpReq.Header.Set("Content-Type","application/json")
	httpReq.Header.Set("Accept","application/json")
	httpReq.Header.Set("X-Goog-Api-Key",p.cfg.APIKey)
	resp,err:=p.client.Do(httpReq); if err!=nil { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: request failed: %w",err) }
	defer resp.Body.Close()
	raw,err:=io.ReadAll(io.LimitReader(resp.Body,16<<20)); if err!=nil { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: read response: %w",err) }
	if resp.StatusCode<200 || resp.StatusCode>=300 {
		var apiErr struct { Error struct { Message string `json:"message"`; Status string `json:"status"` } `json:"error"` }
		_ = json.Unmarshal(raw,&apiErr)
		message:=strings.TrimSpace(apiErr.Error.Message); if message=="" { message=strings.TrimSpace(string(raw)) }
		if len(message)>1500 { message=message[:1500]+"…" }
		return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: HTTP %d %s: %s",resp.StatusCode,apiErr.Error.Status,message)
	}
	return parseGeminiResponse(raw)
}

func parseGeminiResponse(raw []byte) (llm.Message,string,llm.Usage,error) {
	var data struct {
		Candidates []struct {
			Content struct { Parts []struct {
				Text string `json:"text"`
				Thought bool `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall *struct { ID string `json:"id"`; Name string `json:"name"`; Args map[string]any `json:"args"` } `json:"functionCall"`
			} `json:"parts"` } `json:"content"`
			FinishReason string `json:"finishReason"`
			SafetyRatings []struct { Category string `json:"category"`; Probability string `json:"probability"`; Blocked bool `json:"blocked"` } `json:"safetyRatings"`
		} `json:"candidates"`
		UsageMetadata struct { PromptTokenCount int `json:"promptTokenCount"`; CandidatesTokenCount int `json:"candidatesTokenCount"`; CachedContentTokenCount int `json:"cachedContentTokenCount"` } `json:"usageMetadata"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
			BlockReasonMessage string `json:"blockReasonMessage"`
			SafetyRatings []struct { Category string `json:"category"`; Probability string `json:"probability"`; Blocked bool `json:"blocked"` } `json:"safetyRatings"`
		} `json:"promptFeedback"`
	}
	if err:=json.Unmarshal(raw,&data); err!=nil { return llm.Message{},"",llm.Usage{},fmt.Errorf("gemini: decode response: %w",err) }
	// Google can include usageMetadata even when promptFeedback blocks the
	// request. Preserve those billable token counts for the always-on ledger.
	usage:=llm.Usage{InputTokens:data.UsageMetadata.PromptTokenCount,OutputTokens:data.UsageMetadata.CandidatesTokenCount,CacheReadTokens:data.UsageMetadata.CachedContentTokenCount}
	if len(data.Candidates)==0 {
		reason:=strings.TrimSpace(data.PromptFeedback.BlockReason); if reason=="" { reason="no candidate returned" }
		detail:=strings.TrimSpace(data.PromptFeedback.BlockReasonMessage)
		var ratings []string
		for _, rating := range data.PromptFeedback.SafetyRatings {
			if rating.Blocked || rating.Probability!="" {
				ratings=append(ratings,fmt.Sprintf("%s=%s (blocked=%t)",rating.Category,rating.Probability,rating.Blocked))
			}
		}
		if detail=="" && len(ratings)>0 { detail="prompt safety ratings: "+strings.Join(ratings,", ") }
		if detail!="" { return llm.Message{},"",usage,fmt.Errorf("gemini: prompt blocked (%s): %s; inspect the system instruction and conversation content",reason,detail) }
		return llm.Message{},"",usage,fmt.Errorf("gemini: prompt blocked (%s); inspect the system instruction and conversation content",reason)
	}
	if reason:=strings.TrimSpace(data.Candidates[0].FinishReason); reason=="PROHIBITED_CONTENT" || reason=="SPII" || reason=="SAFETY" {
		var ratings []string
		for _, rating := range data.Candidates[0].SafetyRatings {
			if rating.Blocked || rating.Probability!="" { ratings=append(ratings,fmt.Sprintf("%s=%s (blocked=%t)",rating.Category,rating.Probability,rating.Blocked)) }
		}
		detail:="response blocked"
		if len(ratings)>0 { detail += ": "+strings.Join(ratings,", ") }
		return llm.Message{},"",usage,fmt.Errorf("gemini: %s (%s)",detail,reason)
	}
	var blocks []llm.ContentBlock
	callIndex:=0
	for _,part:=range data.Candidates[0].Content.Parts {
		if part.Text!="" { if part.Thought { blocks=append(blocks,llm.ContentBlock{Type:llm.BlockThinking,Thinking:part.Text,Signature:part.ThoughtSignature}) } else { blocks=append(blocks,llm.ContentBlock{Type:llm.BlockText,Text:part.Text,Signature:part.ThoughtSignature}) } }
		if part.FunctionCall!=nil {
			callIndex++; id:=part.FunctionCall.ID; if id=="" { id=fmt.Sprintf("gemini-call-%d",callIndex) }
			callArgs:=part.FunctionCall.Args; if callArgs==nil { callArgs=map[string]any{} }; args,err:=json.Marshal(callArgs); if err!=nil || len(args)==0 { args=[]byte("{}") }
			blocks=append(blocks,llm.ContentBlock{Type:llm.BlockToolUse,ID:id,Name:part.FunctionCall.Name,Input:args,Signature:part.ThoughtSignature})
		}
	}
	stop:=strings.ToLower(data.Candidates[0].FinishReason)
	if stop=="" || stop=="stop" { stop="end_turn" }
	for _,b:=range blocks { if b.Type==llm.BlockToolUse { stop="tool_use"; break } }
	return llm.Message{Role:llm.RoleAssistant,Content:blocks},stop,usage,nil
}

func (p *geminiProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message,string,llm.Usage,error) {
	return p.generate(ctx,req)
}

// Google native generateContent is a single-response call. This adapter converts
// its completed result into ARTEX's normalized events; the UI disables the SSE
// option for Gemini so the setting never implies token-by-token streaming.
func (p *geminiProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent,error] {
	return func(yield func(llm.StreamEvent,error) bool) {
		message,stop,usage,err:=p.generate(ctx,req)
		if err!=nil {
			// Emit usage before the error when Google reports prompt-token
			// metadata for a blocked request; Recorder folds it into llm_usage.
			if usage.InputTokens+usage.OutputTokens+usage.CacheReadTokens+usage.CacheWriteTokens > 0 {
				yield(llm.StreamEvent{Type:llm.SEMessageStart,Usage:usage},nil)
			}
			yield(llm.StreamEvent{},err)
			return
		}
		if !yield(llm.StreamEvent{Type:llm.SEMessageStart,Usage:llm.Usage{InputTokens:usage.InputTokens,CacheReadTokens:usage.CacheReadTokens,CacheWriteTokens:usage.CacheWriteTokens}},nil) { return }
		for _,b:=range message.Content {
			switch b.Type {
			case llm.BlockText:
				if b.Text!="" && !yield(llm.StreamEvent{Type:llm.SETextDelta,Text:b.Text},nil) { return }
			case llm.BlockThinking:
				if b.Thinking!="" && !yield(llm.StreamEvent{Type:llm.SEThinkingDelta,Text:b.Thinking},nil) { return }
			case llm.BlockToolUse:
				if !yield(llm.StreamEvent{Type:llm.SEToolUseStart,ToolID:b.ID,ToolName:b.Name},nil) { return }
				if len(b.Input)>0 && !yield(llm.StreamEvent{Type:llm.SEToolInputJSON,Text:string(b.Input)},nil) { return }
			}
		}
		if !yield(llm.StreamEvent{Type:llm.SEMessageDelta,StopReason:stop,Usage:llm.Usage{OutputTokens:usage.OutputTokens}},nil) { return }
		yield(llm.StreamEvent{Type:llm.SEMessageStop},nil)
	}
}
