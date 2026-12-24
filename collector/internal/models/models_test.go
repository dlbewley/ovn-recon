package models_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/models/modelstest"
)

func TestAClientWithNoSocketSaysThereIsNoSidecar(t *testing.T) {
	for _, client := range []*models.Client{nil, models.NewClient(""), models.NewClient("  ")} {
		if client.Configured() {
			t.Error("a client with no socket reports itself configured")
		}
		_, err := client.NetworkConfig(context.Background(), models.NetworkConfigRequest{})
		if !errors.Is(err, models.ErrNotConfigured) {
			t.Errorf("err = %v, want ErrNotConfigured", err)
		}
	}
}

func TestASidecarThatIsDownIsUnavailable(t *testing.T) {
	client := models.NewClient(filepath.Join(t.TempDir(), "nobody-listens.sock"))
	_, err := client.NetworkConfig(context.Background(), models.NetworkConfigRequest{})
	if !errors.Is(err, models.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// fakeSidecar answers every request with status and body on a Unix socket.
func fakeSidecar(t *testing.T, status int, body string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ovnm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "m.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return socket
}

func TestASidecarFromAnotherReleaseIsRefused(t *testing.T) {
	client := models.NewClient(fakeSidecar(t, http.StatusOK, `{"contract": 99, "model": {}}`))
	_, err := client.NetworkConfig(context.Background(), models.NetworkConfigRequest{})
	if !errors.Is(err, models.ErrUnavailable) || !strings.Contains(err.Error(), "contract 99") {
		t.Fatalf("err = %v, want ErrUnavailable naming contract 99", err)
	}
}

func TestASidecarErrorIsPassedOn(t *testing.T) {
	client := models.NewClient(fakeSidecar(t, http.StatusInternalServerError, `{"error": "the model failed: boom"}`))
	_, err := client.NetworkConfig(context.Background(), models.NetworkConfigRequest{})
	if !errors.Is(err, models.ErrUnavailable) || !strings.Contains(err.Error(), "the model failed: boom") {
		t.Fatalf("err = %v, want ErrUnavailable carrying the sidecar's message", err)
	}
}

// The real bundle, over the real socket: the client and server.ts agree on
// the contract and on the shape of a request and an answer.
func TestTheRealSidecarAnswersTheClient(t *testing.T) {
	client := models.NewClient(modelstest.Start(t))

	data, err := os.ReadFile(filepath.Join(modelstest.RepoRoot(), "test", "fixtures", "network-config", "default.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	notFound := models.Failed(http.StatusNotFound, "not found")
	request := models.NetworkConfigRequest{
		OperatorNetwork: models.Found(fixture["operatorNetwork"]),
		ConfigNetwork:   models.Found(fixture["configNetwork"]),
		ClusterOperator: models.Found(fixture["clusterOperator"]),
		FeatureGate:     models.Failed(http.StatusForbidden, "featuregates.config.openshift.io \"cluster\" is forbidden"),
		Infrastructure:  models.Failed(0, "connection refused"),
		ConfigMaps: map[string]models.ReadResult{
			models.ConfigMapAppliedCluster: notFound, models.ConfigMapMTU: notFound,
			models.ConfigMapOverrides: notFound, models.ConfigMapGatewayMode: notFound,
		},
	}
	model, err := client.NetworkConfig(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}

	status := map[string]string{}
	for _, source := range model.Sources {
		status[source.ID] = source.Status
		if source.Resource.Kind == "" || source.Resource.Name == "" {
			t.Errorf("source %s has no resource identity: %+v", source.ID, source)
		}
	}
	want := map[string]string{
		"operatorNetwork": "ok", "configNetwork": "ok", "clusterOperator": "ok",
		"featureGate": "forbidden", "infrastructure": "error",
		"configMap:appliedCluster": "absent", "configMap:mtu": "absent", "configMap:overrides": "absent", "configMap:gatewayMode": "absent",
	}
	for id, wanted := range want {
		if status[id] != wanted {
			t.Errorf("source %s is %q, want %q", id, status[id], wanted)
		}
	}
	if len(model.Summary) == 0 || len(model.Sections) == 0 || len(model.Capabilities) == 0 || len(model.Conditions) == 0 {
		t.Errorf("the model is missing a part: %d chips, %d sections, %d capabilities, %d conditions",
			len(model.Summary), len(model.Sections), len(model.Capabilities), len(model.Conditions))
	}
	for _, section := range model.Sections {
		for _, row := range section.Rows {
			if row.ID == "" || row.Label == "" || row.Origin == "" || row.SourcePath == "" {
				t.Errorf("a setting did not decode whole: %+v", row)
			}
		}
	}
	if model.Applied.Status == "" || model.Applied.Text == "" {
		t.Errorf("the applied comparison did not decode: %+v", model.Applied)
	}
}
