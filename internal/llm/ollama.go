package llm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Ollama talks to a local Ollama server's native /api/chat endpoint.
type Ollama struct {
	host  string
	model string
	http  *http.Client
	// NumCtx is the context window to request (num_ctx).
	NumCtx int
}

// DefaultOllamaHost is used when no base URL is configured.
const DefaultOllamaHost = "http://localhost:11434"

// NewOllama creates an Ollama provider. host defaults to $OLLAMA_HOST or localhost.
func NewOllama(host, model string) *Ollama {
	if host == "" {
		host = DefaultOllamaHost
	}
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	return &Ollama{host: strings.TrimRight(host, "/"), model: model, NumCtx: DefaultOllamaContext,
		http: &http.Client{Timeout: 30 * time.Minute}}
}

// DefaultOllamaContext is the context window requested from Ollama. Its own
// default is small and silently drops the oldest tokens (the system prompt
// and safety rules first) once tool schemas and results fill it.
const DefaultOllamaContext = 32768

// Name implements Provider.
func (o *Ollama) Name() string { return "ollama" }

// Model implements Provider.
func (o *Ollama) Model() string { return o.model }

type ollamaToolCall struct {
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type ollamaMessage struct {
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	ToolCalls []ollamaToolCall `json:"tool_calls,omitempty"`
	ToolName  string           `json:"tool_name,omitempty"`
}

type ollamaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type ollamaRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Tools    []ollamaTool    `json:"tools,omitempty"`
	Stream   bool            `json:"stream"`
	Options  map[string]any  `json:"options,omitempty"`
}

type ollamaChunk struct {
	Message         ollamaMessage `json:"message"`
	Done            bool          `json:"done"`
	DoneReason      string        `json:"done_reason"`
	PromptEvalCount int64         `json:"prompt_eval_count"`
	EvalCount       int64         `json:"eval_count"`
	Error           string        `json:"error"`
}

// Chat implements Provider.
func (o *Ollama) Chat(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	body := ollamaRequest{Model: o.model, Stream: true, Messages: o.toMessages(req)}
	body.Options = map[string]any{}
	if o.NumCtx > 0 {
		body.Options["num_ctx"] = o.NumCtx
	}
	if req.MaxTokens > 0 {
		body.Options["num_predict"] = req.MaxTokens
	}
	for _, t := range req.Tools {
		var ot ollamaTool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.Schema
		body.Tools = append(body.Tools, ot)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.host+"/api/chat", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("ollama: %w (is `ollama serve` running at %s?)", err, o.host)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		err := fmt.Errorf("ollama: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
		if resp.StatusCode == http.StatusNotFound {
			hint := "\nhint: run `ollama pull " + o.model + "`"
			if models, lerr := o.ListModels(ctx); lerr == nil && len(models) > 0 {
				hint += " or pick an installed model, e.g. `dscowboy config set providers.ollama.model " + models[0] + "` (installed: " + strings.Join(models, ", ") + ")"
			}
			err = fmt.Errorf("%w%s", err, hint)
		}
		return nil, err
	}

	out := Message{Role: RoleAssistant, Provider: "ollama"}
	var text strings.Builder
	var usage Usage
	stop := StopEnd
	calls := 0
	sawDone := false
	callPrefix := "call_" + randomHex(4) + "_" // unique across turns
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var ch ollamaChunk
		if err := json.Unmarshal(sc.Bytes(), &ch); err != nil {
			continue
		}
		if ch.Error != "" {
			return nil, fmt.Errorf("ollama: %s", ch.Error)
		}
		if ch.Message.Content != "" {
			text.WriteString(ch.Message.Content)
			if onText != nil {
				onText(ch.Message.Content)
			}
		}
		for _, tc := range ch.Message.ToolCalls {
			calls++
			out.Parts = append(out.Parts, Part{Type: PartToolCall, ToolCallID: callPrefix + strconv.Itoa(calls),
				ToolName: tc.Function.Name, Args: argsOrEmpty(tc.Function.Arguments)})
		}
		if ch.Done {
			sawDone = true
			usage = Usage{InputTokens: ch.PromptEvalCount, OutputTokens: ch.EvalCount}
			if ch.DoneReason == "length" {
				stop = StopMaxTokens
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("ollama: %w", err)
	}
	if !sawDone {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("ollama: the reply stream ended early (connection dropped?)")
	}
	if text.Len() > 0 {
		out.Parts = append([]Part{{Type: PartText, Text: text.String()}}, out.Parts...)
	}
	if calls > 0 {
		stop = StopToolUse
	}
	return &Response{Message: out, StopReason: stop, Usage: usage}, nil
}

func (o *Ollama) toMessages(req Request) []ollamaMessage {
	var out []ollamaMessage
	if req.System != "" {
		out = append(out, ollamaMessage{Role: "system", Content: req.System})
	}
	// Ollama identifies tool results by tool name, so map call IDs to names.
	names := map[string]string{}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			om := ollamaMessage{Role: "assistant"}
			for _, p := range m.Parts {
				switch p.Type {
				case PartText:
					om.Content += p.Text
				case PartToolCall:
					names[p.ToolCallID] = p.ToolName
					var tc ollamaToolCall
					tc.Function.Name = p.ToolName
					tc.Function.Arguments = argsOrEmpty(p.Args)
					om.ToolCalls = append(om.ToolCalls, tc)
				}
			}
			out = append(out, om)
		default:
			var text strings.Builder
			for _, p := range m.Parts {
				switch p.Type {
				case PartText:
					text.WriteString(p.Text)
				case PartToolResult:
					out = append(out, ollamaMessage{Role: "tool", Content: p.Text, ToolName: names[p.ToolCallID]})
				}
			}
			if text.Len() > 0 {
				out = append(out, ollamaMessage{Role: "user", Content: text.String()})
			}
		}
	}
	return out
}

// ListModels returns locally installed Ollama models.
func (o *Ollama) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.host+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tags); err != nil {
		return nil, err
	}
	var out []string
	for _, m := range tags.Models {
		out = append(out, m.Name)
	}
	return out, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
