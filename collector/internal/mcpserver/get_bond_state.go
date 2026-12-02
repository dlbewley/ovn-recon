package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	bondsDefaultLimit = 20
	bondsMaxLimit     = 100
)

// GetBondStateInput is get_bond_state's arguments.
type GetBondStateInput struct {
	Node           string `json:"node" jsonschema:"The node whose OVS bonds to read, exactly as list_nodes names it"`
	Bond           string `json:"bond,omitempty" jsonschema:"Return only this bond, by name"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per bond its mode, LACP status, active member and each member's state. detailed: adds the delays, rebalance timer, configured primary and LACP fallback"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most bonds to return. Default 20, at most 100"`
	Offset         int    `json:"offset,omitempty" jsonschema:"Bonds to skip, for the next page"`
}

// GetBondStateOutput is get_bond_state's answer.
type GetBondStateOutput struct {
	Node         string      `json:"node"`
	Live         bool        `json:"live" jsonschema:"true only when this was read from the node just now. false means fixture or placeholder data that says nothing about the node's present state"`
	Provenance   string      `json:"provenance" jsonschema:"Where the answer came from, in a sentence. Repeat it when you report bond state"`
	SourceHealth string      `json:"sourceHealth" jsonschema:"healthy, or degraded when the live read failed"`
	GeneratedAt  string      `json:"generatedAt,omitempty" jsonschema:"When the answer was produced (RFC 3339)"`
	Warnings     []Warning   `json:"warnings,omitempty" jsonschema:"LIVE_PROBE_FAILED carries the reason a live read failed"`
	Total        int         `json:"total" jsonschema:"OVS bonds on the node, before paging and filtering"`
	Summary      string      `json:"summary" jsonschema:"The result in a sentence"`
	Bonds        []BondState `json:"bonds"`
	More         string      `json:"more,omitempty" jsonschema:"Present when bonds were left out: how to get them"`
	ConsoleLink  string      `json:"consoleLink" jsonschema:"The node's physical topology in OVN Recon, which draws each OVS bond between its members and its bridge"`
	NotCovered   string      `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// BondState is one OVS bond's runtime state.
type BondState struct {
	Name         string       `json:"name"`
	Mode         string       `json:"mode,omitempty" jsonschema:"active-backup, balance-slb or balance-tcp"`
	LACPStatus   string       `json:"lacpStatus,omitempty" jsonschema:"off (no LACP), negotiated (the switch agreed) or configured (LACP is asked for but the switch has not agreed: usually a switch-side problem)"`
	ActiveMember string       `json:"activeMember,omitempty" jsonschema:"The member currently carrying traffic for active-backup, or the active member OVS reports. Absent when none is active"`
	Health       string       `json:"health" jsonschema:"ok, or what is wrong: no active member, a member disabled, LACP not negotiated"`
	Members      []BondMember `json:"members"`
	// Detailed only.
	ActiveMemberMAC     string `json:"activeMemberMac,omitempty"`
	ConfiguredPrimary   string `json:"configuredPrimary,omitempty" jsonschema:"The member configured as primary (detailed only)"`
	LACPFallbackAB      *bool  `json:"lacpFallbackActiveBackup,omitempty" jsonschema:"Falls back to active-backup when LACP fails (detailed only)"`
	UpdelayMs           *int64 `json:"updelayMs,omitempty"`
	DowndelayMs         *int64 `json:"downdelayMs,omitempty"`
	NextRebalanceMs     *int64 `json:"nextRebalanceMs,omitempty" jsonschema:"Milliseconds to the next rebalance, for a balancing mode (detailed only)"`
	AllMembersActiveSet *bool  `json:"allMembersActive,omitempty"`
}

// BondMember is one member interface of a bond.
type BondMember struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled" jsonschema:"OVS is using the member"`
	Active    bool   `json:"active" jsonschema:"This is the active member"`
	MayEnable bool   `json:"mayEnable" jsonschema:"OVS would enable the member (carrier up, LACP agreeing). true with enabled false means it is waiting out the up delay; false means the link or LACP is down"`
}

const getBondStateDescription = `Read the runtime state of the OVS bonds on one node: for each bond inside an OVS bridge its mode, LACP status, which member is active, and whether each member interface is enabled. Use it for "is the uplink bond healthy?", "which NIC is carrying traffic?" or "did LACP come up?".

This is the one tool that reads the node at the moment of the call (the collector runs ovs-appctl bond/show there) rather than a stored snapshot, and the only one that shows runtime rather than configured state.

Reading the answer:
- Check live first. live false means the collector could not read the node, or runs without a cluster, and the bonds shown are fixture or placeholder data: do not report them as the node's state. provenance says which.
- health names what is wrong with a bond. lacpStatus "configured" means LACP is asked for and the switch has not agreed.
- No bonds on a node is normal: most nodes use a kernel bond or a single uplink, which OVS does not report here.

It covers bonds that OVS itself runs. Kernel (Linux) bonds, the bond's configuration, the bridge and the NICs are in NodeNetworkState, which this server does not read: consoleLink opens the node's physical view. Read-only; same data as the collector's GET /api/v1/ovs/bonds/{node}.`

func registerGetBondState(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_bond_state",
		Title:       "Read a node's OVS bond runtime state",
		Description: getBondStateDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetBondStateInput) (*sdk.CallToolResult, GetBondStateOutput, error) {
		output, err := getBondState(ctx, d, input)
		return nil, output, err
	})
}

func getBondState(ctx context.Context, d deps, input GetBondStateInput) (GetBondStateOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetBondStateOutput{}, err
	}
	node := strings.TrimSpace(input.Node)
	if node == "" {
		return GetBondStateOutput{}, errors.New("node is required. Call list_nodes for the node names")
	}
	// The node name is checked against the collector's own list before
	// anything is read: with a cluster, the read is an exec on that node.
	known, err := d.source.Nodes(ctx)
	switch {
	case errors.Is(err, ErrNodesUnknown):
		known = nil
	case err != nil:
		return GetBondStateOutput{}, fmt.Errorf("the collector could not list the cluster's nodes (%v), so node %q was not read. This is usually brief; retry, and if it lasts call list_nodes to see the collector's health", err, node)
	case !slices.Contains(known, node):
		return GetBondStateOutput{}, errUnknownNode(node, known)
	}

	payload, live, err := d.source.OVSBonds(ctx, node)
	if errors.Is(err, snapshot.ErrNotFound) {
		return GetBondStateOutput{}, errUnknownNode(node, known)
	}
	if err != nil {
		return GetBondStateOutput{}, fmt.Errorf("the collector could not read the OVS bonds of node %q (%v). Retry shortly; list_nodes shows whether the collector reaches that node", node, err)
	}

	output := GetBondStateOutput{
		Node:         node,
		Live:         live,
		SourceHealth: payload.Metadata.SourceHealth,
		GeneratedAt:  timestamp(payload.Metadata.GeneratedAt),
		Warnings:     warningsOf(payload.Warnings),
		Total:        len(payload.Bonds),
		Bonds:        []BondState{},
		ConsoleLink:  d.links.nodePhysical(node),
		NotCovered:   "Only bonds OVS runs, and only their runtime state. Kernel bonds, the bond's configuration, its bridge, VLANs and NICs come from NodeNetworkState, which this server does not read: open the node's physical view in the console (" + d.links.nodePhysical(node) + ").",
	}
	failed := slices.ContainsFunc(payload.Warnings, func(warning snapshot.Warning) bool { return warning.Code == "LIVE_PROBE_FAILED" })
	switch {
	case live:
		output.Provenance = "Live: read from the node with ovs-appctl bond/show at " + output.GeneratedAt + "."
	case failed:
		output.Provenance = "NOT LIVE: the read of the node failed (see warnings), and what is shown is fixture or placeholder data, not this node's present state."
	default:
		output.Provenance = "NOT LIVE: this collector runs without a cluster connection and serves fixture data. It says nothing about a real node's present state."
	}

	bonds := payload.Bonds
	if wanted := strings.TrimSpace(input.Bond); wanted != "" {
		names := make([]string, 0, len(bonds))
		kept := []snapshot.OVSBond{}
		for _, bond := range bonds {
			names = append(names, bond.Name)
			if bond.Name == wanted {
				kept = append(kept, bond)
			}
		}
		if len(kept) == 0 {
			if len(names) == 0 {
				return GetBondStateOutput{}, fmt.Errorf("node %q reports no OVS bond at all, so there is no bond %q. A kernel (Linux) bond is not an OVS bond: see the node's physical view (%s)", node, wanted, d.links.nodePhysical(node))
			}
			return GetBondStateOutput{}, fmt.Errorf("node %q has no OVS bond %q. Its OVS bonds: %s", node, wanted, listNames(names))
		}
		bonds = kept
	}

	window, err := paginate(len(bonds), input.Limit, input.Offset, bondsDefaultLimit, bondsMaxLimit)
	if err != nil {
		return GetBondStateOutput{}, err
	}
	output.More = window.more("bonds", "pass bond=NAME for one bond")
	unhealthy := 0
	for _, bond := range bonds {
		if bondHealth(bond) != "ok" {
			unhealthy++
		}
	}
	switch {
	case len(payload.Bonds) == 0:
		output.Summary = "No OVS bond on this node. That is normal where the uplink is a kernel bond or a single interface."
	case unhealthy == 0:
		output.Summary = fmt.Sprintf("%d OVS bonds, none with a problem.", len(bonds))
	default:
		output.Summary = fmt.Sprintf("%d OVS bonds, %d with a problem (see each bond's health).", len(bonds), unhealthy)
	}
	if !live {
		output.Summary = "Not live data. " + output.Summary
	}

	for _, bond := range bonds[window.start:window.end] {
		entry := BondState{
			Name:       bond.Name,
			Mode:       bond.Mode,
			LACPStatus: bond.LACPStatus,
			Health:     bondHealth(bond),
			Members:    make([]BondMember, 0, len(bond.Members)),
		}
		if bond.ActiveMember != nil {
			entry.ActiveMember = bond.ActiveMember.Name
		}
		for _, member := range bond.Members {
			entry.Members = append(entry.Members, BondMember{Name: member.Name, Enabled: member.Enabled, Active: member.Active, MayEnable: member.MayEnable})
		}
		if detailed {
			if bond.ActiveMember != nil {
				entry.ActiveMemberMAC = bond.ActiveMember.MAC
			}
			if bond.ActiveBackupPrimary != nil {
				entry.ConfiguredPrimary = *bond.ActiveBackupPrimary
			}
			entry.LACPFallbackAB = bond.LACPFallbackAB
			entry.UpdelayMs, entry.DowndelayMs, entry.NextRebalanceMs = bond.UpdelayMs, bond.DowndelayMs, bond.NextRebalanceMs
			entry.AllMembersActiveSet = bond.AllMembersActive
		}
		output.Bonds = append(output.Bonds, entry)
	}
	return output, nil
}

// bondHealth is "ok" or what is wrong with a bond, read from what OVS
// printed and nothing else.
func bondHealth(bond snapshot.OVSBond) string {
	problems := []string{}
	if bond.ActiveMember == nil {
		problems = append(problems, "no active member")
	}
	disabled := []string{}
	for _, member := range bond.Members {
		if !member.Enabled {
			disabled = append(disabled, member.Name)
		}
	}
	if len(disabled) > 0 {
		problems = append(problems, "disabled: "+strings.Join(disabled, ", "))
	}
	if bond.LACPStatus == "configured" {
		problems = append(problems, "LACP configured but not negotiated")
	}
	if len(bond.Members) == 0 {
		problems = append(problems, "no members")
	}
	if len(problems) == 0 {
		return "ok"
	}
	return strings.Join(problems, "; ")
}
