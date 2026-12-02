package snapshot

import (
	"context"
	"testing"
)

// BenchmarkSnapshotDecode is what every request for a zone pays before it
// can read anything, a tool call of the MCP server included: the fixture
// store and the disk cache both keep a zone as one JSON file and decode all
// of it per read, optional sections and all. cnv-1 is the largest fixture
// (about 1.6 MB, of which the policy section is about 0.85 MB). Measured
// for plan open question 7 of docs/tasks/MCP_SERVER_PLAN.md.
func BenchmarkSnapshotDecode(b *testing.B) {
	store := NewFileStore("../../fixtures/snapshots", "default.json")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := store.GetByNode(context.Background(), "cnv-1"); err != nil {
			b.Fatal(err)
		}
	}
}
