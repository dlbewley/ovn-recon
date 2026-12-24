package main

import (
	"context"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverTools is every tool the suite was written against. A tool added to
// the server fails TestServerOffersTheToolsTheSuiteCovers until a task uses it.
var serverTools = []string{
	"explain_policy", "find", "get_bgp_state", "get_bond_state", "get_construct", "get_findings",
	"get_host_routes", "get_logical_summary", "get_network_config", "get_service", "list_nodes", "match_route", "trace_path",
}

// collectorBinary is built by `make eval-collector` in collector/.
const collectorBinary = "../bin/ovn-collector"

func startForTest(t *testing.T) *mcp.ClientSession {
	t.Helper()
	if _, err := os.Stat(collectorBinary); err != nil {
		if os.Getenv("EVALS_REQUIRE_COLLECTOR") != "" {
			t.Fatalf("%s is missing: run `make eval-collector` in collector/", collectorBinary)
		}
		t.Skipf("%s is missing: run `make eval-test` in collector/", collectorBinary)
	}
	if _, err := os.Stat(modelsBundle); err != nil {
		if os.Getenv("EVALS_REQUIRE_COLLECTOR") != "" {
			t.Fatalf("%s is missing: run `make models-bundle` in collector/", modelsBundle)
		}
		t.Skipf("%s is missing: run `make eval-test` in collector/", modelsBundle)
	}
	built, err := buildCorpus(fixturesDir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	collector, err := startCollector(context.Background(), collectorBinary, modelsBundle, built)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(collector.Stop)
	session, err := connectMCP(context.Background(), collector.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestServerOffersTheToolsTheSuiteCovers(t *testing.T) {
	session := startForTest(t)
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, tool := range listed.Tools {
		got = append(got, tool.Name)
		if _, err := toolDefinition(tool); err != nil {
			t.Error(err)
		}
	}
	sort.Strings(got)
	if !slices.Equal(got, serverTools) {
		t.Errorf("server tools = %v, the suite covers %v", got, serverTools)
	}
}

// The answer key, checked against the tools: each task's evidence is a tool
// call whose result holds the facts its reference answer states.
func TestAnswerKeyHoldsOnTheCorpus(t *testing.T) {
	session := startForTest(t)
	for _, task := range tasks {
		for _, e := range task.Evidence {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: e.Tool, Arguments: e.Args})
			if err != nil {
				t.Errorf("%s: %s: %v", task.ID, e.Tool, err)
				continue
			}
			text := toolResultText(result)
			if result.IsError != e.IsError {
				t.Errorf("%s: %s isError = %v, want %v: %s", task.ID, e.Tool, result.IsError, e.IsError, text)
			}
			for _, want := range e.Has {
				if !strings.Contains(text, want) {
					t.Errorf("%s: %s %v lacks %q", task.ID, e.Tool, e.Args, want)
				}
			}
			for _, unwanted := range e.Lacks {
				if strings.Contains(text, unwanted) {
					t.Errorf("%s: %s %v holds %q", task.ID, e.Tool, e.Args, unwanted)
				}
			}
			if len(text) > maxResultChars {
				t.Errorf("%s: %s result is %d characters, over the %d a client would cut it at", task.ID, e.Tool, len(text), maxResultChars)
			}
		}
	}
}
