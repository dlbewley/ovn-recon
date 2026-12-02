package mcpserver

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The plugin's findings engine is TypeScript (src/insights). These are Go
// ports of the three logical rules that read a zone snapshot and nothing else
// (docs/tasks/MCP_SERVER_PLAN.md, "Which logical rules get_findings reports in
// Go"): the same rule id, severity, summary, evidence, remedy and quiet
// conditions, so an agent and the UI report one thing under one name.
// findings_rules_test.go reads src/insights/registry.ts and fails on a rule id
// here that the plugin does not have.
//
// The rule the plugin's README states applies here too: absence of data is
// never a finding. A rule that cannot read what it needs stays quiet, and
// says why through quiet.

// The plugin's severity vocabulary (src/insights/types.ts).
const (
	severityWarning = "warning"
	severityInfo    = "info"
)

// Subject kinds: a logical switch of one zone, or the zone as a whole (the
// plugin addresses a zone as its Node).
const (
	subjectSwitch = "switch"
	subjectZone   = "zone"
)

// ruleK8sRef is the plugin's K8sRef: a Kubernetes object to look at.
type ruleK8sRef struct {
	Group     string
	Version   string
	Kind      string
	Name      string
	Namespace string
}

func ruleNodeRef(node string) ruleK8sRef {
	return ruleK8sRef{Version: "v1", Kind: "Node", Name: node}
}

// ruleSubject is what a finding is about.
type ruleSubject struct {
	Kind string // subjectSwitch or subjectZone
	Name string // the switch's name; the node's for a zone
}

type ruleEvidence struct {
	Fact   string
	Path   string
	Origin string
}

type ruleRemedy struct {
	Text   string
	Target ruleK8sRef
	Verb   string
}

// ruleFinding is the plugin's Finding, for one zone.
type ruleFinding struct {
	Key      string
	RuleID   string
	Severity string
	Node     string
	Subject  ruleSubject
	Summary  string
	Evidence []ruleEvidence
	Remedy   ruleRemedy
}

// StaticMacBindingRow is one NB Static_MAC_Binding row in the shape
// ovn-recon-e2b.7 plans to collect it. It is not in the snapshot contract
// yet, so ruleZone carries it beside the snapshot.
type StaticMacBindingRow struct {
	UUID        string
	LogicalPort string
	IP          string
	MAC         string
}

// ruleZone is what a rule reads: one zone's snapshot.
type ruleZone struct {
	Node     string
	Snapshot snapshot.LogicalTopologySnapshot
	// StaticMacBindings is nil while the collector does not send the table,
	// which is always today.
	StaticMacBindings []StaticMacBindingRow
}

// logicalRule is one ported rule.
type logicalRule struct {
	ID       string
	Severity string
	Title    string
	// quiet says why the rule cannot or must not judge this zone, or "" when
	// it can. evaluate reports nothing for a zone quiet names.
	quiet    func(ruleZone) string
	evaluate func(ruleZone) []ruleFinding
}

// goLogicalRules are the rules get_findings runs, in the order of the
// plugin's LOGICAL_RULES.
var goLogicalRules = []logicalRule{matchRefUnresolvedRule, macBindingOrphanRule, collectorDegradedRule}

// rulesNotInGo are the plugin's logical rules get_findings does not run, and
// why. The physical rules are named as a group, by the page that shows them.
var rulesNotInGo = []struct{ ID, Reason string }{
	{"lsp-down", "needs the Pods scheduled on the node, which the collector does not watch"},
	{"mnp-missing-nad", "needs the cluster's MultiNetworkPolicies and NetworkAttachmentDefinitions, which the collector does not watch"},
}

func (rule logicalRule) run(zone ruleZone) []ruleFinding {
	if rule.quiet(zone) != "" {
		return nil
	}
	return rule.evaluate(zone)
}

// zoneOrigin is the plugin's zoneOrigin: where a snapshot fact was read.
func zoneOrigin(node string) string {
	return "the northbound database of node " + node
}

func snapshotFact(node, fact, path string) ruleEvidence {
	return ruleEvidence{Fact: fact, Path: path, Origin: zoneOrigin(node)}
}

// findingKey is the plugin's findingKey (src/insights/refs.ts): rule, subject
// and scope, so the same state gives the same key in the UI and here.
func findingKey(ruleID, node string, subject ruleSubject, discriminator string) string {
	subjectKey := "k8s:/Node/" + node
	if subject.Kind == subjectSwitch {
		subjectKey = "construct:" + node + ":switch:" + subject.Name
	}
	parts := []string{ruleID, subjectKey, node, ""}
	if discriminator != "" {
		parts = append(parts, discriminator)
	}
	return strings.Join(parts, "|")
}

// ---------------------------------------------------------------------------
// collector-degraded (src/insights/rules/collectorDegraded.ts)

const (
	warningLiveProbeFailed  = "LIVE_PROBE_FAILED"
	warningSnapshotStale    = "SNAPSHOT_STALE"
	warningCollectorWarming = "COLLECTOR_WARMING"
)

func hasWarning(warnings []snapshot.Warning, code string) bool {
	return slices.ContainsFunc(warnings, func(warning snapshot.Warning) bool { return warning.Code == code })
}

// collectorDegradedRule: the node's snapshot carries LIVE_PROBE_FAILED or
// SNAPSHOT_STALE, so it is not this node's current database. Quiet while the
// same snapshot carries COLLECTOR_WARMING. One finding per zone.
var collectorDegradedRule = logicalRule{
	ID:       "collector-degraded",
	Severity: severityWarning,
	Title:    "Collector could not read OVN",
	quiet: func(zone ruleZone) string {
		if hasWarning(zone.Snapshot.Warnings, warningCollectorWarming) {
			return "the collector is warming its cache after start-up (COLLECTOR_WARMING), when a failed probe is expected"
		}
		return ""
	},
	evaluate: func(zone ruleZone) []ruleFinding {
		node := zone.Node
		degraded := []snapshot.Warning{}
		for _, warning := range zone.Snapshot.Warnings {
			if warning.Code == warningLiveProbeFailed || warning.Code == warningSnapshotStale {
				degraded = append(degraded, warning)
			}
		}
		if len(degraded) == 0 {
			return nil
		}
		showing := "a fallback snapshot from its own files, not this node's database"
		if hasWarning(degraded, warningSnapshotStale) {
			showing = "the last snapshot it collected"
			if generatedAt := zone.Snapshot.Metadata.GeneratedAt; !generatedAt.IsZero() {
				showing += ", from " + generatedAt.UTC().Format(time.RFC3339Nano)
			}
		}
		evidence := make([]ruleEvidence, 0, len(degraded))
		for _, warning := range degraded {
			evidence = append(evidence, ruleEvidence{
				Fact:   warning.Code + ": " + warning.Message,
				Path:   "warnings",
				Origin: "the collector's snapshot of node " + node,
			})
		}
		subject := ruleSubject{Kind: subjectZone, Name: node}
		return []ruleFinding{{
			Key:      findingKey("collector-degraded", node, subject, ""),
			RuleID:   "collector-degraded",
			Severity: severityWarning,
			Node:     node,
			Subject:  subject,
			Summary:  fmt.Sprintf("The collector could not read OVN on %s; this view shows %s.", node, showing),
			Evidence: evidence,
			Remedy: ruleRemedy{
				Text:   fmt.Sprintf("Check that the ovnkube-node pod on %s is running and ready, then the ovn-collector pod's log for the probe error.", node),
				Target: ruleNodeRef(node),
				Verb:   "view",
			},
		}}
	},
}

// ---------------------------------------------------------------------------
// mac-binding-orphan (src/insights/rules/macBindingOrphan.ts)

// macBindingOrphanRule: a Static_MAC_Binding names a router port the zone
// does not hold. One finding per row, on the zone.
var macBindingOrphanRule = logicalRule{
	ID:       "mac-binding-orphan",
	Severity: severityWarning,
	Title:    "Static MAC binding on a missing router port",
	quiet: func(zone ruleZone) string {
		if zone.Snapshot.Database == nil {
			return "the snapshot holds no database"
		}
		if zone.StaticMacBindings == nil {
			return "the collector does not collect Static_MAC_Binding rows yet (ovn-recon-e2b.7), so this rule cannot fire"
		}
		return ""
	},
	evaluate: func(zone ruleZone) []ruleFinding {
		node := zone.Node
		routerPorts := map[string]bool{}
		for _, port := range zone.Snapshot.Database.LogicalRouterPorts {
			routerPorts[port.Name] = true
		}
		subject := ruleSubject{Kind: subjectZone, Name: node}
		findings := []ruleFinding{}
		for _, row := range zone.StaticMacBindings {
			if routerPorts[row.LogicalPort] {
				continue
			}
			findings = append(findings, ruleFinding{
				Key:      findingKey("mac-binding-orphan", node, subject, row.UUID),
				RuleID:   "mac-binding-orphan",
				Severity: severityWarning,
				Node:     node,
				Subject:  subject,
				Summary: fmt.Sprintf("A static MAC binding for %s names router port %s, which does not exist on %s.",
					row.IP, row.LogicalPort, node),
				Evidence: []ruleEvidence{
					snapshotFact(node, fmt.Sprintf("Static_MAC_Binding %s to %s names logical_port %s.", row.IP, row.MAC, row.LogicalPort),
						fmt.Sprintf("Static_MAC_Binding[uuid=%s].logical_port", row.UUID)),
					snapshotFact(node, fmt.Sprintf("No Logical_Router_Port named %s exists in this zone.", row.LogicalPort),
						"Logical_Router_Port.name"),
				},
				Remedy: ruleRemedy{
					Text: "OVN-Kubernetes writes these bindings for its gateway routers, so one left pointing at a " +
						"removed port is a leftover it did not clean up. Look for errors in the ovnkube-controller " +
						"container of the ovnkube-node pod on " + node + ".",
					Target: ruleNodeRef(node),
					Verb:   "view",
				},
			})
		}
		return findings
	},
}

// ---------------------------------------------------------------------------
// match-ref-unresolved (src/insights/rules/matchRefUnresolved.ts)

// maxCitedACLs is how many ACLs one finding cites by name before a count
// stands for the rest.
const maxCitedACLs = 3

var (
	// Quoted strings in a match are port names, not references.
	matchQuoted    = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	matchReference = regexp.MustCompile(`([@$])([A-Za-z_][A-Za-z0-9_.]*)`)
	// OVN derives <group>_ip4 and <group>_ip6 from every port group; a match
	// names them like any address set but no Address_Set row holds them.
	implicitAddressSet = regexp.MustCompile(`^(.+)_ip[46]$`)
)

// matchRefs is the plugin's matchRefs (src/components/policyIndex.ts): the
// port groups (@name) and address sets ($name) a match names, each once, in
// order of appearance.
func matchRefs(match string) (portGroups, addressSets []string) {
	for _, found := range matchReference.FindAllStringSubmatch(matchQuoted.ReplaceAllString(match, `""`), -1) {
		if found[1] == "@" {
			if !slices.Contains(portGroups, found[2]) {
				portGroups = append(portGroups, found[2])
			}
		} else if !slices.Contains(addressSets, found[2]) {
			addressSets = append(addressSets, found[2])
		}
	}
	return portGroups, addressSets
}

// compareACLRows is the plugin's compareAcls: by direction (from-lport, then
// to-lport), then as OVN evaluates them (lower tier first, higher priority
// first), then name and uuid. Names compare by byte where the plugin uses
// the locale, which can only reorder the ACLs one finding cites.
func compareACLRows(a, b snapshot.ACLRow) int {
	order := func(direction string) int {
		switch direction {
		case "from-lport":
			return 0
		case "to-lport":
			return 1
		}
		return 2
	}
	return cmp.Or(
		cmp.Compare(order(a.Direction), order(b.Direction)),
		strings.Compare(a.Direction, b.Direction),
		cmp.Compare(a.Tier, b.Tier),
		cmp.Compare(b.Priority, a.Priority),
		strings.Compare(a.Name, b.Name),
		strings.Compare(a.UUID, b.UUID),
	)
}

// hasFullPolicySection: all three policy tables were collected. A nil slice
// is a table that was not; an empty one was collected and holds no row.
func hasFullPolicySection(db *snapshot.LogicalDatabase) bool {
	return db != nil && db.ACLs != nil && db.PortGroups != nil && db.AddressSets != nil
}

// aclsOnSwitches is the apply side of the plugin's policy index: per logical
// switch uuid, the ACLs set on the switch plus those of every port group with
// a port on it, each once, in compareACLRows order.
func aclsOnSwitches(db *snapshot.LogicalDatabase) map[string][]snapshot.ACLRow {
	aclByUUID := make(map[string]snapshot.ACLRow, len(db.ACLs))
	for _, acl := range db.ACLs {
		aclByUUID[acl.UUID] = acl
	}
	switchOfPort := map[string]string{}
	for _, logicalSwitch := range db.LogicalSwitches {
		for _, port := range logicalSwitch.PortUUIDs {
			switchOfPort[port] = logicalSwitch.UUID
		}
	}
	onSwitch := map[string]map[string]bool{}
	add := func(switchUUID string, aclUUIDs []string) {
		if onSwitch[switchUUID] == nil {
			onSwitch[switchUUID] = map[string]bool{}
		}
		for _, uuid := range aclUUIDs {
			if _, known := aclByUUID[uuid]; known {
				onSwitch[switchUUID][uuid] = true
			}
		}
	}
	for _, logicalSwitch := range db.LogicalSwitches {
		add(logicalSwitch.UUID, logicalSwitch.ACLUUIDs)
	}
	for _, group := range db.PortGroups {
		for _, port := range group.PortUUIDs {
			if switchUUID, placed := switchOfPort[port]; placed {
				add(switchUUID, group.ACLUUIDs)
			}
		}
	}
	out := make(map[string][]snapshot.ACLRow, len(onSwitch))
	for switchUUID, uuids := range onSwitch {
		rows := make([]snapshot.ACLRow, 0, len(uuids))
		for uuid := range uuids {
			rows = append(rows, aclByUUID[uuid])
		}
		slices.SortFunc(rows, compareACLRows)
		out[switchUUID] = rows
	}
	return out
}

// The external_ids ovn-kubernetes stamps on the rows it owns
// (src/components/ovnOwner.ts).
const (
	ownerControllerKey      = "k8s.ovn.org/owner-controller"
	ownerTypeKey            = "k8s.ovn.org/owner-type"
	ownerNameKey            = "k8s.ovn.org/name"
	networkControllerSuffix = "-network-controller"
)

// aclOwnerRef is the plugin's ownerTarget without a role resolver, as the
// rule calls it: the Kubernetes object behind an ACL's owner, for the owner
// types whose name format is known. A NetworkPolicy-typed owner resolves only
// on the default network; on any other the kind (NetworkPolicy or
// MultiNetworkPolicy) follows the network's role, which the rule does not
// read, so there is no target rather than a guess.
func aclOwnerRef(externalIDs map[string]string) (ruleK8sRef, bool) {
	ownerType, name := externalIDs[ownerTypeKey], externalIDs[ownerNameKey]
	switch ownerType {
	case "NetworkPolicy":
		network, isNetworkController := strings.CutSuffix(externalIDs[ownerControllerKey], networkControllerSuffix)
		colon := strings.Index(name, ":")
		if !isNetworkController || network != "default" || colon <= 0 || colon == len(name)-1 {
			return ruleK8sRef{}, false
		}
		return ruleK8sRef{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy", Namespace: name[:colon], Name: name[colon+1:]}, true
	case "Namespace", "NetpolNamespace":
		if name == "" {
			return ruleK8sRef{}, false
		}
		return ruleK8sRef{Version: "v1", Kind: "Namespace", Name: name}, true
	}
	return ruleK8sRef{}, false
}

// matchRefUnresolvedRule: an ACL's match names a port group (@name) or
// address set ($name) that does not exist in the zone. Reported on each
// switch the ACL applies on, once per missing name; an ACL that applies on no
// switch of the zone is reported on the zone. Quiet unless all three policy
// tables were collected.
var matchRefUnresolvedRule = logicalRule{
	ID:       "match-ref-unresolved",
	Severity: severityWarning,
	Title:    "ACL names a missing group or set",
	quiet: func(zone ruleZone) string {
		if zone.Snapshot.Database == nil {
			return "the snapshot holds no database"
		}
		if !hasFullPolicySection(zone.Snapshot.Database) {
			return "the zone's policy section (acls, portGroups, addressSets) was not collected, and without it every name would read as missing"
		}
		return ""
	},
	evaluate: func(zone ruleZone) []ruleFinding {
		db, node := zone.Snapshot.Database, zone.Node
		portGroups, addressSets := map[string]bool{}, map[string]bool{}
		for _, group := range db.PortGroups {
			portGroups[group.Name] = true
		}
		for _, set := range db.AddressSets {
			addressSets[set.Name] = true
		}
		unresolved := func(acl snapshot.ACLRow) []string {
			groups, sets := matchRefs(acl.Match)
			refs := []string{}
			for _, name := range groups {
				if !portGroups[name] {
					refs = append(refs, "@"+name)
				}
			}
			for _, name := range sets {
				if addressSets[name] {
					continue
				}
				if implicit := implicitAddressSet.FindStringSubmatch(name); implicit != nil && portGroups[implicit[1]] {
					continue
				}
				refs = append(refs, "$"+name)
			}
			return refs
		}
		// Missing name to the ACLs naming it, names in first-seen order.
		findingsFor := func(acls []snapshot.ACLRow, switchName string) []ruleFinding {
			order := []string{}
			naming := map[string][]snapshot.ACLRow{}
			for _, acl := range acls {
				for _, ref := range unresolved(acl) {
					if _, seen := naming[ref]; !seen {
						order = append(order, ref)
					}
					naming[ref] = append(naming[ref], acl)
				}
			}
			findings := []ruleFinding{}
			for _, ref := range order {
				findings = append(findings, matchRefFinding(node, ref, naming[ref], switchName))
			}
			return findings
		}

		findings := []ruleFinding{}
		bySwitch := aclsOnSwitches(db)
		placed := map[string]bool{}
		for _, logicalSwitch := range db.LogicalSwitches {
			acls := bySwitch[logicalSwitch.UUID]
			for _, acl := range acls {
				placed[acl.UUID] = true
			}
			findings = append(findings, findingsFor(acls, logicalSwitch.Name)...)
		}
		unplaced := []snapshot.ACLRow{}
		for _, acl := range db.ACLs {
			if !placed[acl.UUID] {
				unplaced = append(unplaced, acl)
			}
		}
		return append(findings, findingsFor(unplaced, "")...)
	},
}

func matchRefFinding(node, ref string, acls []snapshot.ACLRow, switchName string) ruleFinding {
	kind, table := "address set", "Address_Set.name"
	if strings.HasPrefix(ref, "@") {
		kind, table = "port group", "Port_Group.name"
	}
	cited := acls[:min(len(acls), maxCitedACLs)]
	evidence := []ruleEvidence{snapshotFact(node, fmt.Sprintf("No %s named %s exists in this zone.", kind, ref[1:]), table)}
	for _, acl := range cited {
		label := "ACL " + acl.UUID
		if acl.Name != "" {
			label = "ACL " + acl.Name
		}
		evidence = append(evidence, snapshotFact(node,
			fmt.Sprintf("%s (%s, priority %d) matches on %s: %s", label, acl.Direction, acl.Priority, ref, acl.Match),
			fmt.Sprintf("ACL[uuid=%s].match", acl.UUID)))
	}
	if len(acls) > len(cited) {
		evidence = append(evidence, snapshotFact(node, fmt.Sprintf("%d more ACLs here name %s.", len(acls)-len(cited), ref), ""))
	}

	subject, where := ruleSubject{Kind: subjectZone, Name: node}, "the zone of "+node
	if switchName != "" {
		subject, where = ruleSubject{Kind: subjectSwitch, Name: switchName}, "switch "+switchName
	}
	count, names, inForce := "An ACL", "names", "the ACL is"
	if len(acls) != 1 {
		count, names, inForce = fmt.Sprintf("%d ACLs", len(acls)), "name", "those ACLs are"
	}

	// Start from the ACL's owner when the external IDs name one; else the node.
	target := ruleNodeRef(node)
	for _, acl := range acls {
		if owner, ok := aclOwnerRef(acl.ExternalIDs); ok {
			target = owner
			break
		}
	}
	return ruleFinding{
		Key:      findingKey("match-ref-unresolved", node, subject, ref),
		RuleID:   "match-ref-unresolved",
		Severity: severityWarning,
		Node:     node,
		Subject:  subject,
		Summary: fmt.Sprintf("%s on %s %s %s %s, which does not exist; OVN cannot compile such a match, so %s likely not in force.",
			count, where, names, kind, ref, inForce),
		Evidence: evidence,
		Remedy: ruleRemedy{
			Text: "OVN-Kubernetes writes these ACLs together with the groups and sets they name, so a " +
				"missing name usually means it has not finished, or has failed, reconciling the policy behind them. " +
				"Look for errors about it in the ovnkube-controller container of the ovnkube-node pod on " + node + ".",
			Target: target,
			Verb:   "view",
		},
	}
}
