package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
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
	Task  string `json:"task"`
	Rep   int    `json:"rep"`
	Label string `json:"label"`
	// Remote is true for a run against a server that was already up, and
	// ToolPrefix is the prefix its gateway put on the server's tool names.
	// The endpoint itself is never recorded.
	Remote     bool   `json:"remote,omitempty"`
	ToolPrefix string `json:"toolPrefix,omitempty"`
	// ToolLists is how many tools the model was offered each time the list
	// was read: once, and again whenever the server changed it.
	ToolLists   []int      `json:"toolLists,omitempty"`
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
	source       toolSource
	model        string
	effort       string
	system       string
	tools        []anthropic.ToolUnionParam
	keepResults  bool
	instructions string
	remote       bool
	toolPrefix   string
	resourceTool bool
}

// agentOptions are what differs between a run on the fixture collector and
// one against a server that is already up.
type agentOptions struct {
	// source hands each attempt its session. Nil means every attempt shares
	// the session given to newAgent.
	source       toolSource
	remote       bool
	toolPrefix   string
	resourceTool bool
}

// newAgent lists the server's tools and turns each into a tool definition for
// the Messages API, unchanged: name, description and input schema are the
// server's.
func newAgent(ctx context.Context, client anthropic.Client, session *mcp.ClientSession, model, effort string, options agentOptions) (*agent, error) {
	a := &agent{client: client, model: model, effort: effort, keepResults: true,
		source: options.source, remote: options.remote, toolPrefix: options.toolPrefix, resourceTool: options.resourceTool}
	tools, err := listTools(ctx, session, a.resourceTool)
	if err != nil {
		return nil, err
	}
	a.tools = tools
	if len(a.tools) == 0 || (a.resourceTool && len(a.tools) == 1) {
		return nil, fmt.Errorf("the server offers no tools")
	}
	if a.source == nil {
		shared := &toolbox{session: session, tools: a.tools, changed: &atomic.Bool{}, close: func() {}}
		a.source = func(context.Context) (*toolbox, error) { return shared, nil }
	}
	if initialized := session.InitializeResult(); initialized != nil {
		a.instructions = initialized.Instructions
	}
	a.system = rolePrompt
	if a.instructions != "" {
		// An MCP client shows the model the server's instructions; so does
		// this. Through a gateway they are the gateway's, not OVN Recon's.
		heading := "# OVN Recon MCP server instructions"
		if a.remote {
			heading = "# MCP server instructions"
		}
		a.system += "\n\n" + heading + "\n\n" + a.instructions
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
	out = run{Task: t.ID, Rep: rep, Label: label, Model: a.model, Effort: a.effort, Answerable: t.Answerable, Status: statusOK, ToolCalls: []toolCall{},
		Remote: a.remote, ToolPrefix: a.toolPrefix}
	defer func() { out.WallMillis = time.Since(started).Milliseconds() }()

	box, err := a.source(ctx)
	if err != nil {
		out.Status, out.Error = statusError, err.Error()
		return out
	}
	defer box.close()
	tools := box.tools
	out.ToolLists = []int{len(tools)}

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
			Tools:        tools,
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
				call, text := a.callTool(ctx, box.session, out.Turns, variant.Name, variant.JSON.Input.Raw())
				if a.toolPrefix != "" && variant.Name != resourceToolName && !strings.HasPrefix(variant.Name, a.toolPrefix) {
					// A gateway's own tool. It may have changed the list, and
					// the notification that says so can arrive late or not at
					// all, so the list is read again either way.
					box.changed.Store(true)
				}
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
			// A server may change its tool list mid-session (a gateway whose
			// tools were narrowed by a call). An MCP client reads the list
			// again and offers the model what is there now; so does this.
			if box.changed.Swap(false) {
				if listed, err := listTools(ctx, box.session, a.resourceTool); err == nil && len(listed) > 0 {
					tools = listed
					out.ToolLists = append(out.ToolLists, len(tools))
				}
			}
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
func (a *agent) callTool(ctx context.Context, session *mcp.ClientSession, turnNumber int, name, rawInput string) (toolCall, string) {
	call := toolCall{Turn: turnNumber, Name: name, Input: json.RawMessage(rawInput)}
	arguments := map[string]any{}
	if strings.TrimSpace(rawInput) != "" {
		if err := json.Unmarshal([]byte(rawInput), &arguments); err != nil {
			call.IsError = true
			return call, "the tool input was not valid JSON: " + err.Error()
		}
	}
	started := time.Now()
	text := ""
	var (
		result *mcp.CallToolResult
		err    error
	)
	if a.resourceTool && name == resourceToolName {
		text, call.IsError = readResource(ctx, session, rawInput)
	} else {
		result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	}
	call.Millis = time.Since(started).Milliseconds()
	if a.resourceTool && name == resourceToolName {
		// text and IsError are set.
	} else if err != nil {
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
