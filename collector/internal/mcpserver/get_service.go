package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	serviceDefaultLimit = 20
	serviceMaxLimit     = 100
	// serviceNamesShown caps each list of names inside one load balancer
	// (backends of a VIP, zones, switches, routers) in the concise format.
	serviceNamesShown = 10
)

// GetServiceInput is get_service's arguments.
type GetServiceInput struct {
	Service        string `json:"service,omitempty" jsonschema:"The Service as namespace/name. Give this or vip"`
	VIP            string `json:"vip,omitempty" jsonschema:"A load balancer VIP: an address (172.30.0.10), or address:port (172.30.0.10:53, [fd02::a]:53). Give this or service"`
	Node           string `json:"node,omitempty" jsonschema:"Read only this node's zone. Per-node load balancers are named after their node, so this cuts the answer to one node's view"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per load balancer its VIPs, up to 10 backends each, and up to 10 zones, switches and routers. detailed: every backend, zone, switch and router, the groups, options and a console link per zone"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most load balancers to return. Default 20, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Load balancers to skip, for the next page. They are ordered by name"`
}

// GetServiceOutput is get_service's answer.
type GetServiceOutput struct {
	Services      []string              `json:"services" jsonschema:"The Services (namespace/name) the matched load balancers belong to. More than one for a VIP means several Services share the address"`
	Summary       string                `json:"summary" jsonschema:"The result in a sentence"`
	Total         int                   `json:"total" jsonschema:"Distinct load balancers matched, before paging"`
	LoadBalancers []ServiceLoadBalancer `json:"loadBalancers" jsonschema:"The OVN load balancers. ovn-kubernetes writes several per Service: one shared by the cluster, and per node ones for its gateway router and its switch"`
	ZonesSearched int                   `json:"zonesSearched"`
	ZonesCarrying []string              `json:"zonesCarrying" jsonschema:"Nodes whose zone holds at least one of the load balancers"`
	ZonesMissing  []string              `json:"zonesMissing,omitempty" jsonschema:"Nodes whose zone was searched and holds none. For a cluster-wide Service that is a zone out of step"`
	Warnings      []Warning             `json:"warnings,omitempty" jsonschema:"Collector warnings, and zones whose snapshot lacks the load balancer tables"`
	More          string                `json:"more,omitempty" jsonschema:"Present when load balancers were left out: how to get them"`
	ConsoleLink   string                `json:"consoleLink" jsonschema:"The Services tab of a switch or router that carries the Service in OVN Recon, else the cluster's logical topology"`
	NotCovered    string                `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// ServiceLoadBalancer is one OVN load balancer, merged across the zones
// that hold the same row (same name, protocol and VIPs).
type ServiceLoadBalancer struct {
	Name         string            `json:"name" jsonschema:"The row's name: Service_<namespace>/<name>_<protocol>_<scope>. Scope cluster is shared by every node; node_router_<node>, node_switch_<node> and node_router+switch_<node> belong to one node's gateway router, switch, or both"`
	Service      string            `json:"service,omitempty" jsonschema:"namespace/name of the owning Service"`
	Protocol     string            `json:"protocol" jsonschema:"tcp, udp or sctp"`
	VIPs         []ServiceVIP      `json:"vips" jsonschema:"Each VIP and port with the backends traffic to it is spread over"`
	ZoneCount    int               `json:"zoneCount"`
	Zones        []string          `json:"zones" jsonschema:"Nodes whose zone holds this load balancer (up to 10 in concise)"`
	SwitchCount  int               `json:"switchCount"`
	Switches     []string          `json:"switches,omitempty" jsonschema:"Logical switches that apply it, directly or through a load balancer group, in any zone (up to 10 in concise)"`
	RouterCount  int               `json:"routerCount"`
	Routers      []string          `json:"routers,omitempty" jsonschema:"Logical routers that apply it, directly or through a group, in any zone (up to 10 in concise)"`
	Groups       []string          `json:"groups,omitempty" jsonschema:"Load balancer groups it is a member of"`
	Note         string            `json:"note,omitempty" jsonschema:"Present when nothing applies the load balancer, so it has no effect"`
	Options      map[string]string `json:"options,omitempty" jsonschema:"The row's options (detailed only)"`
	ConsoleLinks []string          `json:"consoleLinks,omitempty" jsonschema:"Per zone, the Services tab of a switch or router that applies it (detailed only)"`
}

// ServiceVIP is one VIP of a load balancer.
type ServiceVIP struct {
	VIP          string   `json:"vip" jsonschema:"address:port as stored. A name in place of the address (^NODEIP_...) is a per-node template value"`
	BackendCount int      `json:"backendCount" jsonschema:"0 means the Service has no ready endpoint: OVN rejects or drops traffic to the VIP"`
	Backends     []string `json:"backends" jsonschema:"Backend address:port list (up to 10 in concise)"`
}

const getServiceDescription = `Show how OVN implements a Kubernetes Service: its load balancer rows, their VIPs and backends, the logical switches and routers that apply them, and which node zones hold them. Use it for "why does this Service not answer?", "which pods back this ClusterIP?" or "what is this VIP?".

Give service as namespace/name, or vip as an address with an optional port. node narrows the answer to one node's zone.

Reading the answer:
- backendCount 0 on a VIP means no ready endpoint: traffic to it is rejected. That is the usual cause of a Service that does not answer.
- A Service has several load balancers: one named ..._cluster shared by all nodes, and per node ones (..._node_router_<node>, ..._node_switch_<node>) whose backends can differ, for example to keep traffic on the node.
- zonesMissing lists nodes whose zone has none of them. For an ordinary Service every zone should have some.
- A load balancer nothing applies has no effect; note says so.
- A headless Service (clusterIP None) has no load balancer at all.

Backends are pod addresses: call find with one to see the pod. If find has no exact hit for it, the pod runs on a node whose zone the collector does not hold, or started after the snapshot; say so rather than searching further. This shows OVN's rows, not the Service or EndpointSlice objects, and not NodePort handling on the host. Read-only; reads the services section of the collector's snapshots.`

func registerGetService(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_service",
		Title:       "Show a Service's OVN load balancers",
		Description: getServiceDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetServiceInput) (*sdk.CallToolResult, GetServiceOutput, error) {
		output, err := getService(ctx, d, input)
		return nil, output, err
	})
}

// serviceQuery is what get_service was asked for.
type serviceQuery struct {
	service string // namespace/name, or
	addr    netip.Addr
	port    uint16 // 0: any port
}

func (q serviceQuery) String() string {
	if q.service != "" {
		return "Service " + q.service
	}
	if q.port != 0 {
		return "VIP " + netip.AddrPortFrom(q.addr, q.port).String()
	}
	return "VIP " + q.addr.String()
}

func parseServiceQuery(service, vip string) (serviceQuery, error) {
	service, vip = strings.TrimSpace(service), strings.TrimSpace(vip)
	switch {
	case service == "" && vip == "":
		return serviceQuery{}, errors.New("give service as namespace/name, or vip as an address with an optional port. Call find with a name or address if you have neither")
	case service != "" && vip != "":
		return serviceQuery{}, errors.New("give service or vip, not both")
	case service != "":
		namespace, name, found := strings.Cut(service, "/")
		if !found || namespace == "" || name == "" || strings.Contains(name, "/") {
			return serviceQuery{}, fmt.Errorf("service %q is not namespace/name (for example openshift-dns/dns-default)", service)
		}
		return serviceQuery{service: service}, nil
	}
	if addrPort, err := netip.ParseAddrPort(vip); err == nil {
		return serviceQuery{addr: addrPort.Addr().Unmap(), port: addrPort.Port()}, nil
	}
	addr, err := netip.ParseAddr(strings.Trim(vip, "[]"))
	if err != nil {
		return serviceQuery{}, fmt.Errorf("vip %q is not an address or address:port (for example 172.30.0.10, 172.30.0.10:53 or [fd02::a]:53). To search by name use service=namespace/name", vip)
	}
	return serviceQuery{addr: addr.Unmap()}, nil
}

// matches reports whether a load balancer row answers the query.
func (q serviceQuery) matches(row snapshot.LoadBalancerRow) bool {
	if q.service != "" {
		return row.ExternalIDs["k8s.ovn.org/owner"] == q.service && row.ExternalIDs["k8s.ovn.org/kind"] == "Service"
	}
	for vip := range row.VIPs {
		addrPort, err := netip.ParseAddrPort(vip)
		if err != nil {
			if addr, err := netip.ParseAddr(strings.Trim(vip, "[]")); err == nil && addr.Unmap() == q.addr && q.port == 0 {
				return true
			}
			continue
		}
		if addrPort.Addr().Unmap() == q.addr && (q.port == 0 || q.port == addrPort.Port()) {
			return true
		}
	}
	return false
}

// mergedLB gathers one load balancer over the zones that hold it.
type mergedLB struct {
	row      snapshot.LoadBalancerRow
	zones    []string
	switches map[string]bool
	routers  map[string]bool
	groups   map[string]bool
	links    []string
}

func getService(ctx context.Context, d deps, input GetServiceInput) (GetServiceOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetServiceOutput{}, err
	}
	query, err := parseServiceQuery(input.Service, input.VIP)
	if err != nil {
		return GetServiceOutput{}, err
	}

	status, zones, err := d.source.Status(ctx)
	if errors.Is(err, ErrNodesUnknown) {
		return GetServiceOutput{}, errors.New("this collector cannot read across zones because it has no list of nodes. Call list_nodes to see its state")
	}
	if err != nil {
		return GetServiceOutput{}, fmt.Errorf("the collector could not read the cluster's zones (%v). This is usually brief; retry, and if it lasts call list_nodes to see the collector's health", err)
	}
	if wanted := strings.TrimSpace(input.Node); wanted != "" {
		kept := zones[:0:0]
		names := make([]string, 0, len(zones))
		for _, zone := range zones {
			names = append(names, zone.Metadata.NodeName)
			if zone.Metadata.NodeName == wanted {
				kept = append(kept, zone)
			}
		}
		if len(kept) == 0 {
			return GetServiceOutput{}, errUnknownNode(wanted, names)
		}
		zones = kept
	}

	output := GetServiceOutput{
		Services:      []string{},
		LoadBalancers: []ServiceLoadBalancer{},
		ZonesSearched: len(zones),
		ZonesCarrying: []string{},
		Warnings:      warningsOf(status.Warnings),
		ConsoleLink:   d.links.clusterLogical(),
		NotCovered:    "OVN's load balancer rows only: not the Service and EndpointSlice objects, and not what the host does for NodePort or external traffic before it reaches OVN. A node's interfaces and bridges are on its physical view in the console (" + strings.Replace(d.links.nodePhysical("NODE"), "NODE", "{node}", 1) + ").",
	}

	merged := map[string]*mergedLB{}
	searched := 0
	for _, zone := range zones {
		node, db := zone.Metadata.NodeName, zone.Database
		if db == nil || db.LoadBalancers == nil {
			output.Warnings = append(output.Warnings, Warning{Code: "SERVICES_NOT_COLLECTED", Message: fmt.Sprintf("the snapshot of node %s's zone has no load balancer tables, so it was not searched", node)})
			continue
		}
		searched++
		attachments := newLBAttachments(db)
		carries := false
		for _, row := range db.LoadBalancers {
			if !query.matches(row) {
				continue
			}
			carries = true
			key := lbKey(row)
			entry := merged[key]
			if entry == nil {
				entry = &mergedLB{row: row, switches: map[string]bool{}, routers: map[string]bool{}, groups: map[string]bool{}}
				merged[key] = entry
			}
			entry.zones = append(entry.zones, node)
			switches, routers, groups := attachments.of(row.UUID)
			for _, name := range switches {
				entry.switches[name] = true
			}
			for _, name := range routers {
				entry.routers[name] = true
			}
			for _, name := range groups {
				entry.groups[name] = true
			}
			filter := row.ExternalIDs["k8s.ovn.org/owner"]
			switch {
			case len(switches) > 0:
				entry.links = append(entry.links, d.links.constructTab(node, constructKindSwitch, switches[0], constructTabServices, filter, ""))
			case len(routers) > 0:
				entry.links = append(entry.links, d.links.constructTab(node, constructKindRouter, routers[0], constructTabServices, filter, ""))
			}
		}
		if carries {
			output.ZonesCarrying = append(output.ZonesCarrying, node)
		} else {
			output.ZonesMissing = append(output.ZonesMissing, node)
		}
	}
	output.ZonesSearched = searched

	if len(merged) == 0 {
		if searched == 0 {
			return GetServiceOutput{}, fmt.Errorf("no zone snapshot with load balancer tables was available, so %s could not be looked up. Call list_nodes to see each zone's health and warnings", query)
		}
		if query.service != "" {
			return GetServiceOutput{}, fmt.Errorf("no OVN load balancer belongs to %s in the %d zones searched. Check the namespace and name (call find with part of the name: it does not search load balancers by name, but finds the Service's pods). A headless Service (clusterIP None) and a Service of type ExternalName have no load balancer", query, searched)
		}
		return GetServiceOutput{}, fmt.Errorf("no OVN load balancer has %s in the %d zones searched. Call find with the address to see whether a pod, a router port or a NAT rule holds it instead", query, searched)
	}

	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(a, b int) bool {
		x, y := merged[keys[a]].row, merged[keys[b]].row
		if x.Name != y.Name {
			return x.Name < y.Name
		}
		return keys[a] < keys[b]
	})

	noBackends, unapplied := 0, 0
	for _, key := range keys {
		entry := merged[key]
		if owner := entry.row.ExternalIDs["k8s.ovn.org/owner"]; owner != "" && !slices.Contains(output.Services, owner) {
			output.Services = append(output.Services, owner)
		}
		for _, backends := range entry.row.VIPs {
			if strings.TrimSpace(backends) == "" {
				noBackends++
			}
		}
		if len(entry.switches)+len(entry.routers) == 0 {
			unapplied++
		}
		if len(entry.links) > 0 && output.ConsoleLink == d.links.clusterLogical() {
			output.ConsoleLink = entry.links[0]
		}
	}
	sort.Strings(output.Services)
	output.Total = len(keys)
	output.Summary = fmt.Sprintf("%d load balancers for %s in %d of %d zones searched.", len(keys), query, len(output.ZonesCarrying), searched)
	if noBackends > 0 {
		output.Summary += fmt.Sprintf(" %d VIP entries have no backend: traffic to them is refused.", noBackends)
	}
	if unapplied > 0 {
		output.Summary += fmt.Sprintf(" %d load balancers are applied by no switch or router.", unapplied)
	}

	window, err := paginate(len(keys), input.Limit, input.Offset, serviceDefaultLimit, serviceMaxLimit)
	if err != nil {
		return GetServiceOutput{}, err
	}
	output.More = window.more("load balancers", "pass node=NAME for one node's view")
	shown := serviceNamesShown
	if detailed {
		shown = -1
	}
	for _, key := range keys[window.start:window.end] {
		entry := merged[key]
		row := entry.row
		lb := ServiceLoadBalancer{
			Name:        row.Name,
			Service:     row.ExternalIDs["k8s.ovn.org/owner"],
			Protocol:    labelOr(row.Protocol, "tcp"),
			VIPs:        make([]ServiceVIP, 0, len(row.VIPs)),
			ZoneCount:   len(entry.zones),
			Zones:       firstNames(entry.zones, shown),
			SwitchCount: len(entry.switches),
			Switches:    firstNames(setNames(entry.switches), shown),
			RouterCount: len(entry.routers),
			Routers:     firstNames(setNames(entry.routers), shown),
			Groups:      setNames(entry.groups),
		}
		if lb.SwitchCount+lb.RouterCount == 0 {
			lb.Note = "No switch or router applies this load balancer in the zones searched, so it has no effect there."
		}
		vips := make([]string, 0, len(row.VIPs))
		for vip := range row.VIPs {
			vips = append(vips, vip)
		}
		sort.Strings(vips)
		for _, vip := range vips {
			backends := splitBackends(row.VIPs[vip])
			lb.VIPs = append(lb.VIPs, ServiceVIP{VIP: vip, BackendCount: len(backends), Backends: firstNames(backends, shown)})
		}
		if detailed {
			lb.Options = row.Options
			lb.ConsoleLinks = entry.links
		}
		output.LoadBalancers = append(output.LoadBalancers, lb)
	}
	return output, nil
}

// lbKey identifies a load balancer across zones: the same name, protocol
// and VIP table is the same load balancer, whatever UUID each zone gave it.
// Rows that differ stay apart, so a zone out of step shows.
func lbKey(row snapshot.LoadBalancerRow) string {
	vips := make([]string, 0, len(row.VIPs))
	for vip, backends := range row.VIPs {
		vips = append(vips, vip+"="+backends)
	}
	sort.Strings(vips)
	return row.Name + "\x00" + row.Protocol + "\x00" + strings.Join(vips, "\x00")
}

func splitBackends(stored string) []string {
	backends := []string{}
	for _, backend := range strings.Split(stored, ",") {
		if backend = strings.TrimSpace(backend); backend != "" {
			backends = append(backends, backend)
		}
	}
	return backends
}

func setNames(set map[string]bool) []string {
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// firstNames is the first limit names, never nil; a negative limit is all.
func firstNames(names []string, limit int) []string {
	if limit >= 0 && len(names) > limit {
		names = names[:limit]
	}
	return append([]string{}, names...)
}

// lbAttachments answers, for one zone, which switches and routers apply a
// load balancer: directly, or through a load balancer group.
type lbAttachments struct {
	switches map[string][]string // load balancer uuid -> switch names
	routers  map[string][]string
	groups   map[string][]string // load balancer uuid -> group names
}

func newLBAttachments(db *snapshot.LogicalDatabase) *lbAttachments {
	a := &lbAttachments{switches: map[string][]string{}, routers: map[string][]string{}, groups: map[string][]string{}}
	members := map[string][]string{} // group uuid -> load balancer uuids
	for _, group := range db.LoadBalancerGroups {
		members[group.UUID] = group.LoadBalancerUUIDs
		for _, uuid := range group.LoadBalancerUUIDs {
			a.groups[uuid] = append(a.groups[uuid], group.Name)
		}
	}
	attach := func(into map[string][]string, name string, direct, groups []string) {
		seen := map[string]bool{}
		add := func(uuid string) {
			if !seen[uuid] {
				seen[uuid] = true
				into[uuid] = append(into[uuid], name)
			}
		}
		for _, uuid := range direct {
			add(uuid)
		}
		for _, group := range groups {
			for _, uuid := range members[group] {
				add(uuid)
			}
		}
	}
	for _, row := range db.LogicalSwitches {
		attach(a.switches, row.Name, row.LoadBalancerUUIDs, row.LoadBalancerGroupUUIDs)
	}
	for _, row := range db.LogicalRouters {
		attach(a.routers, row.Name, row.LoadBalancerUUIDs, row.LoadBalancerGroupUUIDs)
	}
	return a
}

func (a *lbAttachments) of(uuid string) (switches, routers, groups []string) {
	switches, routers, groups = slices.Clone(a.switches[uuid]), slices.Clone(a.routers[uuid]), slices.Clone(a.groups[uuid])
	sort.Strings(switches)
	sort.Strings(routers)
	sort.Strings(groups)
	return switches, routers, groups
}
