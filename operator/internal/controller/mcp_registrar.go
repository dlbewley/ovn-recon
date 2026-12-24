/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// GatewayRegistrar registers the collector's MCP endpoint with one kind of MCP
// gateway. There is one implementation per gateway API, so a new gateway is a
// new file: Kuadrant today (mcp_registrar_kuadrant.go), Praxis once its API
// exists (ovn-recon-khy.9).
//
// A gateway's API is an optional runtime dependency. Implementations reach it
// with unstructured clients and must report a missing API through Available
// rather than as an error.
type GatewayRegistrar interface {
	// Mode is the spec.mcp.gateway.mode value this registrar serves.
	Mode() string
	// Available reports whether the gateway's API is installed.
	Available(ctx context.Context) (bool, error)
	// Register creates or updates the registration objects in the OvnRecon's
	// target namespace, owned by the OvnRecon, and returns what it made.
	Register(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) (*GatewayRegistration, error)
	// Unregister removes the registration objects. Objects, or a whole API,
	// that are already gone are not an error.
	Unregister(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) error
}

// GatewayRegistration is the result of a successful Register.
type GatewayRegistration struct {
	// Objects are the registration objects, for status.mcp.registrations.
	Objects []reconv1beta1.MCPRegistrationObject
	// Gateway is the gateway the endpoint was registered with.
	Gateway reconv1beta1.MCPGatewayRef
	// Endpoint is the gateway's MCP URL for clients, when it can be derived.
	Endpoint string
	// EndpointNote says where Endpoint came from, or why there is none. It
	// ends the status message, so a reader can judge the address.
	EndpointNote string
	// SourceNamespaces are the namespaces the gateway's pods call the
	// collector from; the collector NetworkPolicy admits them.
	SourceNamespaces []string
}
