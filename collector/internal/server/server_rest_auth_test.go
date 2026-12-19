package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpauth"
	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// The caller check in front of the REST routes (ovn-recon-49x), against the
// same stand-in API server as direct-access MCP.

// restRoutes is one request per REST route, and one for a route that is not there.
var restRoutes = []string{
	"/api/v1/status",
	"/api/v1/snapshots",
	"/api/v1/snapshots/cnv-1",
	"/api/v1/sections/policy/snapshots/cnv-1",
	"/api/v1/attachments",
	"/api/v1/lookup/name/a",
	"/api/v1/ovs/bonds/cnv-1",
	"/api/v1/frr/bgp/cnv-1",
	"/api/v1/host/routes/cnv-1",
	"/api/v1/no-such-route",
}

func guardedServer(t *testing.T, api *fakeReviewAPI, logger *slog.Logger) *Server {
	t.Helper()
	guard, err := mcpauth.New(mcpauth.Config{Client: api.client(t), Logger: logger})
	if err != nil {
		t.Fatalf("mcpauth.New: %v", err)
	}
	return fixtureServer().
		WithOVSBonds(nil, snapshot.NewOVSBondFixtures("../../fixtures/ovs-bonds")).
		WithRESTGuard(guard.WrapREST)
}

func getAs(srv *Server, path, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	return rr
}

func TestRESTRoutesRefuseCallersWhoMayNotGetNodes(t *testing.T) {
	api := newFakeReviewAPI(t)
	srv := guardedServer(t, api, nil)
	for _, path := range restRoutes {
		for name, refused := range map[string]struct {
			authorization string
			want          int
		}{
			"no token":       {"", http.StatusUnauthorized},
			"not bearer":     {"Basic " + adminToken, http.StatusUnauthorized},
			"empty bearer":   {"Bearer ", http.StatusUnauthorized},
			"unknown token":  {"Bearer " + unknownToken, http.StatusUnauthorized},
			"may not get it": {"Bearer " + limitedToken, http.StatusForbidden},
		} {
			rr := getAs(srv, path, refused.authorization)
			if rr.Code != refused.want {
				t.Errorf("GET %s, %s: %d, want %d", path, name, rr.Code, refused.want)
			}
			// The plugin recognises the collector's refusal by this prefix,
			// and the body is that one line: no data.
			body := rr.Body.String()
			if !strings.HasPrefix(body, mcpauth.RefusalPrefix) || strings.Count(body, "\n") != 1 {
				t.Errorf("GET %s, %s: body %q, want one line starting %q", path, name, body, mcpauth.RefusalPrefix)
			}
		}
	}
}

func TestRESTRoutesServeACallerWhoMayGetNodes(t *testing.T) {
	api := newFakeReviewAPI(t)
	guarded, open := guardedServer(t, api, nil), fixtureServer().
		WithOVSBonds(nil, snapshot.NewOVSBondFixtures("../../fixtures/ovs-bonds"))
	for _, path := range restRoutes {
		rr, want := getAs(guarded, path, "Bearer "+adminToken), getAs(open, path, "")
		if rr.Code != want.Code || strings.HasPrefix(rr.Body.String(), mcpauth.RefusalPrefix) {
			t.Errorf("GET %s = %d, want the unguarded answer %d", path, rr.Code, want.Code)
		}
	}
	if rr := getAs(guarded, "/api/v1/snapshots/cnv-1", "Bearer "+adminToken); rr.Code != http.StatusOK {
		t.Errorf("snapshot for an admitted caller: %d, want 200", rr.Code)
	}
	// One pair of reviews served every request above.
	if seen := api.requests(); len(seen) != 2 {
		t.Errorf("API requests = %d, want 2 for one caller within the cache TTL", len(seen))
	}
}

func TestRESTRoutesFailClosed(t *testing.T) {
	api := newFakeReviewAPI(t)
	api.fail = true
	for name, srv := range map[string]*Server{
		"reviews failing": guardedServer(t, api, nil),
		"no reviewer":     fixtureServer().WithRESTGuard(mcpauth.RefuseREST),
	} {
		rr := getAs(srv, "/api/v1/snapshots", "Bearer "+adminToken)
		if rr.Code != http.StatusServiceUnavailable || !strings.HasPrefix(rr.Body.String(), mcpauth.RefusalPrefix) {
			t.Errorf("%s: %d %q, want 503 and a refusal", name, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), "etcd") {
			t.Errorf("%s: the failure leaks detail: %q", name, rr.Body.String())
		}
	}
}

// TestRESTGuardLeavesHealthAndMCPAlone: the kubelet sends no token, and /mcp
// behind a gateway is called with none the API server knows.
func TestRESTGuardLeavesHealthAndMCPAlone(t *testing.T) {
	api := newFakeReviewAPI(t)
	srv := guardedServer(t, api, nil).WithMCP(mcpserver.Options{})
	for _, path := range []string{"/healthz", "/readyz"} {
		if rr := getAs(srv, path, ""); rr.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, rr.Code)
		}
	}
	if rr := postMCP(srv, "", listNodesCall); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "cnv-1") {
		t.Errorf("/mcp behind a gateway: %d %s, want the tool's answer", rr.Code, rr.Body.String())
	}
	if seen := api.requests(); len(seen) != 0 {
		t.Errorf("the API was asked %d times", len(seen))
	}
}

func TestRESTCallerTokenIsNeitherLoggedNorForwarded(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	api := newFakeReviewAPI(t)
	srv := guardedServer(t, api, logger)
	tokens := []string{adminToken, limitedToken, unknownToken}
	for _, token := range tokens {
		rr := getAs(srv, "/api/v1/status", "Bearer "+token)
		if strings.Contains(rr.Body.String(), token) {
			t.Error("a caller's token was echoed")
		}
	}
	for _, request := range api.requests() {
		if request.authorization != "Bearer "+collectorToken {
			t.Errorf("%s sent as %q, want the collector's own credential", request.path, request.authorization)
		}
		for _, token := range tokens {
			if request.path != tokenReviewsPath && strings.Contains(request.body, token) {
				t.Errorf("%s carries a caller's token", request.path)
			}
		}
	}
	for _, token := range tokens {
		if strings.Contains(logs.String(), token) {
			t.Error("a caller's token was logged")
		}
	}
}
