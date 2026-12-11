package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var testTools = []ToolSpec{{Name: "list_volumes", Description: "List volumes",
	Schema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []string{"path"}}}}

func history() []Message {
	return []Message{
		UserText("how full is my disk?"),
		{Role: RoleAssistant, Parts: []Part{{Type: PartText, Text: "Checking."},
			{Type: PartToolCall, ToolCallID: "call_1", ToolName: "list_volumes", Args: json.RawMessage(`{"path":"/"}`)}}},
		{Role: RoleUser, Parts: []Part{{Type: PartToolResult, ToolCallID: "call_1", ToolName: "list_volumes", Text: `[{"mount":"/"}]`}}},
	}
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		var m map[string]any
		_ = json.Unmarshal([]byte(e), &m)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", m["type"], e)
	}
}

func TestAnthropicToolCallAndReplay(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		sse(w,
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":10,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"look."}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"list_volumes","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\": \"/\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
			`{"type":"message_stop"}`,
		)
	}))
	defer srv.Close()

	p := NewAnthropic("test-key", "claude-test", srv.URL)
	var streamed strings.Builder
	resp, err := p.Chat(context.Background(), Request{System: "sys", Messages: history(), Tools: testTools, MaxTokens: 100},
		func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if streamed.String() != "Let me look." {
		t.Errorf("streamed %q", streamed.String())
	}
	if resp.StopReason != StopToolUse {
		t.Errorf("stop = %s", resp.StopReason)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 1 || calls[0].ToolCallID != "toolu_9" || calls[0].ToolName != "list_volumes" {
		t.Fatalf("calls = %+v", calls)
	}
	var args map[string]string
	if err := json.Unmarshal(calls[0].Args, &args); err != nil || args["path"] != "/" {
		t.Errorf("args = %s (%v)", calls[0].Args, err)
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 7 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if len(resp.Message.Native) == 0 {
		t.Error("expected native replay data")
	}

	// The request carried system, tools and the translated history.
	msgs := body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("sent %d messages", len(msgs))
	}
	asst := msgs[1].(map[string]any)["content"].([]any)
	if asst[1].(map[string]any)["type"] != "tool_use" {
		t.Errorf("assistant content = %v", asst)
	}
	res := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if res["type"] != "tool_result" || res["tool_use_id"] != "call_1" {
		t.Errorf("tool result = %v", res)
	}
	if body["tools"] == nil || body["system"] == nil {
		t.Error("tools or system missing")
	}

	// Native replay is used for the provider's own messages.
	h := append(history(), resp.Message)
	got := p.toParams(h)
	if len(got) != 4 {
		t.Fatalf("replay gave %d messages", len(got))
	}
}

func TestAnthropicRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"refusal"},"usage":{"output_tokens":0}}`,
			`{"type":"message_stop"}`,
		)
	}))
	defer srv.Close()
	resp, err := NewAnthropic("k", "m", srv.URL).Chat(context.Background(), Request{Messages: []Message{UserText("hi")}, MaxTokens: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != StopRefusal {
		t.Errorf("stop = %s", resp.StopReason)
	}
}

func TestOpenAIToolCall(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		final := `{"id":"resp_1","object":"response","status":"completed","model":"m","output":[` +
			`{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"xyz"},` +
			`{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Checking.","annotations":[]}]},` +
			`{"type":"function_call","id":"fc_1","call_id":"call_7","name":"list_volumes","arguments":"{\"path\":\"/\"}","status":"completed"}` +
			`],"usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17}}`
		sse(w,
			`{"type":"response.output_text.delta","delta":"Checking.","item_id":"msg_1","output_index":1,"content_index":0,"sequence_number":1}`,
			`{"type":"response.completed","response":`+final+`,"sequence_number":2}`,
		)
	}))
	defer srv.Close()

	p := NewOpenAI("k", "gpt-test", srv.URL)
	var streamed strings.Builder
	resp, err := p.Chat(context.Background(), Request{System: "sys", Messages: history(), Tools: testTools, MaxTokens: 100},
		func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if streamed.String() != "Checking." || resp.Message.Text() != "Checking." {
		t.Errorf("text %q / %q", streamed.String(), resp.Message.Text())
	}
	if resp.StopReason != StopToolUse {
		t.Errorf("stop = %s", resp.StopReason)
	}
	calls := resp.Message.ToolCalls()
	if len(calls) != 1 || calls[0].ToolCallID != "call_7" {
		t.Fatalf("calls = %+v", calls)
	}
	if resp.Usage.InputTokens != 12 {
		t.Errorf("usage %+v", resp.Usage)
	}
	if body["store"] != false || body["instructions"] != "sys" {
		t.Errorf("store/instructions = %v / %v", body["store"], body["instructions"])
	}
	input := body["input"].([]any)
	// user message, assistant text, function_call, function_call_output
	if len(input) != 4 {
		t.Fatalf("input items = %d: %v", len(input), input)
	}
	out := input[3].(map[string]any)
	if out["type"] != "function_call_output" || out["call_id"] != "call_1" {
		t.Errorf("tool output item = %v", out)
	}

	// Replaying the provider's own turn uses its raw output items verbatim.
	items := p.toInput(append(history(), resp.Message))
	data, _ := json.Marshal(items)
	if !strings.Contains(string(data), `"encrypted_content":"xyz"`) {
		t.Errorf("reasoning item not replayed: %s", data)
	}
}

func TestOllamaToolCall(t *testing.T) {
	var body ollamaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":"On it."},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"list_volumes","arguments":{"path":"/"}}}]},"done":false}`)
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":20,"eval_count":4}`)
	}))
	defer srv.Close()

	p := NewOllama(srv.URL, "qwen-test")
	resp, err := p.Chat(context.Background(), Request{System: "sys", Messages: history(), Tools: testTools, MaxTokens: 50}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != StopToolUse || resp.Message.Text() != "On it." {
		t.Errorf("stop=%s text=%q", resp.StopReason, resp.Message.Text())
	}
	if c := resp.Message.ToolCalls(); len(c) != 1 || string(c[0].Args) != `{"path":"/"}` {
		t.Errorf("calls = %+v", c)
	}
	if resp.Usage.InputTokens != 20 || resp.Usage.OutputTokens != 4 {
		t.Errorf("usage = %+v", resp.Usage)
	}
	// system, user, assistant(with tool call), tool
	if len(body.Messages) != 4 || body.Messages[0].Role != "system" || body.Messages[3].Role != "tool" || body.Messages[3].ToolName != "list_volumes" {
		t.Errorf("messages = %+v", body.Messages)
	}
	if !body.Stream || len(body.Tools) != 1 {
		t.Errorf("stream=%v tools=%d", body.Stream, len(body.Tools))
	}
}

func TestOllamaError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"model 'nope' not found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := NewOllama(srv.URL, "nope").Chat(context.Background(), Request{Messages: []Message{UserText("hi")}}, nil)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %v", err)
	}
}

func TestSchemaParts(t *testing.T) {
	props, req := schemaParts(map[string]any{"properties": map[string]any{"a": 1}, "required": []any{"a"}})
	if props == nil || len(req) != 1 || req[0] != "a" {
		t.Errorf("got %v %v", props, req)
	}
	props, req = schemaParts(map[string]any{})
	if props == nil || req != nil {
		t.Errorf("empty: %v %v", props, req)
	}
}
