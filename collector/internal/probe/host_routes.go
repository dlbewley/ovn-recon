package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dlbewley/ovn-recon/collector/internal/snapshot"
)

// hostRoutesCommand prints three JSON documents: the IPv4 routes of every
// table, the IPv6 routes of every table, and the VRF devices with their
// tables (ovn-recon-az0.4). The families are asked for apart because
// `default` does not say which it is. The route reads must succeed for the
// exec to count, so a container without `ip` fails and the next is tried;
// the VRF read may fail and only costs the VRF names.
var hostRoutesCommand = []string{
	"sh", "-c",
	"ip -j -4 route show table all && echo && ip -j -6 route show table all && echo && { ip -j -d link show type vrf || true; }",
}

// HostNetworkRunnerFactory resolves a runner that executes only in
// host-networked pods on the named node.
type HostNetworkRunnerFactory interface {
	HostNetworkRunnerForNode(nodeName string) (Runner, error)
}

// HostRoutes is what one read of a node's kernel routes found.
type HostRoutes struct {
	Routes   []snapshot.HostRoute
	Warnings []snapshot.Warning
}

// HostRoutesCollector reads a node's kernel routing tables live.
type HostRoutesCollector struct {
	runnerFactory      HostNetworkRunnerFactory
	logger             *slog.Logger
	includeProbeOutput bool
}

// NewHostRoutesCollector constructs a live host routes collector.
func NewHostRoutesCollector(factory HostNetworkRunnerFactory, logger *slog.Logger, includeProbeOutput bool) *HostRoutesCollector {
	if logger == nil {
		logger = slog.Default()
	}
	return &HostRoutesCollector{runnerFactory: factory, logger: logger, includeProbeOutput: includeProbeOutput}
}

// CollectHostRoutes runs `ip -j route show table all` in a host-networked
// pod on the node: the frr container of its frr-k8s pod first, and where
// the node has none, its ovnkube-node pod, which shares the same kernel.
// Never a pod with its own network namespace, and never another node's.
func (c *HostRoutesCollector) CollectHostRoutes(ctx context.Context, nodeName string) (HostRoutes, error) {
	runner, err := c.runnerFactory.HostNetworkRunnerForNode(nodeName)
	if err != nil {
		return HostRoutes{}, fmt.Errorf("resolve probe runner: %w", err)
	}
	logger := c.logger.With("node", nodeName)
	start := time.Now()
	raw, err := runner.Run(ctx, hostRoutesCommand)
	if err != nil {
		logger.Warn("host routes probe failed", "durationMs", time.Since(start).Milliseconds(), "error", err)
		return HostRoutes{}, fmt.Errorf("ip route show table all: %w", err)
	}
	logProbeOutput(logger, c.includeProbeOutput, hostRoutesCommand, raw)
	routes, err := ParseHostRoutes(raw)
	if err != nil {
		return HostRoutes{}, err
	}
	logger.Debug("host routes collected", "durationMs", time.Since(start).Milliseconds(), "routeCount", len(routes.Routes))
	return routes, nil
}

type ipRoute struct {
	Type     string `json:"type"`
	Dst      string `json:"dst"`
	Gateway  string `json:"gateway"`
	Via      *ipVia `json:"via"`
	Dev      string `json:"dev"`
	Table    string `json:"table"`
	Protocol string `json:"protocol"`
	Scope    string `json:"scope"`
	PrefSrc  string `json:"prefsrc"`
	Metric   int64  `json:"metric"`
	NextHops []struct {
		Gateway string `json:"gateway"`
		Via     *ipVia `json:"via"`
		Dev     string `json:"dev"`
		Weight  int    `json:"weight"`
	} `json:"nexthops"`
}

// ipVia is a gateway of the other family (an IPv4 route through an IPv6
// next hop), which ip prints as an object instead of `gateway`.
type ipVia struct {
	Host string `json:"host"`
}

type ipVRFLink struct {
	IfName   string `json:"ifname"`
	LinkInfo struct {
		InfoData struct {
			Table int `json:"table"`
		} `json:"info_data"`
	} `json:"linkinfo"`
}

// ParseHostRoutes parses hostRoutesCommand's output: the IPv4 routes, the
// IPv6 routes and, when it is there, the VRF devices. The kernel's `local`
// table (255: the local, broadcast, anycast and multicast entries it keeps
// for every address) is left out, as `ip route` leaves it out unless
// asked; a VRF's own table keeps the ones it holds.
func ParseHostRoutes(output string) (HostRoutes, error) {
	documents := decodeJSONDocuments(output)
	if len(documents) < 2 {
		return HostRoutes{}, fmt.Errorf("ip route show table all: expected the IPv4 and IPv6 routes, got %d JSON documents: %s", len(documents), snippet(output))
	}

	result := HostRoutes{Routes: []snapshot.HostRoute{}, Warnings: []snapshot.Warning{}}
	vrfByTable := map[int]string{}
	var links []ipVRFLink
	if len(documents) < 3 || json.Unmarshal(documents[2], &links) != nil {
		result.Warnings = append(result.Warnings, snapshot.Warning{
			Code:    snapshot.WarningVRFTablesUnavailable,
			Message: "The node's VRF devices could not be read, so routes do not name their VRF.",
		})
	}
	for _, link := range links {
		if link.IfName != "" && link.LinkInfo.InfoData.Table != 0 {
			vrfByTable[link.LinkInfo.InfoData.Table] = link.IfName
		}
	}

	for index, family := range []string{"ipv4", "ipv6"} {
		var entries []ipRoute
		if err := json.Unmarshal(documents[index], &entries); err != nil {
			return HostRoutes{}, fmt.Errorf("decode the %s routes: %w", family, err)
		}
		for _, entry := range entries {
			tableID := routeTableID(entry.Table)
			if tableID == snapshot.RouteTableLocal {
				continue
			}
			route := snapshot.HostRoute{
				Destination: routeDestination(entry.Dst, family),
				Family:      family,
				Gateway:     gatewayOf(entry.Gateway, entry.Via),
				Device:      entry.Dev,
				TableID:     tableID,
				VRF:         vrfByTable[tableID],
				Protocol:    entry.Protocol,
				Type:        entry.Type,
				Metric:      entry.Metric,
				Source:      entry.PrefSrc,
				Scope:       entry.Scope,
			}
			// ip prints neither the boot protocol nor the unicast type.
			if route.Protocol == "" {
				route.Protocol = "boot"
			}
			if route.Type == "" {
				route.Type = "unicast"
			}
			for _, hop := range entry.NextHops {
				route.NextHops = append(route.NextHops, snapshot.HostRouteNextHop{
					Gateway: gatewayOf(hop.Gateway, hop.Via),
					Device:  hop.Dev,
					Weight:  hop.Weight,
				})
			}
			result.Routes = append(result.Routes, route)
		}
	}
	return result, nil
}

func gatewayOf(gateway string, via *ipVia) string {
	if gateway == "" && via != nil {
		return via.Host
	}
	return gateway
}

// routeTableID resolves ip's table column: absent for main, a name for the
// kernel's three well-known tables, otherwise the number. A name only the
// container's rt_tables knows reads 0.
func routeTableID(table string) int {
	switch table {
	case "", "main":
		return snapshot.RouteTableMain
	case "local":
		return snapshot.RouteTableLocal
	case "default":
		return snapshot.RouteTableDefault
	}
	id, err := strconv.Atoi(table)
	if err != nil {
		return 0
	}
	return id
}

// routeDestination spells a destination as a prefix, the way
// NodeNetworkState does: `default` by family, a bare address as a host
// route.
func routeDestination(dst, family string) string {
	ipv6 := family == "ipv6"
	switch {
	case dst == "default" && ipv6:
		return "::/0"
	case dst == "default":
		return "0.0.0.0/0"
	case strings.Contains(dst, "/") || dst == "":
		return dst
	case ipv6:
		return dst + "/128"
	default:
		return dst + "/32"
	}
}
