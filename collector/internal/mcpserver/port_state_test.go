package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

func TestSwitchPortStateByType(t *testing.T) {
	yes, no := true, false
	for _, test := range []struct {
		name     string
		port     snapshot.LogicalSwitchPortRow
		state    string
		readDown bool
	}{
		{"vif up", snapshot.LogicalSwitchPortRow{Up: &yes}, portStateUp, false},
		{"vif down", snapshot.LogicalSwitchPortRow{Up: &no}, portStateDown, true},
		{"vif unset", snapshot.LogicalSwitchPortRow{}, portStateUnknown, false},
		{"vif disabled", snapshot.LogicalSwitchPortRow{Up: &yes, Enabled: &no}, portStateDisabled, false},
		{"router", snapshot.LogicalSwitchPortRow{Type: "router", Up: &yes}, portStateUp, false},
		{"remote up", snapshot.LogicalSwitchPortRow{Type: "remote", Up: &yes}, portStateUp, false},
		{"remote down", snapshot.LogicalSwitchPortRow{Type: "remote", Up: &no}, portStateDown, true},
		{"virtual down", snapshot.LogicalSwitchPortRow{Type: "virtual", Up: &no}, portStateDown, true},
		{"external down", snapshot.LogicalSwitchPortRow{Type: "external", Up: &no}, portStateDown, true},
		// Always false in OVN, whatever the port is doing.
		{"localnet", snapshot.LogicalSwitchPortRow{Type: "localnet", Up: &no}, portStateNotApplicable, false},
		{"localnet unset", snapshot.LogicalSwitchPortRow{Type: "localnet"}, portStateNotApplicable, false},
		{"localport", snapshot.LogicalSwitchPortRow{Type: "localport", Up: &no}, portStateNotApplicable, false},
		// Administrative state still applies to them.
		{"localnet disabled", snapshot.LogicalSwitchPortRow{Type: "localnet", Up: &no, Enabled: &no}, portStateDisabled, false},
	} {
		if got := switchPortState(test.port); got != test.state {
			t.Errorf("%s: state = %s, want %s", test.name, got, test.state)
		}
		if got := switchPortIsDown(test.port); got != test.readDown {
			t.Errorf("%s: read as down = %v, want %v", test.name, got, test.readDown)
		}
	}
}

// The claim the helper rests on, held against the captured zones: every
// localnet port has up=false and every router port up=true. A capture that
// breaks this means OVN changed and lspUpIsNeverSet needs another look.
func TestFixturesHoldTheUpValuesTheHelperAssumes(t *testing.T) {
	files, err := filepath.Glob("../../fixtures/snapshots/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no snapshot fixtures: %v", err)
	}
	localnets := 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var payload snapshot.LogicalTopologySnapshot
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if payload.Database == nil {
			continue
		}
		for _, port := range payload.Database.LogicalSwitchPorts {
			switch port.Type {
			case lspTypeLocalnet:
				localnets++
				if port.Up == nil || *port.Up {
					t.Errorf("%s: localnet port %s has up=%v, want false", file, port.Name, port.Up)
				}
			case lspTypeRouter:
				if port.Up == nil || !*port.Up {
					t.Errorf("%s: router port %s is not up=true", file, port.Name)
				}
			}
		}
	}
	if localnets == 0 {
		t.Error("the fixtures hold no localnet port, so nothing was checked")
	}
}
