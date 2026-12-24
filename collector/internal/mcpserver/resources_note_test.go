package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// toolWord is a bare word shaped like a tool name; a trailing underscore (the
// gateway's prefix, ovnrecon_) does not match.
var toolWord = regexp.MustCompile(`\b[a-z]+(?:_[a-z]+)+\b`)

// TestResourceURIsCarryAnAccessNote: a client behind an MCP gateway cannot
// read a resource (ovn-recon-khy.14), so a tool file that hands out a
// resource URI must hand out the note with it, and the notes may name only
// tools that exist.
func TestResourceURIsCarryAnAccessNote(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	handedOut := regexp.MustCompile(`nodeSnapshotURI\(|schemaResourceURI|eventReasonsResourceURI|ovnrecon://`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "resources.go" {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if handedOut.Match(source) && !strings.Contains(string(source), "snapshotResourceNote") {
			t.Errorf("%s hands out a resource URI without snapshotResourceNote", file)
		}
	}

	registered := map[string]bool{}
	for _, name := range registeredTools(t, connect(t, newFixtureSource(), Options{})) {
		registered[name] = true
	}
	for _, note := range []string{snapshotResourceNote, resourceAccessNote} {
		for _, word := range toolWord.FindAllString(note, -1) {
			if !registered[word] {
				t.Errorf("note names %q, which is not a registered tool", word)
			}
		}
	}
}
