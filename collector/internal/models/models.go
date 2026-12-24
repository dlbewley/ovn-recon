// Package models calls the derived-model sidecar (ovn-recon-khy.10.1): the
// plugin's own TypeScript models, run under Node in a second container of the
// collector pod (collector/models). The collector gathers a model's inputs and
// sends them over a Unix socket on a volume the two containers share; the
// sidecar computes and answers. Nothing here, and nothing in the sidecar,
// listens on a network address.
//
// The types below are the wire contract with collector/models/server.ts and
// the parts of the plugin's model a tool reads. The sidecar reports a
// contract number; a client that meets another refuses the answer, so a
// collector and a sidecar from different releases fail plainly.
package models

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Contract is the wire contract this client speaks: server.ts CONTRACT.
const Contract = 1

// maxAnswerBytes bounds what is read from the sidecar.
const maxAnswerBytes = 16 * 1024 * 1024

// ErrNotConfigured is the answer of a collector started without a sidecar.
var ErrNotConfigured = errors.New("this collector has no derived-model sidecar")

// ErrUnavailable wraps every failure to get an answer from the sidecar: not
// listening, not answering in time, or answering something this client does
// not understand.
var ErrUnavailable = errors.New("the derived-model sidecar is not answering")

// ReadResult is one object the collector tried to read for a model: the
// object, or why there is none. Exactly one of the two is set.
type ReadResult struct {
	Object json.RawMessage `json:"object,omitempty"`
	Error  *ReadError      `json:"error,omitempty"`
}

// ReadError is a failed read. Code is the HTTP status the API server gave:
// the model reads 404 as absent and 401 or 403 as forbidden; anything else,
// zero included, as an error.
type ReadError struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Found is a read that returned an object.
func Found(object json.RawMessage) ReadResult { return ReadResult{Object: object} }

// Failed is a read that returned none.
func Failed(code int, message string) ReadResult {
	return ReadResult{Error: &ReadError{Code: code, Message: message}}
}

// The ids of the Cluster Network Operator's optional ConfigMaps, as
// cnoConfigModel.ts CNO_CONFIG_MAPS keys them.
const (
	ConfigMapAppliedCluster = "appliedCluster"
	ConfigMapMTU            = "mtu"
	ConfigMapOverrides      = "overrides"
	ConfigMapGatewayMode    = "gatewayMode"
)

// NetworkConfigRequest is the input of the network configuration model: the
// nine objects the Network config tab watches.
type NetworkConfigRequest struct {
	OperatorNetwork ReadResult            `json:"operatorNetwork"`
	ConfigNetwork   ReadResult            `json:"configNetwork"`
	ClusterOperator ReadResult            `json:"clusterOperator"`
	FeatureGate     ReadResult            `json:"featureGate"`
	Infrastructure  ReadResult            `json:"infrastructure"`
	ConfigMaps      map[string]ReadResult `json:"configMaps"`
	// Now is the clock conditions are aged against, in Unix milliseconds.
	Now int64 `json:"now,omitempty"`
}

// NetworkConfigModel is cnoConfigModel.ts CnoConfigModel, less the masquerade
// layout, which needs lists the collector does not read.
type NetworkConfigModel struct {
	Sources      []ConfigSource    `json:"sources"`
	Summary      []SummaryChip     `json:"summary"`
	Notices      []ConfigNotice    `json:"notices"`
	Capabilities []Capability      `json:"capabilities"`
	Sections     []ConfigSection   `json:"sections"`
	Conditions   []ConditionRow    `json:"conditions"`
	Applied      AppliedComparison `json:"applied"`
}

// ConfigSource is SourceSummary: one object and how reading it went.
type ConfigSource struct {
	ID       string           `json:"id"`
	Label    string           `json:"label"`
	Resource ResourceIdentity `json:"resource"`
	// Status is ok, absent, forbidden or error.
	Status   string `json:"status"`
	Optional bool   `json:"optional"`
	Message  string `json:"message,omitempty"`
}

// ResourceIdentity names one object.
type ResourceIdentity struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// SummaryChip is one headline value: MTU, gateway mode.
type SummaryChip struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
	RowID string `json:"rowId"`
}

// ConfigNotice is something the model wants said first.
type ConfigNotice struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
}

// Capability is one advanced feature and what it needs.
type Capability struct {
	ID            string         `json:"id"`
	Label         string         `json:"label"`
	Status        string         `json:"status"`
	StatusText    string         `json:"statusText"`
	Prerequisites []Prerequisite `json:"prerequisites"`
	Notes         []string       `json:"notes"`
}

// Prerequisite is one thing a feature needs, and whether the cluster has it.
type Prerequisite struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	State      string `json:"state"`
	Actual     string `json:"actual"`
	Source     string `json:"source"`
	SourcePath string `json:"sourcePath"`
}

// ConfigSection is a titled group of settings.
type ConfigSection struct {
	ID    string      `json:"id"`
	Title string      `json:"title"`
	Rows  []ConfigRow `json:"rows"`
}

// ConfigRow is one setting.
type ConfigRow struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Value      string `json:"value"`
	Origin     string `json:"origin"`
	Changed    bool   `json:"changed"`
	Source     string `json:"source"`
	SourcePath string `json:"sourcePath"`
	Immutable  string `json:"immutable,omitempty"`
	Note       string `json:"note,omitempty"`
}

// ConditionRow is one condition of the operator or its ClusterOperator.
type ConditionRow struct {
	ID                 string `json:"id"`
	Source             string `json:"source"`
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
	Severity           string `json:"severity"`
	Note               string `json:"note,omitempty"`
}

// AppliedComparison is the spec against what the operator last applied.
type AppliedComparison struct {
	Status      string              `json:"status"`
	Differences []AppliedDifference `json:"differences"`
	Text        string              `json:"text"`
}

// AppliedDifference is one field the operator has not applied.
type AppliedDifference struct {
	Path    string `json:"path"`
	Spec    string `json:"spec"`
	Applied string `json:"applied"`
}

// Client calls the sidecar over its Unix socket.
type Client struct {
	socket string
	http   *http.Client
}

// NewClient is a client of the sidecar listening on socketPath. An empty path
// gives a client whose every call reports ErrNotConfigured.
func NewClient(socketPath string) *Client {
	socketPath = strings.TrimSpace(socketPath)
	client := &Client{socket: socketPath}
	if socketPath == "" {
		return client
	}
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	client.http = &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			// The address in the URL is ignored: every request goes to the socket.
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socketPath)
			},
			MaxIdleConns:    2,
			IdleConnTimeout: 30 * time.Second,
		},
	}
	return client
}

// Configured reports whether the collector was given a sidecar to call.
func (c *Client) Configured() bool { return c != nil && c.http != nil }

// NetworkConfig is the Network config tab's model for what the collector read.
func (c *Client) NetworkConfig(ctx context.Context, request NetworkConfigRequest) (NetworkConfigModel, error) {
	var answer struct {
		Contract int                `json:"contract"`
		Model    NetworkConfigModel `json:"model"`
	}
	if err := c.post(ctx, "/v1/network-config", request, &answer); err != nil {
		return NetworkConfigModel{}, err
	}
	if answer.Contract != Contract {
		return NetworkConfigModel{}, fmt.Errorf("%w: it speaks contract %d and this collector speaks %d, so the two are from different releases", ErrUnavailable, answer.Contract, Contract)
	}
	return answer.Model, nil
}

func (c *Client) post(ctx context.Context, route string, body, answer any) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode the model's inputs: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://models"+route, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAnswerBytes))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		if failure.Error == "" {
			failure.Error = strings.TrimSpace(string(data))
		}
		return fmt.Errorf("%w: %s answered HTTP %d: %s", ErrUnavailable, route, response.StatusCode, failure.Error)
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return fmt.Errorf("%w: its answer to %s is not what this collector expects: %v", ErrUnavailable, route, err)
	}
	return nil
}
