// Package mcpauth is the collector's opt-in direct-access mode for /mcp
// (ovn-recon-khy.6), for clusters with no MCP gateway in front of it.
//
// In this mode the collector is its own OAuth resource server, as far as a
// Kubernetes cluster lets it be one. A caller presents a bearer token the
// cluster's API server accepts. The collector asks the API server who the
// token belongs to (TokenReview) and whether that user may `get` `nodes`
// (SubjectAccessReview), and serves the read-only tools to whoever passes
// both. All tools return the same data to every caller, so that one check is
// the whole of authorization.
//
// What happens to the caller's token:
//
//   - it is sent in exactly one request, the TokenReview, to the API server
//     the collector already talks to;
//   - the SubjectAccessReview names the user the review returned and does not
//     carry the token;
//   - it is never logged, never put in an error or an answer, and never sent
//     anywhere else. The collector's own calls (pod exec, lists) use the
//     collector's ServiceAccount, as they do in every mode;
//   - the cache keeps a SHA-256 digest of it, never the token, for CacheTTL.
package mcpauth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	// MetadataPath is where RFC 9728 puts a protected resource's metadata
	// when the resource identifier has no path.
	MetadataPath = "/.well-known/oauth-protected-resource"

	// DefaultCacheTTL bounds how long a verdict is reused. It is also how
	// long a revoked token, or a removed role binding, keeps working.
	DefaultCacheTTL = 30 * time.Second
	// cacheLimit bounds the cache's size; past it, everything is forgotten.
	cacheLimit = 1024

	// authorizedKey marks, in TokenInfo.Extra, a caller who passed the access
	// review. The SDK middleware knows 401; the 403 is answered here.
	authorizedKey = "ovn-recon/authorized"

	resourceName = "OVN Recon MCP server"
)

// Config is what direct mode needs.
type Config struct {
	// Client creates the two reviews. Required.
	Client kubernetes.Interface
	// MCPPath is the path of the protected endpoint ("/mcp").
	MCPPath string
	// Audiences, when set, are the audiences a token must have been issued
	// for; one match is enough. Empty means the API server's own audience,
	// which is what an OpenShift OAuth access token and a plain ServiceAccount
	// token carry: any token the API server accepts is then accepted here.
	Audiences []string
	// ResourceURL is the endpoint's public URL (https://host/mcp), published
	// as the metadata's `resource`. Empty derives it from each request's Host
	// and X-Forwarded-Proto, which is what a client behind one Route sees.
	ResourceURL string
	// AuthorizationServers are the issuer URLs published in the metadata.
	// Empty publishes none: the collector does not guess an issuer a client
	// could not use (see "Security and trust model" in
	// docs/tasks/MCP_SERVER_PLAN.md).
	AuthorizationServers []string
	// CacheTTL bounds verdict reuse; zero means DefaultCacheTTL, negative
	// turns the cache off.
	CacheTTL time.Duration
	Logger   *slog.Logger
}

// Authenticator guards /mcp in direct mode.
type Authenticator struct {
	config Config
	logger *slog.Logger
	ttl    time.Duration
	now    func() time.Time

	mu    sync.Mutex
	cache map[[sha256.Size]byte]verdict
}

// verdict is what the two reviews said about one token.
type verdict struct {
	authenticated bool
	authorized    bool
	user          string
	expires       time.Time
}

// New returns the guard for one collector.
func New(config Config) (*Authenticator, error) {
	if config.Client == nil {
		return nil, errors.New("mcpauth: a Kubernetes client is required to review tokens")
	}
	if config.MCPPath == "" {
		config.MCPPath = "/mcp"
	}
	if config.ResourceURL != "" {
		parsed, err := url.Parse(config.ResourceURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return nil, fmt.Errorf("mcpauth: resource URL %q is not an http(s) URL", config.ResourceURL)
		}
	}
	for _, server := range config.AuthorizationServers {
		parsed, err := url.Parse(server)
		if err != nil || parsed.Host == "" || parsed.Scheme != "https" {
			return nil, fmt.Errorf("mcpauth: authorization server %q is not an https URL", server)
		}
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	ttl := config.CacheTTL
	if ttl == 0 {
		ttl = DefaultCacheTTL
	}
	return &Authenticator{
		config: config,
		logger: logger,
		ttl:    ttl,
		now:    time.Now,
		cache:  map[[sha256.Size]byte]verdict{},
	}, nil
}

// MetadataPaths are the paths the metadata document is served at: the one
// RFC 9728 derives for a resource with a path (the well-known segment goes
// before the path), which the challenge names, and the bare one.
func (a *Authenticator) MetadataPaths() []string {
	return []string{MetadataPath + a.config.MCPPath, MetadataPath}
}

// Wrap puts the bearer-token check in front of next.
//
//   - no token, or one the API server does not accept: 401 with a
//     WWW-Authenticate challenge naming the resource metadata;
//   - a token whose user may not get nodes: 403;
//   - the reviews themselves failing: 500, and the request is not served.
func (a *Authenticator) Wrap(next http.Handler) http.Handler {
	authorized := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := auth.TokenInfoFromContext(r.Context())
		if info == nil || info.Extra[authorizedKey] != true {
			http.Error(w, "forbidden: this server requires permission to get nodes in the cluster", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The challenge depends on the request when no resource URL is
		// configured, so the middleware is built per request. It holds no
		// state of its own.
		auth.RequireBearerToken(a.verify, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL: a.metadataURL(r),
			// A TokenReview does not say when a token expires. The review is
			// the validity check, repeated every CacheTTL.
			AllowMissingExpiration: true,
		})(authorized).ServeHTTP(w, r)
	})
}

// MetadataHandler serves the RFC 9728 protected resource metadata.
func (a *Authenticator) MetadataHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource:               a.resourceURL(r),
			AuthorizationServers:   a.config.AuthorizationServers,
			BearerMethodsSupported: []string{"header"},
			ResourceName:           resourceName,
		}).ServeHTTP(w, r)
	})
}

// origin is the scheme and host the caller used, as far as the request says.
func origin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); forwarded == "https" || forwarded == "http" {
		scheme = forwarded
	}
	return scheme + "://" + r.Host
}

func (a *Authenticator) resourceURL(r *http.Request) string {
	if a.config.ResourceURL != "" {
		return a.config.ResourceURL
	}
	return origin(r) + a.config.MCPPath
}

func (a *Authenticator) metadataURL(r *http.Request) string {
	if a.config.ResourceURL != "" {
		if parsed, err := url.Parse(a.config.ResourceURL); err == nil {
			return parsed.Scheme + "://" + parsed.Host + MetadataPath + strings.TrimSuffix(parsed.Path, "/")
		}
	}
	return origin(r) + MetadataPath + a.config.MCPPath
}

// verify is the SDK's TokenVerifier. Errors it returns reach the caller as
// the response body, so they are fixed strings: nothing from the API server,
// and nothing of the token, is echoed.
func (a *Authenticator) verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	key := sha256.Sum256([]byte(token))
	result, cached := a.cached(key)
	if !cached {
		var err error
		result, err = a.review(ctx, token)
		if err != nil {
			// client-go errors do not quote the request body, but nothing
			// here depends on that.
			a.logger.Error("token review failed", "error", strings.ReplaceAll(err.Error(), token, "[redacted]"))
			return nil, errors.New("the collector could not review the token")
		}
		a.remember(key, result)
	}
	if !result.authenticated {
		return nil, fmt.Errorf("%w", auth.ErrInvalidToken)
	}
	return &auth.TokenInfo{
		UserID: result.user,
		Extra:  map[string]any{authorizedKey: result.authorized},
	}, nil
}

// review asks the API server about one token: who it is, then whether that
// user may get nodes.
func (a *Authenticator) review(ctx context.Context, token string) (verdict, error) {
	tokenReview, err := a.config.Client.AuthenticationV1().TokenReviews().Create(ctx, &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: a.config.Audiences},
	}, metav1.CreateOptions{})
	if err != nil {
		return verdict{}, fmt.Errorf("create TokenReview: %w", err)
	}
	status := tokenReview.Status
	if !status.Authenticated || status.Error != "" || status.User.Username == "" {
		a.logger.Debug("token rejected by the API server")
		return verdict{}, nil
	}
	// An API server that honours spec.audiences answers with the ones the
	// token is valid for; one that does not answers with none, and must not
	// be taken to have checked.
	if len(a.config.Audiences) > 0 && !slices.ContainsFunc(status.Audiences, func(audience string) bool {
		return slices.Contains(a.config.Audiences, audience)
	}) {
		a.logger.Debug("token rejected: not issued for a required audience", "user", status.User.Username)
		return verdict{}, nil
	}

	// Extra carries an OpenShift OAuth token's scopes, so a token scoped to
	// less than its user (user:info, say) is judged by its scopes.
	extra := make(map[string]authorizationv1.ExtraValue, len(status.User.Extra))
	for name, values := range status.User.Extra {
		extra[name] = authorizationv1.ExtraValue(values)
	}
	accessReview, err := a.config.Client.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   status.User.Username,
			UID:    status.User.UID,
			Groups: status.User.Groups,
			Extra:  extra,
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb:     "get",
				Resource: "nodes",
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return verdict{}, fmt.Errorf("create SubjectAccessReview: %w", err)
	}
	allowed := accessReview.Status.Allowed && !accessReview.Status.Denied
	if !allowed {
		a.logger.Info("caller may not get nodes; MCP request refused", "user", status.User.Username)
	}
	return verdict{authenticated: true, authorized: allowed, user: status.User.Username}, nil
}

func (a *Authenticator) cached(key [sha256.Size]byte) (verdict, bool) {
	if a.ttl < 0 {
		return verdict{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	result, ok := a.cache[key]
	if !ok || !a.now().Before(result.expires) {
		delete(a.cache, key)
		return verdict{}, false
	}
	return result, true
}

func (a *Authenticator) remember(key [sha256.Size]byte, result verdict) {
	if a.ttl < 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.cache) >= cacheLimit {
		clear(a.cache)
	}
	result.expires = a.now().Add(a.ttl)
	a.cache[key] = result
}
