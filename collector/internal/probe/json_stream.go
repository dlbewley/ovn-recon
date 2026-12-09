package probe

import (
	"encoding/json"
	"strings"
)

// decodeJSONDocuments splits output that is several JSON documents one
// after another: what vtysh prints for several -c commands, and what a
// shell prints for several `ip -j` commands. It stops at the first text
// that is not JSON and returns what it read before it.
func decodeJSONDocuments(output string) []json.RawMessage {
	decoder := json.NewDecoder(strings.NewReader(output))
	documents := []json.RawMessage{}
	for {
		var document json.RawMessage
		if err := decoder.Decode(&document); err != nil {
			return documents
		}
		documents = append(documents, document)
	}
}

// snippet is the start of a probe's output, for an error message.
func snippet(output string) string {
	output = strings.Join(strings.Fields(output), " ")
	if len(output) > 160 {
		return output[:160] + "..."
	}
	return output
}
