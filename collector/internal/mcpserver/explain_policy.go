package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

const (
	policyDefaultLimit = 40
	policyMaxLimit     = 200
	// policyMatchPreview is how much of an ACL's match the concise format
	// shows. Most ovn-kubernetes matches are shorter.
	policyMatchPreview = 200
	// policyZoneTries caps the zones read to find a pod's own zone when no
	// node is given.
	policyZoneTries = 8
)

// The external_ids ovn-kubernetes stamps on ACLs and port groups.
const (
	externalIDOwnerType = "k8s.ovn.org/owner-type"
	externalIDOwnerName = "k8s.ovn.org/name"
	externalIDOwnerCtl  = "k8s.ovn.org/owner-controller"
)

const (
	aclFromLport = "from-lport"
	aclToLport   = "to-lport"
)

// ExplainPolicyInput is explain_policy's arguments.
type ExplainPolicyInput struct {
	Pod            string `json:"pod,omitempty" jsonschema:"The pod as namespace/name. Give this or port"`
	Port           string `json:"port,omitempty" jsonschema:"A logical switch port by its exact OVN name, as find reports it. Give this or pod"`
	Node           string `json:"node,omitempty" jsonschema:"The node the pod runs on. Optional: without it the pod is located by searching the stored zones, which costs more"`
	Direction      string `json:"direction,omitempty" jsonschema:"ingress (traffic to the pod) or egress (traffic from it). Omit for both"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): per ACL its direction, tier, priority, action, match (cut to 200 characters), owner and how it reaches the port. detailed: the whole match, what each port group and address set in it is, the ACL's name, UUID, logging and options"`
	Limit          int    `json:"limit,omitempty" jsonschema:"Most ACLs to return per port. Default 40, at most 200"`
	Offset         int    `json:"offset,omitempty" jsonschema:"ACLs to skip per port, for the next page. ACLs are in evaluation order"`
}

// ExplainPolicyOutput is explain_policy's answer.
type ExplainPolicyOutput struct {
	Node               string       `json:"node" jsonschema:"The zone the answer was read from: the node the port is bound on"`
	SourceHealth       string       `json:"sourceHealth" jsonschema:"healthy (read live) or degraded (a cache entry or placeholder stands in; see warnings)"`
	SnapshotAgeSeconds int64        `json:"snapshotAgeSeconds"`
	Warnings           []Warning    `json:"warnings,omitempty"`
	Ports              []PortPolicy `json:"ports" jsonschema:"One entry per logical switch port of the pod. A pod on a primary user-defined network has two: one on the default network and one on its own network, each with its own ACLs"`
	EvaluationOrder    string       `json:"evaluationOrder" jsonschema:"How to read the order of each port's ACLs"`
	NotCovered         string       `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// PortPolicy is the ACLs on one logical switch port.
type PortPolicy struct {
	Port        string         `json:"port"`
	Pod         string         `json:"pod,omitempty" jsonschema:"namespace/name of the pod behind the port, when it is a pod port"`
	Network     string         `json:"network"`
	Switch      string         `json:"switch"`
	Addresses   []string       `json:"addresses,omitempty" jsonschema:"The port's MAC and IP addresses as stored"`
	Summary     string         `json:"summary" jsonschema:"The result in a sentence"`
	ACLCount    int            `json:"aclCount" jsonschema:"ACLs that apply to the port in the directions asked for, before paging"`
	Counts      map[string]int `json:"counts,omitempty" jsonschema:"ACLs by direction and action, for example ingress allow-related: 3"`
	PortGroups  []PortGroupRef `json:"portGroups" jsonschema:"The port groups the port is a member of in this zone. ACLs reach it through these and through its switch"`
	ACLs        []AppliedACL   `json:"acls" jsonschema:"The ACLs, in evaluation order: egress then ingress, each by tier then priority"`
	More        string         `json:"more,omitempty" jsonschema:"Present when ACLs were left out: how to get them"`
	ConsoleLink string         `json:"consoleLink" jsonschema:"The switch's Policy tab in OVN Recon, narrowed to this port"`
}

// PortGroupRef is one port group, by the hash OVN names it with and the
// readable name ovn-kubernetes records.
type PortGroupRef struct {
	Name  string `json:"name" jsonschema:"The group's OVN name (a hash); ACL matches refer to it as @name"`
	Owner Owner  `json:"owner" jsonschema:"What the group stands for: a namespace, a NetworkPolicy, or a built-in group"`
	ACLs  int    `json:"acls" jsonschema:"ACLs attached to the group"`
}

// AppliedACL is one ACL as it applies to a port.
type AppliedACL struct {
	Policy     string   `json:"policy" jsonschema:"ingress (to the pod; OVN direction to-lport) or egress (from the pod; from-lport)"`
	Tier       int      `json:"tier" jsonschema:"Evaluated lowest first"`
	Priority   int      `json:"priority" jsonschema:"Within a tier, evaluated highest first"`
	Action     string   `json:"action" jsonschema:"allow, allow-related (allow and track the connection), allow-stateless, drop, reject, or pass (move on to the next tier)"`
	Match      string   `json:"match" jsonschema:"The OVN match expression. @name is a port group and $name an address set; detailed says what each is. Cut to 200 characters in concise"`
	Owner      Owner    `json:"owner" jsonschema:"The Kubernetes policy object, or the ovn-kubernetes built-in rule, that created the ACL"`
	Via        string   `json:"via" jsonschema:"How the ACL reaches this port: through a port group it is a member of, or set on its switch"`
	Name       string   `json:"name,omitempty" jsonschema:"The ACL's name (detailed only; often unset)"`
	References []string `json:"references,omitempty" jsonschema:"What each @port-group and $address-set in the match is (detailed only)"`
	Log        bool     `json:"log,omitempty" jsonschema:"ACL logging is on (detailed only)"`
	AfterLB    bool     `json:"afterLoadBalancing,omitempty" jsonschema:"Evaluated after load balancing, so it sees a Service's backend address, not its VIP (detailed only)"`
	UUID       string   `json:"uuid,omitempty" jsonschema:"The ACL row's UUID in this zone (detailed only)"`
}

const explainPolicyDescription = `Explain which OVN ACLs apply to a pod: the access control rules that NetworkPolicy, MultiNetworkPolicy, AdminNetworkPolicy and ovn-kubernetes itself put on the pod's logical switch port. Use it to answer "is this pod's traffic allowed?" or "which policy is dropping this?".

Give pod as namespace/name, or port as an exact logical switch port name from find. node is optional and makes the call cheaper. For each of the pod's ports it returns the port groups it belongs to and every ACL that reaches it, through those groups or set on its switch, in the order OVN evaluates them, each with its action, its match and the policy object that owns it.

Reading the answer:
- Order is per direction: lower tier first, then higher priority; the first ACL whose match fits the packet decides. evaluationOrder repeats this.
- A drop ACL owned by a namespace's default deny appears as soon as any NetworkPolicy selects the pod; the allow ACLs above it are what the policies permit.
- No ACL at all means nothing restricts the port at this layer.
- A match naming @group or $set is about peers; response_format "detailed" says what each is.

It reads one zone: under OVN interconnect a pod's ACLs live only in the database of the node it runs on. It does not evaluate a packet (trace_path walks the path between two endpoints) and does not read the Kubernetes policy objects themselves. Read-only; reads the policy section of the collector's snapshot.`

func registerExplainPolicy(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "explain_policy",
		Title:       "Explain the ACLs on a pod's port",
		Description: explainPolicyDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input ExplainPolicyInput) (*sdk.CallToolResult, ExplainPolicyOutput, error) {
		output, err := explainPolicy(ctx, d, input)
		return nil, output, err
	})
}

// portSubject is what explain_policy was asked about.
type portSubject struct {
	namespace, pod string // a pod, or
	port           string // one port by name
}

func (s portSubject) String() string {
	if s.port != "" {
		return fmt.Sprintf("port %q", s.port)
	}
	return fmt.Sprintf("pod %s/%s", s.namespace, s.pod)
}

// matches reports whether a switch port is the subject's.
func (s portSubject) matches(port snapshot.LogicalSwitchPortRow) bool {
	if s.port != "" {
		return port.Name == s.port
	}
	namespace, name, ok := podOfPort(port)
	return ok && namespace == s.namespace && name == s.pod
}

// podOfPort names the pod behind a pod port, as the collector's lookup does:
// external_ids pod=true and namespace, and the pod's name as the last
// underscore-separated part of the port name.
func podOfPort(port snapshot.LogicalSwitchPortRow) (namespace, name string, ok bool) {
	namespace = port.ExternalIDs["namespace"]
	if port.ExternalIDs["pod"] != "true" || namespace == "" {
		return "", "", false
	}
	separator := strings.LastIndex(port.Name, "_")
	if separator < 0 || separator == len(port.Name)-1 {
		return "", "", false
	}
	return namespace, port.Name[separator+1:], true
}

func parsePortSubject(pod, port string) (portSubject, error) {
	pod, port = strings.TrimSpace(pod), strings.TrimSpace(port)
	switch {
	case pod == "" && port == "":
		return portSubject{}, errors.New("give pod as namespace/name, or port as a logical switch port name. Call find with the pod's name or IP to get either")
	case pod != "" && port != "":
		return portSubject{}, errors.New("give pod or port, not both: pod covers every port of the pod, port exactly one")
	case port != "":
		return portSubject{port: port}, nil
	}
	namespace, name, found := strings.Cut(pod, "/")
	if !found || namespace == "" || name == "" || strings.Contains(name, "/") {
		return portSubject{}, fmt.Errorf("pod %q is not namespace/name (for example openshift-dns/dns-default-abcde). Call find with the pod's name to see its namespace", pod)
	}
	return portSubject{namespace: namespace, pod: name}, nil
}

func parsePolicyDirection(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case "ingress", aclToLport:
		return aclToLport, nil
	case "egress", aclFromLport:
		return aclFromLport, nil
	default:
		return "", fmt.Errorf("direction %q is not valid. Use ingress (traffic to the pod), egress (traffic from it), or omit it for both", raw)
	}
}

func explainPolicy(ctx context.Context, d deps, input ExplainPolicyInput) (ExplainPolicyOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return ExplainPolicyOutput{}, err
	}
	subject, err := parsePortSubject(input.Pod, input.Port)
	if err != nil {
		return ExplainPolicyOutput{}, err
	}
	direction, err := parsePolicyDirection(input.Direction)
	if err != nil {
		return ExplainPolicyOutput{}, err
	}
	if input.Limit < 0 || input.Offset < 0 {
		return ExplainPolicyOutput{}, fmt.Errorf("limit and offset must not be negative (got limit=%d, offset=%d). Omit both for the first page", input.Limit, input.Offset)
	}

	payload, ports, err := locatePorts(ctx, d, subject, strings.TrimSpace(input.Node))
	if err != nil {
		return ExplainPolicyOutput{}, err
	}
	node, db := payload.Metadata.NodeName, payload.Database
	if db.ACLs == nil && db.PortGroups == nil {
		return ExplainPolicyOutput{}, fmt.Errorf("the snapshot of node %q's zone holds %s but not the policy tables (ACL, Port_Group), so its ACLs cannot be listed. The snapshot may come from an older collector or a failed read: call list_nodes to see that zone's health and warnings", node, subject)
	}

	index := newPolicyIndex(db)
	output := ExplainPolicyOutput{
		Node:               node,
		SourceHealth:       payload.Metadata.SourceHealth,
		SnapshotAgeSeconds: ageSeconds(d.now(), payload.Metadata.GeneratedAt),
		Warnings:           warningsOf(payload.Warnings),
		Ports:              make([]PortPolicy, 0, len(ports)),
		EvaluationOrder:    "ACLs are listed egress (from the pod) first, then ingress (to the pod). Within a direction OVN evaluates the lowest tier first and, within a tier, the highest priority first; the first ACL whose match fits decides, except action pass, which moves on to the next tier. ovn-kubernetes uses tier 1 for AdminNetworkPolicy, tier 2 for NetworkPolicy and tier 3 for BaselineAdminNetworkPolicy, and tier 0 for its own isolation rules.",
		NotCovered:         "The ACLs OVN holds in this zone, not the Kubernetes policy objects they came from and not a verdict on any one packet. The port's physical side (its interface on the node, the bridge and uplink) is on the node's physical view in the console (" + d.links.nodePhysical(node) + ").",
	}
	for _, port := range ports {
		entry, err := index.explainPort(port, direction, detailed, input.Limit, input.Offset)
		if err != nil {
			return ExplainPolicyOutput{}, err
		}
		entry.ConsoleLink = d.links.constructTab(node, constructKindSwitch, entry.Switch, constructTabPolicy, "", port.Name)
		output.Ports = append(output.Ports, entry)
	}
	return output, nil
}

// locatePorts finds the zone that holds the subject's ports as its own (not
// as remote ports) and returns that zone's snapshot with them.
func locatePorts(ctx context.Context, d deps, subject portSubject, node string) (snapshot.LogicalTopologySnapshot, []snapshot.LogicalSwitchPortRow, error) {
	none := snapshot.LogicalTopologySnapshot{}
	candidates := []string{node}
	if node == "" {
		value := subject.port
		if value == "" {
			value = subject.pod
		}
		query, err := snapshot.ParseLookupQuery(string(snapshot.LookupKindName), value)
		if err != nil {
			return none, nil, err
		}
		response, err := lookup(ctx, d.source, query, findScanLimit)
		if err != nil {
			return none, nil, fmt.Errorf("%v. Or pass node= to read one zone directly", err)
		}
		candidates = candidates[:0]
		for _, hit := range response.Hits {
			if hit.Table != snapshot.LookupTableLogicalSwitchPort {
				continue
			}
			isSubject := hit.RowName == subject.port
			if subject.port == "" {
				isSubject = hit.Owner != nil && hit.Owner.Kind == "Pod" && hit.Owner.Namespace == subject.namespace && hit.Owner.Name == subject.pod
			}
			if isSubject && !slices.Contains(candidates, hit.Node) {
				candidates = append(candidates, hit.Node)
			}
		}
		if len(candidates) == 0 {
			return none, nil, fmt.Errorf("%s was not found in the %d zone snapshots the collector has stored. Check the spelling with find (a name search matches part of a name), or pass node= to have that node's zone read now. A pod using host networking has no logical switch port and no ACLs", subject, len(response.Zones))
		}
	}

	remoteIn := []string{}
	for index, candidate := range candidates {
		if index == policyZoneTries {
			break
		}
		payload, err := resolveSnapshot(ctx, d.source, candidate)
		if err != nil {
			return none, nil, err
		}
		if payload.Database == nil {
			if node != "" {
				return none, nil, fmt.Errorf("the collector has no northbound data for node %q, so %s cannot be looked up there. Call list_nodes to see that zone's health and warnings", candidate, subject)
			}
			continue
		}
		local := []snapshot.LogicalSwitchPortRow{}
		seen := false
		for _, port := range payload.Database.LogicalSwitchPorts {
			if !subject.matches(port) {
				continue
			}
			seen = true
			// A remote port stands for a workload on another node: its ACLs
			// are in that node's zone, not here.
			if port.Type != "remote" {
				local = append(local, port)
			}
		}
		if len(local) > 0 {
			sort.Slice(local, func(a, b int) bool { return local[a].Name < local[b].Name })
			return payload, local, nil
		}
		if seen {
			remoteIn = append(remoteIn, candidate)
		}
	}

	if node != "" && len(remoteIn) > 0 {
		return none, nil, fmt.Errorf("%s is a remote port in node %q's zone: the workload runs on another node, and its ACLs are in that node's zone. Omit node to have it located, or call find to see which zones hold it", subject, node)
	}
	if node != "" {
		return none, nil, fmt.Errorf("%s has no logical switch port in node %q's zone. Omit node to search every stored zone, or call find with the name to see where it is. A pod using host networking has no logical switch port", subject, node)
	}
	return none, nil, fmt.Errorf("%s was found only as a remote port (in %s): no stored zone holds it as its own. The zone of the node it runs on may not be collected yet; call list_nodes, or pass node= with the node the pod runs on", subject, listNames(remoteIn))
}

// policyIndex is the policy section of one zone, indexed to answer for a
// port: the groups a port is in, the switch a port is on, and rows by UUID
// and name. Building it is one pass over the port groups and ACLs.
type policyIndex struct {
	aclByUUID      map[string]*snapshot.ACLRow
	groupsOfPort   map[string][]*snapshot.PortGroupRow
	groupByName    map[string]*snapshot.PortGroupRow
	addressSetName map[string]*snapshot.AddressSetRow
	switchOfPort   map[string]*snapshot.LogicalSwitchRow
}

func newPolicyIndex(db *snapshot.LogicalDatabase) *policyIndex {
	index := &policyIndex{
		aclByUUID:      make(map[string]*snapshot.ACLRow, len(db.ACLs)),
		groupsOfPort:   map[string][]*snapshot.PortGroupRow{},
		groupByName:    make(map[string]*snapshot.PortGroupRow, len(db.PortGroups)),
		addressSetName: make(map[string]*snapshot.AddressSetRow, len(db.AddressSets)),
		switchOfPort:   make(map[string]*snapshot.LogicalSwitchRow, len(db.LogicalSwitchPorts)),
	}
	for i := range db.ACLs {
		index.aclByUUID[db.ACLs[i].UUID] = &db.ACLs[i]
	}
	for i := range db.PortGroups {
		group := &db.PortGroups[i]
		index.groupByName[group.Name] = group
		for _, port := range group.PortUUIDs {
			index.groupsOfPort[port] = append(index.groupsOfPort[port], group)
		}
	}
	for i := range db.AddressSets {
		index.addressSetName[db.AddressSets[i].Name] = &db.AddressSets[i]
	}
	for i := range db.LogicalSwitches {
		for _, port := range db.LogicalSwitches[i].PortUUIDs {
			index.switchOfPort[port] = &db.LogicalSwitches[i]
		}
	}
	return index
}

// reached is one ACL on a port with how it got there.
type reached struct {
	acl *snapshot.ACLRow
	via string
}

func (index *policyIndex) explainPort(port snapshot.LogicalSwitchPortRow, direction string, detailed bool, limit, offset int) (PortPolicy, error) {
	entry := PortPolicy{
		Port:       port.Name,
		Network:    snapshot.DefaultNetwork,
		Addresses:  port.Addresses,
		PortGroups: []PortGroupRef{},
		ACLs:       []AppliedACL{},
	}
	if namespace, name, ok := podOfPort(port); ok {
		entry.Pod = namespace + "/" + name
	}
	secondary := false
	logicalSwitch := index.switchOfPort[port.UUID]
	if logicalSwitch != nil {
		entry.Switch = logicalSwitch.Name
		entry.Network = snapshot.NetworkOf(logicalSwitch.ExternalIDs)
		secondary = logicalSwitch.ExternalIDs[externalIDRole] == "secondary"
	}

	// ACLs of the port's groups, then the ACLs set on its switch. An ACL
	// that arrives both ways is listed once, by the group.
	applied := []reached{}
	seen := map[string]bool{}
	groups := index.groupsOfPort[port.UUID]
	sort.Slice(groups, func(a, b int) bool { return groups[a].Name < groups[b].Name })
	for _, group := range groups {
		owner := ownerOf(group.ExternalIDs, secondary)
		entry.PortGroups = append(entry.PortGroups, PortGroupRef{Name: group.Name, Owner: owner, ACLs: len(group.ACLUUIDs)})
		for _, uuid := range group.ACLUUIDs {
			if acl := index.aclByUUID[uuid]; acl != nil && !seen[uuid] {
				seen[uuid] = true
				applied = append(applied, reached{acl: acl, via: "port group " + group.Name + " (" + ownerLabel(owner) + ")"})
			}
		}
	}
	if logicalSwitch != nil {
		for _, uuid := range logicalSwitch.ACLUUIDs {
			if acl := index.aclByUUID[uuid]; acl != nil && !seen[uuid] {
				seen[uuid] = true
				applied = append(applied, reached{acl: acl, via: "switch " + logicalSwitch.Name + " (applies to every port on it)"})
			}
		}
	}

	if direction != "" {
		kept := applied[:0]
		for _, item := range applied {
			if item.acl.Direction == direction {
				kept = append(kept, item)
			}
		}
		applied = kept
	}
	sort.SliceStable(applied, func(a, b int) bool {
		x, y := applied[a].acl, applied[b].acl
		if x.Direction != y.Direction {
			return x.Direction == aclFromLport
		}
		if x.Tier != y.Tier {
			return x.Tier < y.Tier
		}
		if x.Priority != y.Priority {
			return x.Priority > y.Priority
		}
		return x.UUID < y.UUID
	})

	entry.ACLCount = len(applied)
	if len(applied) > 0 {
		entry.Counts = map[string]int{}
	}
	drops := map[string]bool{}
	for _, item := range applied {
		policy := policyDirection(item.acl.Direction)
		entry.Counts[policy+" "+item.acl.Action]++
		if item.acl.Action == "drop" || item.acl.Action == "reject" {
			drops[policy] = true
		}
	}
	entry.Summary = policySummary(len(applied), len(groups), direction, drops)

	window, err := paginate(len(applied), limit, offset, policyDefaultLimit, policyMaxLimit)
	if err != nil {
		return PortPolicy{}, err
	}
	entry.More = window.more("ACLs of port "+port.Name, "pass direction=ingress or direction=egress for one side")
	for _, item := range applied[window.start:window.end] {
		acl := item.acl
		row := AppliedACL{
			Policy:   policyDirection(acl.Direction),
			Tier:     acl.Tier,
			Priority: acl.Priority,
			Action:   acl.Action,
			Match:    acl.Match,
			Owner:    ownerOf(acl.ExternalIDs, secondary),
			Via:      item.via,
		}
		if detailed {
			row.Name = acl.Name
			row.References = index.references(acl.Match, secondary)
			row.Log = acl.Log
			row.AfterLB = acl.Options["apply-after-lb"] == "true"
			row.UUID = acl.UUID
		} else if len(row.Match) > policyMatchPreview {
			row.Match = row.Match[:policyMatchPreview] + "... (cut; response_format=detailed shows it all)"
		}
		entry.ACLs = append(entry.ACLs, row)
	}
	return entry, nil
}

func policyDirection(direction string) string {
	if direction == aclFromLport {
		return "egress"
	}
	return "ingress"
}

func policySummary(acls, groups int, direction string, drops map[string]bool) string {
	scope := ""
	if direction != "" {
		scope = " for " + policyDirection(direction)
	}
	if acls == 0 {
		return fmt.Sprintf("No ACL applies to this port%s: nothing restricts it at the OVN ACL layer. It is a member of %d port groups.", scope, groups)
	}
	denied := []string{}
	for _, side := range []string{"egress", "ingress"} {
		if drops[side] {
			denied = append(denied, side)
		}
	}
	verdict := "None of them drops or rejects, so they only allow."
	if len(denied) > 0 {
		verdict = "At least one drops or rejects " + strings.Join(denied, " and ") + " traffic: what the ACLs above it in the order do not allow is refused."
	}
	return fmt.Sprintf("%d ACLs apply to this port%s, through %d port groups and its switch. %s", acls, scope, groups, verdict)
}

// ownerOf reads who created a policy row from its external_ids. secondary
// says the row's network is a secondary one, where ovn-kubernetes builds
// NetworkPolicy-typed rows from MultiNetworkPolicy objects.
func ownerOf(externalIDs map[string]string, secondary bool) Owner {
	ownerType, name := externalIDs[externalIDOwnerType], externalIDs[externalIDOwnerName]
	policyKind := "NetworkPolicy"
	if secondary {
		policyKind = "MultiNetworkPolicy"
	}
	switch ownerType {
	case "":
		return Owner{Kind: "unknown", Note: "the row names no owner"}
	case "NetworkPolicy":
		// The name is namespace:policy.
		if namespace, policy, found := strings.Cut(name, ":"); found {
			return Owner{Kind: policyKind, Namespace: namespace, Name: policy}
		}
		return Owner{Kind: policyKind, Name: name}
	case "NetpolNamespace":
		return Owner{Kind: policyKind, Namespace: name, Note: "the namespace's default deny, which exists once any " + policyKind + " there selects pods; not one named policy"}
	case "AdminNetworkPolicy", "BaselineAdminNetworkPolicy":
		return Owner{Kind: ownerType, Name: name}
	case "EgressFirewall":
		return Owner{Kind: ownerType, Namespace: name, Name: "default"}
	case "Namespace":
		return Owner{Kind: ownerType, Name: name, Note: "every pod of the namespace on this node"}
	default:
		return Owner{Kind: ownerType, Name: name, Note: "an ovn-kubernetes built-in rule, not a Kubernetes policy object"}
	}
}

func ownerLabel(owner Owner) string {
	label := owner.Kind
	if owner.Namespace != "" && owner.Name != "" {
		return label + " " + owner.Namespace + "/" + owner.Name
	}
	if owner.Namespace != "" {
		return "default deny of namespace " + owner.Namespace
	}
	if owner.Name != "" {
		return label + " " + owner.Name
	}
	return label
}

var (
	quotedInMatch    = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	referenceInMatch = regexp.MustCompile(`([@$])([A-Za-z_][A-Za-z0-9_.]*)`)
)

// references says what each port group (@name) and address set ($name) in a
// match is. Quoted strings (port names) are not scanned.
func (index *policyIndex) references(match string, secondary bool) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, found := range referenceInMatch.FindAllStringSubmatch(quotedInMatch.ReplaceAllString(match, `""`), -1) {
		token, sigil, name := found[0], found[1], found[2]
		if seen[token] {
			continue
		}
		seen[token] = true
		switch sigil {
		case "@":
			if group := index.groupByName[name]; group != nil {
				out = append(out, fmt.Sprintf("%s is the port group of %s, with %d ports in this zone", token, ownerLabel(ownerOf(group.ExternalIDs, secondary)), len(group.PortUUIDs)))
			} else {
				out = append(out, token+" names a port group this zone does not have")
			}
		case "$":
			if set := index.addressSetName[name]; set != nil {
				label := ownerLabel(ownerOf(set.ExternalIDs, secondary))
				if family := set.ExternalIDs["ip-family"]; family != "" {
					label += " (" + family + ")"
				}
				out = append(out, fmt.Sprintf("%s is the address set of %s, with %d addresses", token, label, len(set.Addresses)))
			} else {
				out = append(out, token+" names an address set this zone does not have")
			}
		}
	}
	return out
}
