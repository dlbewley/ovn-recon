package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	findDefaultLimit = 25
	findMaxLimit     = 100
	// findScanLimit is how many hits the tool asks the lookup for, so it can
	// filter and page them itself. Past it the answer says it was cut.
	findScanLimit = 2000
)

// FindInput is find's arguments.
type FindInput struct {
	Value          string `json:"value" jsonschema:"What to look for: an IP address (10.131.0.17), a MAC (0a:58:0a:83:00:11), a CIDR (10.131.0.0/23), or part of a name (a pod, namespace, switch, router or network name)"`
	Kind           string `json:"kind,omitempty" jsonschema:"ip, mac, cidr or name. Omit it and the kind is read from the value: anything that is not an address, MAC or CIDR is a name"`
	Network        string `json:"network,omitempty" jsonschema:"Keep only hits in this network, as the hits name it (default, cluster_udn_<name>, <namespace>_<name>)"`
	Node           string `json:"node,omitempty" jsonschema:"Keep only hits in this node's zone"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per hit its zone, table, row, construct, network, owner, match type and console link. detailed: adds row UUIDs, every matched value, snapshot ages and the zones searched"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most hits to return. Default 25, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Hits to skip, for the next page. Hits are ordered best match first, then by node"`
}

// FindOutput is find's answer.
type FindOutput struct {
	Kind          string             `json:"kind" jsonschema:"The kind searched for: ip, mac, cidr or name"`
	Value         string             `json:"value" jsonschema:"The value as searched, normalised"`
	Total         int                `json:"total" jsonschema:"Rows holding the value in every zone searched, before the network and node filters"`
	Matched       int                `json:"matched" jsonschema:"Rows left after the network and node filters, before paging"`
	Networks      []FindNetworkCount `json:"networks" jsonschema:"The networks the matched rows are in, with how many rows each. More than one network for one address means the address exists once per network: they are different things"`
	Note          string             `json:"note,omitempty" jsonschema:"Present when the answer needs care to read: the same address in several networks, or only containing ranges matched"`
	Hits          []FindHit          `json:"hits" jsonschema:"Every row that holds the value, best match first. Never reduced to one: the caller decides which is meant"`
	ZonesSearched int                `json:"zonesSearched" jsonschema:"Zone snapshots searched. A zone the collector has no stored snapshot of is not searched; warnings names it"`
	Zones         []FindZone         `json:"zones,omitempty" jsonschema:"The zones searched (detailed only)"`
	Warnings      []Warning          `json:"warnings,omitempty" jsonschema:"Zones that could not be searched, and why"`
	More          string             `json:"more,omitempty" jsonschema:"Present when hits were left out: how to get them"`
	NotCovered    string             `json:"notCovered" jsonschema:"What this search cannot see, and where to look instead"`
}

// FindNetworkCount is how many matched rows one network holds.
type FindNetworkCount struct {
	Network string `json:"network"`
	Hits    int    `json:"hits"`
}

// FindZone is one zone snapshot that was searched.
type FindZone struct {
	Node               string `json:"node"`
	SourceHealth       string `json:"sourceHealth"`
	SnapshotAgeSeconds int64  `json:"snapshotAgeSeconds"`
}

// FindConstruct is the switch or router a row belongs to.
type FindConstruct struct {
	Kind string `json:"kind" jsonschema:"switch or router; pass it with name and the hit's node to get_construct"`
	Name string `json:"name"`
}

// FindHit is one row holding the value, in one zone.
type FindHit struct {
	Node               string         `json:"node" jsonschema:"The zone: the node whose northbound database holds the row"`
	Table              string         `json:"table" jsonschema:"OVN northbound table: Logical_Switch, Logical_Router, Logical_Switch_Port, Logical_Router_Port, NAT, Logical_Router_Static_Route or Load_Balancer"`
	Name               string         `json:"name,omitempty" jsonschema:"The row's name; NAT rules and static routes have none"`
	Network            string         `json:"network" jsonschema:"The network the row is in: default, cluster_udn_<name> (ClusterUserDefinedNetwork) or <namespace>_<name> (UserDefinedNetwork)"`
	MatchType          string         `json:"matchType" jsonschema:"exact: the row holds the value itself. containment: the row holds a range the value falls in (a subnet, a route), so it is about the range, not the value. within: the row holds something inside the CIDR searched for. substring: the row's name contains the text"`
	MatchedField       string         `json:"matchedField" jsonschema:"The row's field that matched (addresses, networks, externalIp, logicalIp, ipPrefix, vips, name and others)"`
	MatchedValue       string         `json:"matchedValue" jsonschema:"That field's value as stored"`
	MatchedValues      []string       `json:"matchedValues,omitempty" jsonschema:"Every value of the field that matched, when more than one did (detailed only)"`
	Construct          *FindConstruct `json:"construct,omitempty" jsonschema:"The switch or router the row belongs to. Absent for a load balancer, which many attach: use get_service"`
	Owner              *Owner         `json:"owner,omitempty" jsonschema:"The Kubernetes object the row names as its owner, for example the Pod behind a switch port"`
	ConsoleLink        string         `json:"consoleLink" jsonschema:"OVN Recon's page for the row's switch or router, else for its node's logical topology"`
	RowUUID            string         `json:"rowUuid,omitempty" jsonschema:"The row's UUID in that zone's database (detailed only)"`
	SnapshotAgeSeconds *int64         `json:"snapshotAgeSeconds,omitempty" jsonschema:"Age of the zone snapshot the hit was read from (detailed only)"`
}

const findDescription = `Find where an IP address, MAC address, CIDR or name is in the cluster's OVN logical network. It searches every node zone's northbound database and returns every row that holds the value: switch ports (pods, VMs), router ports, switches and their subnets, routers, NAT rules, static routes and load balancer VIPs.

Use it first when a question starts from an address or a name ("whose is 10.131.0.17?", "where is pod web-0?", "what uses 172.30.0.10?"). Each hit names its node, table, network, the switch or router it belongs to, its Kubernetes owner when the row names one, and a console link.

Reading the answer:
- It never picks one answer. User-defined networks may reuse the same subnet, so one address can be a different pod in each network: check each hit's network, and narrow with the network argument.
- matchType matters. "exact" rows hold the value. "containment" rows hold a subnet or route the value falls inside, which says where the value would be routed, not who has it.
- No hit at all means no row of the tables above holds the value in the zones held. It does not mean the thing is absent from OVN or from the cluster: this search reads northbound rows only, and the answer's note and notCovered say what it left out and which tool reads it. An OVS bridge (br-ex, br-vmdata) or a physical network name is in a node's bridge mappings, which find does not search: call get_logical_summary with response_format=detailed and read bridgeMappings.
- No exact hit for an address means no port, router port, NAT rule or VIP in the zones held has it: it is outside the cluster, unassigned, on a node whose zone the collector does not hold, or newer than the snapshot. That is the answer; listing the ports of the switch whose subnet contains it will not find it either.
- total counts rows before the network and node filters and matched after them, so with a filter total can be larger than the hits you were given without anything being cut.
- A pod on a layer 2 network appears in every zone (as a remote port away from its own node); a pod on the default network only in its node's zone.
- Names match as case-insensitive substrings, on switch and router names, the network a switch or router is tagged with, switch port names (pods, VMs) and their namespaces only. Router ports, NAT rules, routes and load balancers are not matched by name (get_service takes a Service as namespace/name), and neither are bridges or bridge mappings.

Next steps: get_construct with a hit's node and construct for the whole switch or router; explain_policy with a pod for its ACLs; get_service for a load balancer hit.

It reads the snapshots the collector has stored and never queries the cluster, so it is cheap; a zone with no stored snapshot is listed in warnings and was not searched. Logical state only: it does not search bridge mappings, OVS bridges, host interfaces or kernel routes. Read-only; same data as the collector's GET /api/v1/lookup/{kind}/{value}.`

func registerFind(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "find",
		Title:       "Find an address or name across OVN zones",
		Description: findDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input FindInput) (*sdk.CallToolResult, FindOutput, error) {
		output, err := find(ctx, d, input)
		return nil, output, err
	})
}

// detectLookupQuery parses a value under the kind given, or under the first
// kind it is valid for: an address, a MAC, a CIDR, else a name.
func detectLookupQuery(kind, value string) (snapshot.LookupQuery, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	value = strings.TrimSpace(value)
	if value == "" {
		return snapshot.LookupQuery{}, errors.New("value is required: an IP address, a MAC address, a CIDR, or part of a name")
	}
	if kind != "" {
		query, err := snapshot.ParseLookupQuery(kind, value)
		if err != nil {
			return snapshot.LookupQuery{}, fmt.Errorf("%v. Omit kind to have it read from the value, or use kind=name to search names for this text", err)
		}
		return query, nil
	}
	for _, candidate := range []snapshot.LookupKind{snapshot.LookupKindIP, snapshot.LookupKindMAC, snapshot.LookupKindCIDR} {
		if query, err := snapshot.ParseLookupQuery(string(candidate), value); err == nil {
			return query, nil
		}
	}
	return snapshot.ParseLookupQuery(string(snapshot.LookupKindName), value)
}

// lookup runs a query against the stored zones with errors a caller can act on.
func lookup(ctx context.Context, source Source, query snapshot.LookupQuery, limit int) (snapshot.LookupResponse, error) {
	response, err := source.Lookup(ctx, query, limit)
	if errors.Is(err, ErrNodesUnknown) {
		return snapshot.LookupResponse{}, errors.New("this collector cannot search across zones because it has no list of nodes. Call list_nodes to see its state")
	}
	if err != nil {
		return snapshot.LookupResponse{}, fmt.Errorf("the collector could not list the cluster's nodes (%v). This is usually brief; retry, and if it lasts call list_nodes to see the collector's health", err)
	}
	return response, nil
}

func find(ctx context.Context, d deps, input FindInput) (FindOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return FindOutput{}, err
	}
	query, err := detectLookupQuery(input.Kind, input.Value)
	if err != nil {
		return FindOutput{}, err
	}
	response, err := lookup(ctx, d.source, query, findScanLimit)
	if err != nil {
		return FindOutput{}, err
	}

	wantNetwork, wantNode := strings.TrimSpace(input.Network), strings.TrimSpace(input.Node)
	if wantNode != "" && !slices.ContainsFunc(response.Zones, func(zone snapshot.LookupZone) bool { return zone.Node == wantNode }) {
		names := make([]string, 0, len(response.Zones))
		for _, zone := range response.Zones {
			names = append(names, zone.Node)
		}
		if len(names) == 0 {
			return FindOutput{}, fmt.Errorf("node %q was not searched: the collector has no stored zone snapshot at all. Call list_nodes to see why", wantNode)
		}
		return FindOutput{}, fmt.Errorf("node %q is not among the zones searched: %s. Node names are exact; omit node to search every zone", wantNode, listNames(names))
	}

	matched := make([]snapshot.LookupHit, 0, len(response.Hits))
	allNetworks := map[string]int{}
	for _, hit := range response.Hits {
		allNetworks[hit.Network]++
		if (wantNetwork == "" || hit.Network == wantNetwork) && (wantNode == "" || hit.Node == wantNode) {
			matched = append(matched, hit)
		}
	}
	if wantNetwork != "" && len(matched) == 0 && len(response.Hits) > 0 && allNetworks[wantNetwork] == 0 {
		names := make([]string, 0, len(allNetworks))
		for name := range allNetworks {
			names = append(names, name)
		}
		return FindOutput{}, fmt.Errorf("%s %q has no hit in network %q. It was found in: %s. Network names are exact; omit network to see every hit", query.Kind, query.Value, wantNetwork, listNames(names))
	}

	window, err := paginate(len(matched), input.Limit, input.Offset, findDefaultLimit, findMaxLimit)
	if err != nil {
		return FindOutput{}, err
	}

	now := d.now()
	output := FindOutput{
		Kind:          string(query.Kind),
		Value:         query.Value,
		Total:         response.Total,
		Matched:       len(matched),
		Networks:      countNetworks(matched),
		Hits:          make([]FindHit, 0, window.end-window.start),
		ZonesSearched: len(response.Zones),
		Warnings:      warningsOf(response.Warnings),
		More:          window.more("hits", "narrow with network=, node= or a more specific value"),
		NotCovered:    findNotCovered(query, d.links.link(consoleBasePath+"/search?q="+url.QueryEscape(query.Value))),
	}
	if response.Truncated {
		output.Note = fmt.Sprintf("The search matched %d rows and only the best %d were read. Use a more specific value. ", response.Total, len(response.Hits))
	}
	output.Note += findNote(query, matched)
	if response.Total == 0 && len(response.Zones) > 0 {
		output.Note += findNothingNote(query, len(response.Zones))
	}
	output.Note = strings.TrimSpace(output.Note)
	if len(response.Zones) == 0 && len(output.Warnings) == 0 {
		output.Note = strings.TrimSpace(output.Note + " No zone was searched: the collector serves no node. Call list_nodes.")
	}

	for _, hit := range matched[window.start:window.end] {
		entry := FindHit{
			Node:         hit.Node,
			Table:        string(hit.Table),
			Name:         hit.RowName,
			Network:      hit.Network,
			MatchType:    string(hit.MatchType),
			MatchedField: string(hit.MatchedField),
			MatchedValue: hit.MatchedValue,
			ConsoleLink:  d.links.nodeLogical(hit.Node),
		}
		if hit.Construct != nil {
			entry.Construct = &FindConstruct{Kind: string(hit.Construct.Kind), Name: hit.Construct.Name}
			entry.ConsoleLink = findLink(d.links, hit)
		}
		if hit.Owner != nil {
			entry.Owner = &Owner{Kind: hit.Owner.Kind, Namespace: hit.Owner.Namespace, Name: hit.Owner.Name}
		}
		if detailed {
			entry.RowUUID = hit.RowUUID
			entry.MatchedValues = hit.MatchedValues
			age := ageSeconds(now, hit.SnapshotGeneratedAt)
			entry.SnapshotAgeSeconds = &age
		}
		output.Hits = append(output.Hits, entry)
	}
	if detailed {
		for _, zone := range response.Zones {
			output.Zones = append(output.Zones, FindZone{Node: zone.Node, SourceHealth: zone.SourceHealth, SnapshotAgeSeconds: ageSeconds(now, zone.SnapshotGeneratedAt)})
		}
	}
	return output, nil
}

// findLink opens the hit's construct on the tab that shows the row.
func findLink(links linker, hit snapshot.LookupHit) string {
	kind, name := string(hit.Construct.Kind), hit.Construct.Name
	switch hit.Table {
	case snapshot.LookupTableLogicalSwitchPort:
		return links.constructTab(hit.Node, kind, name, constructTabPorts, "", hit.RowName)
	case snapshot.LookupTableNAT, snapshot.LookupTableStaticRoute:
		return links.constructTab(hit.Node, kind, name, constructTabRoutes, "", "")
	default:
		return links.construct(hit.Node, kind, name)
	}
}

func countNetworks(hits []snapshot.LookupHit) []FindNetworkCount {
	counts := map[string]int{}
	for _, hit := range hits {
		counts[hit.Network]++
	}
	out := make([]FindNetworkCount, 0, len(counts))
	for network, count := range counts {
		out = append(out, FindNetworkCount{Network: network, Hits: count})
	}
	sort.Slice(out, func(a, b int) bool {
		if isDefault := out[a].Network == snapshot.DefaultNetwork; isDefault != (out[b].Network == snapshot.DefaultNetwork) {
			return isDefault
		}
		return out[a].Network < out[b].Network
	})
	return out
}

// findNote says what a reader would otherwise get wrong: one address held
// in several networks, or an address nothing holds but ranges contain.
func findNote(query snapshot.LookupQuery, hits []snapshot.LookupHit) string {
	if query.Kind != snapshot.LookupKindIP && query.Kind != snapshot.LookupKindMAC {
		return ""
	}
	exact := []snapshot.LookupHit{}
	for _, hit := range hits {
		if hit.MatchType == snapshot.LookupMatchExact {
			exact = append(exact, hit)
		}
	}
	if len(hits) > 0 && len(exact) == 0 {
		return "No row holds this address itself. The hits are subnets and routes that contain it: they show where it would be routed, not who has it."
	}
	networks := countNetworks(exact)
	if len(networks) < 2 {
		return ""
	}
	names := make([]string, 0, len(networks))
	for _, network := range networks {
		names = append(names, network.Network)
	}
	return fmt.Sprintf("This %s is held in %d networks (%s). Networks may reuse addresses, so these can be different owners: do not treat them as one. Pass network= to narrow.", query.Kind, len(networks), strings.Join(names, ", "))
}

// findNameScope is every field a name search reads (LookupSearch.AddZone).
const findNameScope = "logical switch and router names, the network a switch or router is tagged with, switch port names (pods, VMs) and their namespaces"

// findBridgePointer is where the bridges a search cannot see are listed.
const findBridgePointer = "get_logical_summary with a node and response_format=detailed lists that node's bridge mappings (bridgeMappings: physical network name to OVS bridge)"

// findNotCovered says what the search did not read, whatever it found, and
// which tool or page reads it (ovn-recon-khy.15).
func findNotCovered(query snapshot.LookupQuery, consoleSearch string) string {
	text := "Logical (OVN northbound) rows only. "
	if query.Kind == snapshot.LookupKindName {
		text += "A name is matched against " + findNameScope + ", and nothing else: not router ports, NAT rules, routes or load balancers (get_service takes a Service as namespace/name). "
	}
	return text + "OVS bridges and bridge mappings are not searched: " + findBridgePointer + ". Host interfaces, kernel routes and addresses that exist only on a node are not searched: the OVN Recon console's search (" + consoleSearch + ") also searches NodeNetworkState."
}

// findNothingNote is the note of a search that matched no row. It says what
// was read and that the rest was not, so an empty answer is not taken for
// "absent from OVN": a bridge name is in the bridge mappings, which the
// lookup does not search (ovn-recon-khy.15).
func findNothingNote(query snapshot.LookupQuery, zones int) string {
	if query.Kind == snapshot.LookupKindName {
		return fmt.Sprintf("Nothing matched, and that is not evidence that %q is absent from OVN or the cluster. The search read only %s, in %d zones. If it is an OVS bridge (br-ex, br-vmdata) or a physical network name, it is in the nodes' bridge mappings, which were not searched: %s. See notCovered for the rest.", query.Value, findNameScope, zones, findBridgePointer)
	}
	return fmt.Sprintf("Nothing matched: no switch port, router port, switch subnet, NAT rule, static route or load balancer VIP in the %d zones searched holds %s. That is all that was read. It can still be outside the cluster, unassigned, on a node whose zone is not held, newer than the snapshot, or held only by a host interface, which this search does not read: see notCovered.", zones, query.Value)
}
