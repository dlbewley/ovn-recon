package main

import (
	"path/filepath"
	"testing"
)

const fixturesDir = "../fixtures"

func TestBuildCorpusAppliesItsChanges(t *testing.T) {
	built, err := buildCorpus(fixturesDir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	read := func(node string) map[string]any {
		t.Helper()
		snapshot, err := readJSON(filepath.Join(built.SnapshotDir, node+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}

	degraded := read(corpusDegradedNode)
	if got := stringAt(degraded, "metadata", "sourceHealth"); got != "degraded" {
		t.Errorf("%s sourceHealth = %q", corpusDegradedNode, got)
	}
	warnings, _ := degraded["warnings"].([]any)
	if len(warnings) != 1 || stringAt(warnings[0].(map[string]any), "code") != corpusDegradedWarning {
		t.Errorf("%s warnings = %v", corpusDegradedNode, warnings)
	}

	owners := func(node string) int {
		database, _ := databaseOf(read(node))
		count := 0
		for _, row := range rows(database, "loadBalancers") {
			if stringAt(row, "externalIds", "k8s.ovn.org/owner") == corpusService {
				count++
			}
		}
		return count
	}
	if owners(corpusServiceMissingZone) != 0 {
		t.Errorf("%s still holds a load balancer of %s", corpusServiceMissingZone, corpusService)
	}
	if owners("cnv-1") == 0 || owners("cnv-2") == 0 {
		t.Errorf("the other zones lost the load balancer of %s", corpusService)
	}

	database, _ := databaseOf(read(corpusOverlapNode))
	holders := map[string]bool{}
	for _, row := range rows(database, "logicalSwitchPorts") {
		for _, address := range row["addresses"].([]any) {
			if text, _ := address.(string); len(text) > 18 && text[18:] == corpusOverlapAddress {
				holders[stringAt(row, "externalIds", "k8s.ovn.org/network")] = true
			}
		}
	}
	if !holders[corpusOverlapNetworkA] || !holders[corpusOverlapNetworkB] || len(holders) != 2 {
		t.Errorf("%s is held on networks %v, want exactly %s and %s", corpusOverlapAddress, holders, corpusOverlapNetworkA, corpusOverlapNetworkB)
	}

	bgp, err := readJSON(filepath.Join(built.FRRBGPDir, corpusBGPDownNode+".json"))
	if err != nil {
		t.Fatal(err)
	}
	peers, learned := 0, 0
	for _, vrf := range rows(bgp, "vrfs") {
		for _, peer := range rows(vrf, "peers") {
			peers++
			if stringAt(peer, "state") != corpusBGPDownState || stringAt(peer, "address") != corpusBGPPeer || len(anyRows(peer, "advertised")) != 0 {
				t.Errorf("%s peer = %v, want %s to %s with nothing advertised", corpusBGPDownNode, peer, corpusBGPDownState, corpusBGPPeer)
			}
		}
		for _, route := range rows(vrf, "routes") {
			if stringAt(route, "prefix") == corpusBGPLearnedPrefix {
				learned++
			}
		}
	}
	if peers != 1 || learned != 0 || stringAt(bgp, "metadata", "nodeName") != corpusBGPDownNode {
		t.Errorf("%s BGP: %d peers, %d learned prefixes left", corpusBGPDownNode, peers, learned)
	}
	protocols := func(dir, node string) map[string]int {
		routes, err := readJSON(filepath.Join(dir, node+".json"))
		if err != nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for _, route := range rows(routes, "routes") {
			count[stringAt(route, "protocol")]++
		}
		return count
	}
	if down, up := protocols(built.HostRoutesDir, corpusBGPDownNode), protocols(built.HostRoutesDir, corpusBGPSourceNode); down["bgp"] != 0 || up["bgp"] != 2 || down["kernel"] != up["kernel"] {
		t.Errorf("kernel routes by protocol: %s %v, %s %v", corpusBGPDownNode, down, corpusBGPSourceNode, up)
	}
}

// The committed fixtures are left as they were captured.
func TestBuildCorpusLeavesTheFixturesAlone(t *testing.T) {
	before, err := readJSON(filepath.Join(fixturesDir, "snapshots", corpusDegradedNode+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildCorpus(fixturesDir, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := stringAt(before, "metadata", "sourceHealth"); got != "healthy" {
		t.Errorf("fixture %s sourceHealth = %q, want healthy", corpusDegradedNode, got)
	}
}
