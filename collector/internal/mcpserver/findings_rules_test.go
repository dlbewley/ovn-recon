package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The rule tests mirror the Jest cases of src/insights/rules/*.test.ts, one
// Go test per Jest case, over the same snapshot captures.

// loadZone reads a snapshot fixture as one rule zone, as the Jest tests'
// loadSnapshot and logicalContext do. Each call is a fresh copy to vary.
func loadZone(t *testing.T, name string) ruleZone {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixturesDir, name+".json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var payload snapshot.LogicalTopologySnapshot
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return ruleZone{Node: payload.Metadata.NodeName, Snapshot: payload}
}

// mutatedSource is the fixture source with each zone's snapshot passed
// through mutate, for the states no capture holds.
type mutatedSource struct {
	*fixtureSource
	mutate func(node string, payload *snapshot.LogicalTopologySnapshot)
}

func (s mutatedSource) Snapshot(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	payload, err := s.fixtureSource.Snapshot(ctx, nodeName)
	if err == nil {
		s.mutate(nodeName, &payload)
	}
	return payload, err
}

func (s mutatedSource) Status(ctx context.Context) (snapshot.CollectorStatus, []snapshot.LogicalTopologySnapshot, error) {
	status, zones, err := s.fixtureSource.Status(ctx)
	for index := range zones {
		s.mutate(zones[index].Metadata.NodeName, &zones[index])
	}
	return status, zones, err
}

// ---------------------------------------------------------------------------
// The two rule lists cannot drift

var (
	registryImport   = regexp.MustCompile(`(?m)^import \{ (\w+) \} from './rules/(\w+)';`)
	registryLogical  = regexp.MustCompile(`(?s)export const LOGICAL_RULES: readonly LogicalRule\[\] = \[(.*?)\];`)
	registryIdent    = regexp.MustCompile(`\b[a-zA-Z]\w*\b`)
	ruleIDPattern    = regexp.MustCompile(`(?m)^\s+id: '([^']+)',`)
	ruleSeverity     = regexp.MustCompile(`(?m)^\s+severity: '([^']+)',`)
	ruleTitlePattern = regexp.MustCompile(`(?m)^\s+title: '([^']+)',`)
)

type pluginRule struct{ id, severity, title string }

// pluginLogicalRules reads LOGICAL_RULES out of src/insights/registry.ts and
// each rule's id, severity and title out of its file under rules/.
func pluginLogicalRules(t *testing.T) []pluginRule {
	t.Helper()
	insights := filepath.Join("..", "..", "..", "src", "insights")
	data, err := os.ReadFile(filepath.Join(insights, "registry.ts"))
	if err != nil {
		t.Fatalf("read the plugin's rule registry: %v", err)
	}
	files := map[string]string{}
	for _, match := range registryImport.FindAllStringSubmatch(string(data), -1) {
		files[match[1]] = match[2]
	}
	block := registryLogical.FindStringSubmatch(string(data))
	if block == nil {
		t.Fatal("LOGICAL_RULES not found in registry.ts; update this parser")
	}
	rules := []pluginRule{}
	for _, identifier := range registryIdent.FindAllString(block[1], -1) {
		file, ok := files[identifier]
		if !ok {
			t.Fatalf("LOGICAL_RULES names %s, which registry.ts does not import from ./rules; update this parser", identifier)
		}
		source, err := os.ReadFile(filepath.Join(insights, "rules", file+".ts"))
		if err != nil {
			t.Fatalf("read rule %s: %v", file, err)
		}
		id, severity, title := ruleIDPattern.FindSubmatch(source), ruleSeverity.FindSubmatch(source), ruleTitlePattern.FindSubmatch(source)
		if id == nil || severity == nil || title == nil {
			t.Fatalf("rules/%s.ts: id, severity or title not found; update this parser", file)
		}
		rules = append(rules, pluginRule{id: string(id[1]), severity: string(severity[1]), title: string(title[1])})
	}
	if len(rules) < 5 {
		t.Fatalf("read only %d logical rules from registry.ts; update this parser", len(rules))
	}
	return rules
}

// TestGoRulesAreThePluginsRules: every rule get_findings runs is a logical
// rule of the plugin with the same id, severity and title, in the plugin's
// order; and every logical rule of the plugin is either run here or named as
// not covered. A rule added to, renamed in or removed from
// src/insights/registry.ts fails here until this side is decided.
func TestGoRulesAreThePluginsRules(t *testing.T) {
	plugin := pluginLogicalRules(t)
	byID := map[string]pluginRule{}
	order := []string{}
	for _, rule := range plugin {
		byID[rule.id] = rule
		order = append(order, rule.id)
	}

	ported := []string{}
	for _, rule := range goLogicalRules {
		ported = append(ported, rule.ID)
		want, ok := byID[rule.ID]
		if !ok {
			t.Errorf("Go rule %q is not in LOGICAL_RULES of src/insights/registry.ts (%v)", rule.ID, order)
			continue
		}
		if rule.Severity != want.severity || rule.Title != want.title {
			t.Errorf("%s: Go has severity %q title %q, the plugin %q %q", rule.ID, rule.Severity, rule.Title, want.severity, want.title)
		}
	}
	notCovered := []string{}
	for _, rule := range rulesNotInGo {
		notCovered = append(notCovered, rule.ID)
		if _, ok := byID[rule.ID]; !ok {
			t.Errorf("rulesNotInGo names %q, which is not a logical rule of the plugin", rule.ID)
		}
	}
	wantOrder := []string{}
	for _, id := range order {
		switch {
		case slices.Contains(ported, id):
			wantOrder = append(wantOrder, id)
		case !slices.Contains(notCovered, id):
			t.Errorf("the plugin's logical rule %q is neither ported (goLogicalRules) nor named as not covered (rulesNotInGo)", id)
		}
	}
	if !slices.Equal(ported, wantOrder) {
		t.Errorf("Go rules run in order %v, the plugin's LOGICAL_RULES order is %v", ported, wantOrder)
	}
}

// ---------------------------------------------------------------------------
// match-ref-unresolved (matchRefUnresolved.test.ts)

// placedGroup is a port group of the zone with a member port and ACLs, and
// the switch that port is on.
func placedGroup(t *testing.T, zone ruleZone) (snapshot.PortGroupRow, snapshot.LogicalSwitchRow) {
	t.Helper()
	db := zone.Snapshot.Database
	for _, group := range db.PortGroups {
		if len(group.PortUUIDs) == 0 || len(group.ACLUUIDs) == 0 {
			continue
		}
		for _, logicalSwitch := range db.LogicalSwitches {
			if slices.Contains(logicalSwitch.PortUUIDs, group.PortUUIDs[0]) {
				return group, logicalSwitch
			}
		}
	}
	t.Fatal("no port group with a placed port and ACLs in the fixture")
	return snapshot.PortGroupRow{}, snapshot.LogicalSwitchRow{}
}

func setMatch(t *testing.T, zone ruleZone, aclUUID, match string) {
	t.Helper()
	for index := range zone.Snapshot.Database.ACLs {
		if zone.Snapshot.Database.ACLs[index].UUID == aclUUID {
			zone.Snapshot.Database.ACLs[index].Match = match
			return
		}
	}
	t.Fatalf("ACL %s not in the fixture", aclUUID)
}

func TestMatchRefUnresolvedQuietOnTheCaptureAsTaken(t *testing.T) {
	for _, name := range []string{"cnv-1", "ctrl-1"} {
		if got := matchRefUnresolvedRule.run(loadZone(t, name)); len(got) != 0 {
			t.Errorf("%s: want no finding, got %d: %s", name, len(got), got[0].Summary)
		}
	}
}

func TestMatchRefUnresolvedFiresOncePerMissingNameOnTheSwitch(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	group, logicalSwitch := placedGroup(t, zone)
	setMatch(t, zone, group.ACLUUIDs[0], "outport == @pg_gone && ip4.src == $as_gone")

	findings := matchRefUnresolvedRule.run(zone)

	refs := []string{}
	for _, finding := range findings {
		refs = append(refs, finding.Key[strings.LastIndex(finding.Key, "|")+1:])
	}
	if !slices.Equal(refs, []string{"@pg_gone", "$as_gone"}) {
		t.Fatalf("missing names = %v, want [@pg_gone $as_gone]", refs)
	}
	first := findings[0]
	if first.RuleID != "match-ref-unresolved" || first.Node != "cnv-1" || first.Subject != (ruleSubject{Kind: subjectSwitch, Name: logicalSwitch.Name}) {
		t.Errorf("finding = %+v", first)
	}
	if want := "An ACL on switch " + logicalSwitch.Name + " names port group @pg_gone, which does not exist; " +
		"OVN cannot compile such a match, so the ACL is likely not in force."; first.Summary != want {
		t.Errorf("summary = %q, want %q", first.Summary, want)
	}
	if want := "ACL[uuid=" + group.ACLUUIDs[0] + "].match"; first.Evidence[1].Path != want {
		t.Errorf("evidence[1].path = %q, want %q", first.Evidence[1].Path, want)
	}
	if first.Evidence[0].Fact != "No port group named pg_gone exists in this zone." || first.Evidence[0].Path != "Port_Group.name" ||
		first.Evidence[0].Origin != "the northbound database of node cnv-1" {
		t.Errorf("evidence[0] = %+v", first.Evidence[0])
	}
	if first.Remedy.Verb != "view" {
		t.Errorf("remedy verb = %q, want view", first.Remedy.Verb)
	}
	// The key is the plugin's findingKey for the same state.
	if want := "match-ref-unresolved|construct:cnv-1:switch:" + logicalSwitch.Name + "|cnv-1||@pg_gone"; first.Key != want {
		t.Errorf("key = %q, want %q", first.Key, want)
	}
}

func TestMatchRefUnresolvedTakesAPortGroupsOwnSetsAsResolved(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	group, _ := placedGroup(t, zone)
	setMatch(t, zone, group.ACLUUIDs[0], "ip4.src == $"+group.Name+"_ip4 || ip6.src == $"+group.Name+"_ip6")
	if got := matchRefUnresolvedRule.run(zone); len(got) != 0 {
		t.Errorf("want no finding, got %d: %s", len(got), got[0].Summary)
	}
}

func TestMatchRefUnresolvedReportsAnUnplacedACLOnTheZone(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	var empty *snapshot.PortGroupRow
	for index, group := range zone.Snapshot.Database.PortGroups {
		if len(group.PortUUIDs) == 0 && len(group.ACLUUIDs) > 0 {
			empty = &zone.Snapshot.Database.PortGroups[index]
			break
		}
	}
	if empty == nil {
		t.Fatal("no empty port group with ACLs in the fixture")
	}
	setMatch(t, zone, empty.ACLUUIDs[0], "inport == @pg_gone")

	findings := matchRefUnresolvedRule.run(zone)
	if len(findings) != 1 {
		t.Fatalf("want 1 finding, got %d", len(findings))
	}
	if findings[0].Subject != (ruleSubject{Kind: subjectZone, Name: "cnv-1"}) || !strings.Contains(findings[0].Summary, "on the zone of cnv-1 names port group @pg_gone") {
		t.Errorf("finding = %+v", findings[0])
	}
}

func TestMatchRefUnresolvedQuietWithoutThePolicySection(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	group, _ := placedGroup(t, zone)
	setMatch(t, zone, group.ACLUUIDs[0], "outport == @pg_gone")
	zone.Snapshot.Database.AddressSets = nil
	if got := matchRefUnresolvedRule.run(zone); len(got) != 0 {
		t.Errorf("want no finding without addressSets, got %d", len(got))
	}
	if reason := matchRefUnresolvedRule.quiet(zone); !strings.Contains(reason, "policy section") {
		t.Errorf("quiet reason = %q, want it to name the policy section", reason)
	}
}

// Not a Jest case: the remedy starts from the ACL's owner when its external
// IDs name one whose kind is certain, as remedyFor does.
func TestMatchRefUnresolvedRemedyStartsFromTheOwner(t *testing.T) {
	cases := []struct {
		name        string
		externalIDs map[string]string
		want        ruleK8sRef
	}{
		{"a NetworkPolicy on the default network", map[string]string{ownerControllerKey: "default-network-controller", ownerTypeKey: "NetworkPolicy", ownerNameKey: "shop:deny-all"},
			ruleK8sRef{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy", Namespace: "shop", Name: "deny-all"}},
		{"a namespace", map[string]string{ownerControllerKey: "default-network-controller", ownerTypeKey: "NetpolNamespace", ownerNameKey: "shop"},
			ruleK8sRef{Version: "v1", Kind: "Namespace", Name: "shop"}},
		// NetworkPolicy or MultiNetworkPolicy: the role is not read, so no guess.
		{"a policy on another network", map[string]string{ownerControllerKey: "cluster_udn_a-network-controller", ownerTypeKey: "NetworkPolicy", ownerNameKey: "shop:deny-all"},
			ruleNodeRef("cnv-1")},
		{"no owner", nil, ruleNodeRef("cnv-1")},
	}
	for _, c := range cases {
		zone := loadZone(t, "cnv-1")
		group, _ := placedGroup(t, zone)
		setMatch(t, zone, group.ACLUUIDs[0], "outport == @pg_gone")
		for index := range zone.Snapshot.Database.ACLs {
			if zone.Snapshot.Database.ACLs[index].UUID == group.ACLUUIDs[0] {
				zone.Snapshot.Database.ACLs[index].ExternalIDs = c.externalIDs
			}
		}
		findings := matchRefUnresolvedRule.run(zone)
		if len(findings) == 0 || findings[0].Remedy.Target != c.want {
			t.Errorf("%s: remedy target = %+v, want %+v", c.name, findings, c.want)
		}
	}
}

func TestMatchRefsSkipsQuotedNamesAndRepeats(t *testing.T) {
	groups, sets := matchRefs(`inport == "a_$not_a_set" && outport == @pg1 && ip4.src == {$as1, $as2} && ip4.dst == $as1 && inport == @pg1`)
	if !slices.Equal(groups, []string{"pg1"}) || !slices.Equal(sets, []string{"as1", "as2"}) {
		t.Errorf("matchRefs = %v %v", groups, sets)
	}
}

// ---------------------------------------------------------------------------
// mac-binding-orphan (macBindingOrphan.test.ts)

func binding(logicalPort string) StaticMacBindingRow {
	return StaticMacBindingRow{UUID: "smb-" + logicalPort, LogicalPort: logicalPort, IP: "169.254.0.4", MAC: "0a:58:a9:fe:00:04"}
}

func TestMacBindingOrphanFiresForAMissingRouterPortOnTheZone(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	zone.StaticMacBindings = []StaticMacBindingRow{binding("rtoe-GR_gone")}

	findings := macBindingOrphanRule.run(zone)
	if len(findings) != 1 {
		t.Fatalf("want 1 finding, got %d", len(findings))
	}
	finding := findings[0]
	if finding.RuleID != "mac-binding-orphan" || finding.Subject != (ruleSubject{Kind: subjectZone, Name: "cnv-1"}) {
		t.Errorf("finding = %+v", finding)
	}
	if want := "A static MAC binding for 169.254.0.4 names router port rtoe-GR_gone, which does not exist on cnv-1."; finding.Summary != want {
		t.Errorf("summary = %q, want %q", finding.Summary, want)
	}
	if len(finding.Evidence) != 2 || finding.Evidence[0].Path != "Static_MAC_Binding[uuid=smb-rtoe-GR_gone].logical_port" {
		t.Errorf("evidence = %+v", finding.Evidence)
	}
}

func TestMacBindingOrphanQuietForARouterPortTheZoneHolds(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	zone.StaticMacBindings = []StaticMacBindingRow{binding(zone.Snapshot.Database.LogicalRouterPorts[0].Name)}
	if got := macBindingOrphanRule.run(zone); len(got) != 0 {
		t.Errorf("want no finding, got %d", len(got))
	}
}

func TestMacBindingOrphanQuietWhileTheTableIsNotCollected(t *testing.T) {
	zone := loadZone(t, "cnv-1")
	if got := macBindingOrphanRule.run(zone); len(got) != 0 {
		t.Errorf("want no finding, got %d", len(got))
	}
	if reason := macBindingOrphanRule.quiet(zone); !strings.Contains(reason, "Static_MAC_Binding") {
		t.Errorf("quiet reason = %q, want it to name the table", reason)
	}
}

// ---------------------------------------------------------------------------
// collector-degraded (collectorDegraded.test.ts)

var (
	probeWarning   = snapshot.Warning{Code: "LIVE_PROBE_FAILED", Message: "Live probe collection failed for node cnv-1: pod exec timed out"}
	staleWarning   = snapshot.Warning{Code: "SNAPSHOT_STALE", Message: "Serving cached snapshot generated at 2026-08-29T15:30:40Z; refresh failed"}
	warmingWarning = snapshot.Warning{Code: "COLLECTOR_WARMING", Message: "The collector is warming its snapshot cache after start-up"}
)

func withWarnings(t *testing.T, warnings ...snapshot.Warning) ruleZone {
	zone := loadZone(t, "cnv-1")
	zone.Snapshot.Warnings = warnings
	return zone
}

func TestCollectorDegradedFiresOnAFallbackCitingTheWarning(t *testing.T) {
	findings := collectorDegradedRule.run(withWarnings(t, probeWarning))
	if len(findings) != 1 {
		t.Fatalf("want 1 finding, got %d", len(findings))
	}
	finding := findings[0]
	if finding.RuleID != "collector-degraded" || finding.Subject != (ruleSubject{Kind: subjectZone, Name: "cnv-1"}) {
		t.Errorf("finding = %+v", finding)
	}
	if want := "The collector could not read OVN on cnv-1; this view shows a fallback snapshot from its own files, not this node's database."; finding.Summary != want {
		t.Errorf("summary = %q, want %q", finding.Summary, want)
	}
	if len(finding.Evidence) != 1 || finding.Evidence[0].Fact != "LIVE_PROBE_FAILED: "+probeWarning.Message ||
		finding.Evidence[0].Origin != "the collector's snapshot of node cnv-1" {
		t.Errorf("evidence = %+v", finding.Evidence)
	}
	if want := "collector-degraded|k8s:/Node/cnv-1|cnv-1|"; finding.Key != want {
		t.Errorf("key = %q, want %q", finding.Key, want)
	}
}

func TestCollectorDegradedSaysWhenItIsTheLastSnapshotCollected(t *testing.T) {
	findings := collectorDegradedRule.run(withWarnings(t, probeWarning, staleWarning))
	if len(findings) != 1 {
		t.Fatalf("want 1 finding, got %d", len(findings))
	}
	if want := "The collector could not read OVN on cnv-1; this view shows the last snapshot it collected, from 2026-08-29T15:30:40.909587Z."; findings[0].Summary != want {
		t.Errorf("summary = %q, want %q", findings[0].Summary, want)
	}
	if len(findings[0].Evidence) != 2 {
		t.Errorf("want 2 evidence lines, got %d", len(findings[0].Evidence))
	}
}

func TestCollectorDegradedQuietOnAHealthySnapshot(t *testing.T) {
	if got := collectorDegradedRule.run(loadZone(t, "cnv-1")); len(got) != 0 {
		t.Errorf("want no finding, got %d", len(got))
	}
}

func TestCollectorDegradedQuietWhileWarming(t *testing.T) {
	if got := collectorDegradedRule.run(withWarnings(t, probeWarning, staleWarning, warmingWarning)); len(got) != 0 {
		t.Errorf("want no finding while warming, got %d", len(got))
	}
}

// ---------------------------------------------------------------------------
// get_findings, through the protocol

func TestGetFindingsQuietAnswerNamesWhatRanAndWhatDidNot(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	var out GetFindingsOutput
	call(t, session, "get_findings", nil, &out)

	if out.Total != 0 || len(out.Findings) != 0 || out.ZonesEvaluated != 3 {
		t.Fatalf("total=%d findings=%d zones=%d, want 0 0 3", out.Total, len(out.Findings), out.ZonesEvaluated)
	}
	ran := map[string]RuleRun{}
	ids := []string{}
	for _, rule := range out.RulesRun {
		ran[rule.ID] = rule
		ids = append(ids, rule.ID)
	}
	if !slices.Equal(ids, []string{"match-ref-unresolved", "mac-binding-orphan", "collector-degraded"}) {
		t.Fatalf("rulesRun = %v", ids)
	}
	// Only cnv-1's capture carries the policy section.
	matchRef := ran["match-ref-unresolved"]
	if matchRef.ZonesEvaluated != 1 || len(matchRef.ZonesSkipped) != 1 || !slices.Equal(matchRef.ZonesSkipped[0].Nodes, []string{"cnv-2", "ctrl-1"}) ||
		!strings.Contains(matchRef.ZonesSkipped[0].Reason, "policy section") {
		t.Errorf("match-ref-unresolved run = %+v", matchRef)
	}
	// The table is not collected, so the rule judged no zone and says so.
	macBinding := ran["mac-binding-orphan"]
	if macBinding.ZonesEvaluated != 0 || len(macBinding.ZonesSkipped) != 1 || macBinding.ZonesSkipped[0].Count != 3 ||
		!strings.Contains(macBinding.ZonesSkipped[0].Reason, "cannot fire") {
		t.Errorf("mac-binding-orphan run = %+v", macBinding)
	}
	if degraded := ran["collector-degraded"]; degraded.ZonesEvaluated != 3 || len(degraded.ZonesSkipped) != 0 {
		t.Errorf("collector-degraded run = %+v", degraded)
	}

	notCovered := []string{}
	for _, rule := range out.RulesNotCovered {
		notCovered = append(notCovered, rule.ID)
	}
	if !slices.Equal(notCovered, []string{"lsp-down", "mnp-missing-nad"}) {
		t.Errorf("rulesNotCovered = %v", notCovered)
	}
	wantContains(t, out.Coverage, "Rules run: match-ref-unresolved, mac-binding-orphan, collector-degraded", "lsp-down and mnp-missing-nad",
		"physical and Kubernetes rule", "not a clean cluster", "/ovn-recon/findings")
}

// brokenFixtures is the fixtures with one ACL of cnv-1 naming a missing port
// group, and ctrl-1 served as a stale copy.
func brokenFixtures(t *testing.T) (mutatedSource, string) {
	t.Helper()
	zone := loadZone(t, "cnv-1")
	group, logicalSwitch := placedGroup(t, zone)
	return mutatedSource{fixtureSource: newFixtureSource(), mutate: func(node string, payload *snapshot.LogicalTopologySnapshot) {
		switch node {
		case "cnv-1":
			for index := range payload.Database.ACLs {
				if payload.Database.ACLs[index].UUID == group.ACLUUIDs[0] {
					payload.Database.ACLs[index].Match = "outport == @pg_gone"
				}
			}
		case "ctrl-1":
			payload.Warnings = []snapshot.Warning{probeWarning, staleWarning}
		}
	}}, logicalSwitch.Name
}

func TestGetFindingsReportsFindingsWithLinks(t *testing.T) {
	source, switchName := brokenFixtures(t)
	session := connect(t, source, Options{ConsoleURL: "https://console.example.com"})

	var concise GetFindingsOutput
	call(t, session, "get_findings", nil, &concise)
	if concise.Total != 2 || len(concise.Findings) != 2 {
		t.Fatalf("total=%d findings=%d, want 2 2: %+v", concise.Total, len(concise.Findings), concise.Findings)
	}
	matchRef, degraded := concise.Findings[0], concise.Findings[1]
	if matchRef.RuleID != "match-ref-unresolved" || matchRef.Severity != "warning" || matchRef.Node != "cnv-1" ||
		matchRef.Subject != (FindingSubject{Kind: "switch", Name: switchName}) ||
		matchRef.ConsoleLink != "https://console.example.com/ovn-recon/ovn/cnv-1/switch/"+switchName {
		t.Errorf("match-ref finding = %+v", matchRef)
	}
	if degraded.RuleID != "collector-degraded" || degraded.Node != "ctrl-1" || degraded.Subject != (FindingSubject{Kind: "zone", Name: "ctrl-1"}) ||
		degraded.ConsoleLink != "https://console.example.com/ovn-recon/ovn/ctrl-1" {
		t.Errorf("collector-degraded finding = %+v", degraded)
	}
	if matchRef.Evidence != nil || matchRef.Remedy != nil || matchRef.Key != "" {
		t.Errorf("concise carries detail: %+v", matchRef)
	}

	var detailed GetFindingsOutput
	call(t, session, "get_findings", map[string]any{"response_format": "detailed"}, &detailed)
	first := detailed.Findings[0]
	if len(first.Evidence) != 2 || first.Remedy == nil || first.Remedy.Verb != "view" || first.Remedy.Target.Kind == "" || first.Key == "" {
		t.Errorf("detailed finding = %+v", first)
	}
	if detailed.Findings[1].Remedy.Target != (KubernetesObject{APIVersion: "v1", Kind: "Node", Name: "ctrl-1"}) {
		t.Errorf("remedy target = %+v", detailed.Findings[1].Remedy.Target)
	}
}

func TestGetFindingsNarrowsByNodeAndSeverityAndPages(t *testing.T) {
	source, _ := brokenFixtures(t)
	session := connect(t, source, Options{})

	var one GetFindingsOutput
	call(t, session, "get_findings", map[string]any{"node": "ctrl-1"}, &one)
	if one.ZonesEvaluated != 1 || one.Total != 1 || one.Findings[0].RuleID != "collector-degraded" {
		t.Errorf("node=ctrl-1: %+v", one)
	}

	var warnings GetFindingsOutput
	call(t, session, "get_findings", map[string]any{"severity": "warning"}, &warnings)
	if warnings.Total != 2 || len(warnings.RulesRun) != 3 {
		t.Errorf("severity=warning: total=%d rules=%d", warnings.Total, len(warnings.RulesRun))
	}

	// No rule here reports at info, and the answer says that rather than
	// looking like a clean result.
	var info GetFindingsOutput
	call(t, session, "get_findings", map[string]any{"severity": "info"}, &info)
	if info.Total != 0 || len(info.RulesRun) != 0 {
		t.Errorf("severity=info: total=%d rules=%d", info.Total, len(info.RulesRun))
	}
	wantContains(t, info.Coverage, "No rule ran", `severity "info"`)

	var paged GetFindingsOutput
	call(t, session, "get_findings", map[string]any{"limit": 1}, &paged)
	if paged.Total != 2 || len(paged.Findings) != 1 {
		t.Errorf("limit=1: total=%d findings=%d", paged.Total, len(paged.Findings))
	}
	wantContains(t, paged.More, "findings 1 to 1 of 2", "offset=1", "pass node")
}

func TestGetFindingsErrorsSayWhatToDo(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})
	wantContains(t, callError(t, session, "get_findings", map[string]any{"severity": "critical"}), `"critical"`, "warning", "info")
	wantContains(t, callError(t, session, "get_findings", map[string]any{"node": "cnv-9"}), "cnv-9", "cnv-1", "list_nodes")
	wantContains(t, callError(t, session, "get_findings", map[string]any{"response_format": "full"}), "concise", "detailed")

	source.nodesErr = ErrNodesUnknown
	wantContains(t, callError(t, session, "get_findings", nil), "Pass node")
}
