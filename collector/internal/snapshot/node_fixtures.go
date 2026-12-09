package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// readNodeFixture decodes <dir>/<node>.json into payload, or returns
// ErrNotFound: the per-node fixture lookup of the routes that read a node
// live and have no default file (ovn-recon-az0.4). A node name that is not
// a plain file name finds nothing.
func readNodeFixture(dir, nodeName, what string, payload any) error {
	if dir == "" || nodeName == "" || filepath.Base(nodeName) != nodeName {
		return ErrNotFound
	}
	path := filepath.Join(dir, nodeName+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if err := json.Unmarshal(data, payload); err != nil {
		return fmt.Errorf("decode %s fixture %s: %w", what, path, err)
	}
	return nil
}
