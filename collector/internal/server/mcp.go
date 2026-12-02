package server

import (
	"context"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// WithMCP mounts the read-only MCP server at /mcp (ovn-recon-khy.1). Its tools
// read through the three methods below, so they resolve zones exactly as the
// REST routes do. Without this call the path is not served.
func (s *Server) WithMCP(options mcpserver.Options) *Server {
	s.mcp = &options
	return s
}

// Status is what GET /api/v1/status reports, with the zone snapshots it was
// reduced from in the same order as its Zones. The REST handler and the MCP
// list_nodes tool both call it, so they agree on every number.
func (s *Server) Status(ctx context.Context) (snapshot.CollectorStatus, []snapshot.LogicalTopologySnapshot, error) {
	if s.nodeLister == nil {
		return snapshot.CollectorStatus{}, nil, mcpserver.ErrNodesUnknown
	}
	collected, err := s.collectZones(ctx)
	if err != nil {
		return snapshot.CollectorStatus{}, nil, err
	}

	status := snapshot.CollectorStatus{
		Metadata: snapshot.ClusterMetadata{
			SchemaVersion: snapshot.StatusSchemaVersion,
			GeneratedAt:   time.Now().UTC(),
			SourceHealth:  collected.sourceHealth,
		},
		Zones:    make([]snapshot.ZoneStatus, 0, len(collected.zones)),
		Warnings: collected.warnings,
	}
	for _, zone := range collected.zones {
		status.Zones = append(status.Zones, snapshot.ZoneStatusOf(zone))
	}
	if s.warming.Load() {
		status.WarmUp = &snapshot.WarmUp{Nodes: int(s.warmNodes.Load()), Done: int(s.warmDone.Load())}
	}
	return status, collected.zones, nil
}

// Snapshot resolves one node's zone snapshot as GET /api/v1/snapshots/{node}
// does, before any section is projected away.
func (s *Server) Snapshot(ctx context.Context, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	return s.collectZoneMarked(ctx, nodeName)
}

// Nodes names the nodes the collector serves a zone for.
func (s *Server) Nodes(ctx context.Context) ([]string, error) {
	if s.nodeLister == nil {
		return nil, mcpserver.ErrNodesUnknown
	}
	return s.nodeLister.ListNodes(ctx)
}
