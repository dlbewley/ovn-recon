package server

import (
	"context"

	"github.com/dlbewley/ovn-recon/collector/internal/mcpserver"
	"github.com/dlbewley/ovn-recon/collector/internal/models"
)

// NetworkConfigReader reads the nine objects the cluster network
// configuration model is built from (ovn-recon-khy.10.1): the cluster's API
// (netconfig.KubeReader) or a captured fixture (netconfig.FileReader).
type NetworkConfigReader interface {
	// Read reports each object with how its read went; it has no error of
	// its own.
	Read(ctx context.Context) models.NetworkConfigRequest
	// Live is true when Read asks the cluster.
	Live() bool
}

// WithNetworkConfig gives the MCP tool get_network_config its inputs. It
// serves no REST route: the plugin reads these objects itself, with the
// console user's own token.
func (s *Server) WithNetworkConfig(reader NetworkConfigReader) *Server {
	s.networkConfig = reader
	return s
}

// NetworkConfig is mcpserver.Source's read of the network configuration.
func (s *Server) NetworkConfig(ctx context.Context) (models.NetworkConfigRequest, bool, error) {
	if s.networkConfig == nil {
		return models.NetworkConfigRequest{}, false, mcpserver.ErrNoNetworkConfig
	}
	return s.networkConfig.Read(ctx), s.networkConfig.Live(), nil
}
