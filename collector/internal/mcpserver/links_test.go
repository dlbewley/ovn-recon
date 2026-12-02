package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// routesSource is the plugin's one home for page paths.
var routesSource = filepath.Join("..", "..", "..", "src", "routes.ts")

var (
	basePathPattern   = regexp.MustCompile(`(?m)^export const BASE_PATH = '([^']+)';`)
	segmentPattern    = regexp.MustCompile(`(?m)^const (\w+) = '([^']+)';`)
	shellRoutesBlock  = regexp.MustCompile(`(?s)export const SHELL_ROUTES = \{(.*?)\n\} as const;`)
	shellRoutePattern = regexp.MustCompile("(?m)^\\s+(\\w+): (?:`([^`]*)`|(\\w+)),")
	interpolation     = regexp.MustCompile(`\$\{(\w+)\}`)
)

// shellRoutesOfThePlugin reads SHELL_ROUTES out of src/routes.ts, resolving
// the segment constants its template literals use.
func shellRoutesOfThePlugin(t *testing.T) (basePath string, routes map[string]string) {
	t.Helper()
	data, err := os.ReadFile(routesSource)
	if err != nil {
		t.Fatalf("read the plugin's routes: %v", err)
	}
	source := string(data)

	base := basePathPattern.FindStringSubmatch(source)
	if base == nil {
		t.Fatalf("BASE_PATH not found in %s; update this parser", routesSource)
	}
	constants := map[string]string{}
	for _, match := range segmentPattern.FindAllStringSubmatch(source, -1) {
		constants[match[1]] = match[2]
	}
	block := shellRoutesBlock.FindStringSubmatch(source)
	if block == nil {
		t.Fatalf("SHELL_ROUTES not found in %s; update this parser", routesSource)
	}

	resolve := func(name string) string {
		value, ok := constants[name]
		if !ok {
			t.Fatalf("SHELL_ROUTES uses %s, which is not a string constant in %s; update this parser", name, routesSource)
		}
		return value
	}
	routes = map[string]string{}
	for _, match := range shellRoutePattern.FindAllStringSubmatch(block[1], -1) {
		key, template, identifier := match[1], match[2], match[3]
		if identifier != "" {
			routes[key] = resolve(identifier)
			continue
		}
		routes[key] = interpolation.ReplaceAllStringFunc(template, func(found string) string {
			return resolve(interpolation.FindStringSubmatch(found)[1])
		})
	}
	if len(routes) < 10 {
		t.Fatalf("read only %d routes from SHELL_ROUTES (%v); update this parser", len(routes), routes)
	}
	return base[1], routes
}

// TestConsolePathsMatchThePlugin keeps the Go path builders in step with
// src/routes.ts: every pattern they fill in must be the plugin's pattern of
// the same name. A page that moves in the plugin fails here, not in an
// agent's dead link.
func TestConsolePathsMatchThePlugin(t *testing.T) {
	basePath, routes := shellRoutesOfThePlugin(t)
	if basePath != consoleBasePath {
		t.Errorf("consoleBasePath = %q, routes.ts BASE_PATH = %q", consoleBasePath, basePath)
	}
	for key, pattern := range shellRoutes {
		plugin, ok := routes[key]
		if !ok {
			t.Errorf("shellRoutes[%q]: routes.ts SHELL_ROUTES has no such route", key)
			continue
		}
		if plugin != pattern {
			t.Errorf("shellRoutes[%q] = %q, routes.ts has %q", key, pattern, plugin)
		}
	}
}

func TestConsoleLinks(t *testing.T) {
	relative := newLinker("")
	absolute := newLinker(" https://console.example.com/ ")

	cases := []struct{ got, want string }{
		{relative.nodeLogical("cnv-1"), "/ovn-recon/ovn/cnv-1"},
		{relative.nodePhysical("cnv-1"), "/ovn-recon/node-network-state/cnv-1"},
		{relative.clusterLogical(), "/ovn-recon/ovn"},
		{relative.clusterFindings(), "/ovn-recon/findings"},
		{relative.construct("cnv-1", constructKindSwitch, "cluster_udn_a.b_ovn_layer2_switch"), "/ovn-recon/ovn/cnv-1/switch/cluster_udn_a.b_ovn_layer2_switch"},
		{absolute.construct("cnv-1", constructKindRouter, "GR_cnv-1"), "https://console.example.com/ovn-recon/ovn/cnv-1/router/GR_cnv-1"},
		// Encoded as encodeURIComponent does, so a name cannot add a segment
		// or a query to the path.
		{relative.nodeLogical("a/b?c=d e"), "/ovn-recon/ovn/a%2Fb%3Fc%3Dd%20e"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// TestEncodeURIComponent: the cases where JavaScript's encoding and Go's
// url.PathEscape part ways, and a UTF-8 name.
func TestEncodeURIComponent(t *testing.T) {
	cases := map[string]string{
		"plain-name_1.x": "plain-name_1.x",
		"!~*'()":         "!~*'()",
		"a:b@c$d&e+f,g":  "a%3Ab%40c%24d%26e%2Bf%2Cg",
		"a;b=c":          "a%3Bb%3Dc",
		"né":             "n%C3%A9",
	}
	for input, want := range cases {
		if got := encodeURIComponent(input); got != want {
			t.Errorf("encodeURIComponent(%q) = %q, want %q", input, got, want)
		}
		if got := decodeURIComponent(want); got != input {
			t.Errorf("decodeURIComponent(%q) = %q, want %q", want, got, input)
		}
	}
}
