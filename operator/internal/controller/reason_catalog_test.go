package controller

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestOperatorEventReasonCatalogIsStable(t *testing.T) {
	t.Helper()

	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "ovnrecon_controller.go", nil, 0)
	if err != nil {
		t.Fatalf("failed to parse controller source: %v", err)
	}

	reasons := map[string]struct{}{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}

		switch sel.Sel.Name {
		case "updateCondition":
			addReasonFromArg(t, call.Args, 4, reasons)
		case "recordEvent":
			// (ovnRecon, policy, eventType, reason, message)
			addReasonFromArg(t, call.Args, 3, reasons)
		case "reconcileStepFailed":
			// Failure paths funnel through this helper, which emits the event
			// and sets the condition from the same reason. Signature:
			// (ctx, ovnRecon, policy, eventPolicy, err, message, reason, conditionType)
			addReasonFromArg(t, call.Args, 6, reasons)
		}
		return true
	})

	// The MCP reasons are constants in mcp.go, because one outcome feeds the
	// event, the condition and status.mcp.reason.
	mcpFile, err := parser.ParseFile(fileSet, "mcp.go", nil, 0)
	if err != nil {
		t.Fatalf("failed to parse mcp source: %v", err)
	}
	ast.Inspect(mcpFile, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if !strings.HasPrefix(name.Name, "reason") || i >= len(spec.Values) {
				continue
			}
			addReasonFromArg(t, spec.Values, i, reasons)
		}
		return true
	})

	expected := []string{
		"CollectorCacheFallback",
		"CollectorDeploymentReconcileFailed",
		"CollectorNetworkPolicyReconcileFailed",
		"MCPCollectorDisabled",
		"MCPDirectAccess",
		"MCPDisabled",
		"MCPGatewayNone",
		"MCPGatewayNotFound",
		"MCPGatewayUnsupported",
		"MCPRegistered",
		"MCPRegistrationFailed",
		"MCPUnregisterFailed",
		"MCPUnregistered",
		"CollectorFeatureDisabled",
		"CollectorRBACReconcileFailed",
		"CollectorReady",
		"CollectorServiceReconcileFailed",
		"ConsoleOperatorUpdateFailed",
		"ConsolePluginReady",
		"ConsolePluginReconcileFailed",
		"DeploymentNotReady",
		"DeploymentReady",
		"DeploymentReconcileFailed",
		"NamespaceFound",
		"NamespaceNotFound",
		"NotPrimary",
		"PluginDisabled",
		"PluginEnabled",
		"PluginEnabling",
		"ServiceReady",
		"ServiceReconcileFailed",
	}

	actual := make([]string, 0, len(reasons))
	for reason := range reasons {
		actual = append(actual, reason)
	}
	sort.Strings(actual)
	sort.Strings(expected)

	if len(actual) != len(expected) {
		t.Fatalf("reason catalog size mismatch:\nactual=%v\nexpected=%v", actual, expected)
	}
	for i := range actual {
		if actual[i] != expected[i] {
			t.Fatalf("reason catalog mismatch:\nactual=%v\nexpected=%v", actual, expected)
		}
	}
}

func addReasonFromArg(t *testing.T, args []ast.Expr, idx int, set map[string]struct{}) {
	t.Helper()

	if len(args) <= idx {
		return
	}
	lit, ok := args[idx].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	reason, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatalf("failed to unquote reason literal %q: %v", lit.Value, err)
	}
	set[reason] = struct{}{}
}
