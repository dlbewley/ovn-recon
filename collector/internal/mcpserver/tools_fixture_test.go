package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/netconfig"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The fixture source's reads for the tools of ovn-recon-khy.4, as the
// collector answers them in fixture mode.

const bondFixturesDir = "../../fixtures/ovs-bonds"

func (s *fixtureSource) Lookup(ctx context.Context, query snapshot.LookupQuery, limit int) (snapshot.LookupResponse, error) {
	nodes, err := s.Nodes(ctx)
	if err != nil {
		return snapshot.LookupResponse{}, err
	}
	search := snapshot.NewLookupSearch(query)
	for _, node := range nodes {
		zone, err := s.store.GetByNode(ctx, node)
		if err != nil {
			return snapshot.LookupResponse{}, err
		}
		search.AddZone(zone)
	}
	return search.Response(limit), nil
}

func (s *fixtureSource) OVSBonds(_ context.Context, nodeName string) (snapshot.OVSBondsResponse, bool, error) {
	payload, err := snapshot.NewOVSBondFixtures(bondFixturesDir).GetByNode(nodeName)
	return payload, false, err
}

func (s *fixtureSource) FRRBGP(_ context.Context, nodeName string) (snapshot.FRRBGPResponse, bool, error) {
	payload, err := snapshot.NewFRRBGPFixtures("../../fixtures/frr-bgp").GetByNode(nodeName)
	if errors.Is(err, snapshot.ErrNotFound) {
		// As the collector answers for a node it knows and has no fixture for.
		return snapshot.FRRBGPResponse{Metadata: snapshot.Metadata{NodeName: nodeName, SourceHealth: snapshot.SourceHealthy}, VRFs: []snapshot.BGPVRF{}}, false, nil
	}
	return payload, false, err
}

func (s *fixtureSource) HostRoutes(_ context.Context, nodeName string) (snapshot.HostRoutesResponse, bool, error) {
	payload, err := snapshot.NewHostRoutesFixtures("../../fixtures/host-routes").GetByNode(nodeName)
	if errors.Is(err, snapshot.ErrNotFound) {
		return snapshot.HostRoutesResponse{Metadata: snapshot.Metadata{NodeName: nodeName, SourceHealth: snapshot.SourceHealthy}, Routes: []snapshot.HostRoute{}}, false, nil
	}
	return payload, false, err
}

func (s *fixtureSource) NetworkConfig(ctx context.Context) (models.NetworkConfigRequest, bool, error) {
	return netconfig.NewFileReader("../../fixtures/network-config").Read(ctx), false, nil
}

// memorySource is a Source over snapshots built in a test, for the states
// the fixture corpus does not hold (a pod on two networks, a remote port,
// an address reused across networks, a VIP without backends, a live or
// failed bond read).
type memorySource struct {
	zones     []snapshot.LogicalTopologySnapshot
	bonds     snapshot.OVSBondsResponse
	bondsLive bool
	bondsErr  error
	bondReads []string

	bgp        snapshot.FRRBGPResponse
	routes     snapshot.HostRoutesResponse
	notLive    bool
	runtimeErr error
	nodeReads  []string

	networkConfig     models.NetworkConfigRequest
	networkConfigLive bool
	networkConfigErr  error
}

func (s *memorySource) NetworkConfig(context.Context) (models.NetworkConfigRequest, bool, error) {
	return s.networkConfig, s.networkConfigLive, s.networkConfigErr
}

func (s *memorySource) Nodes(context.Context) ([]string, error) {
	nodes := []string{}
	for _, zone := range s.zones {
		nodes = append(nodes, zone.Metadata.NodeName)
	}
	return nodes, nil
}

func (s *memorySource) Snapshot(_ context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	for _, zone := range s.zones {
		if zone.Metadata.NodeName == nodeName {
			return zone, nil
		}
	}
	return snapshot.LogicalTopologySnapshot{}, snapshot.ErrNotFound
}

func (s *memorySource) Status(context.Context) (snapshot.CollectorStatus, []snapshot.LogicalTopologySnapshot, error) {
	status := snapshot.CollectorStatus{
		Metadata: snapshot.ClusterMetadata{SchemaVersion: snapshot.StatusSchemaVersion, GeneratedAt: testNow, SourceHealth: snapshot.SourceHealthy},
		Zones:    []snapshot.ZoneStatus{},
	}
	for _, zone := range s.zones {
		status.Zones = append(status.Zones, snapshot.ZoneStatusOf(zone))
	}
	return status, s.zones, nil
}

func (s *memorySource) Lookup(_ context.Context, query snapshot.LookupQuery, limit int) (snapshot.LookupResponse, error) {
	return snapshot.Lookup(query, s.zones, limit), nil
}

func (s *memorySource) OVSBonds(_ context.Context, nodeName string) (snapshot.OVSBondsResponse, bool, error) {
	s.bondReads = append(s.bondReads, nodeName)
	if s.bondsErr != nil {
		return snapshot.OVSBondsResponse{}, false, s.bondsErr
	}
	payload := s.bonds
	payload.Metadata.NodeName = nodeName
	return payload, s.bondsLive, nil
}

func (s *memorySource) FRRBGP(_ context.Context, nodeName string) (snapshot.FRRBGPResponse, bool, error) {
	s.nodeReads = append(s.nodeReads, nodeName)
	if s.runtimeErr != nil {
		return snapshot.FRRBGPResponse{}, false, s.runtimeErr
	}
	payload := s.bgp
	payload.Metadata.NodeName = nodeName
	return payload, !s.notLive, nil
}

func (s *memorySource) HostRoutes(_ context.Context, nodeName string) (snapshot.HostRoutesResponse, bool, error) {
	s.nodeReads = append(s.nodeReads, nodeName)
	if s.runtimeErr != nil {
		return snapshot.HostRoutesResponse{}, false, s.runtimeErr
	}
	payload := s.routes
	payload.Metadata.NodeName = nodeName
	return payload, !s.notLive, nil
}

// zoneOf builds a healthy zone snapshot around a database.
func zoneOf(node string, db snapshot.LogicalDatabase) snapshot.LogicalTopologySnapshot {
	return snapshot.LogicalTopologySnapshot{
		Metadata: snapshot.Metadata{SchemaVersion: snapshot.SchemaVersionV2, GeneratedAt: testNow.Add(-60e9), SourceHealth: snapshot.SourceHealthy, NodeName: node},
		Database: &db,
		Warnings: []snapshot.Warning{},
	}
}

// dump prints a tool's structured answer, for a failing test's message.
func dump(value any) string {
	data, _ := json.MarshalIndent(value, "", "  ")
	return string(data)
}

// resultSize is the size of a tool result as a client receives it.
func resultSize(t *testing.T, value any) int {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return len(data)
}
