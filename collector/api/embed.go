// Package api holds the collector's JSON schema contracts and embeds the ones
// the binary serves itself.
package api

import _ "embed"

// LogicalTopologySnapshotSchema is logical-topology-snapshot.schema.json, the
// contract of GET /api/v1/snapshots/{node}. The MCP server serves it as a
// resource (ovn-recon-khy.1).
//
//go:embed logical-topology-snapshot.schema.json
var LogicalTopologySnapshotSchema []byte
