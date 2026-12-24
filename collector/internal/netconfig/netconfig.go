// Package netconfig reads the nine objects the cluster network configuration
// model is built from (ovn-recon-khy.10.1): the ones the plugin's Network
// config tab watches (src/components/cnoConfigModel.ts, useNetworkConfigSources.ts).
//
// Each object is read by name with one GET and nothing is listed or watched.
// A read that fails is reported with the API server's status code, so the
// model can tell an optional ConfigMap that is not there (404) from an object
// the reader may not see (403) from a failure; it is never replaced by a
// default or by a fixture.
package netconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	"github.com/dlbewley/ovn-recon/collector/internal/models"
)

// Namespace is where the Cluster Network Operator keeps its ConfigMaps:
// cnoConfigModel.ts CNO_NAMESPACE.
const Namespace = "openshift-network-operator"

// The cluster-scoped objects, as cnoConfigModel.ts names them (OPERATOR_NETWORK
// and its neighbours). netconfig_test.go reads that file to keep these equal.
var (
	OperatorNetwork = Object{Group: "operator.openshift.io", Version: "v1", Resource: "networks", Kind: "Network", Name: "cluster"}
	ConfigNetwork   = Object{Group: "config.openshift.io", Version: "v1", Resource: "networks", Kind: "Network", Name: "cluster"}
	ClusterOperator = Object{Group: "config.openshift.io", Version: "v1", Resource: "clusteroperators", Kind: "ClusterOperator", Name: "network"}
	FeatureGate     = Object{Group: "config.openshift.io", Version: "v1", Resource: "featuregates", Kind: "FeatureGate", Name: "cluster"}
	Infrastructure  = Object{Group: "config.openshift.io", Version: "v1", Resource: "infrastructures", Kind: "Infrastructure", Name: "cluster"}
)

// ConfigMaps are the operator's optional ConfigMaps by the model's id for
// each: cnoConfigModel.ts CNO_CONFIG_MAPS.
var ConfigMaps = map[string]string{
	models.ConfigMapAppliedCluster: "applied-cluster",
	models.ConfigMapMTU:            "mtu",
	models.ConfigMapOverrides:      "ovn-kubernetes-config-overrides",
	models.ConfigMapGatewayMode:    "gateway-mode-config",
}

// Object names one object to read.
type Object struct {
	Group, Version, Resource, Kind, Namespace, Name string
}

// ConfigMap is one of the operator's ConfigMaps.
func ConfigMap(name string) Object {
	return Object{Version: "v1", Resource: "configmaps", Kind: "ConfigMap", Namespace: Namespace, Name: name}
}

// Path is the object's path on the API server.
func (o Object) Path() string {
	path := "/api/" + o.Version
	if o.Group != "" {
		path = "/apis/" + o.Group + "/" + o.Version
	}
	if o.Namespace != "" {
		path += "/namespaces/" + o.Namespace
	}
	return path + "/" + o.Resource + "/" + o.Name
}

// readTimeout bounds the nine reads together.
const readTimeout = 10 * time.Second

// KubeReader reads the objects from the API server with the client's own
// credentials: in a cluster, the collector's ServiceAccount.
type KubeReader struct {
	client rest.Interface
}

// NewKubeReader reads through client, any REST client of the cluster (the
// paths are absolute).
func NewKubeReader(client rest.Interface) *KubeReader {
	return &KubeReader{client: client}
}

// Live is true: the answer is the cluster's, read now.
func (r *KubeReader) Live() bool { return true }

// Read gets the nine objects at once. It has no error of its own: each read
// carries its result.
func (r *KubeReader) Read(ctx context.Context) models.NetworkConfigRequest {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	request := models.NetworkConfigRequest{ConfigMaps: map[string]models.ReadResult{}}
	var wait sync.WaitGroup
	var lock sync.Mutex
	read := func(object Object, store func(models.ReadResult)) {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result := r.get(ctx, object)
			lock.Lock()
			defer lock.Unlock()
			store(result)
		}()
	}
	read(OperatorNetwork, func(result models.ReadResult) { request.OperatorNetwork = result })
	read(ConfigNetwork, func(result models.ReadResult) { request.ConfigNetwork = result })
	read(ClusterOperator, func(result models.ReadResult) { request.ClusterOperator = result })
	read(FeatureGate, func(result models.ReadResult) { request.FeatureGate = result })
	read(Infrastructure, func(result models.ReadResult) { request.Infrastructure = result })
	for id, name := range ConfigMaps {
		read(ConfigMap(name), func(result models.ReadResult) { request.ConfigMaps[id] = result })
	}
	wait.Wait()
	return request
}

func (r *KubeReader) get(ctx context.Context, object Object) models.ReadResult {
	result := r.client.Get().AbsPath(object.Path()).Do(ctx)
	code := 0
	result.StatusCode(&code)
	data, err := result.Raw()
	if err != nil {
		// The API server's own words when it sent a Status; client-go's
		// error for a raw path is generic ("unknown").
		message := err.Error()
		var status struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &status) == nil && status.Kind == "Status" && status.Message != "" {
			message = status.Message
		}
		if code >= http.StatusOK && code < http.StatusMultipleChoices {
			// A failure after a good status line is not a statement about the object.
			code = 0
		}
		return models.Failed(code, message)
	}
	if !json.Valid(data) {
		return models.Failed(0, fmt.Sprintf("the API server's answer for %s %s is not JSON", object.Kind, object.Name))
	}
	return models.Found(data)
}

// FixtureFile is the file a FileReader reads in its directory.
const FixtureFile = "cluster.json"

// FileReader serves one captured cluster from a file, for a collector run
// without a cluster. The file has the shape of the plugin's
// test/fixtures/network-config captures: the five objects by the model's
// names and a configMaps object by ConfigMap id; an object left out reads as
// not found, as it would on the cluster the capture was taken from.
type FileReader struct {
	path string
}

// NewFileReader reads FixtureFile in dir.
func NewFileReader(dir string) *FileReader {
	return &FileReader{path: filepath.Join(dir, FixtureFile)}
}

// Live is false: a fixture says nothing about a real cluster's present state.
func (r *FileReader) Live() bool { return false }

// Read returns the capture. A file that cannot be read makes every read an
// error that says so.
func (r *FileReader) Read(context.Context) models.NetworkConfigRequest {
	var capture struct {
		OperatorNetwork json.RawMessage            `json:"operatorNetwork"`
		ConfigNetwork   json.RawMessage            `json:"configNetwork"`
		ClusterOperator json.RawMessage            `json:"clusterOperator"`
		FeatureGate     json.RawMessage            `json:"featureGate"`
		Infrastructure  json.RawMessage            `json:"infrastructure"`
		ConfigMaps      map[string]json.RawMessage `json:"configMaps"`
	}
	data, err := os.ReadFile(r.path)
	if err == nil {
		err = json.Unmarshal(data, &capture)
	}
	result := func(object json.RawMessage) models.ReadResult {
		switch {
		case err != nil:
			return models.Failed(0, fmt.Sprintf("the network configuration fixture could not be read: %v", err))
		case len(object) == 0 || string(object) == "null":
			return models.Failed(http.StatusNotFound, "not in the fixture")
		default:
			return models.Found(object)
		}
	}
	request := models.NetworkConfigRequest{
		OperatorNetwork: result(capture.OperatorNetwork),
		ConfigNetwork:   result(capture.ConfigNetwork),
		ClusterOperator: result(capture.ClusterOperator),
		FeatureGate:     result(capture.FeatureGate),
		Infrastructure:  result(capture.Infrastructure),
		ConfigMaps:      map[string]models.ReadResult{},
	}
	for id := range ConfigMaps {
		request.ConfigMaps[id] = result(capture.ConfigMaps[id])
	}
	return request
}
