package mcpserver

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	listNodesDefaultLimit = 50
	listNodesMaxLimit     = 200
)

// ListNodesInput is list_nodes' arguments.
type ListNodesInput struct {
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per zone its node, health, age, OVN version, warnings with their messages, counts and console link. That is everything needed to judge a zone; detailed only adds the snapshot time, NAT and static route counts, the physical view link and the snapshot resource URI, which only a client connected to the collector directly (no MCP gateway) can read"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most zones to return. Default 50, at most 200"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Zones to skip, for the next page. Zones are ordered as the collector lists nodes"`
}

// ListNodesOutput is list_nodes' answer.
type ListNodesOutput struct {
	SourceHealth string     `json:"sourceHealth" jsonschema:"healthy when every zone was read live; degraded when any zone failed, or a cache entry or fixture stands in for one"`
	GeneratedAt  string     `json:"generatedAt" jsonschema:"When this status was assembled (RFC 3339)"`
	Total        int        `json:"total" jsonschema:"Zones the collector has a snapshot for, before paging"`
	Zones        []NodeZone `json:"zones" jsonschema:"One entry per node zone"`
	Warnings     []Warning  `json:"warnings,omitempty" jsonschema:"Warnings about the collection as a whole: a node whose zone could not be collected at all is named here and is missing from zones"`
	WarmUp       *WarmUp    `json:"warmUp,omitempty" jsonschema:"Present only while the collector warms its cache after start-up. Until done equals nodes, a degraded zone may simply not have been collected yet"`
	More         string     `json:"more,omitempty" jsonschema:"Present when zones were left out: how to get them"`
	ResourceNote string     `json:"resourceNote,omitempty" jsonschema:"Who can read the zones' snapshotResource URIs, and which tools to use instead (detailed only)"`
	NotCovered   string     `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// NodeZone is one node's zone in list_nodes.
type NodeZone struct {
	Node               string     `json:"node" jsonschema:"Node name; pass it as the node argument of other tools"`
	SourceHealth       string     `json:"sourceHealth" jsonschema:"healthy (read live) or degraded (probe failed or warned; see warnings)"`
	SnapshotAgeSeconds int64      `json:"snapshotAgeSeconds" jsonschema:"Seconds since this zone's snapshot was taken"`
	GeneratedAt        string     `json:"generatedAt,omitempty" jsonschema:"When this zone's snapshot was taken (RFC 3339)"`
	OVNVersion         string     `json:"ovnVersion,omitempty" jsonschema:"ovn-northd's internal version, when the zone reports it"`
	WarningCodes       []string   `json:"warningCodes,omitempty" jsonschema:"Codes of this zone's warnings (concise only; warnings has the same with messages)"`
	Warnings           []Warning  `json:"warnings,omitempty" jsonschema:"This zone's warnings in full: code and the collector's message"`
	Counts             ZoneCounts `json:"counts" jsonschema:"Rows in the zone's northbound database"`
	ConsoleLink        string     `json:"consoleLink" jsonschema:"OVN Recon's logical topology page for this node: an absolute URL when the collector knows the console's address, else a path under the console URL"`
	PhysicalLink       string     `json:"physicalLink,omitempty" jsonschema:"OVN Recon's physical topology page for this node (detailed only)"`
	SnapshotResource   string     `json:"snapshotResource,omitempty" jsonschema:"URI of the resource holding this zone's raw snapshot (detailed only). Large: read it only when the summary tools do not answer, and see resourceNote for who can read it"`
}

// ZoneCounts counts a zone's northbound rows.
type ZoneCounts struct {
	Switches     int  `json:"switches" jsonschema:"Logical switches"`
	Routers      int  `json:"routers" jsonschema:"Logical routers"`
	SwitchPorts  int  `json:"switchPorts" jsonschema:"Logical switch ports"`
	RouterPorts  int  `json:"routerPorts" jsonschema:"Logical router ports"`
	NATs         *int `json:"nats,omitempty" jsonschema:"NAT rules (detailed only)"`
	StaticRoutes *int `json:"staticRoutes,omitempty" jsonschema:"Static routes (detailed only)"`
}

// WarmUp is the start-up cache sweep's progress.
type WarmUp struct {
	Nodes int `json:"nodes" jsonschema:"Zones the sweep set out to collect; 0 until it has listed the nodes"`
	Done  int `json:"done" jsonschema:"Zones it has finished, whether or not the collection worked"`
}

const listNodesDescription = `List the cluster's nodes as OVN zones, with the state of the collector's snapshot of each. Call it when you need the node names other tools take, or the health of every zone at once. It is not a required first step: a tool that takes a node (get_logical_summary, get_construct, explain_policy, get_bond_state) reports that zone's sourceHealth, age and warnings itself. Do call it before trusting an answer that spans zones (find, get_service, trace_path, get_findings), which does not say how healthy each zone is.

OVN-Kubernetes runs one northbound database per node (a zone). For each zone this returns: the node, whether its snapshot was read live (sourceHealth), how old it is, the OVN version, any collector warnings, counts of logical switches, routers and ports, and a link to the node's page in the OVN Recon console plugin.

Reading the answer:
- sourceHealth "degraded" or a warning code such as LIVE_PROBE_FAILED or SNAPSHOT_STALE means the zone's data is a cached or placeholder copy, not the live database. Say so when you use it.
- A node missing from zones, with a ZONE_COLLECTION_FAILED warning naming it, could not be collected at all.
- warmUp is present only just after the collector starts; degraded zones then may only be waiting their turn.

This is logical (OVN northbound) state. It does not show physical interfaces, bridges or pods' Kubernetes objects. Read-only; same data as the collector's GET /api/v1/status.`

func registerListNodes(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "list_nodes",
		Title:       "List nodes and OVN zone health",
		Description: listNodesDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input ListNodesInput) (*sdk.CallToolResult, ListNodesOutput, error) {
		output, err := listNodes(ctx, d, input)
		return nil, output, err
	})
}

func listNodes(ctx context.Context, d deps, input ListNodesInput) (ListNodesOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return ListNodesOutput{}, err
	}

	status, zones, err := d.source.Status(ctx)
	if err != nil {
		return ListNodesOutput{}, fmt.Errorf("the collector could not list the cluster's nodes (%v). This is usually brief (the collector or the API server restarting); retry in a few seconds", err)
	}

	window, err := paginate(len(status.Zones), input.Limit, input.Offset, listNodesDefaultLimit, listNodesMaxLimit)
	if err != nil {
		return ListNodesOutput{}, err
	}

	now := d.now()
	output := ListNodesOutput{
		SourceHealth: status.Metadata.SourceHealth,
		GeneratedAt:  timestamp(status.Metadata.GeneratedAt),
		Total:        window.total,
		Zones:        make([]NodeZone, 0, window.end-window.start),
		Warnings:     warningsOf(status.Warnings),
		More:         window.more("zones", ""),
		NotCovered:   "Logical (OVN northbound) state only. Physical interfaces, bridges, VRFs and NodeNetworkState are not visible to this server: open a node's physical view in the console (" + strings.Replace(d.links.nodePhysical("NODE"), "NODE", "{node}", 1) + ").",
	}
	if detailed && window.end > window.start {
		output.ResourceNote = snapshotResourceNote
	}
	if status.WarmUp != nil {
		output.WarmUp = &WarmUp{Nodes: status.WarmUp.Nodes, Done: status.WarmUp.Done}
	}

	for index := window.start; index < window.end; index++ {
		zone := status.Zones[index]
		entry := NodeZone{
			Node:               zone.NodeName,
			SourceHealth:       zone.SourceHealth,
			SnapshotAgeSeconds: ageSeconds(now, zone.GeneratedAt),
			OVNVersion:         zone.OVNVersion,
			ConsoleLink:        d.links.nodeLogical(zone.NodeName),
		}
		// The message is why a zone is degraded, and an agent that sees only
		// the code asks again for it (ovn-recon-khy.7 evals), so both formats
		// carry it. A healthy zone has none.
		if len(zone.Warnings) > 0 {
			entry.Warnings = warningsOf(zone.Warnings)
		}
		var db *snapshot.LogicalDatabase
		if index < len(zones) {
			db = zones[index].Database
		}
		if db != nil {
			entry.Counts = ZoneCounts{
				Switches:    len(db.LogicalSwitches),
				Routers:     len(db.LogicalRouters),
				SwitchPorts: len(db.LogicalSwitchPorts),
				RouterPorts: len(db.LogicalRouterPorts),
			}
		}
		if detailed {
			entry.GeneratedAt = timestamp(zone.GeneratedAt)
			entry.PhysicalLink = d.links.nodePhysical(zone.NodeName)
			entry.SnapshotResource = nodeSnapshotURI(zone.NodeName)
			if db != nil {
				nats, staticRoutes := len(db.NATs), len(db.StaticRoutes)
				entry.Counts.NATs, entry.Counts.StaticRoutes = &nats, &staticRoutes
			}
		} else {
			entry.WarningCodes = warningCodes(zone.Warnings)
		}
		output.Zones = append(output.Zones, entry)
	}
	return output, nil
}
