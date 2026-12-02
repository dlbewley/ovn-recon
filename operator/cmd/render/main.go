package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
	"github.com/dlbewley/ovn-recon-operator/internal/controller"
)

func main() {
	var inputPath string
	flag.StringVar(&inputPath, "f", "", "Path to OvnRecon YAML ('-' for stdin)")
	var mcpGateway string
	flag.StringVar(&mcpGateway, "mcp-gateway", "gateway-system/mcp-gateway/mcps/mcp-system",
		"Gateway to render MCP registration against: namespace/name/listener/broker-namespace")
	flag.Parse()

	if inputPath == "" {
		inputPath = filepath.Join("config", "samples", "recon_v1beta1_ovnrecon.yaml")
	}

	data, err := readInput(inputPath)
	if err != nil {
		exitf("read input: %v", err)
	}

	var ovnRecon reconv1beta1.OvnRecon
	if err := yaml.Unmarshal(data, &ovnRecon); err != nil {
		exitf("parse OvnRecon: %v", err)
	}
	if ovnRecon.Name == "" {
		ovnRecon.Name = "ovn-recon"
	}
	if ovnRecon.APIVersion == "" {
		ovnRecon.APIVersion = "recon.bewley.net/v1beta1"
	}
	if ovnRecon.Kind == "" {
		ovnRecon.Kind = "OvnRecon"
	}

	objects := []interface{}{
		controller.DesiredDeployment(&ovnRecon),
		controller.DesiredService(&ovnRecon),
		controller.DesiredConsolePlugin(&ovnRecon),
	}

	// What spec.mcp adds. The gateway is discovered on the cluster at
	// reconcile time, which an offline render cannot do, so --mcp-gateway
	// says which one to render against; it defaults to the names in the
	// Kuadrant registration guide.
	var gatewayNamespaces []string
	mcpEnabled := ovnRecon.Spec.MCP.Enabled != nil && *ovnRecon.Spec.MCP.Enabled
	mode := ovnRecon.Spec.MCP.Gateway.Mode
	// Direct-access mode registers with no gateway (ovn-recon-khy.6).
	direct := strings.EqualFold(strings.TrimSpace(ovnRecon.Spec.MCP.Auth.Mode), "direct")
	if mcpEnabled && !direct && (mode == "" || mode == "auto" || mode == "kuadrant") {
		gateway, err := parseGateway(mcpGateway, ovnRecon.Name)
		if err != nil {
			exitf("--mcp-gateway: %v", err)
		}
		gatewayNamespaces = []string{gateway.Namespace, gateway.ExtensionNamespace}
		objects = append(objects,
			controller.DesiredMCPHTTPRoute(&ovnRecon, gateway),
			controller.DesiredMCPServerRegistration(&ovnRecon),
		)
		fmt.Fprintf(os.Stderr, "render: MCP objects assume Gateway %s/%s (listener %s) with the broker in %s; "+
			"the operator discovers these from the cluster's MCPGatewayExtension\n",
			gateway.Namespace, gateway.Name, gateway.SectionName, gateway.ExtensionNamespace)
	}
	// The collector NetworkPolicy is rendered with or without MCP.
	objects = append(objects, controller.DesiredCollectorNetworkPolicy(&ovnRecon, gatewayNamespaces))

	for i, obj := range objects {
		out, err := yaml.Marshal(obj)
		if err != nil {
			exitf("render YAML: %v", err)
		}
		if i > 0 {
			fmt.Fprintln(os.Stdout, "---")
		}
		fmt.Fprint(os.Stdout, string(out))
	}
}

func parseGateway(raw, instance string) (controller.KuadrantGateway, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != 4 {
		return controller.KuadrantGateway{}, fmt.Errorf("want namespace/name/listener/broker-namespace, got %q", raw)
	}
	return controller.KuadrantGateway{
		Namespace:          parts[0],
		Name:               parts[1],
		SectionName:        parts[2],
		Hostname:           instance + ".mcp.local",
		ExtensionNamespace: parts[3],
	}, nil
}

func readInput(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func exitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
