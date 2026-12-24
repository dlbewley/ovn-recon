package netconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
)

// modelSource is where the plugin names the objects its model reads.
var modelSource = filepath.Join("..", "..", "..", "src", "components", "cnoConfigModel.ts")

// The objects read here must be the ones the plugin's tab watches: a rename
// there fails here, not as a source that silently reads absent.
func TestObjectsMatchThePlugin(t *testing.T) {
	data, err := os.ReadFile(modelSource)
	if err != nil {
		t.Fatalf("read the plugin's model: %v", err)
	}
	source := string(data)

	identity := regexp.MustCompile(`(?m)^export const (\w+): ResourceIdentity = \{ apiVersion: '([^']+)', kind: '([^']+)', name: '([^']+)' \};`)
	found := map[string]string{}
	for _, match := range identity.FindAllStringSubmatch(source, -1) {
		found[match[1]] = match[2] + " " + match[3] + " " + match[4]
	}
	want := map[string]Object{
		"OPERATOR_NETWORK": OperatorNetwork, "CONFIG_NETWORK": ConfigNetwork, "NETWORK_CLUSTER_OPERATOR": ClusterOperator,
		"FEATURE_GATE": FeatureGate, "INFRASTRUCTURE": Infrastructure,
	}
	if len(found) != len(want) {
		t.Fatalf("cnoConfigModel.ts names %d cluster-scoped objects (%v) and this package reads %d; update one of them", len(found), found, len(want))
	}
	for name, object := range want {
		if got := object.Group + "/" + object.Version + " " + object.Kind + " " + object.Name; found[name] != got {
			t.Errorf("%s: cnoConfigModel.ts has %q, this package reads %q", name, found[name], got)
		}
	}

	if namespace := regexp.MustCompile(`(?m)^export const CNO_NAMESPACE = '([^']+)';`).FindStringSubmatch(source); namespace == nil || namespace[1] != Namespace {
		t.Errorf("CNO_NAMESPACE = %v, this package reads %q", namespace, Namespace)
	}
	block := regexp.MustCompile(`(?s)export const CNO_CONFIG_MAPS = \{(.*?)\} as const;`).FindStringSubmatch(source)
	if block == nil {
		t.Fatal("CNO_CONFIG_MAPS not found in cnoConfigModel.ts; update this parser")
	}
	configMaps := map[string]string{}
	for _, match := range regexp.MustCompile(`(\w+): '([^']+)'`).FindAllStringSubmatch(block[1], -1) {
		configMaps[match[1]] = match[2]
	}
	if fmt.Sprint(configMaps) != fmt.Sprint(ConfigMaps) {
		t.Errorf("CNO_CONFIG_MAPS = %v, this package reads %v", configMaps, ConfigMaps)
	}
}

func TestPaths(t *testing.T) {
	cases := map[string]string{
		OperatorNetwork.Path():              "/apis/operator.openshift.io/v1/networks/cluster",
		ConfigNetwork.Path():                "/apis/config.openshift.io/v1/networks/cluster",
		ClusterOperator.Path():              "/apis/config.openshift.io/v1/clusteroperators/network",
		FeatureGate.Path():                  "/apis/config.openshift.io/v1/featuregates/cluster",
		Infrastructure.Path():               "/apis/config.openshift.io/v1/infrastructures/cluster",
		ConfigMap("mtu").Path():             "/api/v1/namespaces/openshift-network-operator/configmaps/mtu",
		ConfigMap("applied-cluster").Path(): "/api/v1/namespaces/openshift-network-operator/configmaps/applied-cluster",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("path %q, want %q", got, want)
		}
	}
}

// apiServer answers each path with what answers holds for it, a 404 Status
// otherwise, and records every request.
type apiServer struct {
	lock     sync.Mutex
	requests []string
	answers  map[string]func(http.ResponseWriter)
}

func (a *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.lock.Lock()
	a.requests = append(a.requests, r.Method+" "+r.URL.Path)
	a.lock.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if answer, ok := a.answers[r.URL.Path]; ok {
		answer(w)
		return
	}
	status(http.StatusNotFound, "NotFound", "not found")(w)
}

func status(code int, reason, message string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind": "Status", "apiVersion": "v1", "status": "Failure", "message": message, "reason": reason, "code": code,
		})
	}
}

func object(body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { _, _ = w.Write([]byte(body)) }
}

func TestKubeReaderReadsNineObjectsByNameAndReportsEachRead(t *testing.T) {
	api := &apiServer{answers: map[string]func(http.ResponseWriter){
		OperatorNetwork.Path():              object(`{"kind":"Network","metadata":{"name":"cluster"},"spec":{}}`),
		ConfigNetwork.Path():                object(`{"kind":"Network","metadata":{"name":"cluster"}}`),
		ClusterOperator.Path():              status(http.StatusForbidden, "Forbidden", `clusteroperators.config.openshift.io "network" is forbidden`),
		FeatureGate.Path():                  status(http.StatusInternalServerError, "InternalError", "etcd is unhappy"),
		Infrastructure.Path():               object(`{"kind":"Infrastructure","metadata":{"name":"cluster"}}`),
		ConfigMap("applied-cluster").Path(): object(`{"kind":"ConfigMap","data":{"applied":"{}"}}`),
	}}
	server := httptest.NewServer(api)
	defer server.Close()
	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	reader := NewKubeReader(clientset.CoreV1().RESTClient())
	if !reader.Live() {
		t.Error("a read of the cluster is live")
	}
	request := reader.Read(context.Background())

	found := func(name string, result models.ReadResult, kind string) {
		t.Helper()
		if result.Error != nil || !strings.Contains(string(result.Object), `"kind":"`+kind+`"`) {
			t.Errorf("%s = %s / %+v, want the %s object", name, result.Object, result.Error, kind)
		}
	}
	failed := func(name string, result models.ReadResult, code int, message string) {
		t.Helper()
		if result.Object != nil || result.Error == nil || result.Error.Code != code || !strings.Contains(result.Error.Message, message) {
			t.Errorf("%s = %s / %+v, want code %d and %q", name, result.Object, result.Error, code, message)
		}
	}
	found("operatorNetwork", request.OperatorNetwork, "Network")
	found("configNetwork", request.ConfigNetwork, "Network")
	found("infrastructure", request.Infrastructure, "Infrastructure")
	failed("clusterOperator", request.ClusterOperator, http.StatusForbidden, "is forbidden")
	failed("featureGate", request.FeatureGate, http.StatusInternalServerError, "etcd is unhappy")
	found("appliedCluster", request.ConfigMaps[models.ConfigMapAppliedCluster], "ConfigMap")
	for _, id := range []string{models.ConfigMapMTU, models.ConfigMapOverrides, models.ConfigMapGatewayMode} {
		failed(id, request.ConfigMaps[id], http.StatusNotFound, "not found")
	}
	if len(request.ConfigMaps) != 4 {
		t.Errorf("configMaps = %v, want the four", request.ConfigMaps)
	}

	// Nine GETs of named objects, and nothing else: no list, no watch.
	sort.Strings(api.requests)
	want := []string{}
	for _, o := range []Object{OperatorNetwork, ConfigNetwork, ClusterOperator, FeatureGate, Infrastructure,
		ConfigMap("applied-cluster"), ConfigMap("mtu"), ConfigMap("ovn-kubernetes-config-overrides"), ConfigMap("gateway-mode-config")} {
		want = append(want, "GET "+o.Path())
	}
	sort.Strings(want)
	if strings.Join(api.requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(api.requests, "\n"), strings.Join(want, "\n"))
	}
}

func TestKubeReaderReportsAnUnreachableAPIAsAnErrorOnEveryRead(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	request := NewKubeReader(clientset.CoreV1().RESTClient()).Read(context.Background())
	for name, result := range map[string]models.ReadResult{"operatorNetwork": request.OperatorNetwork, "mtu": request.ConfigMaps[models.ConfigMapMTU]} {
		// Code 0: the model reads it as an error, never as absent.
		if result.Error == nil || result.Error.Code != 0 || result.Error.Message == "" {
			t.Errorf("%s = %+v, want an error with no status code", name, result.Error)
		}
	}
}

func TestFileReaderServesTheCollectorsFixtureAsNotLive(t *testing.T) {
	reader := NewFileReader(filepath.Join("..", "..", "fixtures", "network-config"))
	if reader.Live() {
		t.Error("a fixture is not live")
	}
	request := reader.Read(context.Background())
	for name, result := range map[string]models.ReadResult{
		"operatorNetwork": request.OperatorNetwork, "configNetwork": request.ConfigNetwork, "clusterOperator": request.ClusterOperator,
		"featureGate": request.FeatureGate, "infrastructure": request.Infrastructure,
		"appliedCluster": request.ConfigMaps[models.ConfigMapAppliedCluster], "mtu": request.ConfigMaps[models.ConfigMapMTU],
	} {
		if result.Error != nil || !json.Valid(result.Object) {
			t.Errorf("%s: %+v", name, result.Error)
		}
	}
	// The capture's cluster had neither: not found, as on that cluster.
	for _, id := range []string{models.ConfigMapOverrides, models.ConfigMapGatewayMode} {
		if result := request.ConfigMaps[id]; result.Error == nil || result.Error.Code != http.StatusNotFound {
			t.Errorf("%s = %+v, want not found", id, result)
		}
	}
}

func TestFileReaderWithNoFileMakesEveryReadAnError(t *testing.T) {
	request := NewFileReader(t.TempDir()).Read(context.Background())
	for name, result := range map[string]models.ReadResult{"operatorNetwork": request.OperatorNetwork, "mtu": request.ConfigMaps[models.ConfigMapMTU]} {
		if result.Error == nil || result.Error.Code != 0 {
			t.Errorf("%s = %+v, want an error that is not \"not found\"", name, result)
		}
	}
}
