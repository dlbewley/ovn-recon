package mcpauth

import (
	"context"
	"net/http"
	"strings"
)

// The same two reviews in front of the REST routes (ovn-recon-49x). The
// console puts the signed-in user's token on every request it forwards to a
// plugin, and the plugin's nginx passes it on, so the caller here is the
// console user and not the plugin.

// RefusalPrefix starts the body of every REST request the check turns away.
// The plugin reads it (REFUSAL_PREFIX in src/components/collectorApi.ts) to
// tell the collector's refusal from a 401 or 403 of the console's own.
const RefusalPrefix = "ovn-recon collector: "

const (
	refusedNoIdentity  = RefusalPrefix + "a token the cluster's API server accepts is required"
	refusedForbidden   = RefusalPrefix + "permission to get nodes in the cluster is required"
	refusedUnavailable = RefusalPrefix + "the caller's permissions could not be checked"
)

// WrapREST puts the bearer-token check in front of the REST routes. It answers
// as Wrap does, without the OAuth resource metadata, which describes /mcp:
//
//   - no token, or one the API server does not accept: 401;
//   - a token whose user may not get nodes: 403;
//   - the reviews themselves failing: 503, and the request is not served.
func (a *Authenticator) WrapREST(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			refuseREST(w, http.StatusUnauthorized, refusedNoIdentity)
			return
		}
		result, err := a.check(r.Context(), token)
		switch {
		case err != nil:
			refuseREST(w, http.StatusServiceUnavailable, refusedUnavailable)
		case !result.authenticated:
			refuseREST(w, http.StatusUnauthorized, refusedNoIdentity)
		case !result.authorized:
			refuseREST(w, http.StatusForbidden, refusedForbidden)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// RefuseREST stands in for WrapREST when the check was asked for and cannot be
// set up: every request is refused rather than served unchecked.
func RefuseREST(http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		refuseREST(w, http.StatusServiceUnavailable, refusedUnavailable)
	})
}

func refuseREST(w http.ResponseWriter, status int, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	http.Error(w, message, status)
}

func bearerToken(r *http.Request) string {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "bearer") {
		return ""
	}
	return fields[1]
}

// check is the verdict on one token, from the cache or the API server.
func (a *Authenticator) check(ctx context.Context, token string) (verdict, error) {
	key := digest(token)
	if result, ok := a.cached(key); ok {
		return result, nil
	}
	result, err := a.review(ctx, token)
	if err != nil {
		// client-go errors do not quote the request body, but nothing here
		// depends on that.
		a.logger.Error("token review failed", "error", strings.ReplaceAll(err.Error(), token, "[redacted]"))
		return verdict{}, err
	}
	a.remember(key, result)
	return result, nil
}
