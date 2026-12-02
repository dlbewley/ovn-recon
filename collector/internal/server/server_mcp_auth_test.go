package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpauth"
	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// Direct-access mode (ovn-recon-khy.6), tested against a stand-in for the
// Kubernetes API that answers the two reviews. No real API server, and no
// real OAuth server, is involved.

const (
	// The collector's own credential, which its client sends to the API.
	collectorToken = "collector-serviceaccount-token"
	// Callers' tokens, as the stand-in API knows them.
	adminToken   = "sha256~caller-admin-token-9f2c"
	limitedToken = "sha256~caller-limited-token-4b7e"
	unknownToken = "sha256~caller-unknown-token-d1a0"

	tokenReviewsPath  = "/apis/authentication.k8s.io/v1/tokenreviews"
	accessReviewsPath = "/apis/authorization.k8s.io/v1/subjectaccessreviews"
)

type apiRequest struct {
	method, path, authorization, body string
}

// fakeReviewAPI stands in for the API server: admin may get nodes, limited is
// authenticated but may not, anything else is not authenticated. It records
// every request it receives.
type fakeReviewAPI struct {
	server *httptest.Server
	mu     sync.Mutex
	seen   []apiRequest
	// fail makes every request answer 500.
	fail bool
}

func newFakeReviewAPI(t *testing.T) *fakeReviewAPI {
	t.Helper()
	api := &fakeReviewAPI{}
	api.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		api.mu.Lock()
		api.seen = append(api.seen, apiRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(body)})
		fail := api.fail
		api.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if fail {
			http.Error(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"etcd is down","code":500}`, http.StatusInternalServerError)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == tokenReviewsPath:
			var review authenticationv1.TokenReview
			_ = json.Unmarshal(body, &review)
			switch review.Spec.Token {
			case adminToken:
				review.Status = authenticationv1.TokenReviewStatus{Authenticated: true, User: authenticationv1.UserInfo{
					Username: "alice", UID: "uid-alice", Groups: []string{"system:authenticated", "network-admins"},
					Extra: map[string]authenticationv1.ExtraValue{"scopes.authorization.openshift.io": {"user:full"}},
				}}
			case limitedToken:
				review.Status = authenticationv1.TokenReviewStatus{Authenticated: true, User: authenticationv1.UserInfo{
					Username: "bob", Groups: []string{"system:authenticated"},
				}}
			default:
				review.Status = authenticationv1.TokenReviewStatus{Error: "token not found"}
			}
			// A real API server never echoes the token back.
			review.Spec.Token = ""
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(review)
		case r.Method == http.MethodPost && r.URL.Path == accessReviewsPath:
			var review authorizationv1.SubjectAccessReview
			_ = json.Unmarshal(body, &review)
			attributes := review.Spec.ResourceAttributes
			review.Status.Allowed = review.Spec.User == "alice" && attributes != nil &&
				attributes.Verb == "get" && attributes.Resource == "nodes" && attributes.Group == "" && attributes.Namespace == ""
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(review)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.server.Close)
	return api
}

func (api *fakeReviewAPI) requests() []apiRequest {
	api.mu.Lock()
	defer api.mu.Unlock()
	return append([]apiRequest(nil), api.seen...)
}

func (api *fakeReviewAPI) client(t *testing.T) kubernetes.Interface {
	t.Helper()
	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: api.server.URL, BearerToken: collectorToken})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return clientset
}

// directServer is the fixture collector with MCP on in direct-access mode.
func directServer(t *testing.T, api *fakeReviewAPI, config mcpauth.Config) *Server {
	t.Helper()
	config.Client = api.client(t)
	config.MCPPath = mcpserver.Path
	guard, err := mcpauth.New(config)
	if err != nil {
		t.Fatalf("mcpauth.New: %v", err)
	}
	return fixtureServer().WithMCP(mcpserver.Options{}).WithMCPGuard(guard)
}

const listNodesCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_nodes","arguments":{}}}`

// postMCP sends one MCP request as a client outside the cluster would reach
// the collector through a TLS-terminating route.
func postMCP(srv *Server, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://ovn-recon-mcp.apps.example.test"+mcpserver.Path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Forwarded-Proto", "https")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func bearerChallenge(t *testing.T, rr *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	challenges, err := oauthex.ParseWWWAuthenticate(rr.Header().Values("WWW-Authenticate"))
	if err != nil {
		t.Fatalf("parse WWW-Authenticate %q: %v", rr.Header().Values("WWW-Authenticate"), err)
	}
	for _, challenge := range challenges {
		if challenge.Scheme == "bearer" {
			return challenge.Params
		}
	}
	t.Fatalf("no Bearer challenge in %q", rr.Header().Values("WWW-Authenticate"))
	return nil
}

const wantMetadataURL = "https://ovn-recon-mcp.apps.example.test/.well-known/oauth-protected-resource/mcp"

func TestDirectModeWithoutATokenIsChallenged(t *testing.T) {
	api := newFakeReviewAPI(t)
	rr := postMCP(directServer(t, api, mcpauth.Config{}), "", listNodesCall)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", rr.Code)
	}
	params := bearerChallenge(t, rr)
	if got := params["resource_metadata"]; got != wantMetadataURL {
		t.Errorf("resource_metadata = %q, want %q", got, wantMetadataURL)
	}
	// RFC 6750 3.1: a request with no credentials gets no error code.
	if got, ok := params["error"]; ok {
		t.Errorf("error = %q, want none for a request without credentials", got)
	}
	if seen := api.requests(); len(seen) != 0 {
		t.Errorf("the API was asked %d times about a request with no token", len(seen))
	}
}

func TestDirectModeRejectsATokenTheAPIServerDoesNotKnow(t *testing.T) {
	api := newFakeReviewAPI(t)
	rr := postMCP(directServer(t, api, mcpauth.Config{}), unknownToken, listNodesCall)

	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d, want 401", rr.Code)
	}
	params := bearerChallenge(t, rr)
	if params["error"] != "invalid_token" || params["resource_metadata"] != wantMetadataURL {
		t.Errorf("challenge = %v, want invalid_token and the metadata URL", params)
	}
	if strings.Contains(rr.Body.String(), "nodeSummaries") {
		t.Error("a rejected request was answered with tool output")
	}
	// Not authenticated: there is nobody to review access for.
	if seen := api.requests(); len(seen) != 1 || seen[0].path != tokenReviewsPath {
		t.Errorf("API requests = %+v, want the TokenReview alone", seen)
	}
}

func TestDirectModeForbidsAnAuthenticatedCallerWhoMayNotGetNodes(t *testing.T) {
	api := newFakeReviewAPI(t)
	rr := postMCP(directServer(t, api, mcpauth.Config{}), limitedToken, listNodesCall)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("valid token, access review fails: %d, want 403", rr.Code)
	}
	// Getting another token would not help, so the caller is not sent to get one.
	if challenge := rr.Header().Get("WWW-Authenticate"); challenge != "" {
		t.Errorf("403 carries a challenge: %q", challenge)
	}
	if seen := api.requests(); len(seen) != 2 {
		t.Errorf("API requests = %d, want both reviews", len(seen))
	}
}

func TestDirectModeServesACallerWhoMayGetNodes(t *testing.T) {
	api := newFakeReviewAPI(t)
	srv := directServer(t, api, mcpauth.Config{})
	rr := postMCP(srv, adminToken, listNodesCall)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid token: %d %s, want 200", rr.Code, rr.Body.String())
	}
	var answer struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if answer.Result.IsError || len(answer.Result.Content) == 0 || !strings.Contains(answer.Result.Content[0].Text, "cnv-1") {
		t.Errorf("list_nodes through the guard: %s", rr.Body.String())
	}

	// The access review is for the user the token review named, with the
	// groups and scopes it reported, and asks for exactly get on nodes.
	seen := api.requests()
	if len(seen) != 2 {
		t.Fatalf("API requests = %d, want 2", len(seen))
	}
	var review authorizationv1.SubjectAccessReview
	if err := json.Unmarshal([]byte(seen[1].body), &review); err != nil {
		t.Fatalf("decode SubjectAccessReview: %v", err)
	}
	spec := review.Spec
	if spec.User != "alice" || spec.UID != "uid-alice" || len(spec.Groups) != 2 ||
		len(spec.Extra["scopes.authorization.openshift.io"]) != 1 {
		t.Errorf("SubjectAccessReview subject = %+v", spec)
	}
	if got := spec.ResourceAttributes; got == nil || got.Verb != "get" || got.Resource != "nodes" || got.Group != "" {
		t.Errorf("SubjectAccessReview attributes = %+v, want get nodes", got)
	}

	// The verdict is reused for a while: a second call asks the API nothing.
	if rr := postMCP(srv, adminToken, listNodesCall); rr.Code != http.StatusOK {
		t.Fatalf("second call: %d", rr.Code)
	}
	if again := api.requests(); len(again) != 2 {
		t.Errorf("API requests after a second call = %d, want the same 2", len(again))
	}
}

func TestDirectModeFailsClosedWhenTheReviewsFail(t *testing.T) {
	api := newFakeReviewAPI(t)
	api.fail = true
	rr := postMCP(directServer(t, api, mcpauth.Config{}), adminToken, listNodesCall)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("API down: %d, want 500", rr.Code)
	}
	if body := rr.Body.String(); strings.Contains(body, "etcd") || strings.Contains(body, adminToken) {
		t.Errorf("the failure leaks detail to the caller: %q", body)
	}
}

func TestDirectModeProtectedResourceMetadata(t *testing.T) {
	api := newFakeReviewAPI(t)
	get := func(srv *Server, path string) (oauthex.ProtectedResourceMetadata, *httptest.ResponseRecorder) {
		req := httptest.NewRequest(http.MethodGet, "http://ovn-recon-mcp.apps.example.test"+path, nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)
		var metadata oauthex.ProtectedResourceMetadata
		if rr.Code == http.StatusOK {
			if err := json.Unmarshal(rr.Body.Bytes(), &metadata); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
		return metadata, rr
	}

	// Nothing configured: the resource is what the caller asked for, and no
	// authorization server is claimed.
	derived := directServer(t, api, mcpauth.Config{})
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		metadata, rr := get(derived, path)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s = %d without a token, want 200", path, rr.Code)
		}
		if metadata.Resource != "https://ovn-recon-mcp.apps.example.test/mcp" {
			t.Errorf("%s resource = %q", path, metadata.Resource)
		}
		if len(metadata.AuthorizationServers) != 0 || strings.Contains(rr.Body.String(), "authorization_servers") {
			t.Errorf("%s names authorization servers nobody configured: %s", path, rr.Body.String())
		}
		if len(metadata.BearerMethodsSupported) != 1 || metadata.BearerMethodsSupported[0] != "header" {
			t.Errorf("%s bearer methods = %v", path, metadata.BearerMethodsSupported)
		}
	}

	// Configured: published as given, and the challenge follows the resource.
	configured := directServer(t, api, mcpauth.Config{
		ResourceURL:          "https://mcp.example.test/mcp",
		AuthorizationServers: []string{"https://idp.example.test/realms/cluster"},
	})
	metadata, _ := get(configured, "/.well-known/oauth-protected-resource/mcp")
	if metadata.Resource != "https://mcp.example.test/mcp" ||
		len(metadata.AuthorizationServers) != 1 || metadata.AuthorizationServers[0] != "https://idp.example.test/realms/cluster" {
		t.Errorf("configured metadata = %+v", metadata)
	}
	if got := bearerChallenge(t, postMCP(configured, "", listNodesCall))["resource_metadata"]; got != "https://mcp.example.test/.well-known/oauth-protected-resource/mcp" {
		t.Errorf("configured resource_metadata = %q", got)
	}
}

// TestDefaultModeIsUntouched: without the guard /mcp is served as khy.1 built
// it, a token or none, no metadata is published and the API is never asked.
func TestDefaultModeIsUntouched(t *testing.T) {
	api := newFakeReviewAPI(t)
	srv := fixtureServer().WithMCP(mcpserver.Options{})
	for _, token := range []string{"", unknownToken} {
		if rr := postMCP(srv, token, listNodesCall); rr.Code != http.StatusOK || rr.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("gateway-trusted mode, token %q: %d, want 200 and no challenge", token, rr.Code)
		}
	}
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusNotFound {
			t.Errorf("gateway-trusted mode: GET %s = %d, want 404", path, rr.Code)
		}
	}
	if seen := api.requests(); len(seen) != 0 {
		t.Errorf("gateway-trusted mode asked the API %d times", len(seen))
	}
}

// TestDirectModeLeavesRESTAndHealthAlone: the guard is on /mcp only.
func TestDirectModeLeavesRESTAndHealthAlone(t *testing.T) {
	api := newFakeReviewAPI(t)
	srv := directServer(t, api, mcpauth.Config{})
	var status snapshot.CollectorStatus
	if rr := getJSON(t, srv, "/api/v1/status", &status); rr.Code != http.StatusOK || len(status.Zones) != 3 {
		t.Errorf("GET /api/v1/status = %d with %d zones, want 200 with 3", rr.Code, len(status.Zones))
	}
	for _, path := range []string{"/healthz", "/readyz", "/api/v1/snapshots/worker-a"} {
		if rr := getJSON(t, srv, path, nil); rr.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 without a token", path, rr.Code)
		}
	}
	if seen := api.requests(); len(seen) != 0 {
		t.Errorf("REST and health routes asked the API %d times", len(seen))
	}
}

// recordingTransport records every request that leaves the process through
// the default transport, which is also what client-go sends through.
type recordingTransport struct {
	next http.RoundTripper
	mu   sync.Mutex
	seen []apiRequest
	urls []string
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	rt.mu.Lock()
	rt.seen = append(rt.seen, apiRequest{req.Method, req.URL.Path, req.Header.Get("Authorization"), string(body)})
	rt.urls = append(rt.urls, req.URL.Scheme+"://"+req.URL.Host)
	rt.mu.Unlock()
	return rt.next.RoundTrip(req)
}

// TestCallerTokenGoesNowhereButTheTokenReview is the passthrough proof: across
// an admitted tool call, a refused one and a rejected one, the caller's token
// leaves the collector in exactly one place, the body of its TokenReview. It
// is not in the SubjectAccessReview, not in any Authorization header the
// collector sends, not in any other outbound request, not in a log line and
// not in an answer.
func TestCallerTokenGoesNowhereButTheTokenReview(t *testing.T) {
	// Every request the process sends is recorded as it leaves, whoever
	// sends it: the review client included.
	stray := &recordingTransport{next: http.DefaultTransport}
	original := http.DefaultTransport
	http.DefaultTransport = stray
	defer func() { http.DefaultTransport = original }()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	previous := slog.Default()
	slog.SetDefault(logger)
	defer slog.SetDefault(previous)

	api := newFakeReviewAPI(t)
	// The cache is off so every call is reviewed afresh.
	guard, err := mcpauth.New(mcpauth.Config{Client: api.client(t), MCPPath: mcpserver.Path, Logger: logger, CacheTTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
	srv := New(store).WithNodeLister(store).WithMCP(mcpserver.Options{Logger: logger}).WithMCPGuard(guard)

	tokens := []string{adminToken, limitedToken, unknownToken}
	calls := []string{
		listNodesCall,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_logical_summary","arguments":{"node":"cnv-1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
	}
	var answers strings.Builder
	for _, token := range tokens {
		for _, call := range calls {
			rr := postMCP(srv, token, call)
			answers.WriteString(rr.Body.String())
			for name, values := range rr.Header() {
				answers.WriteString(name + ": " + strings.Join(values, ",") + "\n")
			}
		}
	}

	carries := func(text string) bool {
		for _, token := range tokens {
			if strings.Contains(text, token) {
				return true
			}
		}
		return false
	}

	// Nothing left the process for anywhere but the API server.
	stray.mu.Lock()
	outbound, destinations := stray.seen, stray.urls
	stray.mu.Unlock()
	for i, destination := range destinations {
		if destination != api.server.URL {
			t.Errorf("an outbound request went to %s: %s %s", destination, outbound[i].method, outbound[i].path)
		}
	}
	if len(outbound) != len(api.requests()) {
		t.Errorf("%d requests left the process, the API server received %d", len(outbound), len(api.requests()))
	}

	reviews := 0
	for _, request := range outbound {
		switch request.path {
		case tokenReviewsPath:
			reviews++
			if !carries(request.body) {
				t.Errorf("a TokenReview without the token under review: %s", request.body)
			}
		case accessReviewsPath:
			if carries(request.body) {
				t.Errorf("the SubjectAccessReview carries a caller's token: %s", request.body)
			}
		default:
			t.Errorf("the collector made a request that is neither review: %s %s", request.method, request.path)
		}
		// Every request is made as the collector, never as the caller.
		if request.authorization != "Bearer "+collectorToken {
			t.Errorf("%s was sent with Authorization %q, want the collector's own credential", request.path, request.authorization)
		}
	}
	if want := len(tokens) * len(calls); reviews != want {
		t.Errorf("TokenReviews = %d, want %d (one per call with the cache off)", reviews, want)
	}

	if carries(logs.String()) {
		t.Errorf("a caller's token was logged:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "may not get nodes") {
		t.Errorf("the log under test recorded nothing from the guard:\n%s", logs.String())
	}
	if carries(answers.String()) {
		t.Error("a caller's token was echoed in an answer")
	}
}
