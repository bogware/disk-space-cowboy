package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/bedrock"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic talks to Claude through the Messages API, either directly or via
// Claude in Amazon Bedrock (the bedrock-mantle endpoint).
type Anthropic struct {
	name   string
	model  string
	client messagesClient
}

// messagesClient is the subset of the SDK both clients share.
type messagesClient interface {
	NewStreaming(ctx context.Context, params anthropic.MessageNewParams) streamIter
}

type streamIter interface {
	Next() bool
	Current() anthropic.MessageStreamEventUnion
	Err() error
	Close() error
}

type directClient struct{ c anthropic.Client }

func (d directClient) NewStreaming(ctx context.Context, p anthropic.MessageNewParams) streamIter {
	return d.c.Messages.NewStreaming(ctx, p)
}

type mantleClient struct{ c *bedrock.MantleClient }

func (m mantleClient) NewStreaming(ctx context.Context, p anthropic.MessageNewParams) streamIter {
	return m.c.Messages.NewStreaming(ctx, p)
}

// NewAnthropic creates a direct Claude API provider. An empty apiKey lets the
// SDK resolve credentials itself (ANTHROPIC_API_KEY, `ant auth login` profile).
func NewAnthropic(apiKey, model, baseURL string) *Anthropic {
	var opts []option.RequestOption
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return &Anthropic{name: "anthropic", model: model, client: directClient{anthropic.NewClient(opts...)}}
}

// NewBedrock creates a Claude in Amazon Bedrock provider using the AWS
// credential chain (or AWS_BEARER_TOKEN_BEDROCK).
func NewBedrock(ctx context.Context, region, profile, model, baseURL string) (*Anthropic, error) {
	c, err := bedrock.NewMantleClient(ctx, bedrock.MantleClientConfig{AWSRegion: region, AWSProfile: profile, BaseURL: baseURL})
	if err != nil {
		return nil, fmt.Errorf("bedrock: %w", err)
	}
	return &Anthropic{name: "bedrock", model: model, client: mantleClient{c}}, nil
}

// Name implements Provider.
func (a *Anthropic) Name() string { return a.name }

// Model implements Provider.
func (a *Anthropic) Model() string { return a.model }

// Chat implements Provider.
func (a *Anthropic) Chat(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	params := anthropic.MessageNewParams{
		Model:     a.model,
		MaxTokens: int64(req.MaxTokens),
		Messages:  a.toParams(req.Messages),
	}
	if a.name == "anthropic" {
		// Automatic caching of the conversation prefix, so each turn doesn't
		// re-bill the whole history. (Bedrock gets the system breakpoint only.)
		params.CacheControl = anthropic.NewCacheControlEphemeralParam()
	}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{
			Text:         req.System,
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}}
	}
	for _, t := range req.Tools {
		props, required := schemaParts(t.Schema)
		tp := anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: props, Required: required},
		}
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &tp})
	}

	stream := a.client.NewStreaming(ctx, params)
	defer stream.Close()
	msg := anthropic.Message{}
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			return nil, wrapErr(a.name, err)
		}
		if d, ok := ev.AsAny().(anthropic.ContentBlockDeltaEvent); ok && onText != nil {
			if t, ok := d.Delta.AsAny().(anthropic.TextDelta); ok {
				onText(t.Text)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return nil, a.explainErr(err)
	}

	out := Message{Role: RoleAssistant, Provider: a.name}
	if native, err := json.Marshal(msg.ToParam()); err == nil {
		out.Native = native
	}
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			out.Parts = append(out.Parts, Part{Type: PartText, Text: b.Text})
		case anthropic.ToolUseBlock:
			out.Parts = append(out.Parts, Part{Type: PartToolCall, ToolCallID: b.ID, ToolName: b.Name,
				Args: json.RawMessage(b.JSON.Input.Raw())})
		}
	}
	stop := StopOther
	switch msg.StopReason {
	case anthropic.StopReasonEndTurn, anthropic.StopReasonStopSequence:
		stop = StopEnd
	case anthropic.StopReasonToolUse:
		stop = StopToolUse
	case anthropic.StopReasonMaxTokens:
		stop = StopMaxTokens
	case anthropic.StopReasonRefusal:
		stop = StopRefusal
	}
	return &Response{Message: out, StopReason: stop,
		Usage: Usage{InputTokens: msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens,
			OutputTokens: msg.Usage.OutputTokens}}, nil
}

// explainErr adds a setup hint to authentication failures. SDK errors already
// start with "anthropic:", so they are not prefixed again.
func (a *Anthropic) explainErr(err error) error {
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) && (apiErr.StatusCode == 401 || apiErr.StatusCode == 403) {
		if a.name == "bedrock" {
			return fmt.Errorf("%w\nhint: check your AWS credentials, region and Bedrock model access", err)
		}
		return fmt.Errorf("%w\nhint: set ANTHROPIC_API_KEY, run `dscowboy auth set anthropic`, or sign in with `ant auth login`", err)
	}
	if a.name == "bedrock" {
		return wrapErr(a.name, err)
	}
	return err
}

func (a *Anthropic) toParams(msgs []Message) []anthropic.MessageParam {
	var out []anthropic.MessageParam
	for _, m := range msgs {
		if m.Role == RoleAssistant && m.Provider == a.name && len(m.Native) > 0 {
			var p anthropic.MessageParam
			if json.Unmarshal(m.Native, &p) == nil {
				out = append(out, p)
				continue
			}
		}
		var blocks []anthropic.ContentBlockParamUnion
		for _, p := range m.Parts {
			switch p.Type {
			case PartText:
				if p.Text != "" {
					blocks = append(blocks, anthropic.NewTextBlock(p.Text))
				}
			case PartToolCall:
				blocks = append(blocks, anthropic.NewToolUseBlock(p.ToolCallID, argsOrEmpty(p.Args), p.ToolName))
			case PartToolResult:
				blocks = append(blocks, anthropic.NewToolResultBlock(p.ToolCallID, p.Text, p.IsError))
			}
		}
		if len(blocks) == 0 {
			continue
		}
		if m.Role == RoleAssistant {
			out = append(out, anthropic.NewAssistantMessage(blocks...))
		} else {
			out = append(out, anthropic.NewUserMessage(blocks...))
		}
	}
	return out
}
