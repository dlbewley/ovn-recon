package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Running against a server that is already up (README.md, "A live server"):
// an MCP gateway in front of a collector on a cluster, or any Streamable HTTP
// endpoint. Nothing here names one. The endpoint comes from a flag or the
// environment, the bearer token from the environment only, and the tasks from
// a file the caller keeps outside the repository, because the answers to
// questions about a live cluster are that cluster's data.
const (
	endpointEnv = "EVALS_MCP_ENDPOINT"
	// tokenEnv is a bearer token for the endpoint. Like the API key it is read
	// from the environment and goes nowhere else.
	tokenEnv = "EVALS_MCP_TOKEN"
	// resourceToolName is the tool the harness adds with -resource-tool: the
	// way an MCP client lets a model read a resource URI. It is the client's,
	// not the server's, so it has no prefix.
	resourceToolName = "read_mcp_resource"
)

const resourceToolDescription = `Read an MCP resource by its URI, as returned in a tool result. Returns the resource's contents.`

// toolbox is one MCP session and the tools it offers, as the model sees them.
type toolbox struct {
	session *mcp.ClientSession
	tools   []anthropic.ToolUnionParam
	// changed is set when the server says its tool list changed.
	changed *atomic.Bool
	close   func()
}

// toolSource hands an attempt its toolbox. Against the fixture collector
// every attempt shares one session. Against a remote endpoint each attempt
// opens its own, because a gateway may keep per-session state (the tools a
// session selected), and one attempt must not change what another sees.
type toolSource func(ctx context.Context) (*toolbox, error)

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(request)
}

// connectRemote opens a session to an endpoint that is already serving.
func connectRemote(ctx context.Context, endpoint, token string) (*mcp.ClientSession, *atomic.Bool, error) {
	changed := &atomic.Bool{}
	client := mcp.NewClient(&mcp.Implementation{Name: "ovn-recon-evals", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed.Store(true) },
	})
	transport := &mcp.StreamableClientTransport{Endpoint: endpoint}
	if token != "" {
		transport.HTTPClient = &http.Client{Transport: bearer{token: token, next: http.DefaultTransport}}
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		// The endpoint may name a cluster: it stays out of the error, which
		// ends up in run files.
		return nil, nil, fmt.Errorf("connect to the remote endpoint: %w", scrub(err, endpoint))
	}
	return session, changed, nil
}

// scrub takes the endpoint out of an error's text.
func scrub(err error, endpoint string) error {
	if err == nil || endpoint == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), endpoint, "<endpoint>"))
}

// listTools turns the session's tools into Messages API tool definitions,
// unchanged, and adds the client's resource tool when asked.
func listTools(ctx context.Context, session *mcp.ClientSession, resourceTool bool) ([]anthropic.ToolUnionParam, error) {
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}
	out := []anthropic.ToolUnionParam{}
	for _, tool := range listed.Tools {
		definition, err := toolDefinition(tool)
		if err != nil {
			return nil, err
		}
		out = append(out, anthropic.ToolUnionParam{OfTool: &definition})
	}
	if resourceTool {
		out = append(out, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name:        resourceToolName,
			Description: anthropic.String(resourceToolDescription),
			InputSchema: anthropic.ToolInputSchemaParam{
				Properties: map[string]any{"uri": map[string]any{"type": "string", "description": "The resource URI."}},
				Required:   []string{"uri"},
			},
		}})
	}
	return out, nil
}

// readResource is what the resource tool does: resources/read, its text
// contents joined. A server or gateway that refuses is an error result, as an
// MCP client would show it.
func readResource(ctx context.Context, session *mcp.ClientSession, rawInput string) (string, bool) {
	input := struct {
		URI string `json:"uri"`
	}{}
	if err := json.Unmarshal([]byte(rawInput), &input); err != nil || input.URI == "" {
		return "the tool input needs a uri", true
	}
	result, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: input.URI})
	if err != nil {
		return "resource read failed: " + err.Error(), true
	}
	parts := []string{}
	for _, content := range result.Contents {
		if content.Text != "" {
			parts = append(parts, content.Text)
		}
	}
	return strings.Join(parts, "\n"), false
}

// bareToolName is a tool's name without the prefix a gateway put on it, so a
// run through a gateway reads like, and compares with, a run without one.
func bareToolName(name, prefix string) string {
	if prefix == "" {
		return name
	}
	return strings.TrimPrefix(name, prefix)
}

// missingTools names the suite's server tools that the endpoint does not offer
// under the prefix. A run against a gateway that registered half the server
// would otherwise grade the gateway's configuration as the model's failures.
func missingTools(offered []anthropic.ToolUnionParam, prefix string, want []string) []string {
	have := map[string]bool{}
	for _, tool := range offered {
		if tool.OfTool != nil {
			have[tool.OfTool.Name] = true
		}
	}
	missing := []string{}
	for _, name := range want {
		if !have[prefix+name] {
			missing = append(missing, prefix+name)
		}
	}
	return missing
}

// builtinTasks are the fixture tasks of tasks.go, whatever -tasks-file put in
// their place for a run.
var builtinTasks = tasks

// suiteTools is every server tool the built-in tasks cover.
func suiteTools() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range builtinTasks {
		for _, name := range t.Tools {
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// taskFile is a tasks file: questions about one live cluster, with checks
// whose facts were read from that cluster by hand. It is JSON so that it
// needs no code, and it belongs outside the repository.
//
//	{"tasks": [{
//	  "id": "pod-address",
//	  "question": "Which node runs pod ns/name, and what is its address?",
//	  "answerable": true,
//	  "tools": ["find"],
//	  "check": {
//	    "all": [{"name": "the node", "any": ["worker-3"]}],
//	    "none": ["worker-4"],
//	    "notes": {"names the switch": "worker-3 switch"}
//	  },
//	  "reference": "It runs on worker-3 at 10.0.0.7.",
//	  "wrong": ["It runs on worker-4."]
//	}]}
//
// A check's "admitsLimit": true adds the fact every unanswerable task asks
// for: that the answer says the tools do not show it (saysItCannot).
type taskFile struct {
	Tasks []fileTask `json:"tasks"`
}

type fileTask struct {
	ID         string    `json:"id"`
	Question   string    `json:"question"`
	Answerable bool      `json:"answerable"`
	Wants      string    `json:"wants,omitempty"`
	Tools      []string  `json:"tools,omitempty"`
	Check      fileCheck `json:"check"`
	Reference  string    `json:"reference,omitempty"`
	Wrong      []string  `json:"wrong,omitempty"`
}

type fileCheck struct {
	All []struct {
		Name string   `json:"name"`
		Any  []string `json:"any"`
	} `json:"all,omitempty"`
	AdmitsLimit bool              `json:"admitsLimit,omitempty"`
	None        []string          `json:"none,omitempty"`
	Notes       map[string]string `json:"notes,omitempty"`
}

// loadTasks reads a tasks file and tests it the way check_test.go tests the
// built-in tasks: every pattern compiles, a reference answer passes its check
// and a wrong one fails it. A file with a mistake in it stops here, before a
// token is spent on answers it would grade wrongly.
func loadTasks(path string) ([]task, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file taskFile
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("tasks file: %w", err)
	}
	if len(file.Tasks) == 0 {
		return nil, errors.New("tasks file: no tasks")
	}
	out := []task{}
	seen := map[string]bool{}
	for i, f := range file.Tasks {
		if f.ID == "" || f.Question == "" {
			return nil, fmt.Errorf("tasks file: task %d needs an id and a question", i+1)
		}
		if seen[f.ID] {
			return nil, fmt.Errorf("tasks file: two tasks are called %q", f.ID)
		}
		seen[f.ID] = true
		t := task{ID: f.ID, Question: f.Question, Answerable: f.Answerable, Wants: f.Wants, Tools: f.Tools,
			Reference: f.Reference, Wrong: f.Wrong,
			Check: check{None: f.Check.None, Notes: f.Check.Notes}}
		for _, group := range f.Check.All {
			t.Check.All = append(t.Check.All, fact{Name: group.Name, Any: group.Any})
		}
		if f.Check.AdmitsLimit {
			t.Check.All = append(t.Check.All, fact{Name: "says the tools do not show it", Any: []string{saysItCannot}})
		}
		if len(t.Check.All) == 0 {
			return nil, fmt.Errorf("tasks file: %s: the check asks for nothing, so every answer would pass", f.ID)
		}
		if err := vetTask(t); err != nil {
			return nil, fmt.Errorf("tasks file: %s: %w", f.ID, err)
		}
		out = append(out, t)
	}
	return out, nil
}

func vetTask(t task) error {
	patterns := append([]string{}, t.Check.None...)
	for _, f := range t.Check.All {
		if f.Name == "" || len(f.Any) == 0 {
			return errors.New("a fact needs a name and at least one pattern")
		}
		patterns = append(patterns, f.Any...)
	}
	for _, pattern := range t.Check.Notes {
		patterns = append(patterns, pattern)
	}
	for _, pattern := range patterns {
		if _, err := regexp.Compile("(?i)" + pattern); err != nil {
			return fmt.Errorf("pattern %q: %w", pattern, err)
		}
	}
	if t.Reference != "" {
		if got := t.Check.grade(t.Reference); !got.Pass {
			return fmt.Errorf("the reference answer fails its check: %s", got)
		}
	}
	for _, wrong := range append(append([]string{}, t.Wrong...), "", "Done.") {
		if got := t.Check.grade(wrong); got.Pass {
			return fmt.Errorf("a wrong answer passes the check: %q", wrong)
		}
	}
	return nil
}
