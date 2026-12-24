package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
)

// GetNetworkConfigInput is get_network_config's arguments.
type GetNetworkConfigInput struct {
	Feature        string `json:"feature,omitempty" jsonschema:"Answer for one advanced feature only: its id or label as the capability checklist names it (route-advertisements, evpn, ipsec, ...). Its prerequisites are then shown in full and the settings are left out"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default): the headline values, the settings somebody changed, the checklist with what each unready feature is missing, and conditions that need attention. detailed: every setting with the field it was read from, every prerequisite and note, every condition and every source"`
}

// GetNetworkConfigOutput is get_network_config's answer.
type GetNetworkConfigOutput struct {
	Live          bool               `json:"live" jsonschema:"true only when the configuration was read from the cluster just now. false means fixture data that says nothing about a real cluster"`
	Provenance    string             `json:"provenance" jsonschema:"Where the answer came from, in a sentence. Repeat it when you report a setting"`
	GeneratedAt   string             `json:"generatedAt" jsonschema:"When the configuration was read (RFC 3339)"`
	Summary       string             `json:"summary" jsonschema:"The result in a sentence or two"`
	Overview      []ConfigHeadline   `json:"overview" jsonschema:"The headline values: network type, gateway mode, transport, MTU, IPsec, routing. Empty when the configuration could not be read"`
	Unread        []UnreadSource     `json:"unread,omitempty" jsonschema:"Objects that could not be read. What they hold is missing from this answer: it is unknown, NOT at its default. Say so rather than reporting a default"`
	Notices       []ConfigNotice     `json:"notices,omitempty" jsonschema:"What the model wants said first: a change the operator has not applied, a setting that contradicts another"`
	Applied       *AppliedState      `json:"applied,omitempty" jsonschema:"Whether the operator has applied the spec as written"`
	Capabilities  []ConfigCapability `json:"capabilities" jsonschema:"The advanced features and whether the cluster meets each one's prerequisites"`
	Settings      []ConfigSetting    `json:"settings,omitempty" jsonschema:"The settings. concise: only those somebody changed from the platform default. detailed: all of them"`
	SettingsTotal int                `json:"settingsTotal" jsonschema:"Settings the model read, shown or not"`
	Conditions    []ConfigCondition  `json:"conditions,omitempty" jsonschema:"Conditions of the network operator. concise: only those that are not as expected"`
	Sources       []ConfigSourceRead `json:"sources,omitempty" jsonschema:"Every object read and how it went (detailed only)"`
	More          string             `json:"more,omitempty" jsonschema:"Present when something was left out: how to get it"`
	ConsoleLink   string             `json:"consoleLink" jsonschema:"The Network config tab in OVN Recon, drawn from the same model"`
	NotCovered    string             `json:"notCovered" jsonschema:"What this answer cannot see, and where to look instead"`
}

// ConfigHeadline is one headline value.
type ConfigHeadline struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// UnreadSource is an object the collector could not read.
type UnreadSource struct {
	Source string `json:"source" jsonschema:"The object, by kind and name"`
	Status string `json:"status" jsonschema:"forbidden (the collector's ServiceAccount may not read it), absent (it is not on the cluster) or error"`
	Reason string `json:"reason" jsonschema:"Why, and what is missing from the answer because of it"`
}

// ConfigNotice is something to say first.
type ConfigNotice struct {
	Severity string `json:"severity" jsonschema:"info or warning"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
}

// AppliedState is the spec against what the operator last applied.
type AppliedState struct {
	Status      string              `json:"status" jsonschema:"match (everything in the spec is applied), differs (something is refused or still pending), unavailable (the applied copy or the spec could not be read) or unreadable"`
	Text        string              `json:"text"`
	Differences []AppliedDifference `json:"differences,omitempty" jsonschema:"Fields whose value in the spec is not what the operator last applied"`
}

// AppliedDifference is one field not applied as written.
type AppliedDifference struct {
	Path    string `json:"path"`
	Spec    string `json:"spec"`
	Applied string `json:"applied"`
}

// ConfigCapability is one advanced feature.
type ConfigCapability struct {
	ID            string               `json:"id"`
	Label         string               `json:"label"`
	Status        string               `json:"status" jsonschema:"ready (every prerequisite met), not-ready, or unknown (none unmet, but one could not be read)"`
	StatusText    string               `json:"statusText"`
	Prerequisites []ConfigPrerequisite `json:"prerequisites,omitempty" jsonschema:"concise: the prerequisites that are unmet or unknown. detailed, or with feature: all of them"`
	Notes         []string             `json:"notes,omitempty" jsonschema:"What is known beyond the prerequisites (detailed, or with feature)"`
}

// ConfigPrerequisite is one thing a feature needs.
type ConfigPrerequisite struct {
	Label      string `json:"label" jsonschema:"What is needed"`
	State      string `json:"state" jsonschema:"met, unmet or unknown (it could not be read)"`
	Actual     string `json:"actual" jsonschema:"What the cluster has, or why it could not be read"`
	Source     string `json:"source,omitempty" jsonschema:"The object the value was read from"`
	SourcePath string `json:"sourcePath,omitempty" jsonschema:"The field's path in that object: what to change"`
}

// ConfigSetting is one setting.
type ConfigSetting struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Label   string `json:"label"`
	Value   string `json:"value"`
	Origin  string `json:"origin" jsonschema:"set (written in the spec), default (absent from the spec, so the platform default shown applies), reported (read from a status or ConfigMap) or unset (absent, with no fixed default)"`
	Changed bool   `json:"changed" jsonschema:"Set to something other than the platform default: what somebody chose"`
	// Detailed only.
	Source     string `json:"source,omitempty" jsonschema:"The object the value was read from (detailed only)"`
	SourcePath string `json:"sourcePath,omitempty" jsonschema:"The field's path in that object (detailed only)"`
	Immutable  string `json:"immutable,omitempty" jsonschema:"Why the value cannot be changed on a running cluster, when it cannot (detailed only)"`
	Note       string `json:"note,omitempty"`
}

// ConfigCondition is one condition of the operator or its ClusterOperator.
type ConfigCondition struct {
	Source             string `json:"source"`
	Type               string `json:"type"`
	Status             string `json:"status"`
	Severity           string `json:"severity" jsonschema:"none (as expected), info, warning or danger"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	Note               string `json:"note,omitempty" jsonschema:"What the severity says in words"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
}

// ConfigSourceRead is one object and how reading it went.
type ConfigSourceRead struct {
	Source string `json:"source"`
	Status string `json:"status" jsonschema:"ok, absent, forbidden or error"`
	Detail string `json:"detail,omitempty"`
}

const getNetworkConfigDescription = `Read the cluster-wide network configuration: what the Cluster Network Operator is set to. Use it for "what is the cluster MTU?", "is IPsec on?", "local or shared gateway?", "is this cluster ready for BGP route advertisements / EVPN / no-overlay?", "what has been changed from the defaults?" or "has the operator applied my change?".

It reports the headline values (network type, gateway mode, transport, MTU, IPsec, routing), every setting marked as set in the spec or left to the platform default, a checklist of the advanced features (route advertisements, EVPN, no-overlay, MultiNetworkPolicy, IPsec, hybrid overlay and others) with each prerequisite met, unmet or unknown and the field to change, the operator's conditions, and whether the spec has been applied. Pass feature for one feature's prerequisites in full.

Reading the answer:
- Check unread first. An object listed there could not be read, and what it holds is unknown: never report such a setting as being at its default.
- origin "default" means the field is absent from the spec and the platform default shown applies; changed true marks what somebody chose.
- live false means fixture data from a collector with no cluster connection: do not report it as a cluster's configuration.

It reads nine objects by name at the moment of the call: the operator.openshift.io and config.openshift.io Network named cluster, ClusterOperator network, FeatureGate and Infrastructure cluster, and four optional ConfigMaps in openshift-network-operator. It is the model the console's Network config tab draws, computed by the collector pod's derived-model sidecar; if that is not running the tool says so and every other tool still works. It does not list RouteAdvertisements, VTEPs, Nodes or networks: per-node and per-network state are other tools'. Read-only.`

func registerGetNetworkConfig(server *sdk.Server, d deps) {
	addTool(server, &sdk.Tool{
		Name:        "get_network_config",
		Title:       "Read the cluster network configuration and feature readiness",
		Description: getNetworkConfigDescription,
	}, func(ctx context.Context, _ *sdk.CallToolRequest, input GetNetworkConfigInput) (*sdk.CallToolResult, GetNetworkConfigOutput, error) {
		output, err := getNetworkConfig(ctx, d, input)
		return nil, output, err
	})
}

// The model's notes for the two lists the collector does not read. The plugin
// words them for a console user ("not visible to you"); a tool caller is told
// what is true here instead. get_network_config_test.go runs the real bundle
// to keep these prefixes equal to cnoConfigModel.ts.
var unlistedNotes = map[string]string{
	"RouteAdvertisements could not be listed": "RouteAdvertisements are not listed by this tool: whether any exists, and whether it is accepted, is on the console's Network config tab",
	"VTEPs could not be listed":               "VTEPs are not listed by this tool: whether any exists is on the console's Network config tab",
}

func getNetworkConfig(ctx context.Context, d deps, input GetNetworkConfigInput) (GetNetworkConfigOutput, error) {
	detailed, err := parseFormat(input.ResponseFormat)
	if err != nil {
		return GetNetworkConfigOutput{}, err
	}
	tab := d.links.clusterNetworkConfig()
	// Asked before anything is read: without the sidecar there is no answer,
	// and no reason to spend nine API reads finding that out.
	if d.models == nil {
		return GetNetworkConfigOutput{}, errNoSidecar(models.ErrNotConfigured, tab)
	}

	inputs, live, err := d.source.NetworkConfig(ctx)
	if errors.Is(err, ErrNoNetworkConfig) {
		return GetNetworkConfigOutput{}, fmt.Errorf("this collector has nothing to read the cluster network configuration from: it has neither a working cluster client nor a fixture for it. Every other tool is unaffected. The console's Network config tab shows it (%s)", tab)
	}
	if err != nil {
		return GetNetworkConfigOutput{}, fmt.Errorf("the collector could not read the cluster network configuration (%v). Retry shortly; every other tool is unaffected", err)
	}
	generatedAt := d.now()
	inputs.Now = generatedAt.UnixMilli()

	model, err := d.models.NetworkConfig(ctx, inputs)
	if err != nil {
		return GetNetworkConfigOutput{}, errNoSidecar(err, tab)
	}

	output := GetNetworkConfigOutput{
		Live:         live,
		GeneratedAt:  timestamp(generatedAt),
		Overview:     []ConfigHeadline{},
		Capabilities: []ConfigCapability{},
		ConsoleLink:  tab,
		NotCovered:   "Cluster-wide configuration only, from nine objects read by name. Not read here: RouteAdvertisements and VTEP resources, the masquerade subnet each Node reports and its address layout, and anything per node or per network. The console's Network config tab shows those (" + tab + "); a node's BGP sessions are get_bgp_state's.",
	}
	if live {
		output.Provenance = "Live: read from the cluster's API at " + output.GeneratedAt + " with the collector's own ServiceAccount, and modelled as the console's Network config tab models it."
	} else {
		output.Provenance = "NOT LIVE: this collector runs without a cluster connection and serves a captured fixture. It says nothing about a real cluster's configuration."
	}

	for _, chip := range model.Summary {
		output.Overview = append(output.Overview, ConfigHeadline{Label: chip.Label, Value: chip.Value})
	}
	for _, source := range model.Sources {
		name := sourceName(source)
		detail := source.Message
		if source.Status == "absent" && source.Optional {
			detail = "Optional: the operator creates it only when it has something to record"
		}
		if detailed {
			output.Sources = append(output.Sources, ConfigSourceRead{Source: name, Status: source.Status, Detail: detail})
		}
		if unread, isUnread := unreadSource(source, name); isUnread {
			output.Unread = append(output.Unread, unread)
		}
	}
	for _, notice := range model.Notices {
		output.Notices = append(output.Notices, ConfigNotice{Severity: notice.Severity, Title: notice.Title, Body: notice.Body})
	}
	// "loading" cannot happen here (every read has answered); anything else
	// is worth a line, a match included: it answers "was my change applied?".
	if model.Applied.Status != "" && model.Applied.Status != "loading" {
		applied := &AppliedState{Status: model.Applied.Status, Text: forToolCaller(model.Applied.Text)}
		for _, difference := range model.Applied.Differences {
			applied.Differences = append(applied.Differences, AppliedDifference{Path: difference.Path, Spec: difference.Spec, Applied: difference.Applied})
		}
		output.Applied = applied
	}

	feature := strings.TrimSpace(input.Feature)
	capabilities := model.Capabilities
	if feature != "" && len(capabilities) > 0 {
		wanted, found := findCapability(capabilities, feature)
		if !found {
			known := make([]string, 0, len(capabilities))
			for _, capability := range capabilities {
				known = append(known, fmt.Sprintf("%s (%s)", capability.ID, capability.Label))
			}
			return GetNetworkConfigOutput{}, fmt.Errorf("no feature %q in the capability checklist. Use one of: %s. Omit feature for all of them", feature, strings.Join(known, ", "))
		}
		capabilities = []models.Capability{wanted}
	}
	ready, notReady, unknown := []string{}, []string{}, []string{}
	for _, capability := range capabilities {
		entry := ConfigCapability{ID: capability.ID, Label: capability.Label, Status: capability.Status, StatusText: capability.StatusText}
		full := detailed || feature != ""
		for _, prerequisite := range capability.Prerequisites {
			if !full && prerequisite.State == "met" {
				continue
			}
			entry.Prerequisites = append(entry.Prerequisites, ConfigPrerequisite{
				Label: prerequisite.Label, State: prerequisite.State, Actual: prerequisite.Actual,
				Source: prerequisite.Source, SourcePath: prerequisite.SourcePath,
			})
		}
		if full {
			for _, note := range capability.Notes {
				entry.Notes = append(entry.Notes, forToolCaller(note))
			}
		}
		output.Capabilities = append(output.Capabilities, entry)
		switch capability.Status {
		case "ready":
			ready = append(ready, capability.Label)
		case "not-ready":
			notReady = append(notReady, capability.Label)
		default:
			unknown = append(unknown, capability.Label)
		}
	}

	changed := 0
	for _, section := range model.Sections {
		for _, row := range section.Rows {
			output.SettingsTotal++
			if row.Changed {
				changed++
			}
			if feature != "" || (!detailed && !row.Changed) {
				continue
			}
			setting := ConfigSetting{ID: row.ID, Section: section.Title, Label: row.Label, Value: row.Value, Origin: row.Origin, Changed: row.Changed, Note: row.Note}
			if detailed {
				setting.Source, setting.SourcePath, setting.Immutable = row.Source, row.SourcePath, row.Immutable
			}
			output.Settings = append(output.Settings, setting)
		}
	}

	attention := 0
	for _, condition := range model.Conditions {
		if condition.Severity != "none" {
			attention++
		}
		if feature != "" || (!detailed && condition.Severity == "none") {
			continue
		}
		entry := ConfigCondition{Source: condition.Source, Type: condition.Type, Status: condition.Status, Severity: condition.Severity, Reason: condition.Reason, Note: condition.Note}
		if detailed || condition.Severity != "none" {
			entry.Message = condition.Message
		}
		if detailed {
			entry.LastTransitionTime = condition.LastTransitionTime
		}
		output.Conditions = append(output.Conditions, entry)
	}

	output.Summary = networkConfigSummary(output, live, feature, changed, attention, ready, notReady, unknown)
	switch {
	case feature != "":
		output.More = "Narrowed to one feature. Omit feature for the settings, the conditions and the whole checklist."
	case !detailed && output.SettingsTotal > len(output.Settings):
		output.More = fmt.Sprintf("Showing the %d settings changed from the platform default, of %d. response_format=detailed lists every setting with the field it was read from, every prerequisite and every condition; feature=ID gives one feature's prerequisites in full.", len(output.Settings), output.SettingsTotal)
	}
	return output, nil
}

// networkConfigSummary is the answer in a sentence or two, the unread
// sources first: they change how everything after them should be read.
func networkConfigSummary(output GetNetworkConfigOutput, live bool, feature string, changed, attention int, ready, notReady, unknown []string) string {
	parts := []string{}
	if !live {
		parts = append(parts, "Not live data.")
	}
	if len(output.Unread) > 0 {
		names := make([]string, 0, len(output.Unread))
		for _, unread := range output.Unread {
			names = append(names, unread.Source)
		}
		parts = append(parts, fmt.Sprintf("Could not read %s: what it holds is unknown, not default (see unread).", listNames(names)))
	}
	if len(output.Overview) > 0 {
		headlines := make([]string, 0, len(output.Overview))
		for _, headline := range output.Overview {
			headlines = append(headlines, headline.Label+" "+headline.Value)
		}
		parts = append(parts, strings.Join(headlines, "; ")+".")
	}
	if feature != "" {
		for _, capability := range output.Capabilities {
			parts = append(parts, fmt.Sprintf("%s: %s.", capability.Label, capability.StatusText))
		}
		if len(output.Capabilities) == 0 {
			parts = append(parts, "The capability checklist could not be built: the network operator's configuration was not read.")
		}
		return strings.Join(parts, " ")
	}
	if output.SettingsTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d of %d settings changed from the platform default.", changed, output.SettingsTotal))
	}
	if len(output.Capabilities) > 0 {
		parts = append(parts, fmt.Sprintf("Features: %d ready, %d not ready, %d unknown.", len(ready), len(notReady), len(unknown)))
		if len(ready) > 0 {
			parts = append(parts, "Ready: "+strings.Join(ready, ", ")+".")
		}
	}
	if output.Applied != nil && output.Applied.Status == "differs" {
		parts = append(parts, "The operator has not applied the spec as written (see applied).")
	}
	if attention > 0 {
		parts = append(parts, fmt.Sprintf("%d operator conditions need attention.", attention))
	}
	return strings.Join(parts, " ")
}

// sourceName names a source by kind and name, with the ConfigMaps' namespace.
func sourceName(source models.ConfigSource) string {
	resource := source.Resource
	name := resource.Kind + " " + resource.Name
	if strings.Contains(resource.APIVersion, "/") {
		name += " (" + strings.SplitN(resource.APIVersion, "/", 2)[0] + ")"
	}
	if resource.Namespace != "" {
		name += " in " + resource.Namespace
	}
	return name
}

// unreadSource says what a source that was not read costs the answer. An
// optional ConfigMap that is not there is ordinary, and not unread.
func unreadSource(source models.ConfigSource, name string) (UnreadSource, bool) {
	if source.Status == "ok" || (source.Status == "absent" && source.Optional) {
		return UnreadSource{}, false
	}
	missing := map[string]string{
		"operatorNetwork":          "every setting of the operator's spec, the headline values and the capability checklist",
		"configNetwork":            "the cluster and service networks, the network type and the MTU as the cluster reports them",
		"clusterOperator":          "the operator's Available, Progressing and Degraded conditions",
		"featureGate":              "which feature gates are on, so a gated prerequisite reads unknown",
		"infrastructure":           "the platform and control plane topology",
		"configMap:appliedCluster": "whether the operator has applied the spec",
		"configMap:mtu":            "the MTU the operator probed",
		"configMap:overrides":      "any override of the OVN-Kubernetes configuration",
		"configMap:gatewayMode":    "any gateway mode override",
	}[source.ID]
	if missing == "" {
		missing = "what it holds"
	}
	var why string
	switch source.Status {
	case "forbidden":
		why = "The collector's ServiceAccount may not read it"
	case "absent":
		why = "It is not on the cluster"
	default:
		why = "The read failed"
	}
	if source.Message != "" {
		why += " (" + source.Message + ")"
	}
	return UnreadSource{Source: name, Status: source.Status, Reason: why + ". Missing from this answer, and unknown rather than default: " + missing + "."}, true
}

// findCapability matches a feature by id or label, ignoring case, spaces and
// the difference between - and _.
func findCapability(capabilities []models.Capability, feature string) (models.Capability, bool) {
	fold := func(value string) string {
		return strings.NewReplacer(" ", "-", "_", "-").Replace(strings.ToLower(strings.TrimSpace(value)))
	}
	wanted := fold(feature)
	for _, capability := range capabilities {
		if fold(capability.ID) == wanted || fold(capability.Label) == wanted {
			return capability, true
		}
	}
	return models.Capability{}, false
}

// forToolCaller rewords the model's text that addresses a console user.
func forToolCaller(text string) string {
	for prefix, replacement := range unlistedNotes {
		if strings.HasPrefix(text, prefix) {
			return replacement
		}
	}
	return strings.ReplaceAll(text, "is not visible to you", "may not be read by the collector's ServiceAccount")
}

// errNoSidecar is the tool's error when the derived-model sidecar gave no
// answer, written so the caller knows nothing else is broken.
func errNoSidecar(err error, tab string) error {
	if errors.Is(err, models.ErrNotConfigured) {
		return fmt.Errorf("get_network_config needs the collector's derived-model sidecar, and this collector was started without one (COLLECTOR_MODELS_SOCKET is not set; the operator adds the container when it deploys a collector of this version). Nothing is wrong with the cluster, and every other tool works without it. The console's Network config tab shows the same settings (%s)", tab)
	}
	return fmt.Errorf("get_network_config could not answer: %v. The derived-model sidecar is a second container of the collector pod; it may still be starting, so retry shortly. Nothing was read as a default, and every other tool works without it. The console's Network config tab shows the same settings (%s)", err, tab)
}
