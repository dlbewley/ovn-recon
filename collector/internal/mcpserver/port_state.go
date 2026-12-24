package mcpserver

import "github.com/dlbewley/ovn-recon/collector/internal/snapshot"

// What a tool may say about a switch port's state. Every tool that prints or
// acts on Logical_Switch_Port.up goes through switchPortState, so none of
// them reads the column for a type where it says nothing.
const (
	portStateUp       = "up"
	portStateDown     = "down"
	portStateDisabled = "disabled"
	portStateUnknown  = "unknown"
	// portStateNotApplicable is a port type no chassis binds: its up is
	// false by construction, and reading it as down would be wrong.
	portStateNotApplicable = "not-applicable"

	lspTypeLocalport = "localport"
)

// lspUpIsNeverSet reports whether ovn-northd leaves up false for every port
// of the type, working or not.
//
// northd (handle_port_binding_changes, OVN 26.03) writes up=true for the
// router and switch types, and otherwise true only when the southbound
// Port_Binding has a chassis. No chassis claims a localnet port (every
// chassis with the bridge mapping realises it) or a localport (every chassis
// has it, and ovn-controller releases any claim), so theirs is always false.
// ovn-nb(5) states the rule and names only router as an exception; the
// per-type consequence is from the source and the fixtures (ovn-recon-khy.16).
//
// Other types are left as reported: a VIF, virtual, external, l2gateway or
// vtep port is bound by a chassis, and a remote port is true once northd has
// bound it to its remote chassis.
func lspUpIsNeverSet(portType string) bool {
	return portType == lspTypeLocalnet || portType == lspTypeLocalport
}

// switchPortState is the one reading of a switch port's enabled and up
// columns: disabled, not-applicable, unknown, up or down.
func switchPortState(port snapshot.LogicalSwitchPortRow) string {
	switch {
	case port.Enabled != nil && !*port.Enabled:
		return portStateDisabled
	case lspUpIsNeverSet(port.Type):
		return portStateNotApplicable
	case port.Up == nil:
		return portStateUnknown
	case *port.Up:
		return portStateUp
	default:
		return portStateDown
	}
}

// switchPortIsDown reports whether OVN says the port is not bound to a
// chassis, for a port type where that is a statement about the port.
func switchPortIsDown(port snapshot.LogicalSwitchPortRow) bool {
	return !lspUpIsNeverSet(port.Type) && port.Up != nil && !*port.Up
}
