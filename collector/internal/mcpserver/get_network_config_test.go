package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/models/modelstest"
	"github.com/dlbewley/ovn-recon/collector/internal/netconfig"
)

// get_network_config (ovn-recon-khy.10.1), against the real derived-model
// sidecar: the bundle built from the plugin's src/, run under Node. The
// fixtures are the plugin's own (test/fixtures/network-config), the ones the
// Network config tab's Jest suites read.

// pluginNetworkConfigFixtures are the plugin's captures, by file name.
func pluginNetworkConfigFixtures(t *testing.T) map[string]models.NetworkConfigRequest {
	t.Helper()
	dir := filepath.Join(modelstest.RepoRoot(), "test", "fixtures", "network-config")
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) < 3 {
		t.Fatalf("the plugin's network configuration fixtures: %v, %v", files, err)
	}
	out := map[string]models.NetworkConfigRequest{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// A FileReader reads cluster.json in a directory: the collector's
		// fixture has the plugin fixtures' shape.
		one := t.TempDir()
		if err := os.WriteFile(filepath.Join(one, netconfig.FixtureFile), data, 0o600); err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(file)] = netconfig.NewFileReader(one).Read(context.Background())
	}
	return out
}

func networkConfigRequest(t *testing.T, fixture string) models.NetworkConfigRequest {
	t.Helper()
	request, ok := pluginNetworkConfigFixtures(t)[fixture]
	if !ok {
		t.Fatalf("no fixture %s", fixture)
	}
	return request
}

// TestGetNetworkConfigAgreesWithTheModelForEveryFixture: what the tool says is
// what the plugin's model says, for each fixture. The model is asked for
// directly from the same sidecar (collector/models/bundle.test.ts shows that
// answer equal to the plugin's own module); the detailed answer must carry
// every setting, prerequisite, condition and headline of it, unchanged.
func TestGetNetworkConfigAgreesWithTheModelForEveryFixture(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))
	for name, request := range pluginNetworkConfigFixtures(t) {
		t.Run(name, func(t *testing.T) {
			request.Now = testNow.UnixMilli()
			model, err := client.NetworkConfig(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			session := connect(t, &memorySource{networkConfig: request, networkConfigLive: true}, Options{Models: client})
			var output GetNetworkConfigOutput
			call(t, session, "get_network_config", map[string]any{"response_format": "detailed"}, &output)

			if !output.Live || !strings.HasPrefix(output.Provenance, "Live: read from the cluster's API") {
				t.Errorf("live = %v, provenance = %q", output.Live, output.Provenance)
			}

			wantSettings := []ConfigSetting{}
			for _, section := range model.Sections {
				for _, row := range section.Rows {
					wantSettings = append(wantSettings, ConfigSetting{
						ID: row.ID, Section: section.Title, Label: row.Label, Value: row.Value, Origin: row.Origin, Changed: row.Changed,
						Source: row.Source, SourcePath: row.SourcePath, Immutable: row.Immutable, Note: row.Note,
					})
				}
			}
			if len(wantSettings) < 30 {
				t.Fatalf("the model has only %d settings: the fixture did not load", len(wantSettings))
			}
			if !reflect.DeepEqual(output.Settings, wantSettings) {
				t.Errorf("settings differ from the model's rows:\n got %s\nwant %s", dump(output.Settings), dump(wantSettings))
			}
			if output.SettingsTotal != len(wantSettings) {
				t.Errorf("settingsTotal = %d, want %d", output.SettingsTotal, len(wantSettings))
			}

			wantOverview := []ConfigHeadline{}
			for _, chip := range model.Summary {
				wantOverview = append(wantOverview, ConfigHeadline{Label: chip.Label, Value: chip.Value})
			}
			if !reflect.DeepEqual(output.Overview, wantOverview) {
				t.Errorf("overview = %v, want %v", output.Overview, wantOverview)
			}

			if len(output.Capabilities) != len(model.Capabilities) || len(model.Capabilities) < 5 {
				t.Fatalf("%d capabilities, the model has %d", len(output.Capabilities), len(model.Capabilities))
			}
			for index, capability := range model.Capabilities {
				got := output.Capabilities[index]
				if got.ID != capability.ID || got.Label != capability.Label || got.Status != capability.Status || got.StatusText != capability.StatusText {
					t.Errorf("capability %s = %+v, the model has %+v", capability.ID, got, capability)
				}
				wantPrerequisites := []ConfigPrerequisite(nil)
				for _, p := range capability.Prerequisites {
					wantPrerequisites = append(wantPrerequisites, ConfigPrerequisite{Label: p.Label, State: p.State, Actual: p.Actual, Source: p.Source, SourcePath: p.SourcePath})
				}
				if !reflect.DeepEqual(got.Prerequisites, wantPrerequisites) {
					t.Errorf("capability %s prerequisites = %v, the model has %v", capability.ID, got.Prerequisites, wantPrerequisites)
				}
				if len(got.Notes) != len(capability.Notes) {
					t.Errorf("capability %s has %d notes, the model has %d", capability.ID, len(got.Notes), len(capability.Notes))
				}
			}

			wantConditions := []ConfigCondition(nil)
			for _, c := range model.Conditions {
				wantConditions = append(wantConditions, ConfigCondition{
					Source: c.Source, Type: c.Type, Status: c.Status, Severity: c.Severity, Reason: c.Reason,
					Message: c.Message, Note: c.Note, LastTransitionTime: c.LastTransitionTime,
				})
			}
			if !reflect.DeepEqual(output.Conditions, wantConditions) {
				t.Errorf("conditions = %s\nthe model has %s", dump(output.Conditions), dump(wantConditions))
			}

			if output.Applied == nil || output.Applied.Status != model.Applied.Status || len(output.Applied.Differences) != len(model.Applied.Differences) {
				t.Errorf("applied = %+v, the model has %+v", output.Applied, model.Applied)
			}
			if len(output.Sources) != 9 {
				t.Errorf("sources = %v, want the nine", output.Sources)
			}
			// Every object the fixture holds was read; the ConfigMaps it lacks are optional.
			if len(output.Unread) != 0 {
				t.Errorf("unread = %v, want none", output.Unread)
			}
			// The model's text for a console user never reaches a tool caller.
			if text := dump(output); strings.Contains(text, "to you") {
				t.Errorf("the answer addresses a console user:\n%s", text)
			}
		})
	}
}

func settingOf(output GetNetworkConfigOutput, id string) (ConfigSetting, bool) {
	for _, setting := range output.Settings {
		if setting.ID == id {
			return setting, true
		}
	}
	return ConfigSetting{}, false
}

func headlineOf(output GetNetworkConfigOutput, label string) string {
	for _, headline := range output.Overview {
		if headline.Label == label {
			return headline.Value
		}
	}
	return ""
}

func capabilityOf(output GetNetworkConfigOutput, id string) ConfigCapability {
	for _, capability := range output.Capabilities {
		if capability.ID == id {
			return capability
		}
	}
	return ConfigCapability{}
}

// The values a reader would ask for, as the plugin's own suites state them
// for these fixtures.
func TestGetNetworkConfigDefaultClusterIsAllDefaults(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))
	session := connect(t, &memorySource{networkConfig: networkConfigRequest(t, "default.json"), networkConfigLive: true}, Options{Models: client, ConsoleURL: "https://console.example.com"})

	var concise GetNetworkConfigOutput
	result := call(t, session, "get_network_config", nil, &concise)
	for label, want := range map[string]string{"Network type": "OVNKubernetes", "Gateway mode": "Shared", "Transport": "Geneve", "MTU": "1400", "IPsec": "Disabled", "Routing": "None"} {
		if got := headlineOf(concise, label); got != want {
			t.Errorf("%s = %q, want %q", label, got, want)
		}
	}
	// Nothing changed, so concise lists no setting and says how to see them.
	if len(concise.Settings) != 0 || concise.SettingsTotal < 30 {
		t.Errorf("settings = %v of %d, want none shown", concise.Settings, concise.SettingsTotal)
	}
	wantContains(t, concise.Summary, "0 of ", "settings changed from the platform default", "MTU 1400")
	wantContains(t, concise.More, "response_format=detailed", "feature=ID")
	if concise.ConsoleLink != "https://console.example.com/ovn-recon/network-config" {
		t.Errorf("consoleLink = %q", concise.ConsoleLink)
	}
	wantContains(t, concise.NotCovered, "RouteAdvertisements", "get_bgp_state", concise.ConsoleLink)
	if len(concise.Sources) != 0 {
		t.Errorf("concise lists sources: %v", concise.Sources)
	}

	routes := capabilityOf(concise, "route-advertisements")
	if routes.Status != "not-ready" || len(routes.Prerequisites) == 0 || len(routes.Notes) != 0 {
		t.Errorf("route advertisements = %+v, want not-ready with its unmet prerequisites and no notes", routes)
	}
	for _, prerequisite := range routes.Prerequisites {
		if prerequisite.State == "met" || prerequisite.SourcePath == "" {
			t.Errorf("concise shows prerequisite %+v: want only unmet or unknown ones, each with the field to change", prerequisite)
		}
	}
	// Small enough to read: the concise answer of a whole cluster.
	if size := resultSize(t, result.StructuredContent); size > 8000 {
		t.Errorf("concise answer is %d bytes", size)
	}

	var detailed GetNetworkConfigOutput
	call(t, session, "get_network_config", map[string]any{"response_format": "detailed"}, &detailed)
	// Absent from the spec: the platform default, marked as one, with the field to set.
	transport, ok := settingOf(detailed, "transport")
	if !ok || transport.Value != "Geneve" || transport.Origin != "default" || transport.Changed || !strings.HasSuffix(transport.SourcePath, "ovnKubernetesConfig.transport") {
		t.Errorf("transport = %+v, want Geneve by default with its field path", transport)
	}
	// Written in the spec at the default's value: set, and not a change.
	ipsec, ok := settingOf(detailed, "ipsec-mode")
	if !ok || ipsec.Value != "Disabled" || ipsec.Origin != "set" || ipsec.Changed {
		t.Errorf("ipsec-mode = %+v, want Disabled, set and unchanged", ipsec)
	}
}

func TestGetNetworkConfigShowsWhatACaptureChanged(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))
	session := connect(t, &memorySource{networkConfig: networkConfigRequest(t, "ocp-5.0-capture.json"), networkConfigLive: true}, Options{Models: client})

	var concise GetNetworkConfigOutput
	call(t, session, "get_network_config", nil, &concise)
	if got := headlineOf(concise, "Gateway mode"); got != "Local" {
		t.Errorf("gateway mode = %q, want Local", got)
	}
	if got := headlineOf(concise, "Routing"); got != "FRR + route advertisements" {
		t.Errorf("routing = %q", got)
	}
	for id, want := range map[string]string{"routing-via-host": "true", "ip-forwarding": "Global", "routing-providers": "FRR", "route-advertisements": "Enabled", "use-multi-network-policy": "true"} {
		setting, ok := settingOf(concise, id)
		if !ok || setting.Value != want || !setting.Changed || setting.Origin != "set" {
			t.Errorf("%s = %+v, want %q set and changed", id, setting, want)
		}
		if setting.SourcePath != "" {
			t.Errorf("%s: concise carries the field path %q", id, setting.SourcePath)
		}
	}
	if len(concise.Settings) != 5 {
		t.Errorf("concise settings = %s, want the five changed", dump(concise.Settings))
	}
	if ready := capabilityOf(concise, "route-advertisements"); ready.Status != "ready" || len(ready.Prerequisites) != 0 {
		t.Errorf("route advertisements = %+v, want ready with nothing to list", ready)
	}
	if concise.Applied == nil || concise.Applied.Status != "match" {
		t.Errorf("applied = %+v, want match", concise.Applied)
	}
	wantContains(t, concise.Summary, "5 of ", "Ready: ", "BGP route advertisements")

	// One feature, in full, by id or by label.
	for _, feature := range []string{"route-advertisements", "BGP Route Advertisements"} {
		var one GetNetworkConfigOutput
		call(t, session, "get_network_config", map[string]any{"feature": feature}, &one)
		if len(one.Capabilities) != 1 || one.Capabilities[0].ID != "route-advertisements" {
			t.Fatalf("feature %q: capabilities = %+v", feature, one.Capabilities)
		}
		capability := one.Capabilities[0]
		if len(capability.Prerequisites) < 2 || len(capability.Notes) == 0 {
			t.Errorf("feature %q: want every prerequisite and the notes, got %+v", feature, capability)
		}
		// The collector lists no RouteAdvertisements: the note says that,
		// not that none exist and not that they are hidden from "you".
		wantContains(t, strings.Join(capability.Notes, "\n"), "RouteAdvertisements are not listed by this tool")
		if len(one.Settings) != 0 || len(one.Conditions) != 0 {
			t.Errorf("feature %q: settings and conditions are left out, got %d and %d", feature, len(one.Settings), len(one.Conditions))
		}
		wantContains(t, one.Summary, "BGP route advertisements: Prerequisites met")
		wantContains(t, one.More, "Omit feature")
	}

	message := callError(t, session, "get_network_config", map[string]any{"feature": "warp-drive"})
	wantContains(t, message, `no feature "warp-drive"`, "route-advertisements (BGP route advertisements)", "evpn")
	wantContains(t, callError(t, session, "get_network_config", map[string]any{"response_format": "verbose"}), "response_format")
}

// A source that could not be read is named, and nothing it holds is reported
// as a default.
func TestGetNetworkConfigNamesWhatCouldNotBeReadAndNeverDefaultsIt(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))

	request := networkConfigRequest(t, "ocp-5.0-capture.json")
	request.OperatorNetwork = models.Failed(http.StatusForbidden, `networks.operator.openshift.io "cluster" is forbidden: User "system:serviceaccount:ovn-recon:ovn-recon-collector" cannot get resource "networks"`)
	request.ConfigMaps[models.ConfigMapAppliedCluster] = models.Failed(http.StatusForbidden, "configmaps \"applied-cluster\" is forbidden")
	session := connect(t, &memorySource{networkConfig: request, networkConfigLive: true}, Options{Models: client})

	var output GetNetworkConfigOutput
	call(t, session, "get_network_config", map[string]any{"response_format": "detailed"}, &output)
	if len(output.Unread) != 2 {
		t.Fatalf("unread = %s, want the operator Network and the applied ConfigMap", dump(output.Unread))
	}
	operator := output.Unread[0]
	if operator.Source != "Network cluster (operator.openshift.io)" || operator.Status != "forbidden" {
		t.Errorf("unread[0] = %+v", operator)
	}
	wantContains(t, operator.Reason, "The collector's ServiceAccount may not read it", "cannot get resource", "unknown rather than default", "capability checklist")
	wantContains(t, output.Unread[1].Source, "ConfigMap applied-cluster in openshift-network-operator")
	wantContains(t, output.Summary, "Could not read", "Network cluster (operator.openshift.io)", "unknown, not default")

	// Nothing of the operator's spec is shown: not as set, not as default.
	for _, setting := range output.Settings {
		if strings.HasPrefix(setting.SourcePath, "spec.defaultNetwork") || setting.ID == "ipsec-mode" || setting.ID == "routing-via-host" {
			t.Errorf("a setting of the unread operator configuration is reported: %+v", setting)
		}
	}
	if len(output.Capabilities) != 0 {
		t.Errorf("capabilities = %v: there is no checklist without the operator configuration", output.Capabilities)
	}
	if got := headlineOf(output, "Gateway mode"); got != "" {
		t.Errorf("gateway mode = %q is reported without the operator configuration", got)
	}
	if output.Applied == nil || output.Applied.Status != "unavailable" {
		t.Errorf("applied = %+v, want unavailable", output.Applied)
	}
	if text := dump(output); strings.Contains(text, "to you") {
		t.Errorf("the answer addresses a console user:\n%s", text)
	}

	// A feature asked for by name still gets an answer that says why there is none.
	var feature GetNetworkConfigOutput
	call(t, session, "get_network_config", map[string]any{"feature": "evpn"}, &feature)
	wantContains(t, feature.Summary, "Could not read", "The capability checklist could not be built")

	// Feature gates unread: a gated prerequisite is unknown, never met.
	gated := networkConfigRequest(t, "ocp-5.0-capture.json")
	gated.FeatureGate = models.Failed(0, "context deadline exceeded")
	session = connect(t, &memorySource{networkConfig: gated, networkConfigLive: true}, Options{Models: client})
	var unknown GetNetworkConfigOutput
	call(t, session, "get_network_config", nil, &unknown)
	if len(unknown.Unread) != 1 || unknown.Unread[0].Status != "error" {
		t.Fatalf("unread = %s", dump(unknown.Unread))
	}
	wantContains(t, unknown.Unread[0].Reason, "The read failed (context deadline exceeded)", "feature gates")
	sawUnknown := false
	for _, capability := range unknown.Capabilities {
		for _, prerequisite := range capability.Prerequisites {
			if prerequisite.State == "unknown" {
				sawUnknown = true
			}
		}
	}
	if !sawUnknown {
		t.Errorf("no prerequisite reads unknown with the feature gates unread: %s", dump(unknown.Capabilities))
	}
}

func TestGetNetworkConfigOverTheCollectorsFixtureSaysItIsNotLive(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))
	session := connect(t, newFixtureSource(), Options{Models: client})
	var output GetNetworkConfigOutput
	call(t, session, "get_network_config", nil, &output)
	if output.Live {
		t.Error("a fixture is reported live")
	}
	wantContains(t, output.Provenance, "NOT LIVE", "fixture")
	if !strings.HasPrefix(output.Summary, "Not live data.") {
		t.Errorf("summary = %q", output.Summary)
	}
	if output.GeneratedAt != timestamp(testNow) {
		t.Errorf("generatedAt = %q", output.GeneratedAt)
	}
}

// failingModels is a sidecar that is configured and does not answer.
type failingModels struct{ err error }

func (f failingModels) NetworkConfig(context.Context, models.NetworkConfigRequest) (models.NetworkConfigModel, error) {
	return models.NetworkConfigModel{}, f.err
}

// With the sidecar absent or down the tool says so, in words that send
// nobody looking for a cluster fault, and the other twelve tools answer as
// they always did.
func TestWithoutTheSidecarTheToolSaysSoAndTheOthersAreUnaffected(t *testing.T) {
	down := models.NewClient(filepath.Join(t.TempDir(), "nobody-listens.sock"))
	cases := map[string]struct {
		options Options
		want    []string
	}{
		"no sidecar configured":      {Options{}, []string{"started without one", "COLLECTOR_MODELS_SOCKET", "every other tool works without it", "/ovn-recon/network-config"}},
		"sidecar not listening":      {Options{Models: down}, []string{"is not answering", "retry shortly", "Nothing was read as a default", "every other tool works without it"}},
		"sidecar of another release": {Options{Models: failingModels{err: models.ErrUnavailable}}, []string{"is not answering", "second container of the collector pod"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			session := connect(t, newFixtureSource(), c.options)
			wantContains(t, callError(t, session, "get_network_config", nil), c.want...)

			listed, err := session.ListTools(context.Background(), nil)
			if err != nil || len(listed.Tools) != 13 {
				t.Fatalf("tools = %d, %v: want all thirteen listed", len(listed.Tools), err)
			}
			var nodes ListNodesOutput
			call(t, session, "list_nodes", nil, &nodes)
			if nodes.Total == 0 {
				t.Error("list_nodes answers nothing without the sidecar")
			}
			var bonds GetBondStateOutput
			call(t, session, "get_bond_state", map[string]any{"node": "cnv-1"}, &bonds)
			if len(bonds.Bonds) == 0 {
				t.Error("get_bond_state answers nothing without the sidecar")
			}
		})
	}
}

func TestGetNetworkConfigWithNothingToReadFromSaysSo(t *testing.T) {
	session := connect(t, &memorySource{networkConfigErr: ErrNoNetworkConfig}, Options{Models: failingModels{}})
	wantContains(t, callError(t, session, "get_network_config", nil), "nothing to read the cluster network configuration from", "Every other tool is unaffected")
}

// The tool's schema is what a client is shown: the arguments it documents.
func TestGetNetworkConfigArguments(t *testing.T) {
	session := connect(t, newFixtureSource(), Options{})
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name != "get_network_config" {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema)
		wantContains(t, string(schema), `"feature"`, `"response_format"`)
		if strings.Contains(string(schema), `"required"`) {
			t.Errorf("no argument is required: %s", schema)
		}
		return
	}
	t.Fatal("get_network_config is not listed")
}
