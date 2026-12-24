package mcpserver

import (
	"strings"
)

// Console page paths. The plugin builds every page path in src/routes.ts; these
// are Go copies of the few builders the tools need, and links_test.go reads
// routes.ts to keep the patterns below equal to its SHELL_ROUTES.

// consoleBasePath is routes.ts BASE_PATH.
const consoleBasePath = "/ovn-recon"

// shellRoutes are the SHELL_ROUTES patterns the builders fill in, by the same
// keys, relative to consoleBasePath.
var shellRoutes = map[string]string{
	"clusterLogical": "ovn",
	"findings":       "findings",
	"networkConfig":  "network-config",
	"nodePhysical":   "node-network-state/:name",
	"nodeLogical":    "ovn/:name",
	"construct":      "ovn/:node/:kind/:name",
}

// Construct kinds, as the construct page's :kind segment spells them.
const (
	constructKindSwitch = "switch"
	constructKindRouter = "router"
)

// linker turns a page path into what a tool hands back: an absolute URL when
// the collector was told the console's address, else the path, which the
// reader appends to the console URL.
type linker struct {
	base string
}

func newLinker(consoleURL string) linker {
	return linker{base: strings.TrimRight(strings.TrimSpace(consoleURL), "/")}
}

func (l linker) link(path string) string { return l.base + path }

// nodeLogical is routes.ts nodeLogicalPath: one node zone's logical topology.
func (l linker) nodeLogical(node string) string {
	return l.link(fillRoute("nodeLogical", map[string]string{"name": node}))
}

// nodePhysical is routes.ts nodePhysicalPath: one node's physical topology.
func (l linker) nodePhysical(node string) string {
	return l.link(fillRoute("nodePhysical", map[string]string{"name": node}))
}

// construct is routes.ts constructDetailPath: one logical switch or router
// from one node's zone.
func (l linker) construct(node, kind, name string) string {
	return l.link(fillRoute("construct", map[string]string{"node": node, "kind": kind, "name": name}))
}

// clusterLogical is routes.ts clusterLogicalPath: the logical topology merged
// across zones.
func (l linker) clusterLogical() string {
	return l.link(fillRoute("clusterLogical", nil))
}

// clusterFindings is routes.ts clusterFindingsPath: every finding the plugin
// evaluates, the physical and Kubernetes ones included.
func (l linker) clusterFindings() string {
	return l.link(fillRoute("findings", nil))
}

// clusterNetworkConfig is routes.ts clusterNetworkConfigPath: the Network
// config tab, which draws the model get_network_config reports.
func (l linker) clusterNetworkConfig() string {
	return l.link(fillRoute("networkConfig", nil))
}

// fillRoute builds a page path from a shellRoutes pattern, encoding each
// parameter as routes.ts does.
func fillRoute(route string, params map[string]string) string {
	segments := strings.Split(shellRoutes[route], "/")
	for index, segment := range segments {
		if name, isParam := strings.CutPrefix(segment, ":"); isParam {
			segments[index] = encodeURIComponent(params[name])
		}
	}
	return consoleBasePath + "/" + strings.Join(segments, "/")
}

// encodeURIComponent is JavaScript's: every byte of the UTF-8 encoding is
// percent-escaped except A-Z a-z 0-9 - _ . ! ~ * ' ( ). Go's url.PathEscape
// leaves more unescaped ($ & + , : ; = @), so it would not build the same path.
func encodeURIComponent(value string) string {
	const unescaped = "-_.!~*'()"
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', strings.IndexByte(unescaped, c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String()
}
