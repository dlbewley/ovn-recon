package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpauth"
	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/models"
	"github.com/dlbewley/ovn-recon/collector/internal/netconfig"
	"github.com/dlbewley/ovn-recon/collector/internal/probe"
	"github.com/dlbewley/ovn-recon/collector/internal/server"
	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	port := envOrDefault("PORT", "8090")
	snapshotDir := envOrDefault("SNAPSHOT_DIR", "./fixtures/snapshots")
	ovsBondsDir := envOrDefault("OVS_BONDS_DIR", "./fixtures/ovs-bonds")
	frrBGPDir := envOrDefault("FRR_BGP_DIR", "./fixtures/frr-bgp")
	hostRoutesDir := envOrDefault("HOST_ROUTES_DIR", "./fixtures/host-routes")
	networkConfigDir := envOrDefault("NETWORK_CONFIG_DIR", "./fixtures/network-config")
	// The derived-model sidecar's Unix socket (ovn-recon-khy.10.1). Unset:
	// the tools that need the plugin's models say there is no sidecar.
	modelsSocket := strings.TrimSpace(envOrDefault("COLLECTOR_MODELS_SOCKET", ""))
	targetNamespaces := parseCSV(envOrDefault("COLLECTOR_TARGET_NAMESPACES", "openshift-ovn-kubernetes,openshift-frr-k8s"))
	logLevel := parseLogLevel(envOrDefault("COLLECTOR_LOG_LEVEL", "info"))
	includeProbeOutput := parseBool(envOrDefault("COLLECTOR_INCLUDE_PROBE_OUTPUT", "false"))
	cacheDir := strings.TrimSpace(envOrDefault("COLLECTOR_CACHE_DIR", ""))
	cacheTTL := parseCacheTTLSeconds(envOrDefault("COLLECTOR_CACHE_TTL_SECONDS", "120"))
	// The MCP server (ovn-recon-khy) is off unless asked for: the operator
	// turns it on with spec.mcp.enabled, `make run` turns it on locally.
	mcpEnabled := parseBool(envOrDefault("COLLECTOR_MCP_ENABLED", "false"))
	consoleURL := strings.TrimSpace(envOrDefault("COLLECTOR_CONSOLE_URL", ""))
	// Who may call /mcp (ovn-recon-khy.6). "gateway", the default, trusts
	// whatever the NetworkPolicy admits; "direct" reviews each caller's
	// bearer token with the API server.
	mcpAuthMode := strings.ToLower(strings.TrimSpace(envOrDefault("COLLECTOR_MCP_AUTH_MODE", mcpAuthModeGateway)))

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)
	probe.SetDefaultCollectOptions(probe.CollectOptions{
		Logger:             logger.With("component", "probe"),
		IncludeProbeOutput: includeProbeOutput,
	})

	store := snapshot.NewFileStore(snapshotDir, "default.json")
	ovsBondFixtures := snapshot.NewOVSBondFixtures(ovsBondsDir)
	frrBGPFixtures := snapshot.NewFRRBGPFixtures(frrBGPDir)
	hostRoutesFixtures := snapshot.NewHostRoutesFixtures(hostRoutesDir)
	srv := server.New(store).WithNodeLister(store).WithOVSBonds(nil, ovsBondFixtures).
		WithFRRBGP(nil, frrBGPFixtures).WithHostRoutes(nil, hostRoutesFixtures).
		WithNetworkConfig(netconfig.NewFileReader(networkConfigDir))
	liveCollector, runnerFactory, err := buildLiveCollector(targetNamespaces, logger, includeProbeOutput)
	if err != nil {
		logger.Warn("live OVN probing disabled; serving file snapshots only", "error", err)
	} else {
		// Aggregate node discovery prefers live pod placement, with the
		// fixture store's file list as the offline fallback.
		lister := fallbackNodeLister{primary: runnerFactory, fallback: store, logger: logger}
		// OVS bonds are read on the node itself, never from another
		// node's pod (ovn-recon-1tw.7).
		bondCollector := probe.NewOVSBondCollector(runnerFactory, logger.With("component", "ovs-bonds"), includeProbeOutput)
		// BGP runtime comes from the node's own FRR, and kernel routes
		// from a host-networked pod on the node (ovn-recon-az0.4).
		bgpCollector := probe.NewFRRBGPCollector(runnerFactory, logger.With("component", "frr-bgp"), includeProbeOutput)
		routesCollector := probe.NewHostRoutesCollector(runnerFactory, logger.With("component", "host-routes"), includeProbeOutput)
		srv = server.NewWithLiveCollector(store, liveCollector).WithNodeLister(lister).WithOVSBonds(bondCollector, ovsBondFixtures).
			WithFRRBGP(bgpCollector, frrBGPFixtures).WithHostRoutes(routesCollector, hostRoutesFixtures)
		// With a cluster, its network configuration is read from the API with
		// the collector's own credentials and never from the fixture: without
		// a client the tool says it has nothing to read, not a capture.
		if clientset, clientErr := reviewClient(); clientErr != nil {
			logger.Warn("cluster network configuration will not be read", "error", clientErr)
		} else {
			srv = srv.WithNetworkConfig(netconfig.NewKubeReader(clientset.CoreV1().RESTClient()))
		}
		logger.Info("live OVN probing enabled", "targetNamespaces", targetNamespaces)

		// The cache only makes sense in front of live probing; in
		// store-only mode fixtures are already instant and authoritative.
		if cacheDir != "" {
			// Entries are stamped with this binary's build marker, so a
			// volume filled by another collector version is recollected
			// instead of trusted for a TTL after an upgrade.
			build, buildErr := snapshot.ExecutableBuildMarker()
			if buildErr != nil {
				logger.Warn("collector build not identified; cache entries from earlier runs will be recollected", "error", buildErr)
			}
			cache, cacheErr := snapshot.NewDiskCache(cacheDir, build)
			if cacheErr != nil {
				logger.Warn("snapshot cache disabled", "dir", cacheDir, "error", cacheErr)
			} else {
				effectiveTTL := snapshot.ClampCacheTTL(cacheTTL)
				if effectiveTTL != cacheTTL {
					logger.Warn("snapshot cache TTL raised to runtime floor", "requested", cacheTTL.String(), "effective", effectiveTTL.String())
				}
				srv = srv.WithCache(cache, effectiveTTL)
				logger.Info("snapshot cache enabled", "dir", cacheDir, "ttl", effectiveTTL.String(), "build", build)

				// One startup sweep warms missing/stale entries so the first
				// request serves from cache; a PVC-backed cache with fresh
				// entries from this build makes it a no-op. No recurring refresh cycle runs —
				// after this, revalidation is demand-driven per request.
				go srv.WarmCache(context.Background())
			}
		}
	}
	mcpOptions := mcpserver.Options{ConsoleURL: consoleURL, Logger: logger.With("component", "mcp")}
	if modelsSocket != "" {
		mcpOptions.Models = models.NewClient(modelsSocket)
		logger.Info("derived-model sidecar configured", "socket", modelsSocket)
	} else if mcpEnabled {
		logger.Info("no derived-model sidecar: COLLECTOR_MODELS_SOCKET is not set, so get_network_config will say so")
	}
	switch {
	case !mcpEnabled:
	case mcpAuthMode == mcpAuthModeGateway:
		srv = srv.WithMCP(mcpOptions)
		logger.Info("MCP server enabled", "path", mcpserver.Path, "consoleURL", consoleURL, "auth", mcpAuthMode)
	case mcpAuthMode == mcpAuthModeDirect:
		// Fail closed: a direct mode that cannot review tokens serves no
		// /mcp at all rather than an open one.
		guard, guardErr := buildMCPGuard(logger)
		if guardErr != nil {
			logger.Error("MCP server not served: direct auth mode cannot be set up", "error", guardErr)
			break
		}
		srv = srv.WithMCP(mcpOptions).WithMCPGuard(guard)
		logger.Info("MCP server enabled", "path", mcpserver.Path, "consoleURL", consoleURL, "auth", mcpAuthMode)
	default:
		logger.Error("MCP server not served: unknown COLLECTOR_MCP_AUTH_MODE", "mode", mcpAuthMode)
	}
	srv = guardREST(srv, strings.ToLower(strings.TrimSpace(envOrDefault("COLLECTOR_REST_AUTH_MODE", ""))), logger)
	addr := ":" + port

	logger.Info("starting ovn-collector",
		"addr", addr,
		"snapshotDir", snapshotDir,
		"ovsBondsDir", ovsBondsDir,
		"targetNamespaces", targetNamespaces,
		"logLevel", logLevel.String(),
		"includeProbeOutput", includeProbeOutput,
	)
	if err := http.ListenAndServe(addr, srv.Handler()); err != nil {
		logger.Error("collector server failed", "error", err)
		os.Exit(1)
	}
}

const (
	mcpAuthModeGateway = "gateway"
	mcpAuthModeDirect  = "direct"
)

// restAuthModeToken is the one value of COLLECTOR_REST_AUTH_MODE: review each
// REST caller's token, as direct-access mode does for /mcp.
const restAuthModeToken = "token"

// guardREST puts the caller check in front of the REST routes (ovn-recon-49x).
// Unset leaves them open, for a collector run locally and for an operator that
// predates the variable and grants no permission to review tokens. Any other
// value asks for a check, so one that cannot be set up refuses every request.
func guardREST(srv *server.Server, mode string, logger *slog.Logger) *server.Server {
	if mode == "" {
		logger.Warn("REST routes answer any caller: COLLECTOR_REST_AUTH_MODE is not set")
		return srv
	}
	if mode != restAuthModeToken {
		logger.Error("REST requests refused: unknown COLLECTOR_REST_AUTH_MODE", "mode", mode)
		return srv.WithRESTGuard(mcpauth.RefuseREST)
	}
	guard, err := buildRESTGuard(logger)
	if err != nil {
		logger.Error("REST requests refused: the caller check cannot be set up", "error", err)
		return srv.WithRESTGuard(mcpauth.RefuseREST)
	}
	logger.Info("REST callers are checked", "auth", mode)
	return srv.WithRESTGuard(guard.WrapREST)
}

// buildRESTGuard has its own Authenticator: spec.mcp.auth.audiences narrows
// /mcp and must not reach console users, whose tokens carry no audience.
func buildRESTGuard(logger *slog.Logger) (*mcpauth.Authenticator, error) {
	clientset, err := reviewClient()
	if err != nil {
		return nil, err
	}
	return mcpauth.New(mcpauth.Config{Client: clientset, Logger: logger.With("component", "rest-auth")})
}

// reviewClient creates TokenReviews and SubjectAccessReviews with the
// collector's own credentials.
func reviewClient() (kubernetes.Interface, error) {
	restConfig, err := loadRestConfig()
	if err != nil {
		return nil, err
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	return clientset, nil
}

// buildMCPGuard sets up direct-access mode: the client that creates the
// TokenReview and SubjectAccessReview for each caller, with the collector's
// own credentials.
func buildMCPGuard(logger *slog.Logger) (*mcpauth.Authenticator, error) {
	clientset, err := reviewClient()
	if err != nil {
		return nil, err
	}
	return mcpauth.New(mcpauth.Config{
		Client:               clientset,
		MCPPath:              mcpserver.Path,
		Audiences:            parseCSV(envOrDefault("COLLECTOR_MCP_AUTH_AUDIENCES", "")),
		ResourceURL:          strings.TrimSpace(envOrDefault("COLLECTOR_MCP_RESOURCE_URL", "")),
		AuthorizationServers: parseCSV(envOrDefault("COLLECTOR_MCP_AUTHORIZATION_SERVERS", "")),
		Logger:               logger.With("component", "mcp-auth"),
	})
}

func buildLiveCollector(targetNamespaces []string, logger *slog.Logger, includeProbeOutput bool) (*probe.SnapshotCollector, *probe.KubernetesExecRunnerFactory, error) {
	if len(targetNamespaces) == 0 {
		return nil, nil, fmt.Errorf("at least one target namespace is required")
	}

	restConfig, err := loadRestConfig()
	if err != nil {
		return nil, nil, err
	}

	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("create kubernetes client: %w", err)
	}

	runnerFactory := probe.NewKubernetesExecRunnerFactory(clientset, restConfig, targetNamespaces, logger.With("component", "runner"))
	return probe.NewSnapshotCollector(runnerFactory, logger.With("component", "collector"), includeProbeOutput), runnerFactory, nil
}

// fallbackNodeLister prefers live pod placement for node discovery and falls
// back to the snapshot file store when the cluster cannot be listed.
type fallbackNodeLister struct {
	primary  server.NodeLister
	fallback server.NodeLister
	logger   *slog.Logger
}

func (l fallbackNodeLister) ListNodes(ctx context.Context) ([]string, error) {
	nodes, err := l.primary.ListNodes(ctx)
	if err == nil && len(nodes) > 0 {
		return nodes, nil
	}
	if err != nil {
		l.logger.Warn("live node discovery failed; falling back to snapshot files", "error", err)
	}
	return l.fallback.ListNodes(ctx)
}

// loadRestConfig prefers in-cluster config and falls back to kubeconfig so
// the collector can live-probe when run locally during development.
func loadRestConfig() (*rest.Config, error) {
	inClusterConfig, inClusterErr := rest.InClusterConfig()
	if inClusterErr == nil {
		return inClusterConfig, nil
	}

	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	kubeConfig, kubeconfigErr := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, nil).ClientConfig()
	if kubeconfigErr != nil {
		return nil, fmt.Errorf("load in-cluster config: %v; load kubeconfig: %w", inClusterErr, kubeconfigErr)
	}
	return kubeConfig, nil
}

func envOrDefault(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func parseCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" || slices.Contains(values, value) {
			continue
		}
		values = append(values, value)
	}
	return values
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "error":
		return slog.LevelError
	case "warn":
		return slog.LevelWarn
	case "debug":
		return slog.LevelDebug
	case "trace":
		// Go's slog doesn't provide a native trace level; map to debug.
		return slog.LevelDebug
	case "info":
		fallthrough
	default:
		return slog.LevelInfo
	}
}

func parseCacheTTLSeconds(raw string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(seconds) * time.Second
}

func parseBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	default:
		return false
	}
}
