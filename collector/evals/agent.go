package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What the agent is told beyond the server's own instructions. It is short on
// purpose and says nothing about any tool: the tool descriptions and the
// server instructions are the thing under test.
const rolePrompt = `You are helping an OpenShift cluster administrator with questions about their cluster's network. You have the tools of the OVN Recon MCP server. Use them to find the answer, then give it in a few sentences, with the names and addresses it rests on.`

const (
	// maxTurns stops an agent that loops. A turn is one model response.
	maxTurns = 16
	// maxResultChars is where a tool result is cut before the model sees it,
	// about the 25,000 tokens at which Claude Code cuts one. A cut result is
	// counted, because it means a tool's own output cap failed.
	maxResultChars = 100_000
	maxTokens      = 16000
	// caseTimeout is the wall-clock ceiling of one run of one task.
	caseTimeout = 6 * time.Minute
)

// Outcomes of a run. Only statusOK and statusMaxTurns carry a graded answer;
// the others never produced one and are reported apart from pass and fail.
const (
	statusOK        = "ok"
	statusMaxTurns  = "max_turns"
	statusTruncated = "truncated"
	statusRefusal   = "refusal"
	statusError     = "error"
)

type toolCall struct {
	Turn        int             `json:"turn"`
	Name        string          `json:"name"`
	Input       json.RawMessage `json:"input"`
	IsError     bool            `json:"isError,omitempty"`
	ResultChars int             `json:"resultChars"`
	Cut         bool            `json:"cut,omitempty"`
	Millis      int64           `json:"millis"`
	Result      string          `json:"result,omitempty"`
}

type usage struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cacheRead"`
	CacheCreation int64 `json:"cacheCreation"`
}

// Total is every token the run was billed for, at whatever rate.
func (u usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheCreation }

type turn struct {
	Text       string   `json:"text,omitempty"`
	ToolUses   []string `json:"toolUses,omitempty"`
	StopReason string   `json:"stopReason"`
	Usage      usage    `json:"usage"`
}

// run is everything recorded about one attempt at one task.
type run struct {
	Task        string     `json:"task"`
	Rep         int        `json:"rep"`
	Label       string     `json:"label"`
	Model       string     `json:"model"`
	ServedModel string     `json:"servedModel"`
	Effort      string     `json:"effort"`
	Status      string     `json:"status"`
	Error       string     `json:"error,omitempty"`
	Answerable  bool       `json:"answerable"`
	Grade       grade      `json:"grade"`
	Answer      string     `json:"answer"`
	Turns       int        `json:"turns"`
	ToolCalls   []toolCall `json:"toolCalls"`
	ToolErrors  int        `json:"toolErrors"`
	CutResults  int        `json:"cutResults"`
	Usage       usage      `json:"usage"`
	WallMillis  int64      `json:"wallMillis"`
	Transcript  []turn     `json:"transcript,omitempty"`
}

func (r run) toolNames() []string {
	names := make([]string, 0, len(r.ToolCalls))
	for _, call := range r.ToolCalls {
		names = append(names, call.Name)
	}
	return names
}

type agent struct {
	client       anthropic.Client
	session      *mcp.ClientSession
	model        string
	effort       string
	system       string
	tools        []anthropic.ToolUnionParam
	keepResults  bool
	instructions string
}

// newAgent lists the server's tools and turns each into a tool definition for
// the Messages API, unchanged: name, description and input schema are the
// server's.
func newAgent(ctx context.Context, client anthropic.Client, session *mcp.ClientSession, model, effort string) (*agent, error) {
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}
	a := &agent{client: client, session: session, model: model, effort: effort, keepResults: true}
	for _, tool := range listed.Tools {
		definition, err := toolDefinition(tool)
		if err != nil {
			return nil, err
		}
		a.tools = append(a.tools, anthropic.ToolUnionParam{OfTool: &definition})
	}
	if len(a.tools) == 0 {
		return nil, fmt.Errorf("the server offers no tools")
	}
	if initialized := session.InitializeResult(); initialized != nil {
		a.instructions = initialized.Instructions
	}
	a.system = rolePrompt
	if a.instructions != "" {
		// An MCP client shows the model the server's instructions; so does this.
		a.system += "\n\n# OVN Recon MCP server instructions\n\n" + a.instructions
	}
	return a, nil
}

func toolDefinition(tool *mcp.Tool) (anthropic.ToolParam, error) {
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		return anthropic.ToolParam{}, fmt.Errorf("tool %s: %w", tool.Name, err)
	}
	schema := map[string]any{}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return anthropic.ToolParam{}, fmt.Errorf("tool %s: input schema is not an object: %w", tool.Name, err)
	}
	input := anthropic.ToolInputSchemaParam{Properties: schema["properties"], ExtraFields: map[string]any{}}
	if required, ok := schema["required"].([]any); ok {
		for _, name := range required {
			if text, ok := name.(string); ok {
				input.Required = append(input.Required, text)
			}
		}
	}
	for key, value := range schema {
		if key != "properties" && key != "required" && key != "type" {
			input.ExtraFields[key] = value
		}
	}
	return anthropic.ToolParam{
		Name:        tool.Name,
		Description: anthropic.String(tool.Description),
		InputSchema: input,
	}, nil
}

// attempt runs the loop for one task: ask, run the tools the model calls,
// hand the results back, until it answers without calling one.
func (a *agent) attempt(ctx context.Context, t task, rep int, label string) (out run) {
	ctx, cancel := context.WithTimeout(ctx, caseTimeout)
	defer cancel()
	started := time.Now()
	out = run{Task: t.ID, Rep: rep, Label: label, Model: a.model, Effort: a.effort, Answerable: t.Answerable, Status: statusOK, ToolCalls: []toolCall{}}
	defer func() { out.WallMillis = time.Since(started).Milliseconds() }()

	messages := []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(t.Question))}
	adaptive := anthropic.ThinkingConfigAdaptiveParam{}
	for {
		if out.Turns == maxTurns {
			out.Status = statusMaxTurns
			break
		}
		response, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
			Model:        anthropic.Model(a.model),
			MaxTokens:    maxTokens,
			System:       []anthropic.TextBlockParam{{Text: a.system}},
			Messages:     messages,
			Tools:        a.tools,
			Thinking:     anthropic.ThinkingConfigParamUnion{OfAdaptive: &adaptive},
			OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffort(a.effort)},
			// Tools and system are the same for every request of a run of
			// the suite, and each turn extends the last: cache the prefix.
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		})
		if err != nil {
			out.Status, out.Error = statusError, "messages: "+err.Error()
			return out
		}
		out.Turns++
		out.ServedModel = string(response.Model)
		if !strings.HasPrefix(out.ServedModel, a.model) {
			out.Status, out.Error = statusError, fmt.Sprintf("asked for model %s, served by %s", a.model, out.ServedModel)
			return out
		}
		spent := usage{
			Input:         response.Usage.InputTokens,
			Output:        response.Usage.OutputTokens,
			CacheRead:     response.Usage.CacheReadInputTokens,
			CacheCreation: response.Usage.CacheCreationInputTokens,
		}
		out.Usage.Input += spent.Input
		out.Usage.Output += spent.Output
		out.Usage.CacheRead += spent.CacheRead
		out.Usage.CacheCreation += spent.CacheCreation

		messages = append(messages, response.ToParam())
		said := turn{StopReason: string(response.StopReason), Usage: spent}
		texts := []string{}
		results := []anthropic.ContentBlockParamUnion{}
		for _, block := range response.Content {
			switch variant := block.AsAny().(type) {
			case anthropic.TextBlock:
				texts = append(texts, variant.Text)
			case anthropic.ToolUseBlock:
				if response.StopReason != anthropic.StopReasonToolUse {
					// A call in a response that was cut short may be incomplete.
					continue
				}
				call, text := a.callTool(ctx, out.Turns, variant.Name, variant.JSON.Input.Raw())
				out.ToolCalls = append(out.ToolCalls, call)
				if call.IsError {
					out.ToolErrors++
				}
				if call.Cut {
					out.CutResults++
				}
				said.ToolUses = append(said.ToolUses, variant.Name+" "+variant.JSON.Input.Raw())
				results = append(results, anthropic.NewToolResultBlock(variant.ID, text, call.IsError))
			}
		}
		said.Text = strings.TrimSpace(strings.Join(texts, "\n"))
		out.Transcript = append(out.Transcript, said)

		switch response.StopReason {
		case anthropic.StopReasonToolUse:
			messages = append(messages, anthropic.NewUserMessage(results...))
			continue
		case anthropic.StopReasonMaxTokens:
			out.Status = statusTruncated
		case anthropic.StopReasonRefusal:
			out.Status = statusRefusal
		}
		out.Answer = said.Text
		break
	}
	if out.Status == statusOK || out.Status == statusMaxTurns {
		out.Grade = t.Check.grade(out.Answer)
	}
	return out
}

// callTool runs one tool call against the MCP server. A failure to reach the
// server is given to the model as an error result, as an MCP client would,
// and is visible in the record as a tool error.
func (a *agent) callTool(ctx context.Context, turnNumber int, name, rawInput string) (toolCall, string) {
	call := toolCall{Turn: turnNumber, Name: name, Input: json.RawMessage(rawInput)}
	arguments := map[string]any{}
	if strings.TrimSpace(rawInput) != "" {
		if err := json.Unmarshal([]byte(rawInput), &arguments); err != nil {
			call.IsError = true
			return call, "the tool input was not valid JSON: " + err.Error()
		}
	}
	started := time.Now()
	result, err := a.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	call.Millis = time.Since(started).Milliseconds()
	text := ""
	if err != nil {
		call.IsError = true
		text = "tool call failed: " + err.Error()
	} else {
		call.IsError = result.IsError
		text = toolResultText(result)
	}
	call.ResultChars = len(text)
	if len(text) > maxResultChars {
		call.Cut = true
		text = text[:maxResultChars] + fmt.Sprintf("\n[result cut: %d of %d characters shown]", maxResultChars, call.ResultChars)
	}
	if a.keepResults {
		call.Result = text
	}
	return call, text
}
