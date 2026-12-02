package mcpserver

import "net/url"

// Tabs of the construct page (src/components/constructDetailLinks.ts
// DETAIL_TABS) the tools link to. The page shows Ports and Policy for a
// switch, Routes for a router, Services for either with a load balancer.
const (
	constructTabPorts    = "ports"
	constructTabPolicy   = "policy"
	constructTabServices = "services"
	constructTabRoutes   = "routes"
)

// constructTab is routes.ts constructDetailPath with its options: the
// construct page opened on a tab, with the tab's text filter (q) and one
// switch port expanded (port). Empty options are left out, in detailSearch's
// order: tab, q, port.
func (l linker) constructTab(node, kind, name, tab, filter, port string) string {
	query := ""
	add := func(key, value string) {
		if value == "" {
			return
		}
		if query != "" {
			query += "&"
		}
		query += key + "=" + url.QueryEscape(value)
	}
	add("tab", tab)
	add("q", filter)
	add("port", port)
	path := l.construct(node, kind, name)
	if query == "" {
		return path
	}
	return path + "?" + query
}

// Owner is the Kubernetes object, or the ovn-kubernetes rule, a row's
// external_ids name.
type Owner struct {
	Kind      string `json:"kind" jsonschema:"Pod, Service, NetworkPolicy, MultiNetworkPolicy, AdminNetworkPolicy, BaselineAdminNetworkPolicy, EgressFirewall, or the ovn-kubernetes owner type of a built-in rule (NetpolDefault, UDNIsolation, MulticastCluster and others)"`
	Namespace string `json:"namespace,omitempty" jsonschema:"Empty for a cluster-scoped owner"`
	Name      string `json:"name,omitempty"`
	Note      string `json:"note,omitempty" jsonschema:"What kind of owner this is when it is not simply a named Kubernetes object"`
}
