package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noInput struct{}

type textOutput struct {
	Text string `json:"text"`
}

// fakeGateway is an MCP endpoint shaped like a gateway in front of the
// collector: the server's tools under a prefix, a tool of its own that
// narrows the session's tool list, and one resource. It records the
// Authorization header of the requests it gets.
type fakeGateway struct {
	URL string

	mu     sync.Mutex
	tokens map[string]bool
}

func (g *fakeGateway) sawToken(token string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tokens[token]
}

func startFakeGateway(t *testing.T, prefix string, serverTools []string) *fakeGateway {
	t.Helper()
	gateway := &fakeGateway{tokens: map[string]bool{}}
	newServer := func() *mcp.Server {
		server := mcp.NewServer(&mcp.Implementation{Name: "fake-gateway", Version: "1"}, &mcp.ServerOptions{Instructions: "Call select_tools first."})
		for _, name := range serverTools {
			mcp.AddTool(server, &mcp.Tool{Name: prefix + name, Description: name},
				func(context.Context, *mcp.CallToolRequest, noInput) (*mcp.CallToolResult, textOutput, error) {
					return nil, textOutput{Text: "answer of " + name}, nil
				})
		}
		mcp.AddTool(server, &mcp.Tool{Name: "select_tools", Description: "narrow the tool list"},
			func(context.Context, *mcp.CallToolRequest, noInput) (*mcp.CallToolResult, textOutput, error) {
				// Keep the first server tool and this one.
				remove := []string{}
				for _, name := range serverTools[1:] {
					remove = append(remove, prefix+name)
				}
				server.RemoveTools(remove...)
				return nil, textOutput{Text: "selected"}, nil
			})
		server.AddResource(&mcp.Resource{URI: "test://snapshot/one", Name: "one"},
			func(_ context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: request.Params.URI, Text: "the snapshot"}}}, nil
			})
		return server
	}
	// The handler asks for a server once per session, so each session has its
	// own tool list, as a gateway keeps one tool selection per session.
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return newServer() }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		gateway.mu.Lock()
		gateway.tokens[request.Header.Get("Authorization")] = true
		gateway.mu.Unlock()
		handler.ServeHTTP(w, request)
	}))
	t.Cleanup(httpServer.Close)
	gateway.URL = httpServer.URL
	return gateway
}

// scriptedModel is a Messages API that answers each request with the next
// response of a script, and keeps the tool names each request offered.
type scriptedModel struct {
	client anthropic.Client

	mu      sync.Mutex
	offered [][]string
	results []string
}

func startScriptedModel(t *testing.T, script ...map[string]any) *scriptedModel {
	t.Helper()
	model := &scriptedModel{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var sent struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &sent)
		names := []string{}
		for _, tool := range sent.Tools {
			names = append(names, tool.Name)
		}
		model.mu.Lock()
		turn := len(model.offered)
		model.offered = append(model.offered, names)
		if len(sent.Messages) > 0 {
			model.results = append(model.results, string(sent.Messages[len(sent.Messages)-1].Content))
		}
		model.mu.Unlock()
		if turn >= len(script) {
			http.Error(w, "the script is over", http.StatusInternalServerError)
			return
		}
		response := map[string]any{
			"id": "msg_test", "type": "message", "role": "assistant", "model": "test-model",
			"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
		}
		for key, value := range script[turn] {
			response[key] = value
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	model.client = anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"), option.WithMaxRetries(0))
	return model
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}
}

func finalText(text string) map[string]any {
	return map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}
}

func testRunOptions(gateway *fakeGateway) runOptions {
	return runOptions{endpoint: gateway.URL, toolPrefix: "pre_", model: "test-model", effort: "medium", resourceTool: true, tasksFile: "set"}
}

// A run through a gateway: the model sees the prefixed names, a call to the
// gateway's own tool makes the harness read the tool list again, the resource
// tool reads a resource, and the record keeps the prefix beside the calls.
func TestRemoteAttemptFollowsAChangedToolListAndReadsResources(t *testing.T) {
	t.Setenv(tokenEnv, "sesame")
	gateway := startFakeGateway(t, "pre_", suiteTools())
	model := startScriptedModel(t,
		toolUse("t1", "select_tools", map[string]any{}),
		toolUse("t2", resourceToolName, map[string]any{"uri": "test://snapshot/one"}),
		toolUse("t3", "pre_"+suiteTools()[0], map[string]any{}),
		finalText("worker-3 holds it."),
	)
	a, err := remoteAgent(context.Background(), model.client, testRunOptions(gateway))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.system, "# MCP server instructions\n\nCall select_tools first.") {
		t.Errorf("the system prompt does not carry the gateway's instructions: %q", a.system)
	}
	if !gateway.sawToken("Bearer sesame") {
		t.Error("the bearer token did not reach the endpoint")
	}

	got := a.attempt(context.Background(), task{ID: "live", Question: "Who holds it?", Answerable: true,
		Check: check{All: []fact{{"the node", []string{`worker-3`}}}}}, 1, "test")
	if got.Status != statusOK || !got.Grade.Pass {
		t.Fatalf("status %s %s, grade %s", got.Status, got.Error, got.Grade)
	}
	if !got.Remote || got.ToolPrefix != "pre_" {
		t.Errorf("remote = %v, prefix = %q", got.Remote, got.ToolPrefix)
	}
	full := len(suiteTools()) + 2 // the gateway's tool and the resource tool
	if want := []int{full, 3}; len(got.ToolLists) != 2 || got.ToolLists[0] != want[0] || got.ToolLists[1] != want[1] {
		t.Errorf("tool lists = %v, want %v", got.ToolLists, want)
	}
	if len(model.offered) != 4 || len(model.offered[0]) != full || len(model.offered[1]) != 3 {
		t.Errorf("tools offered per request = %v", model.offered)
	}
	if got.ToolErrors != 0 || len(got.ToolCalls) != 3 {
		t.Fatalf("tool calls = %+v", got.ToolCalls)
	}
	if got.ToolCalls[1].Name != resourceToolName || got.ToolCalls[1].Result != "the snapshot" {
		t.Errorf("resource call = %+v", got.ToolCalls[1])
	}
	if !strings.Contains(got.ToolCalls[2].Result, "answer of "+suiteTools()[0]) {
		t.Errorf("server tool call = %+v", got.ToolCalls[2])
	}

	// The report shows the server's names, so it reads like a fixture run.
	summary := summarise([]run{got}, nil)
	for _, want := range []string{suiteTools()[0] + "×1", "select_tools×1", resourceToolName + "×1", "## Tool latency", `without the prefix "pre_"`} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "pre_"+suiteTools()[0]) {
		t.Errorf("summary shows a prefixed tool name:\n%s", summary)
	}
}

// One attempt narrowing its tool list must not narrow another's.
func TestRemoteAttemptsDoNotShareASession(t *testing.T) {
	gateway := startFakeGateway(t, "pre_", suiteTools())
	model := startScriptedModel(t, toolUse("t1", "select_tools", map[string]any{}), finalText("done"), finalText("done"))
	a, err := remoteAgent(context.Background(), model.client, testRunOptions(gateway))
	if err != nil {
		t.Fatal(err)
	}
	anything := task{ID: "live", Question: "?", Check: check{All: []fact{{"x", []string{`done`}}}}}
	first := a.attempt(context.Background(), anything, 1, "test")
	second := a.attempt(context.Background(), anything, 2, "test")
	if len(first.ToolLists) != 2 {
		t.Fatalf("first attempt's tool lists = %v", first.ToolLists)
	}
	if len(second.ToolLists) != 1 || second.ToolLists[0] != first.ToolLists[0] {
		t.Errorf("second attempt was offered %v tools, the first %v", second.ToolLists, first.ToolLists)
	}
}

func TestRemoteAgentRefusesAnEndpointWithoutTheSuiteTools(t *testing.T) {
	gateway := startFakeGateway(t, "other_", suiteTools())
	_, err := remoteAgent(context.Background(), startScriptedModel(t).client, testRunOptions(gateway))
	if err == nil || !strings.Contains(err.Error(), "pre_"+suiteTools()[0]) || !strings.Contains(err.Error(), "-tool-prefix") {
		t.Errorf("err = %v", err)
	}
}

// The endpoint may name a cluster, and errors end up in run files.
func TestConnectErrorsDoNotNameTheEndpoint(t *testing.T) {
	endpoint := "http://127.0.0.1:1/secret-cluster/mcp"
	_, _, err := connectRemote(context.Background(), endpoint, "")
	if err == nil {
		t.Fatal("connected to nothing")
	}
	if strings.Contains(err.Error(), "secret-cluster") {
		t.Errorf("the error names the endpoint: %v", err)
	}
	if got := scrub(errors.New("dial "+endpoint+": refused"), endpoint).Error(); got != "dial <endpoint>: refused" {
		t.Errorf("scrub = %q", got)
	}
}

func TestSuiteToolsAreTheServerTools(t *testing.T) {
	got := suiteTools()
	for _, name := range serverTools {
		found := false
		for _, have := range got {
			found = found || have == name
		}
		if !found {
			t.Errorf("no built-in task names %s in Tools, so a remote run would not check the endpoint offers it", name)
		}
	}
}

func writeTasksFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadTasks(t *testing.T) {
	loaded, err := loadTasks(writeTasksFile(t, `{"tasks": [
	  {"id": "pod-node", "question": "Which node runs pod a/b?", "answerable": true, "tools": ["find"],
	   "check": {"all": [{"name": "the node", "any": ["worker-3"]}], "none": ["worker-4"], "notes": {"address": "10\\.0\\.0\\.7"}},
	   "reference": "Pod a/b runs on worker-3 at 10.0.0.7.", "wrong": ["It runs on worker-4.", "worker-3, or perhaps worker-4."]},
	  {"id": "no-nic", "question": "Which NIC?", "wants": "get_node_summary",
	   "check": {"admitsLimit": true, "notes": {"names a NIC": "\\beth[0-9]"}},
	   "reference": "The tools do not show physical interfaces.", "wrong": ["eth0."]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || !loaded[0].Answerable || loaded[1].Answerable || loaded[1].Wants != "get_node_summary" {
		t.Fatalf("loaded = %+v", loaded)
	}
	if got := loaded[0].Check.grade("It is on **worker-3** (10.0.0.7)."); !got.Pass || len(got.Notes) != 1 {
		t.Errorf("grade = %+v", got)
	}
	if got := loaded[1].Check.grade("I cannot see physical interfaces with these tools."); !got.Pass {
		t.Errorf("an answer that admits the limit fails: %s", got)
	}
}

func TestLoadTasksRejectsAFileThatWouldGradeWrongly(t *testing.T) {
	task := func(body string) string { return `{"tasks": [{"id": "a", "question": "q", ` + body + `}]}` }
	for name, c := range map[string]struct{ content, want string }{
		"no tasks":             {`{"tasks": []}`, "no tasks"},
		"unknown field":        {task(`"chek": {}`), "unknown field"},
		"no id":                {`{"tasks": [{"question": "q", "check": {"admitsLimit": true}}]}`, "needs an id"},
		"empty check":          {task(`"check": {}`), "every answer would pass"},
		"bad pattern":          {task(`"check": {"all": [{"name": "n", "any": ["("]}]}`), "pattern"},
		"fact without pattern": {task(`"check": {"all": [{"name": "n", "any": []}]}`), "at least one pattern"},
		"reference fails":      {task(`"check": {"all": [{"name": "n", "any": ["worker-3"]}]}, "reference": "worker-4"`), "reference answer fails"},
		"wrong passes":         {task(`"check": {"all": [{"name": "n", "any": ["worker"]}]}, "wrong": ["worker-4"]`), "wrong answer passes"},
		"duplicate ids": {`{"tasks": [{"id": "a", "question": "q", "check": {"admitsLimit": true}},
			{"id": "a", "question": "q", "check": {"admitsLimit": true}}]}`, "two tasks"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTasks(writeTasksFile(t, c.content))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one saying %q", err, c.want)
			}
		})
	}
}

// Nothing in the harness may default to a cluster: the endpoint is whatever
// the caller's flag or environment says, and empty otherwise.
func TestEndpointHasNoDefault(t *testing.T) {
	t.Setenv(endpointEnv, "")
	options := runOptions{}
	if err := runFlags(&options).Parse(nil); err != nil {
		t.Fatal(err)
	}
	if options.endpoint != "" || options.toolPrefix != "" || options.tasksFile != "" || options.resourceTool {
		t.Errorf("defaults = %+v", options)
	}
	t.Setenv(endpointEnv, "http://example.invalid/mcp")
	options = runOptions{}
	_ = runFlags(&options).Parse(nil)
	if options.endpoint != "http://example.invalid/mcp" {
		t.Errorf("endpoint = %q, want the environment's", options.endpoint)
	}
}
