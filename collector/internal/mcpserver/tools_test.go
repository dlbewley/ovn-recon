package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// Tests of the collector-native tools of ovn-recon-khy.4 over the fixture
// corpus, and over built snapshots for the states the corpus does not hold.

// ---------------------------------------------------------------- find

func TestFindAnAddressOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{ConsoleURL: "https://console.example.com"})

	var output FindOutput
	call(t, session, "find", map[string]any{"value": "10.131.0.17"}, &output)
	if output.Kind != "ip" || output.Value != "10.131.0.17" || output.ZonesSearched != 3 {
		t.Fatalf("query = %s %s over %d zones, want ip 10.131.0.17 over 3", output.Kind, output.Value, output.ZonesSearched)
	}
	if output.Total != len(output.Hits) || output.Matched != output.Total || output.More != "" {
		t.Errorf("total %d, matched %d, %d hits, more %q: want all shown", output.Total, output.Matched, len(output.Hits), output.More)
	}
	first := output.Hits[0]
	if first.Table != "Logical_Switch_Port" || first.MatchType != "exact" || first.Node != "cnv-1" || first.Network != "default" {
		t.Fatalf("best hit = %s", dump(first))
	}
	if first.Owner == nil || first.Owner.Kind != "Pod" || first.Owner.Namespace != "openshift-network-diagnostics" || first.Owner.Name != "network-check-source-5c98889859-mmc7g" {
		t.Errorf("owner = %+v, want the pod", first.Owner)
	}
	if first.Construct == nil || first.Construct.Kind != "switch" || first.Construct.Name != "cnv-1" {
		t.Errorf("construct = %+v, want switch cnv-1", first.Construct)
	}
	if want := "https://console.example.com/ovn-recon/ovn/cnv-1/switch/cnv-1?tab=ports&port=openshift-network-diagnostics_network-check-source-5c98889859-mmc7g"; first.ConsoleLink != want {
		t.Errorf("link = %s, want %s", first.ConsoleLink, want)
	}
	// Exact rows first, then the ranges that contain the address.
	sawContainment := false
	for _, hit := range output.Hits {
		if hit.MatchType == "containment" {
			sawContainment = true
		} else if sawContainment {
			t.Errorf("an %s hit follows a containment hit: %s", hit.MatchType, dump(hit))
		}
		if hit.RowUUID != "" || hit.SnapshotAgeSeconds != nil {
			t.Errorf("concise hit carries detail: %s", dump(hit))
		}
	}
	if !sawContainment {
		t.Error("want the subnets and routes containing the address among the hits")
	}
	if len(output.Networks) != 1 || output.Networks[0].Network != "default" || output.Note != "" {
		t.Errorf("networks = %+v note = %q, want default alone and no note", output.Networks, output.Note)
	}
	wantContains(t, output.NotCovered, "NodeNetworkState", "https://console.example.com/ovn-recon/search?q=10.131.0.17")

	var detailed FindOutput
	call(t, session, "find", map[string]any{"value": "10.131.0.17", "response_format": "detailed"}, &detailed)
	if detailed.Hits[0].RowUUID != "dde91c7f-9fe2-4414-a5fd-eb4ad8715c01" || detailed.Hits[0].SnapshotAgeSeconds == nil || len(detailed.Zones) != 3 {
		t.Errorf("detailed: uuid %q, age %v, %d zones", detailed.Hits[0].RowUUID, detailed.Hits[0].SnapshotAgeSeconds, len(detailed.Zones))
	}
}

func TestFindDetectsTheKind(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	for value, want := range map[string]string{
		"10.131.0.17":       "ip",
		"0A-58-0A-83-00-11": "mac",
		"10.131.0.0/23":     "cidr",
		"fd69::5":           "ip",
		"dns-default":       "name",
		"GR_cnv-1":          "name",
	} {
		var output FindOutput
		call(t, session, "find", map[string]any{"value": value, "limit": 1}, &output)
		if output.Kind != want {
			t.Errorf("find %q: kind = %s, want %s", value, output.Kind, want)
		}
	}

	var mac FindOutput
	call(t, session, "find", map[string]any{"value": "0A-58-0A-83-00-11"}, &mac)
	if mac.Value != "0a:58:0a:83:00:11" || len(mac.Hits) == 0 || mac.Hits[0].Name != "openshift-network-diagnostics_network-check-source-5c98889859-mmc7g" {
		t.Errorf("mac lookup = %s", dump(mac))
	}

	// A kind the value does not fit is an error that says how to recover.
	message := callError(t, session, "find", map[string]any{"value": "dns-default", "kind": "ip"})
	wantContains(t, message, "not an IP address", "Omit kind", "kind=name")
	wantContains(t, callError(t, session, "find", map[string]any{"value": "x", "kind": "pod"}), "valid kinds: ip, mac, cidr, name")
	wantContains(t, callError(t, session, "find", map[string]any{"value": "  "}), "value is required")
}

func TestFindPagesFiltersAndSaysHowToGetMore(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	// A broad name: far more rows than a page.
	var broad FindOutput
	call(t, session, "find", map[string]any{"value": "openshift"}, &broad)
	if len(broad.Hits) != findDefaultLimit || broad.Total <= findDefaultLimit {
		t.Fatalf("%d hits of %d, want a page of %d", len(broad.Hits), broad.Total, findDefaultLimit)
	}
	wantContains(t, broad.More, "Showing hits 1 to 25 of", "offset=25", "network=", "node=")
	if size := resultSize(t, broad); size > 16000 {
		t.Errorf("a default page is %d bytes, want it well under a client's result cap", size)
	}

	var next FindOutput
	call(t, session, "find", map[string]any{"value": "openshift", "offset": 25, "limit": 500}, &next)
	if len(next.Hits) != min(findMaxLimit, broad.Total-25) || dump(next.Hits[0]) == dump(broad.Hits[0]) {
		t.Errorf("next page has %d hits, want up to the maximum of %d", len(next.Hits), findMaxLimit)
	}

	var oneNode FindOutput
	call(t, session, "find", map[string]any{"value": "openshift", "node": "ctrl-1", "limit": 100}, &oneNode)
	if oneNode.Matched == 0 || oneNode.Matched >= oneNode.Total {
		t.Errorf("node filter kept %d of %d", oneNode.Matched, oneNode.Total)
	}
	for _, hit := range oneNode.Hits {
		if hit.Node != "ctrl-1" {
			t.Fatalf("node filter let through %s", dump(hit))
		}
	}

	wantContains(t, callError(t, session, "find", map[string]any{"value": "openshift", "node": "cnv-9"}), `"cnv-9" is not among the zones searched`, "cnv-1, cnv-2, ctrl-1")
	wantContains(t, callError(t, session, "find", map[string]any{"value": "10.131.0.17", "network": "tenant"}), `no hit in network "tenant"`, "It was found in: default")
	wantContains(t, callError(t, session, "find", map[string]any{"value": "openshift", "offset": 100000}), "past the end")

	// Nothing found is an answer, not an error.
	var none FindOutput
	call(t, session, "find", map[string]any{"value": "203.0.113.77"}, &none)
	if none.Total != 0 || len(none.Hits) != 0 || none.ZonesSearched != 3 {
		t.Errorf("unknown address: %s", dump(none))
	}
}

// overlappingZones is two networks reusing one subnet, with one address held
// by a pod in each: the case find must never reduce to one answer.
func overlappingZones() []snapshot.LogicalTopologySnapshot {
	up := true
	return []snapshot.LogicalTopologySnapshot{zoneOf("node-a", snapshot.LogicalDatabase{
		LogicalSwitches: []snapshot.LogicalSwitchRow{
			{UUID: "ls-red", Name: "cluster_udn_red_ovn_layer2_switch", PortUUIDs: []string{"p-red"}, OtherConfig: map[string]string{"subnet": "10.50.0.0/24"},
				ExternalIDs: map[string]string{"k8s.ovn.org/network": "cluster_udn_red", "k8s.ovn.org/role": "primary", "k8s.ovn.org/topology": "layer2"}},
			{UUID: "ls-blue", Name: "cluster_udn_blue_ovn_layer2_switch", PortUUIDs: []string{"p-blue"}, OtherConfig: map[string]string{"subnet": "10.50.0.0/24"},
				ExternalIDs: map[string]string{"k8s.ovn.org/network": "cluster_udn_blue", "k8s.ovn.org/role": "primary", "k8s.ovn.org/topology": "layer2"}},
		},
		LogicalSwitchPorts: []snapshot.LogicalSwitchPortRow{
			{UUID: "p-red", Name: "cluster_udn_red_shop_web-0", Addresses: []string{"0a:58:0a:32:00:05 10.50.0.5"}, Up: &up, ExternalIDs: map[string]string{"pod": "true", "namespace": "shop"}},
			{UUID: "p-blue", Name: "cluster_udn_blue_bank_db-0", Addresses: []string{"0a:58:0a:32:00:05 10.50.0.5"}, Up: &up, ExternalIDs: map[string]string{"pod": "true", "namespace": "bank"}},
		},
	})}
}

func TestFindReturnsEveryCandidateWhenNetworksOverlap(t *testing.T) {
	session := connect(t, &memorySource{zones: overlappingZones()}, Options{})

	var output FindOutput
	call(t, session, "find", map[string]any{"value": "10.50.0.5"}, &output)
	owners := []string{}
	for _, hit := range output.Hits {
		if hit.MatchType == "exact" {
			owners = append(owners, hit.Network+"="+hit.Owner.Namespace+"/"+hit.Owner.Name)
		}
	}
	if got, want := strings.Join(owners, " "), "cluster_udn_blue=bank/db-0 cluster_udn_red=shop/web-0"; got != want {
		t.Fatalf("exact owners = %q, want both: %q", got, want)
	}
	if len(output.Networks) != 2 {
		t.Errorf("networks = %+v, want both", output.Networks)
	}
	wantContains(t, output.Note, "held in 2 networks", "cluster_udn_blue, cluster_udn_red", "different owners", "network=")

	var narrowed FindOutput
	call(t, session, "find", map[string]any{"value": "10.50.0.5", "network": "cluster_udn_red"}, &narrowed)
	if narrowed.Matched != 2 || narrowed.Total != 4 || narrowed.Note != "" || narrowed.Hits[0].Owner.Name != "web-0" {
		t.Errorf("narrowed = %s", dump(narrowed))
	}

	// An address nothing holds, inside both subnets: say the hits are ranges.
	var contained FindOutput
	call(t, session, "find", map[string]any{"value": "10.50.0.99"}, &contained)
	wantContains(t, contained.Note, "No row holds this address itself", "not who has it")
}

// A bridge is in the bridge mappings, which the lookup does not search. An
// empty answer has to say so and name the tool that lists them, or it reads
// as "not in OVN" (ovn-recon-khy.15).
func TestFindWithNoHitSaysWhatWasNotSearched(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})

	// The fixtures do hold the bridge, where find does not look.
	var summary LogicalSummaryOutput
	call(t, session, "get_logical_summary", map[string]any{"node": "cnv-1", "response_format": "detailed"}, &summary)
	mapped := false
	for _, mapping := range summary.BridgeMappings {
		mapped = mapped || mapping.Bridge == "br-vmdata"
	}
	if !mapped {
		t.Fatalf("fixture cnv-1 no longer maps a network to br-vmdata: %+v", summary.BridgeMappings)
	}

	var bridge FindOutput
	call(t, session, "find", map[string]any{"value": "br-vmdata"}, &bridge)
	if bridge.Kind != "name" || bridge.Total != 0 || len(bridge.Hits) != 0 || bridge.ZonesSearched != 3 {
		t.Fatalf("find br-vmdata = %s, want a name search of 3 zones with no hit", dump(bridge))
	}
	wantContains(t, bridge.Note, "not evidence", `"br-vmdata"`, "absent from OVN", "switch port names", "3 zones",
		"bridge mappings, which were not searched", "get_logical_summary", "response_format=detailed", "bridgeMappings")
	wantContains(t, bridge.NotCovered, "A name is matched against", "bridge mappings are not searched", "get_logical_summary", "get_service", "NodeNetworkState")

	// An address nothing holds or contains: what was read, and what was not.
	var address FindOutput
	call(t, session, "find", map[string]any{"value": "203.0.113.77", "kind": "ip"}, &address)
	if address.Total != 0 {
		t.Fatalf("203.0.113.77 has %d hits in the fixtures, want none", address.Total)
	}
	wantContains(t, address.Note, "Nothing matched", "3 zones", "203.0.113.77", "host interface", "notCovered")
	wantContains(t, address.NotCovered, "bridge mappings are not searched", "NodeNetworkState")
	if strings.Contains(address.NotCovered, "A name is matched") {
		t.Errorf("an address search describes name matching: %s", address.NotCovered)
	}

	// A search with hits keeps its note for what needs care, and still says
	// what it did not read.
	var found FindOutput
	call(t, session, "find", map[string]any{"value": "dns-default", "limit": 1}, &found)
	if found.Total == 0 || strings.Contains(found.Note, "Nothing matched") {
		t.Errorf("find dns-default: total %d, note %q", found.Total, found.Note)
	}
	wantContains(t, found.NotCovered, "bridge mappings are not searched")

	wantContains(t, findDescription, "No hit at all", "does not mean", "bridgeMappings", "response_format=detailed")
}

// ------------------------------------------------------ explain_policy

func TestExplainPolicyForAPodOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var output ExplainPolicyOutput
	call(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw"}, &output)
	if output.Node != "cnv-1" || len(output.Ports) != 1 {
		t.Fatalf("located on %q with %d ports, want cnv-1 and 1", output.Node, len(output.Ports))
	}
	port := output.Ports[0]
	if port.Port != "openshift-dns_dns-default-bp9pw" || port.Pod != "openshift-dns/dns-default-bp9pw" || port.Switch != "cnv-1" || port.Network != "default" {
		t.Errorf("port = %s on %s in %s", port.Port, port.Switch, port.Network)
	}
	if port.ACLCount != 9 || len(port.ACLs) != 9 || port.More != "" || len(port.PortGroups) != 5 {
		t.Fatalf("%d ACLs (%d shown) through %d groups, want 9, 9 and 5", port.ACLCount, len(port.ACLs), len(port.PortGroups))
	}

	// Evaluation order: egress then ingress, lower tier first, higher priority first.
	for index := 1; index < len(port.ACLs); index++ {
		previous, current := port.ACLs[index-1], port.ACLs[index]
		switch {
		case previous.Policy != current.Policy:
			if previous.Policy != "egress" {
				t.Errorf("ACL %d: %s follows %s, want egress first", index, current.Policy, previous.Policy)
			}
		case previous.Tier > current.Tier, previous.Tier == current.Tier && previous.Priority < current.Priority:
			t.Errorf("ACL %d out of order: tier %d priority %d after tier %d priority %d", index, current.Tier, current.Priority, previous.Tier, previous.Priority)
		}
	}

	owners, viaSwitch := map[string]int{}, 0
	for _, acl := range port.ACLs {
		owners[ownerLabel(acl.Owner)]++
		if strings.HasPrefix(acl.Via, "switch cnv-1") {
			viaSwitch++
		}
		if acl.UUID != "" || acl.References != nil {
			t.Errorf("concise ACL carries detail: %s", dump(acl))
		}
	}
	if owners["NetworkPolicy openshift-dns/dns-default"] != 4 || owners["default deny of namespace openshift-dns"] != 4 || viaSwitch != 1 {
		t.Errorf("owners = %v, %d via the switch; want 4 of the policy, 4 of the default deny, 1 on the switch", owners, viaSwitch)
	}
	if port.Counts["ingress drop"] != 1 || port.Counts["egress drop"] != 1 || port.Counts["ingress allow-related"] != 4 {
		t.Errorf("counts = %v", port.Counts)
	}
	wantContains(t, port.Summary, "9 ACLs apply", "5 port groups", "drops or rejects egress and ingress")
	wantContains(t, output.EvaluationOrder, "lowest tier first", "highest priority first")
	wantContains(t, output.NotCovered, "/ovn-recon/node-network-state/cnv-1")
	if want := "/ovn-recon/ovn/cnv-1/switch/cnv-1?tab=policy&port=openshift-dns_dns-default-bp9pw"; port.ConsoleLink != want {
		t.Errorf("link = %s, want %s", port.ConsoleLink, want)
	}

	// The same answer by port name, with the node given.
	var byPort ExplainPolicyOutput
	call(t, session, "explain_policy", map[string]any{"port": "openshift-dns_dns-default-bp9pw", "node": "cnv-1"}, &byPort)
	if dump(byPort.Ports) != dump(output.Ports) {
		t.Error("port= and pod= disagree about the same port")
	}
}

func TestExplainPolicyDirectionDetailAndPaging(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var ingress ExplainPolicyOutput
	call(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw", "direction": "ingress", "response_format": "detailed"}, &ingress)
	port := ingress.Ports[0]
	if port.ACLCount != 6 {
		t.Fatalf("ingress ACLs = %d, want 6", port.ACLCount)
	}
	resolved := 0
	for _, acl := range port.ACLs {
		if acl.Policy != "ingress" || acl.UUID == "" {
			t.Errorf("detailed ingress ACL = %s", dump(acl))
		}
		for _, reference := range acl.References {
			if strings.Contains(reference, "is the port group of") || strings.Contains(reference, "is the address set of") {
				resolved++
			}
			if strings.Contains(reference, "does not have") {
				t.Errorf("unresolved reference in the fixture: %s", reference)
			}
		}
	}
	if resolved == 0 {
		t.Error("detailed: want the port groups and address sets of the matches named")
	}
	wantContains(t, port.Summary, "for ingress")

	var paged ExplainPolicyOutput
	call(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw", "limit": 2, "offset": 2}, &paged)
	if got := paged.Ports[0]; len(got.ACLs) != 2 || got.ACLCount != 9 {
		t.Fatalf("page = %d ACLs of %d", len(got.ACLs), got.ACLCount)
	}
	wantContains(t, paged.Ports[0].More, "3 to 4 of 9", "offset=4", "direction=ingress")

	// A long match is cut in concise and whole in detailed.
	index := newPolicyIndex(&snapshot.LogicalDatabase{
		ACLs:       []snapshot.ACLRow{{UUID: "a", Direction: aclToLport, Action: "allow", Match: strings.Repeat("ip4.src == 10.0.0.1 || ", 40) + "ip4"}},
		PortGroups: []snapshot.PortGroupRow{{UUID: "g", Name: "g1", PortUUIDs: []string{"p"}, ACLUUIDs: []string{"a"}}},
	})
	short, _ := index.explainPort(snapshot.LogicalSwitchPortRow{UUID: "p", Name: "p"}, "", false, 0, 0)
	long, _ := index.explainPort(snapshot.LogicalSwitchPortRow{UUID: "p", Name: "p"}, "", true, 0, 0)
	if !strings.Contains(short.ACLs[0].Match, "response_format=detailed") || len(short.ACLs[0].Match) > policyMatchPreview+60 || len(long.ACLs[0].Match) < 900 {
		t.Errorf("match lengths: concise %d, detailed %d", len(short.ACLs[0].Match), len(long.ACLs[0].Match))
	}
}

func TestExplainPolicyErrorsSayWhatToDo(t *testing.T) {
	source := newFixtureSource()
	session := connect(t, source, Options{})

	wantContains(t, callError(t, session, "explain_policy", map[string]any{}), "give pod as namespace/name, or port", "find")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "a/b", "port": "c"}), "not both")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "dns-default-bp9pw"}), "not namespace/name", "find")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "a/b", "direction": "sideways"}), "ingress", "egress")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/no-such-pod"}), "was not found in the 3 zone snapshots", "host networking", "node=")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw", "node": "cnv-2"}), `no logical switch port in node "cnv-2"`, "Omit node")
	wantContains(t, callError(t, session, "explain_policy", map[string]any{"pod": "openshift-dns/dns-default-bp9pw", "node": "cnv-9"}), "Known nodes: cnv-1, cnv-2, ctrl-1")

	// cnv-2's fixture was captured without the policy section: say so rather
	// than report a pod with no ACLs.
	message := callError(t, session, "explain_policy", map[string]any{"port": "openshift-cnv_virt-platform-autopilot-7f4fd55866-qhzmr"})
	wantContains(t, message, `node "cnv-2"`, "not the policy tables", "list_nodes")
}

// policyZones is one pod with a port on the default network and one on a
// secondary network, seen as its own ports in its zone and as a remote port
// in another.
func policyZones() []snapshot.LogicalTopologySnapshot {
	up := true
	pod := map[string]string{"pod": "true", "namespace": "shop"}
	switches := func(ports ...string) []snapshot.LogicalSwitchRow {
		return []snapshot.LogicalSwitchRow{
			{UUID: "ls-node", Name: "node-switch", PortUUIDs: ports[:1]},
			{UUID: "ls-l2", Name: "shop_tenant_ovn_layer2_switch", PortUUIDs: ports[1:],
				ExternalIDs: map[string]string{"k8s.ovn.org/network": "shop_tenant", "k8s.ovn.org/role": "secondary", "k8s.ovn.org/topology": "layer2"}},
		}
	}
	home := zoneOf("node-b", snapshot.LogicalDatabase{
		LogicalSwitches: switches("p-default", "p-tenant"),
		LogicalSwitchPorts: []snapshot.LogicalSwitchPortRow{
			{UUID: "p-default", Name: "shop_web-0", Addresses: []string{"0a:58:0a:80:00:05 10.128.0.5"}, Up: &up, ExternalIDs: pod},
			{UUID: "p-tenant", Name: "shop.tenant_shop_web-0", Addresses: []string{"0a:58:0a:32:00:05 10.50.0.5"}, Up: &up, ExternalIDs: pod},
		},
		ACLs: []snapshot.ACLRow{
			{UUID: "acl-anp", Priority: 30000, Direction: aclToLport, Action: "pass", Match: "outport == @pgAnp", Tier: 1,
				ExternalIDs: map[string]string{externalIDOwnerType: "AdminNetworkPolicy", externalIDOwnerName: "cluster-baseline", externalIDOwnerCtl: "default-network-controller"}},
			{UUID: "acl-mnp", Priority: 1001, Direction: aclToLport, Action: "allow-related", Match: "outport == @pgMnp && ip4.src == $missing", Tier: 2,
				ExternalIDs: map[string]string{externalIDOwnerType: "NetworkPolicy", externalIDOwnerName: "shop:allow-web", externalIDOwnerCtl: "shop_tenant-network-controller"}},
		},
		PortGroups: []snapshot.PortGroupRow{
			{UUID: "pg-anp", Name: "pgAnp", PortUUIDs: []string{"p-default"}, ACLUUIDs: []string{"acl-anp"},
				ExternalIDs: map[string]string{externalIDOwnerType: "AdminNetworkPolicy", externalIDOwnerName: "cluster-baseline"}},
			{UUID: "pg-mnp", Name: "pgMnp", PortUUIDs: []string{"p-tenant"}, ACLUUIDs: []string{"acl-mnp"},
				ExternalIDs: map[string]string{externalIDOwnerType: "NetworkPolicy", externalIDOwnerName: "shop:allow-web"}},
		},
		AddressSets: []snapshot.AddressSetRow{},
	})
	away := zoneOf("node-a", snapshot.LogicalDatabase{
		LogicalSwitches: switches("x", "p-remote"),
		LogicalSwitchPorts: []snapshot.LogicalSwitchPortRow{
			{UUID: "p-remote", Name: "shop.tenant_shop_web-0", Type: "remote", Addresses: []string{"0a:58:0a:32:00:05 10.50.0.5"}, Up: &up, ExternalIDs: pod},
		},
		ACLs:       []snapshot.ACLRow{},
		PortGroups: []snapshot.PortGroupRow{},
	})
	return []snapshot.LogicalTopologySnapshot{away, home}
}

func TestExplainPolicyReadsThePodsOwnZoneAndEveryPort(t *testing.T) {
	session := connect(t, &memorySource{zones: policyZones()}, Options{})

	// node-a lists the pod first, as a remote port: the answer must come from node-b.
	var output ExplainPolicyOutput
	call(t, session, "explain_policy", map[string]any{"pod": "shop/web-0", "response_format": "detailed"}, &output)
	if output.Node != "node-b" || len(output.Ports) != 2 {
		t.Fatalf("answer from %q with %d ports, want node-b and both ports: %s", output.Node, len(output.Ports), dump(output))
	}
	onDefault, onTenant := output.Ports[1], output.Ports[0]
	if onDefault.Network != "default" || onTenant.Network != "shop_tenant" {
		t.Fatalf("networks = %s, %s", onDefault.Network, onTenant.Network)
	}
	if owner := onDefault.ACLs[0].Owner; owner.Kind != "AdminNetworkPolicy" || owner.Name != "cluster-baseline" || onDefault.ACLs[0].Action != "pass" || onDefault.ACLs[0].Tier != 1 {
		t.Errorf("default network ACL = %s", dump(onDefault.ACLs[0]))
	}
	// On a secondary network the NetworkPolicy-typed rows come from a MultiNetworkPolicy.
	if owner := onTenant.ACLs[0].Owner; owner.Kind != "MultiNetworkPolicy" || owner.Namespace != "shop" || owner.Name != "allow-web" {
		t.Errorf("secondary network ACL owner = %+v", owner)
	}
	wantContains(t, strings.Join(onTenant.ACLs[0].References, "\n"), "@pgMnp is the port group of MultiNetworkPolicy shop/allow-web, with 1 ports", "$missing names an address set this zone does not have")
	wantContains(t, onTenant.Summary, "only allow")

	message := callError(t, session, "explain_policy", map[string]any{"port": "shop.tenant_shop_web-0", "node": "node-a"})
	wantContains(t, message, `remote port in node "node-a"`, "Omit node")

	// A port no ACL reaches is said to be unrestricted, not left blank.
	zones := policyZones()
	zones[1].Database.PortGroups = []snapshot.PortGroupRow{}
	open := connect(t, &memorySource{zones: zones}, Options{})
	var none ExplainPolicyOutput
	call(t, open, "explain_policy", map[string]any{"port": "shop_web-0"}, &none)
	if port := none.Ports[0]; port.ACLCount != 0 || len(port.ACLs) != 0 || !strings.Contains(port.Summary, "No ACL applies") {
		t.Errorf("unrestricted port = %s", dump(port))
	}
}

// --------------------------------------------------------- get_service

func TestGetServiceOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	// A Service with one cluster-wide load balancer, the same in every zone.
	var shared GetServiceOutput
	call(t, session, "get_service", map[string]any{"service": "c9s/clabernetes-http"}, &shared)
	if shared.ZonesSearched != 3 || len(shared.ZonesCarrying) != 3 || len(shared.ZonesMissing) != 0 {
		t.Fatalf("zones: searched %d, carrying %v, missing %v", shared.ZonesSearched, shared.ZonesCarrying, shared.ZonesMissing)
	}
	var cluster *ServiceLoadBalancer
	for index := range shared.LoadBalancers {
		if shared.LoadBalancers[index].Name == "Service_c9s/clabernetes-http_TCP_cluster" {
			cluster = &shared.LoadBalancers[index]
		}
	}
	if cluster == nil {
		t.Fatalf("want the cluster load balancer among %s", dump(shared.LoadBalancers))
	}
	if cluster.ZoneCount != 3 || cluster.Protocol != "tcp" || cluster.Service != "c9s/clabernetes-http" {
		t.Errorf("cluster load balancer = %s", dump(cluster))
	}
	if len(cluster.VIPs) != 1 || cluster.VIPs[0].VIP != "172.30.80.5:443" || cluster.VIPs[0].BackendCount != 1 || cluster.VIPs[0].Backends[0] != "10.129.5.152:10443" {
		t.Errorf("vips = %s", dump(cluster.VIPs))
	}
	// It reaches switches and routers through clusterLBGroup.
	if len(cluster.Groups) != 1 || cluster.Groups[0] != "clusterLBGroup" || cluster.SwitchCount == 0 || cluster.RouterCount == 0 || cluster.Note != "" {
		t.Errorf("attachments = groups %v, %d switches, %d routers, note %q", cluster.Groups, cluster.SwitchCount, cluster.RouterCount, cluster.Note)
	}
	if shared.Services[0] != "c9s/clabernetes-http" || !strings.Contains(shared.Summary, "in 3 of 3 zones") {
		t.Errorf("services %v, summary %q", shared.Services, shared.Summary)
	}
	wantContains(t, shared.ConsoleLink, "tab=services", "q=c9s%2Fclabernetes-http")
	wantContains(t, shared.NotCovered, "EndpointSlice", "/ovn-recon/node-network-state/{node}")

	// By VIP, one node: its per-node load balancers, paged.
	var byVIP GetServiceOutput
	call(t, session, "get_service", map[string]any{"vip": "172.30.0.10:53", "node": "cnv-1", "limit": 1}, &byVIP)
	if byVIP.Total != 4 || len(byVIP.LoadBalancers) != 1 || byVIP.ZonesSearched != 1 || byVIP.Services[0] != "openshift-dns/dns-default" {
		t.Fatalf("by vip = %s", dump(byVIP))
	}
	wantContains(t, byVIP.More, "1 to 1 of 4", "offset=1")
	if lb := byVIP.LoadBalancers[0]; lb.Options != nil || lb.ConsoleLinks != nil {
		t.Errorf("concise load balancer carries detail: %s", dump(lb))
	}

	var anyPort, detailed GetServiceOutput
	call(t, session, "get_service", map[string]any{"vip": "172.30.0.10", "node": "cnv-1"}, &anyPort)
	if anyPort.Total != byVIP.Total {
		t.Errorf("vip without a port matched %d, with port 53 %d", anyPort.Total, byVIP.Total)
	}
	call(t, session, "get_service", map[string]any{"service": "openshift-dns/dns-default", "node": "cnv-1", "response_format": "detailed"}, &detailed)
	if lb := detailed.LoadBalancers[0]; lb.Options["hairpin_snat_ip"] == "" || len(lb.ConsoleLinks) != 1 {
		t.Errorf("detailed load balancer = %s", dump(lb))
	}
}

func TestGetServiceCapsListsAndFlagsWhatIsBroken(t *testing.T) {
	backends := make([]string, 0, 40)
	for index := range 40 {
		backends = append(backends, fmt.Sprintf("10.128.0.%d:8080", index+1))
	}
	row := func(uuid, name string, vips map[string]string) snapshot.LoadBalancerRow {
		return snapshot.LoadBalancerRow{UUID: uuid, Name: name, Protocol: "tcp", VIPs: vips,
			ExternalIDs: map[string]string{"k8s.ovn.org/kind": "Service", "k8s.ovn.org/owner": "shop/web"}}
	}
	withLB := zoneOf("node-a", snapshot.LogicalDatabase{
		LogicalSwitches: []snapshot.LogicalSwitchRow{{UUID: "ls", Name: "node-a", LoadBalancerUUIDs: []string{"lb-1"}}},
		LoadBalancers: []snapshot.LoadBalancerRow{
			row("lb-1", "Service_shop/web_TCP_cluster", map[string]string{"172.30.1.1:80": strings.Join(backends, ","), "172.30.1.1:443": ""}),
			row("lb-2", "Service_shop/web_TCP_node_switch_node-a", map[string]string{"172.30.1.1:80": "10.128.0.1:8080"}),
		},
		LoadBalancerGroups: []snapshot.LoadBalancerGroupRow{},
	})
	empty := zoneOf("node-b", snapshot.LogicalDatabase{LoadBalancers: []snapshot.LoadBalancerRow{}, LoadBalancerGroups: []snapshot.LoadBalancerGroupRow{}})
	notCollected := zoneOf("node-c", snapshot.LogicalDatabase{})
	session := connect(t, &memorySource{zones: []snapshot.LogicalTopologySnapshot{withLB, empty, notCollected}}, Options{})

	var output GetServiceOutput
	call(t, session, "get_service", map[string]any{"service": "shop/web"}, &output)
	if output.ZonesSearched != 2 || strings.Join(output.ZonesCarrying, ",") != "node-a" || strings.Join(output.ZonesMissing, ",") != "node-b" {
		t.Fatalf("zones: searched %d, carrying %v, missing %v", output.ZonesSearched, output.ZonesCarrying, output.ZonesMissing)
	}
	if len(output.Warnings) != 1 || output.Warnings[0].Code != "SERVICES_NOT_COLLECTED" || !strings.Contains(output.Warnings[0].Message, "node-c") {
		t.Errorf("warnings = %+v, want node-c named as not searched", output.Warnings)
	}
	wantContains(t, output.Summary, "1 VIP entries have no backend", "1 load balancers are applied by no switch or router")

	cluster, perNode := output.LoadBalancers[0], output.LoadBalancers[1]
	if vip := cluster.VIPs[0]; vip.VIP != "172.30.1.1:443" || vip.BackendCount != 0 || len(vip.Backends) != 0 {
		t.Errorf("VIP without backends = %s", dump(vip))
	}
	if vip := cluster.VIPs[1]; vip.BackendCount != 40 || len(vip.Backends) != serviceNamesShown {
		t.Errorf("backends: %d counted, %d shown, want 40 and %d", vip.BackendCount, len(vip.Backends), serviceNamesShown)
	}
	if perNode.Note == "" || perNode.SwitchCount != 0 || cluster.Note != "" || cluster.Switches[0] != "node-a" {
		t.Errorf("attachment notes: cluster %q, per node %q", cluster.Note, perNode.Note)
	}

	var detailed GetServiceOutput
	call(t, session, "get_service", map[string]any{"vip": "172.30.1.1:80", "response_format": "detailed"}, &detailed)
	if got := len(detailed.LoadBalancers[0].VIPs[1].Backends); got != 40 {
		t.Errorf("detailed shows %d backends, want all 40", got)
	}
}

func TestGetServiceErrorsSayWhatToDo(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	wantContains(t, callError(t, session, "get_service", map[string]any{}), "give service as namespace/name, or vip", "find")
	wantContains(t, callError(t, session, "get_service", map[string]any{"service": "a/b", "vip": "1.2.3.4"}), "not both")
	wantContains(t, callError(t, session, "get_service", map[string]any{"service": "dns-default"}), "not namespace/name")
	wantContains(t, callError(t, session, "get_service", map[string]any{"vip": "dns-default"}), "not an address or address:port", "service=namespace/name")
	wantContains(t, callError(t, session, "get_service", map[string]any{"service": "shop/nothing"}), "no OVN load balancer belongs to Service shop/nothing in the 3 zones", "headless")
	wantContains(t, callError(t, session, "get_service", map[string]any{"vip": "203.0.113.9"}), "no OVN load balancer has VIP 203.0.113.9", "find")
	wantContains(t, callError(t, session, "get_service", map[string]any{"service": "a/b", "node": "cnv-9"}), "Known nodes: cnv-1, cnv-2, ctrl-1")
}

// ------------------------------------------------------- get_construct

func TestGetConstructRouterOverTheFixtures(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{ConsoleURL: "https://console.example.com"})

	var output GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "router", "name": "GR_cnv-1"}, &output)
	if output.Network != "default" || output.Counts.Ports != 2 || output.Counts.NATRules != 74 || output.Counts.StaticRoutes != 3 {
		t.Fatalf("counts = %s", dump(output.Counts))
	}
	if output.ConsoleLink != "https://console.example.com/ovn-recon/ovn/cnv-1/router/GR_cnv-1" {
		t.Errorf("link = %s", output.ConsoleLink)
	}

	// NAT by intent: the per-pod SNAT rules fold into one entry naming the
	// node subnet; the gateway router's own join address stays apart.
	if len(output.NAT) != 2 {
		t.Fatalf("NAT entries = %s, want the pod group and the join address", dump(output.NAT))
	}
	group, single := output.NAT[0], output.NAT[1]
	if group.Type != "snat" || group.Rules != 73 || group.ExternalIP != "192.168.4.72" || group.CoveringSubnet != "10.131.0.0/23" || len(group.LogicalIPs) != constructAddressesShown {
		t.Errorf("group = %s", dump(group))
	}
	if single.Rules != 1 || single.LogicalIP != "100.64.0.5" || single.ExternalIP != "192.168.4.72" {
		t.Errorf("single = %s", dump(single))
	}

	// Routes: most specific first, the default route last.
	prefixes := []string{}
	for _, route := range output.StaticRoutes {
		prefixes = append(prefixes, route.Prefix)
	}
	if got := strings.Join(prefixes, " "); got != "169.254.0.0/17 10.128.0.0/14 0.0.0.0/0" {
		t.Errorf("route order = %s", got)
	}
	if last := output.StaticRoutes[2]; last.Nexthop != "192.168.4.1" || last.OutputPort != "rtoe-GR_cnv-1" {
		t.Errorf("default route = %s", dump(last))
	}

	ports := map[string]ConstructPort{}
	for _, port := range output.Ports {
		ports[port.Name] = port
	}
	if port := ports["rtoj-GR_cnv-1"]; port.Addresses[0] != "100.64.0.5/16" || port.Peer != "jtor-GR_cnv-1" || port.MAC == "" || port.State != "unknown" {
		t.Errorf("join port = %s", dump(port))
	}
	wantContains(t, output.RouterPolicies, "0 logical router policies", "not collected yet")
	wantContains(t, output.NotCovered, "https://console.example.com/ovn-recon/node-network-state/cnv-1", "get_bond_state")
	if output.Options != nil || output.ExternalIDs != nil || len(output.More) != 0 {
		t.Errorf("concise carries detail or a page note: %s", dump(output.More))
	}

	// A router with policies says how many and that they cannot be listed.
	var cluster GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "router", "name": "ovn_cluster_router", "section": "routes", "response_format": "detailed"}, &cluster)
	if cluster.Counts.RouterPolicies != 5 || cluster.Ports != nil || cluster.NAT != nil || len(cluster.StaticRoutes) == 0 {
		t.Errorf("ovn_cluster_router routes section = %s", dump(cluster.Counts))
	}
	wantContains(t, cluster.RouterPolicies, "5 logical router policies")

	// Every address of a folded group, in detailed.
	var detailed GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "router", "name": "GR_cnv-1", "section": "nat", "response_format": "detailed"}, &detailed)
	if got := len(detailed.NAT[0].LogicalIPs); got != 73 {
		t.Errorf("detailed group lists %d addresses, want 73", got)
	}
}

func TestGetConstructSwitchPortsArePaged(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var output GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "switch", "name": "cnv-1"}, &output)
	if output.Subnet != "10.131.0.0/23" || output.Counts.Ports != 75 || output.Counts.PortsByType["vif"] != 74 || output.Counts.PortsByType["router"] != 1 {
		t.Fatalf("switch = subnet %s, counts %s", output.Subnet, dump(output.Counts))
	}
	if len(output.Ports) != constructDefaultLimit || len(output.More) != 1 {
		t.Fatalf("%d ports shown, more = %v", len(output.Ports), output.More)
	}
	wantContains(t, output.More[0], "Showing ports 1 to 25 of 75", "section=ports and offset=25")
	// The router link first, then workloads.
	if first := output.Ports[0]; first.Type != "router" || first.Peer != "rtos-cnv-1" || first.State != "up" {
		t.Errorf("first port = %s", dump(first))
	}
	if size := resultSize(t, output); size > 12000 {
		t.Errorf("a default page is %d bytes", size)
	}

	var last GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "switch", "name": "cnv-1", "section": "ports", "offset": 50, "limit": 100}, &last)
	if len(last.Ports) != 25 || len(last.More) != 0 {
		t.Errorf("last page: %d ports, more %v", len(last.Ports), last.More)
	}
	pods := 0
	for _, port := range last.Ports {
		if port.Pod != "" && port.Type == "vif" && len(port.Addresses) > 0 {
			pods++
		}
	}
	if pods == 0 {
		t.Error("want pod ports named namespace/name with their addresses")
	}

	// A localnet switch names the physical network and VLAN its port needs.
	var localnet GetConstructOutput
	call(t, session, "get_construct", map[string]any{"node": "cnv-1", "kind": "switch", "name": "cluster_udn_vlan.1924_ovn_localnet_switch"}, &localnet)
	if localnet.Network != "cluster_udn_vlan-1924" || localnet.Topology != "localnet" || localnet.Role != "secondary" {
		t.Errorf("localnet switch = %s %s %s", localnet.Network, localnet.Topology, localnet.Role)
	}
	found := false
	for _, port := range localnet.Ports {
		if port.Type == "localnet" {
			found = true
			wantContains(t, port.Detail, "physical network physnet-vmdata", "VLAN 1924")
			// The fixture holds up=false for it, as OVN does for every localnet
			// port: it must not read as down (ovn-recon-khy.16).
			if port.State != portStateNotApplicable {
				t.Errorf("localnet port state = %s, want %s", port.State, portStateNotApplicable)
			}
		}
	}
	if !found || localnet.Counts.PortsDown != 0 {
		t.Errorf("localnet port found=%v, portsDown=%d, want it found and not counted as down", found, localnet.Counts.PortsDown)
	}
}

func TestGetConstructErrorsSayWhatToDo(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	args := func(kind, name string, more map[string]any) map[string]any {
		out := map[string]any{"node": "cnv-1", "kind": kind, "name": name}
		for key, value := range more {
			out[key] = value
		}
		return out
	}
	wantContains(t, callError(t, session, "get_construct", args("bridge", "br-ex", nil)), "Use switch or router", "get_logical_summary")
	wantContains(t, callError(t, session, "get_construct", args("switch", "GR_cnv-1", nil)), "has a router of that name", "kind=router")
	wantContains(t, callError(t, session, "get_construct", args("router", "GR_cnv-2", nil)), `no router named "GR_cnv-2"`, "GR_cnv-1", "named after their node")
	wantContains(t, callError(t, session, "get_construct", args("switch", "cnv-1", map[string]any{"section": "nat"})), "routers only")
	wantContains(t, callError(t, session, "get_construct", args("switch", "cnv-1", map[string]any{"offset": 25})), "offset needs section")
	wantContains(t, callError(t, session, "get_construct", args("switch", "cnv-1", map[string]any{"section": "acls"})), "ports, nat or routes")
	wantContains(t, callError(t, session, "get_construct", map[string]any{"node": "cnv-9", "kind": "switch", "name": "join"}), "Known nodes: cnv-1, cnv-2, ctrl-1")
}

// ------------------------------------------------------ get_bond_state

func TestGetBondStateOverTheFixturesSaysItIsNotLive(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})

	var output GetBondStateOutput
	call(t, session, "get_bond_state", map[string]any{"node": "cnv-1"}, &output)
	if output.Live || !strings.HasPrefix(output.Provenance, "NOT LIVE") || !strings.HasPrefix(output.Summary, "Not live data.") {
		t.Fatalf("fixture answer must not read as live: live=%v provenance=%q summary=%q", output.Live, output.Provenance, output.Summary)
	}
	wantContains(t, output.Provenance, "without a cluster connection", "fixture data")
	if output.Total != 1 || len(output.Bonds) != 1 {
		t.Fatalf("bonds = %s", dump(output.Bonds))
	}
	bond := output.Bonds[0]
	if bond.Name != "bond1" || bond.Mode != "balance-slb" || bond.LACPStatus != "off" || bond.ActiveMember != "ens161" || bond.Health != "ok" || len(bond.Members) != 2 {
		t.Errorf("bond = %s", dump(bond))
	}
	if member := bond.Members[0]; member.Name != "ens161" || !member.Enabled || !member.Active || !member.MayEnable {
		t.Errorf("member = %+v", member)
	}
	if bond.NextRebalanceMs != nil || bond.ActiveMemberMAC != "" {
		t.Errorf("concise bond carries detail: %s", dump(bond))
	}
	if output.ConsoleLink != "/ovn-recon/node-network-state/cnv-1" {
		t.Errorf("link = %s", output.ConsoleLink)
	}
	wantContains(t, output.NotCovered, "Kernel bonds", "NodeNetworkState", "/ovn-recon/node-network-state/cnv-1")

	var detailed GetBondStateOutput
	call(t, session, "get_bond_state", map[string]any{"node": "cnv-1", "bond": "bond1", "response_format": "detailed"}, &detailed)
	if got := detailed.Bonds[0]; got.NextRebalanceMs == nil || *got.NextRebalanceMs != 9036 || got.ActiveMemberMAC != "00:50:56:b4:1b:27" {
		t.Errorf("detailed bond = %s", dump(got))
	}

	var none GetBondStateOutput
	call(t, session, "get_bond_state", map[string]any{"node": "cnv-2"}, &none)
	if none.Total != 0 || len(none.Bonds) != 0 || !strings.Contains(none.Summary, "No OVS bond on this node") {
		t.Errorf("node without bonds = %s", dump(none))
	}
	wantContains(t, callError(t, session, "get_bond_state", map[string]any{"node": "cnv-2", "bond": "bond1"}), "no OVS bond at all", "kernel (Linux) bond")
	wantContains(t, callError(t, session, "get_bond_state", map[string]any{"node": "cnv-1", "bond": "bond9"}), "Its OVS bonds: bond1")
}

func TestGetBondStateLiveFailedAndUnknownNode(t *testing.T) {
	down := snapshot.OVSBond{Name: "bond0", Mode: "balance-tcp", LACPStatus: "configured",
		Members: []snapshot.OVSBondMember{{Name: "eno1", Enabled: false}, {Name: "eno2", Enabled: false}}}
	source := &memorySource{
		zones:     []snapshot.LogicalTopologySnapshot{zoneOf("node-a", snapshot.LogicalDatabase{})},
		bonds:     snapshot.OVSBondsResponse{Metadata: snapshot.Metadata{GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy}, Bonds: []snapshot.OVSBond{down}},
		bondsLive: true,
	}
	session := connect(t, source, Options{})

	var live GetBondStateOutput
	call(t, session, "get_bond_state", map[string]any{"node": "node-a"}, &live)
	if !live.Live || !strings.HasPrefix(live.Provenance, "Live: read from the node") || strings.Contains(live.Summary, "Not live") {
		t.Errorf("live answer: live=%v provenance=%q summary=%q", live.Live, live.Provenance, live.Summary)
	}
	wantContains(t, live.Bonds[0].Health, "no active member", "disabled: eno1, eno2", "LACP configured but not negotiated")
	wantContains(t, live.Summary, "1 with a problem")

	// A node the collector does not list is refused before anything is read.
	source.bondReads = nil
	wantContains(t, callError(t, session, "get_bond_state", map[string]any{"node": "node-z; reboot"}), "not known to the collector", "Known nodes: node-a")
	wantContains(t, callError(t, session, "get_bond_state", map[string]any{"node": ""}), "node is required")
	if len(source.bondReads) != 0 {
		t.Errorf("an unknown node reached the bond read: %v", source.bondReads)
	}

	// A failed live read: the fixture stands in and the answer says so.
	source.bondsLive = false
	source.bonds.Metadata.SourceHealth = snapshot.SourceDegraded
	source.bonds.Warnings = []snapshot.Warning{{Code: "LIVE_PROBE_FAILED", Message: "Live probe collection failed for node node-a: timeout"}}
	var failed GetBondStateOutput
	call(t, session, "get_bond_state", map[string]any{"node": "node-a"}, &failed)
	if failed.Live || failed.SourceHealth != "degraded" || failed.Warnings[0].Code != "LIVE_PROBE_FAILED" {
		t.Errorf("failed read = %s", dump(failed))
	}
	wantContains(t, failed.Provenance, "NOT LIVE", "read of the node failed")

	source.bondsErr = errors.New("boom")
	wantContains(t, callError(t, session, "get_bond_state", map[string]any{"node": "node-a"}), "could not read the OVS bonds", "Retry")
}

// --------------------------------------------------------------- links

func TestConstructTabLinks(t *testing.T) {
	links := newLinker("")
	for want, got := range map[string]string{
		"/ovn-recon/ovn/n1/switch/s1":                              links.constructTab("n1", "switch", "s1", "", "", ""),
		"/ovn-recon/ovn/n1/switch/s1?tab=policy&port=ns_pod-0":     links.constructTab("n1", "switch", "s1", constructTabPolicy, "", "ns_pod-0"),
		"/ovn-recon/ovn/n1/router/GR_n1?tab=services&q=shop%2Fweb": links.constructTab("n1", "router", "GR_n1", constructTabServices, "shop/web", ""),
		"/ovn-recon/ovn/n1/router/GR_n1?tab=routes":                links.constructTab("n1", "router", "GR_n1", constructTabRoutes, "", ""),
	} {
		if got != want {
			t.Errorf("link = %s, want %s", got, want)
		}
	}
}

// ----------------------------------------------------------- benchmarks

// scaledPolicyZone is cnv-1's zone with its policy section repeated factor
// times under fresh UUIDs: the shape of a cluster with that many times the
// namespaces and policies, for plan open question 7.
func scaledPolicyZone(b *testing.B, factor int) snapshot.LogicalTopologySnapshot {
	b.Helper()
	zone, err := snapshot.NewFileStore(fixturesDir, "default.json").GetByNode(context.Background(), "cnv-1")
	if err != nil {
		b.Fatal(err)
	}
	db := zone.Database
	acls, groups, sets := db.ACLs, db.PortGroups, db.AddressSets
	for copyIndex := 1; copyIndex < factor; copyIndex++ {
		suffix := fmt.Sprintf("-%d", copyIndex)
		for _, acl := range acls {
			acl.UUID += suffix
			db.ACLs = append(db.ACLs, acl)
		}
		for _, group := range groups {
			group.UUID += suffix
			group.Name += suffix
			group.PortUUIDs = nil
			renamed := make([]string, 0, len(group.ACLUUIDs))
			for _, uuid := range group.ACLUUIDs {
				renamed = append(renamed, uuid+suffix)
			}
			group.ACLUUIDs = renamed
			db.PortGroups = append(db.PortGroups, group)
		}
		for _, set := range sets {
			set.UUID += suffix
			set.Name += suffix
			db.AddressSets = append(db.AddressSets, set)
		}
	}
	return zone
}

// BenchmarkExplainPolicy measures one explain_policy answer once the zone
// snapshot is in hand: the index over the policy section plus the walk for
// one port. The read of the snapshot itself is the collector's
// (BenchmarkSnapshotDecode in internal/snapshot).
func BenchmarkExplainPolicy(b *testing.B) {
	for _, factor := range []int{1, 10} {
		zone := scaledPolicyZone(b, factor)
		source := &memorySource{zones: []snapshot.LogicalTopologySnapshot{zone}}
		d := deps{source: source, links: newLinker(""), now: func() time.Time { return testNow }}
		b.Run(fmt.Sprintf("acls=%d", len(zone.Database.ACLs)), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				output, err := explainPolicy(context.Background(), d, ExplainPolicyInput{Port: "openshift-dns_dns-default-bp9pw", Node: "cnv-1"})
				if err != nil || output.Ports[0].ACLCount != 9 {
					b.Fatalf("explain: %v", err)
				}
			}
		})
	}
}
