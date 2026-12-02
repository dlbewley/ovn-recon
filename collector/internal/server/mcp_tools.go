package server

import (
	"context"
	"errors"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The reads behind the MCP tools of ovn-recon-khy.4 (mcpserver.Source). Each
// is the body of a REST route, so a tool and its route cannot disagree.

// Lookup is GET /api/v1/lookup/{kind}/{value} cut to limit hits: a search
// of the stored zone snapshots, which never collects.
func (s *Server) Lookup(ctx context.Context, query snapshot.LookupQuery, limit int) (snapshot.LookupResponse, error) {
	if s.nodeLister == nil {
		return snapshot.LookupResponse{}, mcpserver.ErrNodesUnknown
	}
	nodes, err := s.nodeLister.ListNodes(ctx)
	if err != nil {
		return snapshot.LookupResponse{}, err
	}
	search := snapshot.NewLookupSearch(query)
	warnings := s.searchStoredZones(ctx, nodes, search)
	response := search.Response(limit)
	response.Warnings = append(response.Warnings, warnings...)
	return response, nil
}

// OVSBonds is GET /api/v1/ovs/bonds/{node}. live is true only when the
// answer was read from the node just now: false for a fixture, whether the
// collector runs without a cluster or a probe failed. It reports
// snapshot.ErrNotFound for a node the collector does not know.
func (s *Server) OVSBonds(ctx context.Context, nodeName string) (payload snapshot.OVSBondsResponse, live bool, err error) {
	payload, err = s.resolveOVSBonds(ctx, nodeName)
	if errors.Is(err, errUnknownNode) {
		return snapshot.OVSBondsResponse{}, false, snapshot.ErrNotFound
	}
	if err != nil {
		return snapshot.OVSBondsResponse{}, false, err
	}
	live = s.ovsBondCollector != nil && payload.Metadata.SourceHealth != snapshot.SourceDegraded
	return payload, live, nil
}
