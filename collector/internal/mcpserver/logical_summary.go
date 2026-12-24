package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	summaryDefaultLimit = 20
	summaryMaxLimit     = 100
)

// The external_ids ovn-kubernetes stamps on a user-defined network's
// switches and routers, beside k8s.ovn.org/network.
const (
	externalIDTopology = "k8s.ovn.org/topology"
	externalIDRole     = "k8s.ovn.org/role"
)

// LogicalSummaryInput is get_logical_summary's arguments.
type LogicalSummaryInput struct {
	Node           string `json:"node" jsonschema:"Node whose zone to summarise, exactly as list_nodes names it"`
	Network        string `json:"network,omitempty" jsonschema:"Return only this network, by the name the summary reports it under (default, or a user-defined network's OVN name such as cluster_udn_tenant-a)"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per network its routers and switches with port, NAT and static route counts. detailed: adds each switch's subnet and port types, each router's NAT types, console links per construct, bridge mappings and the snapshot resource URI, which only a client connected to the collector directly (no MCP gateway) can read"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most networks to return. Default 20, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Networks to skip, for the next page. The default network is first, then the others by name"`
}

// LogicalSummaryOutput is get_logical_summary's answer.
type LogicalSummaryOutput struct {
	Node               string           `json:"node"`
	SourceHealth       string           `json:"sourceHealth" jsonschema:"healthy (read live) or degraded (a cache entry or placeholder stands in; see warnings)"`
	SnapshotAgeSeconds int64            `json:"snapshotAgeSeconds" jsonschema:"Seconds since the zone's snapshot was taken"`
	GeneratedAt        string           `json:"generatedAt,omitempty" jsonschema:"When the zone's snapshot was taken (RFC 3339)"`
	OVNVersion         string           `json:"ovnVersion,omitempty"`
	Warnings           []Warning        `json:"warnings,omitempty" jsonschema:"The zone's collector warnings. Any warning here qualifies everything below"`
	Totals             SummaryCounts    `json:"totals" jsonschema:"Rows in the zone's whole northbound database, every network together"`
	NetworkCount       int              `json:"networkCount" jsonschema:"Networks with a switch or router in this zone, before paging and filtering"`
	Networks           []NetworkSummary `json:"networks" jsonschema:"The zone's switches and routers grouped by network"`
	BridgeMappings     []BridgeMapping  `json:"bridgeMappings,omitempty" jsonschema:"The node's localnet-to-OVS-bridge mappings (detailed only). A localnet switch works on this node only if its physical network name is mapped here"`
	More               string           `json:"more,omitempty" jsonschema:"Present when networks were left out: how to get them"`
	ConsoleLink        string           `json:"consoleLink" jsonschema:"OVN Recon's logical topology page for this node: an absolute URL when the collector knows the console's address, else a path under the console URL"`
	SnapshotResource   string           `json:"snapshotResource,omitempty" jsonschema:"URI of the resource holding this zone's raw snapshot (detailed only). See resourceNote for who can read it"`
	ResourceNote       string           `json:"resourceNote,omitempty" jsonschema:"Who can read snapshotResource, and which tools to use instead (detailed only)"`
	NotCovered         string           `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// SummaryCounts counts northbound rows, for a zone or for one network.
type SummaryCounts struct {
	Routers      int `json:"routers"`
	Switches     int `json:"switches"`
	SwitchPorts  int `json:"switchPorts"`
	RouterPorts  int `json:"routerPorts"`
	NATs         int `json:"nats"`
	StaticRoutes int `json:"staticRoutes"`
}

// NetworkSummary is one network's constructs in a zone.
type NetworkSummary struct {
	Network  string          `json:"network" jsonschema:"default for the cluster default network, else the OVN network name ovn-kubernetes gives a user-defined network: cluster_udn_<name> for a ClusterUserDefinedNetwork, <namespace>_<name> for a UserDefinedNetwork"`
	Topology string          `json:"topology,omitempty" jsonschema:"layer2, layer3 or localnet, for a user-defined network"`
	Role     string          `json:"role,omitempty" jsonschema:"primary or secondary, for a user-defined network"`
	Counts   SummaryCounts   `json:"counts" jsonschema:"This network's constructs in this zone, and the ports, NAT rules and static routes they hold"`
	Routers  []RouterSummary `json:"routers"`
	Switches []SwitchSummary `json:"switches"`
}

// RouterSummary is one logical router.
type RouterSummary struct {
	Name         string         `json:"name"`
	Ports        int            `json:"ports"`
	NATs         int            `json:"nats"`
	StaticRoutes int            `json:"staticRoutes"`
	NATsByType   map[string]int `json:"natsByType,omitempty" jsonschema:"NAT rules by type: snat, dnat, dnat_and_snat (detailed only)"`
	ConsoleLink  string         `json:"consoleLink,omitempty" jsonschema:"This router's page in OVN Recon (detailed only)"`
}

// SwitchSummary is one logical switch.
type SwitchSummary struct {
	Name        string         `json:"name"`
	Ports       int            `json:"ports"`
	Subnet      string         `json:"subnet,omitempty" jsonschema:"The switch's subnet, when OVN allocates addresses on it (detailed only)"`
	PortsByType map[string]int `json:"portsByType,omitempty" jsonschema:"Ports by OVN port type (detailed only): vif is a pod or VM interface, router a link to a logical router, localnet a link to a physical network, remote a port whose workload is on another node"`
	ConsoleLink string         `json:"consoleLink,omitempty" jsonschema:"This switch's page in OVN Recon (detailed only)"`
}

// BridgeMapping is one localnet-to-bridge mapping on the node.
type BridgeMapping struct {
	Localnet string `json:"localnet" jsonschema:"Physical network name localnet ports refer to"`
	Bridge   string `json:"bridge" jsonschema:"OVS bridge on the node"`
}

const logicalSummaryDescription = `Summarise one node's OVN zone: its logical routers and switches grouped by network, with port, NAT and static route counts. Use it to see which networks reach a node and how they are built there, before looking at any one construct.

The default network is first (ovn_cluster_router, the node's gateway router GR_<node>, the node switch, join and transit switches). Each user-defined network follows with its own routers and switches. A network absent from a node's zone has nothing configured there.

Arguments: node is required (names come from list_nodes). network narrows the answer to one network. response_format "detailed" adds subnets, port types, NAT types, per-construct console links and the node's bridge mappings.

Check sourceHealth and warnings first: a degraded zone is a cached or placeholder copy. This is logical (OVN northbound) state only; it does not show physical interfaces or which pods are behind the ports. Read-only.`

func registerGetLogicalSummary(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_logical_summary",
		Title:       "Summarise a node's logical OVN topology",
		Description: logicalSummaryDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input LogicalSummaryInput) (*sdk.CallToolResult, LogicalSummaryOutput, error) {
		output, err := logicalSummary(ctx, d, input)
		return nil, output, err
	})
}

func logicalSummary(ctx context.Context, d deps, input LogicalSummaryInput) (LogicalSummaryOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return LogicalSummaryOutput{}, err
	}
	payload, err := resolveSnapshot(ctx, d.source, input.Node)
	if err != nil {
		return LogicalSummaryOutput{}, err
	}
	node := payload.Metadata.NodeName

	output := LogicalSummaryOutput{
		Node:               node,
		SourceHealth:       payload.Metadata.SourceHealth,
		SnapshotAgeSeconds: ageSeconds(d.now(), payload.Metadata.GeneratedAt),
		GeneratedAt:        timestamp(payload.Metadata.GeneratedAt),
		Warnings:           warningsOf(payload.Warnings),
		Networks:           []NetworkSummary{},
		ConsoleLink:        d.links.nodeLogical(node),
		NotCovered:         "Logical (OVN northbound) state only. Physical interfaces, bridges, VRFs and the pods behind ports are not in this answer: open the node's physical view in the console (" + d.links.nodePhysical(node) + ").",
	}
	if detailed {
		output.SnapshotResource = nodeSnapshotURI(node)
		output.ResourceNote = snapshotResourceNote
	}

	db := payload.Database
	if db == nil {
		// A placeholder snapshot: nothing to summarise, and the warnings say why.
		if strings.TrimSpace(input.Network) != "" {
			return LogicalSummaryOutput{}, fmt.Errorf("the collector has no northbound data for node %q, so network %q cannot be shown. Call list_nodes to see that zone's health and warnings", node, input.Network)
		}
		return output, nil
	}

	if db.NBGlobal != nil {
		output.OVNVersion = db.NBGlobal.Options["northd_internal_version"]
	}
	output.Totals = SummaryCounts{
		Routers:      len(db.LogicalRouters),
		Switches:     len(db.LogicalSwitches),
		SwitchPorts:  len(db.LogicalSwitchPorts),
		RouterPorts:  len(db.LogicalRouterPorts),
		NATs:         len(db.NATs),
		StaticRoutes: len(db.StaticRoutes),
	}

	networks := summariseNetworks(db, node, detailed, d.links)
	output.NetworkCount = len(networks)

	if wanted := strings.TrimSpace(input.Network); wanted != "" {
		for _, network := range networks {
			if network.Network == wanted {
				output.Networks = []NetworkSummary{network}
				break
			}
		}
		if len(output.Networks) == 0 {
			names := make([]string, 0, len(networks))
			for _, network := range networks {
				names = append(names, network.Network)
			}
			return LogicalSummaryOutput{}, fmt.Errorf("node %q's zone has no network %q. Networks there: %s. A network missing from a zone has no switch or router on that node; call get_logical_summary on another node to see where it is", node, wanted, listNames(names))
		}
	} else {
		window, err := paginate(len(networks), input.Limit, input.Offset, summaryDefaultLimit, summaryMaxLimit)
		if err != nil {
			return LogicalSummaryOutput{}, err
		}
		output.Networks = networks[window.start:window.end]
		output.More = window.more("networks", "pass network=<name> for one network")
	}

	if detailed {
		for _, mapping := range db.BridgeMappings {
			output.BridgeMappings = append(output.BridgeMappings, BridgeMapping{Localnet: mapping.Localnet, Bridge: mapping.Bridge})
		}
	}
	return output, nil
}

// summariseNetworks groups a zone's routers and switches by network: the
// default network first, the others by name; constructs by name within each.
func summariseNetworks(db *snapshot.LogicalDatabase, node string, detailed bool, links linker) []NetworkSummary {
	natType := make(map[string]string, len(db.NATs))
	for _, nat := range db.NATs {
		natType[nat.UUID] = nat.Type
	}
	portType := make(map[string]string, len(db.LogicalSwitchPorts))
	for _, port := range db.LogicalSwitchPorts {
		portType[port.UUID] = port.Type
	}

	byName := map[string]*NetworkSummary{}
	networkOf := func(externalIDs map[string]string) *NetworkSummary {
		name := snapshot.NetworkOf(externalIDs)
		network := byName[name]
		if network == nil {
			network = &NetworkSummary{Network: name, Routers: []RouterSummary{}, Switches: []SwitchSummary{}}
			byName[name] = network
		}
		if network.Topology == "" {
			network.Topology = externalIDs[externalIDTopology]
		}
		if network.Role == "" {
			network.Role = externalIDs[externalIDRole]
		}
		return network
	}

	for _, router := range db.LogicalRouters {
		network := networkOf(router.ExternalIDs)
		summary := RouterSummary{
			Name:         router.Name,
			Ports:        len(router.PortUUIDs),
			NATs:         len(router.NATUUIDs),
			StaticRoutes: len(router.StaticRouteUUIDs),
		}
		if detailed {
			summary.ConsoleLink = links.construct(node, constructKindRouter, router.Name)
			if len(router.NATUUIDs) > 0 {
				summary.NATsByType = map[string]int{}
				for _, uuid := range router.NATUUIDs {
					summary.NATsByType[labelOr(natType[uuid], "unknown")]++
				}
			}
		}
		network.Routers = append(network.Routers, summary)
		network.Counts.Routers++
		network.Counts.RouterPorts += summary.Ports
		network.Counts.NATs += summary.NATs
		network.Counts.StaticRoutes += summary.StaticRoutes
	}

	for _, logicalSwitch := range db.LogicalSwitches {
		network := networkOf(logicalSwitch.ExternalIDs)
		summary := SwitchSummary{Name: logicalSwitch.Name, Ports: len(logicalSwitch.PortUUIDs)}
		if detailed {
			summary.ConsoleLink = links.construct(node, constructKindSwitch, logicalSwitch.Name)
			summary.Subnet = logicalSwitch.OtherConfig["subnet"]
			if len(logicalSwitch.PortUUIDs) > 0 {
				summary.PortsByType = map[string]int{}
				for _, uuid := range logicalSwitch.PortUUIDs {
					// OVN's empty port type is a VIF: a pod or VM interface.
					summary.PortsByType[labelOr(portType[uuid], "vif")]++
				}
			}
		}
		network.Switches = append(network.Switches, summary)
		network.Counts.Switches++
		network.Counts.SwitchPorts += summary.Ports
	}

	networks := make([]NetworkSummary, 0, len(byName))
	for _, network := range byName {
		sort.Slice(network.Routers, func(a, b int) bool { return network.Routers[a].Name < network.Routers[b].Name })
		sort.Slice(network.Switches, func(a, b int) bool { return network.Switches[a].Name < network.Switches[b].Name })
		networks = append(networks, *network)
	}
	sort.Slice(networks, func(a, b int) bool {
		if isDefault := networks[a].Network == snapshot.DefaultNetwork; isDefault != (networks[b].Network == snapshot.DefaultNetwork) {
			return isDefault
		}
		return networks[a].Network < networks[b].Network
	})
	return networks
}

func labelOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
