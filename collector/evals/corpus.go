package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// The eval corpus is the collector's fixture corpus (../fixtures) with four
// small, named changes. The fixtures were captured from one healthy cluster,
// so they hold no degraded zone, no Service missing from a zone and no address
// reused across networks, and three of the plan's questions need those states.
// The changes are made here, on a copy in a temporary directory, rather than
// committed as fixtures: the Go and Jest tests that read ../fixtures see the
// capture as it was taken.
//
// Each change is the smallest edit that produces the state, and each is one
// the collector or ovn-kubernetes really produces:
//
//   - degradedNode: cnv-2's zone is marked the way the collector marks a zone
//     it could not read live and served from a fixture instead
//     (server.go: sourceHealth "degraded" plus a LIVE_PROBE_FAILED warning).
//   - serviceMissingZone: the load balancer of Service keycloak/keycloak-service
//     is removed from ctrl-1's zone, and from the load balancer group that
//     applied it there.
//   - overlap: two pods hold 10.1.2.10 on cnv-1, on two networks that use the
//     same subnet: one on the existing primary network
//     cluster_udn_example-p-cudn, one on a new secondary layer 2 network
//     tenant-b_blue. User-defined networks may overlap this way.
//   - bgpDown: ctrl-1 gets a BGP runtime answer and kernel routes (the
//     fixtures hold them for cnv-1 only), made from cnv-1's with the session
//     to the external router down: state Active, nothing sent or received,
//     the learned prefix gone from the BGP tables and from the kernel
//     (ovn-recon-khy.12). cnv-1 keeps its healthy session.
const (
	corpusDegradedNode       = "cnv-2"
	corpusDegradedWarning    = "LIVE_PROBE_FAILED"
	corpusServiceMissingZone = "ctrl-1"
	corpusService            = "keycloak/keycloak-service"
	corpusOverlapNode        = "cnv-1"
	corpusOverlapAddress     = "10.1.2.10"
	corpusOverlapNetworkA    = "cluster_udn_example-p-cudn"
	corpusOverlapSwitchA     = "cluster_udn_example.p.cudn_ovn_layer2_switch"
	corpusOverlapPodA        = "tenant-a/web-0"
	corpusOverlapNetworkB    = "tenant-b_blue"
	corpusOverlapSwitchB     = "tenant.b_blue_ovn_layer2_switch"
	corpusOverlapPodB        = "tenant-b/db-0"
	corpusBGPSourceNode      = "cnv-1"
	corpusBGPSourceAddress   = "192.0.2.72"
	corpusBGPDownNode        = "ctrl-1"
	corpusBGPDownAddress     = "192.0.2.70"
	corpusBGPPeer            = "192.0.2.1"
	corpusBGPDownState       = "Active"
	corpusBGPLearnedPrefix   = "10.254.254.0/24"
	corpusBGPAdvertised      = "10.65.0.0/24"
)

// corpus is where a built eval corpus lives.
type corpus struct {
	SnapshotDir      string
	OVSBondsDir      string
	FRRBGPDir        string
	HostRoutesDir    string
	NetworkConfigDir string
}

// buildCorpus copies fixturesDir (the collector's fixtures directory, holding
// snapshots/, ovs-bonds/, frr-bgp/, host-routes/ and network-config/) into dir and applies the
// changes above.
func buildCorpus(fixturesDir, dir string) (corpus, error) {
	out := corpus{
		SnapshotDir:   filepath.Join(dir, "snapshots"),
		OVSBondsDir:   filepath.Join(dir, "ovs-bonds"),
		FRRBGPDir:     filepath.Join(dir, "frr-bgp"),
		HostRoutesDir: filepath.Join(dir, "host-routes"),
		// The cluster network configuration, as captured: no change is made to it.
		NetworkConfigDir: filepath.Join(dir, "network-config"),
	}
	for from, to := range map[string]string{
		filepath.Join(fixturesDir, "snapshots"):      out.SnapshotDir,
		filepath.Join(fixturesDir, "ovs-bonds"):      out.OVSBondsDir,
		filepath.Join(fixturesDir, "frr-bgp"):        out.FRRBGPDir,
		filepath.Join(fixturesDir, "host-routes"):    out.HostRoutesDir,
		filepath.Join(fixturesDir, "network-config"): out.NetworkConfigDir,
	} {
		if err := copyJSONFiles(from, to); err != nil {
			return corpus{}, err
		}
	}
	changes := []struct {
		node  string
		apply func(snapshot map[string]any) error
	}{
		{corpusDegradedNode, markDegraded},
		{corpusServiceMissingZone, removeServiceLoadBalancers},
		{corpusOverlapNode, addOverlappingPods},
	}
	for _, change := range changes {
		path := filepath.Join(out.SnapshotDir, change.node+".json")
		snapshot, err := readJSON(path)
		if err != nil {
			return corpus{}, err
		}
		if err := change.apply(snapshot); err != nil {
			return corpus{}, fmt.Errorf("%s: %w", path, err)
		}
		if err := writeJSON(path, snapshot); err != nil {
			return corpus{}, err
		}
	}
	for _, derived := range []struct {
		dir   string
		apply func(payload map[string]any) error
	}{
		{out.FRRBGPDir, takeBGPSessionDown},
		{out.HostRoutesDir, removeBGPRoutes},
	} {
		if err := deriveNodeFile(derived.dir, derived.apply); err != nil {
			return corpus{}, err
		}
	}
	return out, nil
}

// deriveNodeFile writes corpusBGPDownNode's file in dir from
// corpusBGPSourceNode's, with the node's own address swapped in and apply's
// change made.
func deriveNodeFile(dir string, apply func(payload map[string]any) error) error {
	from := filepath.Join(dir, corpusBGPSourceNode+".json")
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	data = bytes.ReplaceAll(data, []byte(corpusBGPSourceAddress), []byte(corpusBGPDownAddress))
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	if metadata, ok := payload["metadata"].(map[string]any); ok {
		metadata["nodeName"] = corpusBGPDownNode
	}
	if err := apply(payload); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	return writeJSON(filepath.Join(dir, corpusBGPDownNode+".json"), payload)
}

// takeBGPSessionDown leaves every session of a BGP runtime answer in
// corpusBGPDownState, as FRR reports a peer it cannot connect to, and drops
// what was learned over it.
func takeBGPSessionDown(payload map[string]any) error {
	sessions := 0
	for _, vrf := range rows(payload, "vrfs") {
		for _, peer := range rows(vrf, "peers") {
			sessions++
			peer["state"] = corpusBGPDownState
			peer["uptimeMs"] = json.Number("95000")
			peer["prefixesReceived"] = json.Number("0")
			peer["prefixesSent"] = json.Number("0")
			peer["connectionsEstablished"] = json.Number("3")
			peer["connectionsDropped"] = json.Number("3")
			peer["advertised"] = []any{}
		}
		kept := []any{}
		for _, route := range rows(vrf, "routes") {
			if stringAt(route, "prefix") != corpusBGPLearnedPrefix {
				kept = append(kept, route)
			}
		}
		vrf["routes"] = kept
		vrf["totalRoutes"] = json.Number(fmt.Sprint(len(kept)))
	}
	if sessions == 0 {
		return fmt.Errorf("no BGP session to take down")
	}
	return nil
}

// removeBGPRoutes drops the routes BGP installed from a host routes answer.
func removeBGPRoutes(payload map[string]any) error {
	kept := []any{}
	for _, route := range rows(payload, "routes") {
		if stringAt(route, "protocol") != "bgp" {
			kept = append(kept, route)
		}
	}
	if len(kept) == len(anyRows(payload, "routes")) {
		return fmt.Errorf("no BGP route to remove")
	}
	payload["routes"] = kept
	return nil
}

func markDegraded(snapshot map[string]any) error {
	metadata, ok := snapshot["metadata"].(map[string]any)
	if !ok {
		return fmt.Errorf("no metadata object")
	}
	metadata["sourceHealth"] = "degraded"
	warnings, _ := snapshot["warnings"].([]any)
	snapshot["warnings"] = append(warnings, map[string]any{
		"code":    corpusDegradedWarning,
		"message": fmt.Sprintf("Live probe collection failed for node %s: no running ovnkube-node pod found on the node", corpusDegradedNode),
	})
	return nil
}

func removeServiceLoadBalancers(snapshot map[string]any) error {
	database, err := databaseOf(snapshot)
	if err != nil {
		return err
	}
	removed := []string{}
	kept := []any{}
	for _, row := range rows(database, "loadBalancers") {
		if stringAt(row, "externalIds", "k8s.ovn.org/owner") == corpusService {
			removed = append(removed, stringAt(row, "uuid"))
			continue
		}
		kept = append(kept, row)
	}
	if len(removed) == 0 {
		return fmt.Errorf("no load balancer of Service %s to remove", corpusService)
	}
	database["loadBalancers"] = kept
	// Every table that refers to a load balancer by UUID.
	for _, table := range []string{"loadBalancerGroups", "logicalSwitches", "logicalRouters"} {
		for _, row := range rows(database, table) {
			for _, column := range []string{"loadBalancers", "loadBalancer"} {
				references, ok := row[column].([]any)
				if !ok {
					continue
				}
				row[column] = slices.DeleteFunc(references, func(reference any) bool {
					uuid, _ := reference.(string)
					return slices.Contains(removed, uuid)
				})
			}
		}
	}
	return nil
}

func addOverlappingPods(snapshot map[string]any) error {
	database, err := databaseOf(snapshot)
	if err != nil {
		return err
	}
	const (
		portA   = "e7a10000-0000-4000-8000-00000000000a"
		portB   = "e7a10000-0000-4000-8000-00000000000b"
		switchB = "e7a10000-0000-4000-8000-0000000000b0"
	)
	pod := func(uuid, name, mac, namespace, network, nad string) map[string]any {
		return map[string]any{
			"uuid":         uuid,
			"name":         name,
			"addresses":    []any{mac + " " + corpusOverlapAddress},
			"portSecurity": []any{mac + " " + corpusOverlapAddress},
			"up":           true,
			"externalIds": map[string]any{
				"namespace":            namespace,
				"pod":                  "true",
				"k8s.ovn.org/nad":      nad,
				"k8s.ovn.org/network":  network,
				"k8s.ovn.org/topology": "layer2",
			},
		}
	}
	var switchA map[string]any
	for _, row := range rows(database, "logicalSwitches") {
		if stringAt(row, "name") == corpusOverlapSwitchA {
			switchA = row
		}
	}
	if switchA == nil {
		return fmt.Errorf("no logical switch %s", corpusOverlapSwitchA)
	}
	ports, _ := switchA["ports"].([]any)
	switchA["ports"] = append(ports, portA)

	database["logicalSwitchPorts"] = append(anyRows(database, "logicalSwitchPorts"),
		pod(portA, "cluster_udn_example.p.cudn_tenant-a_web-0", "0a:58:0a:01:02:0a", "tenant-a", corpusOverlapNetworkA, "tenant-a/example-p-cudn"),
		pod(portB, "tenant.b_blue_tenant-b_db-0", "0a:58:0a:01:02:0b", "tenant-b", corpusOverlapNetworkB, "tenant-b/blue"),
	)
	database["logicalSwitches"] = append(anyRows(database, "logicalSwitches"), map[string]any{
		"uuid":  switchB,
		"name":  corpusOverlapSwitchB,
		"ports": []any{portB},
		"otherConfig": map[string]any{
			"subnet": "10.1.2.0/24",
		},
		"externalIds": map[string]any{
			"k8s.ovn.org/network":  corpusOverlapNetworkB,
			"k8s.ovn.org/role":     "secondary",
			"k8s.ovn.org/topology": "layer2",
		},
	})
	return nil
}

func databaseOf(snapshot map[string]any) (map[string]any, error) {
	database, ok := snapshot["database"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("no database object")
	}
	return database, nil
}

func anyRows(database map[string]any, table string) []any {
	list, _ := database[table].([]any)
	return list
}

func rows(database map[string]any, table string) []map[string]any {
	out := []map[string]any{}
	for _, row := range anyRows(database, table) {
		if object, ok := row.(map[string]any); ok {
			out = append(out, object)
		}
	}
	return out
}

// stringAt follows keys through nested objects to a string, or "".
func stringAt(object map[string]any, keys ...string) string {
	var current any = object
	for _, key := range keys {
		next, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = next[key]
	}
	text, _ := current.(string)
	return text
}

func copyJSONFiles(from, to string) error {
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	names, err := filepath.Glob(filepath.Join(from, "*.json"))
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("no fixture files in %s", from)
	}
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(to, filepath.Base(name)), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// readJSON decodes a file keeping numbers as written, so a round trip does
// not turn a large integer into a float.
func readJSON(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
