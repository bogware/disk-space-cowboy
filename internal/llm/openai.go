package llm

import (
	"context"
	"encoding/json"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
)

// OpenAI talks to OpenAI models through the Responses API. Nothing is stored
// server-side (store=false); reasoning items are replayed encrypted.
type OpenAI struct {
	model  string
	client openai.Client
}

// NewOpenAI creates an OpenAI provider.
func NewOpenAI(apiKey, model, baseURL string) *OpenAI {
	var opts []option.RequestOption
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return &OpenAI{model: model, client: openai.NewClient(opts...)}
}

// Name implements Provider.
func (o *OpenAI) Name() string { return "openai" }

// Model implements Provider.
func (o *OpenAI) Model() string { return o.model }

// Chat implements Provider.
func (o *OpenAI) Chat(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	params := responses.ResponseNewParams{
		Model:           o.model,
		Input:           responses.ResponseNewParamsInputUnion{OfInputItemList: o.toInput(req.Messages)},
		Store:           openai.Bool(false),
		Include:         []responses.ResponseIncludable{responses.ResponseIncludableReasoningEncryptedContent},
		MaxOutputTokens: openai.Int(int64(req.MaxTokens)),
	}
	if req.System != "" {
		params.Instructions = openai.String(req.System)
	}
	for _, t := range req.Tools {
		params.Tools = append(params.Tools, responses.ToolParamOfFunction(t.Name, t.Schema, false))
		if fn := params.Tools[len(params.Tools)-1].OfFunction; fn != nil {
			fn.Description = openai.String(t.Description)
		}
	}

	stream := o.client.Responses.NewStreaming(ctx, params)
	defer stream.Close()
	var final *responses.Response
	var streamErr string
	for stream.Next() {
		ev := stream.Current()
		switch ev.Type {
		case "response.output_text.delta":
			if onText != nil {
				onText(ev.Delta)
			}
		case "response.completed", "response.incomplete", "response.failed":
			r := ev.Response
			final = &r
		case "error":
			streamErr = ev.Message
		}
	}
	if err := stream.Err(); err != nil {
		return nil, wrapErr("openai", err)
	}
	if final == nil {
		if streamErr == "" {
			streamErr = "stream ended without a response"
		}
		return nil, wrapErr("openai", errString(streamErr))
	}
	if final.Status == "failed" {
		msg := final.Error.Message
		if msg == "" {
			msg = "the response failed without an error message"
		}
		return nil, wrapErr("openai", errString(msg))
	}

	out := Message{Role: RoleAssistant, Provider: "openai"}
	var raws []json.RawMessage
	stop := StopEnd
	for _, item := range final.Output {
		raws = append(raws, json.RawMessage(item.RawJSON()))
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				switch c.Type {
				case "output_text":
					out.Parts = append(out.Parts, Part{Type: PartText, Text: c.Text})
				case "refusal":
					out.Parts = append(out.Parts, Part{Type: PartText, Text: c.Refusal})
					stop = StopRefusal
				}
			}
		case "function_call":
			out.Parts = append(out.Parts, Part{Type: PartToolCall, ToolCallID: item.CallID, ToolName: item.Name,
				Args: json.RawMessage(item.Arguments.OfString)})
			stop = StopToolUse
		}
	}
	if native, err := json.Marshal(raws); err == nil {
		out.Native = native
	}
	if final.Status == "incomplete" && stop != StopToolUse {
		switch final.IncompleteDetails.Reason {
		case "content_filter":
			stop = StopRefusal
		default:
			stop = StopMaxTokens
		}
	}
	return &Response{Message: out, StopReason: stop,
		Usage: Usage{InputTokens: final.Usage.InputTokens, OutputTokens: final.Usage.OutputTokens}}, nil
}

func (o *OpenAI) toInput(msgs []Message) responses.ResponseInputParam {
	var items responses.ResponseInputParam
	for _, m := range msgs {
		if m.Role == RoleAssistant && m.Provider == "openai" && len(m.Native) > 0 {
			var raws []json.RawMessage
			if json.Unmarshal(m.Native, &raws) == nil {
				for _, r := range raws {
					items = append(items, param.Override[responses.ResponseInputItemUnionParam](r))
				}
				continue
			}
		}
		for _, p := range m.Parts {
			switch p.Type {
			case PartText:
				if p.Text == "" {
					continue
				}
				role := responses.EasyInputMessageRoleUser
				if m.Role == RoleAssistant {
					role = responses.EasyInputMessageRoleAssistant
				}
				items = append(items, responses.ResponseInputItemParamOfMessage(p.Text, role))
			case PartToolCall:
				items = append(items, responses.ResponseInputItemParamOfFunctionCall(string(argsOrEmpty(p.Args)), p.ToolCallID, p.ToolName))
			case PartToolResult:
				it := responses.ResponseInputItemParamOfFunctionCallOutput(p.Text)
				it.OfFunctionCallOutput.CallID = openai.String(p.ToolCallID)
				items = append(items, it)
			}
		}
	}
	return items
}

type errString string

func (e errString) Error() string { return string(e) }
