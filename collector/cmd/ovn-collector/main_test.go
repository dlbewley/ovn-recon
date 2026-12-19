package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/dlbewley/ovn-recon/collector/internal/server"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// COLLECTOR_REST_AUTH_MODE (ovn-recon-49x): unset serves anyone, and any value
// that cannot be honoured refuses everyone rather than falling back to that.
func TestGuardRESTByMode(t *testing.T) {
	// No cluster to review tokens with.
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "none"))
	t.Setenv("HOME", t.TempDir())

	for mode, want := range map[string]int{
		"":                http.StatusOK,
		restAuthModeToken: http.StatusServiceUnavailable,
		"off":             http.StatusServiceUnavailable,
	} {
		store := snapshot.NewFileStore("../../fixtures/snapshots", "default.json")
		srv := guardREST(server.New(store).WithNodeLister(store), mode, slog.New(slog.DiscardHandler))
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
		if rr.Code != want {
			t.Errorf("mode %q: GET /api/v1/status = %d, want %d", mode, rr.Code, want)
		}
	}
}
