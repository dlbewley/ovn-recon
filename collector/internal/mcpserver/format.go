package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The response_format argument every tool takes.
const (
	responseFormatArgument = "response_format"
	formatConcise          = "concise"
	formatDetailed         = "detailed"
)

// namesInAnError caps the names an error message lists, so a wrong argument
// on a large cluster does not cost a page of node names.
const namesInAnError = 20

// parseFormat reads response_format; empty means concise.
func parseFormat(raw string) (detailed bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", formatConcise:
		return false, nil
	case formatDetailed:
		return true, nil
	default:
		return false, fmt.Errorf("response_format %q is not valid. Use %q (the default: names and counts) or %q (adds breakdowns, subnets, links and warning text)", raw, formatConcise, formatDetailed)
	}
}

// page is a window over a list of total items.
type page struct {
	start, end, total int
}

// paginate applies limit and offset. A limit of zero means the default; one
// over the maximum is lowered to it rather than refused.
func paginate(total, limit, offset, defaultLimit, maxLimit int) (page, error) {
	if limit < 0 || offset < 0 {
		return page{}, fmt.Errorf("limit and offset must not be negative (got limit=%d, offset=%d). Omit both for the first page", limit, offset)
	}
	if limit == 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)
	if offset > total {
		return page{}, fmt.Errorf("offset %d is past the end: there are %d. Use an offset between 0 and %d", offset, total, max(total-1, 0))
	}
	return page{start: offset, end: min(offset+limit, total), total: total}, nil
}

// more says how to get what the page left out, or nothing when it is whole.
// what names the items ("zones"); narrow, when set, names a cheaper way than
// paging to reach one of them.
func (p page) more(what, narrow string) string {
	if p.end >= p.total {
		return ""
	}
	message := fmt.Sprintf("Showing %s %d to %d of %d. Call again with offset=%d for the next page", what, p.start+1, p.end, p.total, p.end)
	if narrow != "" {
		message += ", or " + narrow
	}
	return message + "."
}

// ageSeconds is how old a snapshot is, never negative (clocks differ).
func ageSeconds(now, generatedAt time.Time) int64 {
	if generatedAt.IsZero() {
		return 0
	}
	return max(int64(now.Sub(generatedAt).Seconds()), 0)
}

// timestamp formats a time for output; empty for the zero time.
func timestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Warning is a collector warning as a tool reports it.
type Warning struct {
	Code    string `json:"code" jsonschema:"Stable warning code, for example LIVE_PROBE_FAILED (a fixture or cache entry stands in for a live read), SNAPSHOT_STALE, COLLECTOR_WARMING, ZONE_COLLECTION_FAILED"`
	Message string `json:"message,omitempty" jsonschema:"What happened, in the collector's words"`
}

func warningsOf(warnings []snapshot.Warning) []Warning {
	out := make([]Warning, 0, len(warnings))
	for _, warning := range warnings {
		out = append(out, Warning{Code: warning.Code, Message: warning.Message})
	}
	return out
}

func warningCodes(warnings []snapshot.Warning) []string {
	codes := []string{}
	for _, warning := range warnings {
		if !slices.Contains(codes, warning.Code) {
			codes = append(codes, warning.Code)
		}
	}
	return codes
}

// listNames joins up to namesInAnError names for an error message.
func listNames(names []string) string {
	sorted := slices.Clone(names)
	sort.Strings(sorted)
	if len(sorted) <= namesInAnError {
		return strings.Join(sorted, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(sorted[:namesInAnError], ", "), len(sorted)-namesInAnError)
}

// errUnknownNode is the error for a node the collector serves no zone for.
// The file store answers any name with a placeholder, so a tool has to check
// the name itself to give an answer worth acting on.
func errUnknownNode(nodeName string, known []string) error {
	if len(known) == 0 {
		return fmt.Errorf("node %q is not known to the collector, which currently serves no node at all. Call list_nodes to see its state", nodeName)
	}
	return fmt.Errorf("node %q is not known to the collector. Known nodes: %s. Node names are exact; call list_nodes for the full list", nodeName, listNames(known))
}

// resolveSnapshot checks the node name against the collector's nodes and
// returns its zone snapshot, with errors written for the caller to act on.
func resolveSnapshot(ctx context.Context, source Source, nodeName string) (snapshot.LogicalTopologySnapshot, error) {
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return snapshot.LogicalTopologySnapshot{}, errors.New("node is required. Call list_nodes for the node names")
	}
	known, err := source.Nodes(ctx)
	switch {
	case errors.Is(err, ErrNodesUnknown):
		// No list to check against: let the snapshot read decide.
	case err != nil:
		return snapshot.LogicalTopologySnapshot{}, fmt.Errorf("the collector could not list the cluster's nodes (%v). This is usually brief; retry, and if it lasts call list_nodes to see the collector's health", err)
	case !slices.Contains(known, nodeName):
		return snapshot.LogicalTopologySnapshot{}, errUnknownNode(nodeName, known)
	}

	payload, err := source.Snapshot(ctx, nodeName)
	if errors.Is(err, snapshot.ErrNotFound) {
		return snapshot.LogicalTopologySnapshot{}, errUnknownNode(nodeName, known)
	}
	if err != nil {
		return snapshot.LogicalTopologySnapshot{}, fmt.Errorf("the collector could not read the zone of node %q (%v). Retry shortly; list_nodes shows whether the zone is being collected", nodeName, err)
	}
	if payload.Metadata.NodeName == "" {
		payload.Metadata.NodeName = nodeName
	}
	return payload, nil
}
