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

package v1beta1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// OvnReconSpec defines the desired state of OvnRecon.
//
// Every field is optional and an empty spec is a complete, working install.
// Defaults are applied by the operator at reconcile time, not by the CRD
// schema, so an omitted field stays omitted in the stored object and follows
// the operator's current default across upgrades. The values the operator
// actually resolved are published in status.effective.
type OvnReconSpec struct {
	// TargetNamespace is where the OVN Recon workload and Service are created.
	// Defaults to "ovn-recon" when omitted.
	// +kubebuilder:validation:MinLength=1
	TargetNamespace string `json:"targetNamespace,omitempty"`

	// Operator configuration.
	Operator OperatorSpec `json:"operator,omitempty"`

	// ConsolePlugin configuration
	ConsolePlugin ConsolePluginSpec `json:"consolePlugin,omitempty"`

	// Collector configuration.
	Collector CollectorSpec `json:"collector,omitempty"`

	// MCP configures the read-only Model Context Protocol server the
	// collector serves at /mcp, and its registration with an MCP gateway.
	// Off by default.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=300,displayName="MCP server",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.enabled:true"
	MCP MCPSpec `json:"mcp,omitempty"`
}

// MCPSpec switches the collector's MCP endpoint on and says how it is
// registered with an MCP gateway. The collector itself never knows which
// gateway is in front of it; everything gateway-specific is done by the
// operator.
type MCPSpec struct {
	// Enabled turns on the collector's MCP endpoint and, when a gateway is
	// resolved, its registration. Defaults to false. It needs the collector
	// (spec.collector.enabled), which serves the endpoint.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=310,displayName="Enable the MCP server"
	Enabled *bool `json:"enabled,omitempty"`

	// Gateway selects the MCP gateway the endpoint is registered with.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=320,displayName="Gateway",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:mcp.enabled:true"
	Gateway MCPGatewaySpec `json:"gateway,omitempty"`

	// Auth says who checks a caller of the endpoint: a gateway in front of
	// the collector (the default), or the collector itself.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=330,displayName="Authentication",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:mcp.enabled:true"
	Auth MCPAuthSpec `json:"auth,omitempty"`
}

// MCPAuthSpec selects how callers of the collector's MCP endpoint are
// authenticated.
type MCPAuthSpec struct {
	// Mode is gateway (the default) or direct.
	//
	// gateway: the collector does not authenticate callers. An MCP gateway
	// does, and the collector NetworkPolicy admits only that gateway.
	//
	// direct: for clusters without a gateway. The collector requires a bearer
	// token on /mcp that the cluster's API server accepts (a TokenReview)
	// and whose user may get nodes (a SubjectAccessReview), and it serves
	// OAuth protected resource metadata. The endpoint is not registered with
	// a gateway, and the collector NetworkPolicy also admits the cluster's
	// ingress routers, so a Route can expose /mcp. The REST routes share the
	// port and check the same permission: limit a Route to the path /mcp.
	// +kubebuilder:validation:Enum=gateway;direct
	Mode string `json:"mode,omitempty"`

	// Audiences, in direct mode, are the audiences a token must have been
	// issued for; one match is enough. Empty accepts any token the API
	// server accepts for itself, which is what an OpenShift OAuth access
	// token is. Set it to accept only ServiceAccount tokens requested for
	// this server (oc create token --audience).
	// +kubebuilder:validation:MaxItems=8
	Audiences []string `json:"audiences,omitempty"`

	// ResourceURL, in direct mode, is the public URL of the endpoint, for
	// example https://ovn-recon-mcp.apps.example.com/mcp. It is published as
	// the resource in the protected resource metadata. Empty derives it from
	// each request's Host header, which is right behind a single Route.
	// +kubebuilder:validation:Pattern=`^https?://[^\s]+$`
	// +kubebuilder:validation:MaxLength=512
	ResourceURL string `json:"resourceURL,omitempty"`

	// AuthorizationServers, in direct mode, are the issuer URLs published as
	// authorization_servers in the protected resource metadata. Empty
	// publishes none: the operator does not guess one. Name an issuer only
	// if an MCP client can obtain from it a token the cluster's API server
	// accepts.
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:items:Pattern=`^https://[^\s]+$`
	AuthorizationServers []string `json:"authorizationServers,omitempty"`
}

// MCPGatewaySpec selects an MCP gateway and the tool prefix used on it.
type MCPGatewaySpec struct {
	// Mode selects the gateway API to register with. auto (the default)
	// registers with the Kuadrant MCP gateway when its API (mcp.kuadrant.io)
	// is installed and otherwise registers nowhere. kuadrant requires that
	// API and reports a failure when it is missing. praxis is reserved for
	// the Praxis gateway and is not supported yet. none never registers; the
	// endpoint is then reachable only by what the collector NetworkPolicy
	// admits.
	// +kubebuilder:validation:Enum=auto;kuadrant;praxis;none
	Mode string `json:"mode,omitempty"`

	// Prefix is prepended by the gateway to every tool name this server
	// offers, so tools from different servers cannot collide. Lowercase
	// letters, digits and underscores. Defaults to "ovnrecon_". The Kuadrant
	// gateway treats a registration's prefix as immutable, so changing it
	// replaces the registration.
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9_]*$`
	// +kubebuilder:validation:MaxLength=63
	Prefix string `json:"prefix,omitempty"`
}

type ImageSpec struct {
	// Repository is the plugin container image, without a tag. Leave it
	// unset to run the image the operator release declares (RELATED_IMAGE_PLUGIN,
	// which mirrored installs rewrite); the built-in fallback is
	// quay.io/dbewley/ovn-recon.
	Repository string `json:"repository,omitempty"`
	// Tag overrides the image tag. Defaults to the operator's own release
	// version, so the plugin upgrades in lockstep with the operator.
	Tag string `json:"tag,omitempty"`
	// PullPolicy for the plugin container. Defaults to IfNotPresent.
	PullPolicy string `json:"pullPolicy,omitempty"`
}

type CollectorImageSpec struct {
	// Repository is the collector container image, without a tag. Leave it
	// unset to run the image the operator release declares
	// (RELATED_IMAGE_COLLECTOR, which mirrored installs rewrite); the built-in
	// fallback is quay.io/dbewley/ovn-collector.
	Repository string `json:"repository,omitempty"`
	// Tag overrides the image tag. Defaults to the console plugin's tag, so
	// the collector upgrades in lockstep with the plugin.
	Tag string `json:"tag,omitempty"`
	// PullPolicy for the collector container. Defaults to the console
	// plugin's pull policy.
	PullPolicy string `json:"pullPolicy,omitempty"`
}

type OperatorSpec struct {
	// Logging controls for the operator controller.
	Logging OperatorLoggingSpec `json:"logging,omitempty"`
}

type OperatorLoggingSpec struct {
	// Level sets the operator controller's log verbosity. Defaults to info.
	// +kubebuilder:validation:Enum=error;warn;info;debug;trace
	Level string `json:"level,omitempty"`

	// Events controls Kubernetes Event behavior from the operator.
	Events OperatorEventsSpec `json:"events,omitempty"`
}

type OperatorEventsSpec struct {
	// MinType is the least severe Kubernetes Event type the operator emits:
	// Normal records routine reconcile progress, Warning restricts events to
	// problems. Defaults to Normal.
	// +kubebuilder:validation:Enum=Normal;Warning
	MinType string `json:"minType,omitempty"`

	// DedupeWindow suppresses repeat events with the same reason within this
	// duration (Go duration syntax, e.g. "5m"). Defaults to 5m.
	DedupeWindow string `json:"dedupeWindow,omitempty"`
}

type ConsolePluginSpec struct {
	// DisplayName is shown for the plugin in the console UI. Defaults to
	// "OVN Recon".
	DisplayName string `json:"displayName,omitempty"`

	// Enabled auto-registers the plugin in the Console operator configuration.
	// Defaults to true — the plugin appears in the console without further
	// action. Set false to deploy the plugin resources without registering.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=10,displayName="Show OVN Recon in the console"
	Enabled *bool `json:"enabled,omitempty"`

	// Image configuration for the plugin container.
	Image ImageSpec `json:"image,omitempty"`

	// Logging controls for the console plugin backend.
	Logging ConsolePluginLoggingSpec `json:"logging,omitempty"`

	// Integration controls what OVN Recon adds to console pages it does not
	// own, such as the Node and network details pages. Every switch is off
	// by default, so installing or upgrading the plugin changes nothing on
	// those pages until an administrator opts in. The switches are
	// cluster-wide: they apply to every console user.
	Integration ConsolePluginIntegrationSpec `json:"integration,omitempty"`
}

// ConsolePluginIntegrationSpec switches the plugin's contributions to other
// console pages. Each field is read by the plugin from status.effective.
type ConsolePluginIntegrationSpec struct {
	// ResourceTabs adds an "OVN Recon" tab to the Node,
	// ClusterUserDefinedNetwork, UserDefinedNetwork and
	// NetworkAttachmentDefinition details pages. Defaults to false.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=20,displayName="OVN Recon tab on resource pages"
	ResourceTabs *bool `json:"resourceTabs,omitempty"`

	// ResourceActions adds an "Open in OVN Recon" action to the actions menu
	// of Node, ClusterUserDefinedNetwork, UserDefinedNetwork and
	// NetworkAttachmentDefinition resources. Defaults to false.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=30,displayName="Open in OVN Recon action"
	ResourceActions *bool `json:"resourceActions,omitempty"`
}

type ConsolePluginLoggingSpec struct {
	// Level sets the plugin backend's log verbosity. Defaults to info.
	// +kubebuilder:validation:Enum=error;warn;info;debug
	Level string `json:"level,omitempty"`

	// AccessLog controls per-request access logging in the plugin backend.
	AccessLog AccessLogSpec `json:"accessLog,omitempty"`
}

type AccessLogSpec struct {
	// Enabled logs every HTTP request served by the plugin backend.
	// Defaults to false.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=40,displayName="Access log"
	Enabled bool `json:"enabled,omitempty"`
}

type CollectorSpec struct {
	// Enabled toggles logical topology features backed by the collector service.
	// Defaults to true; set false to disable the collector and the logical views.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=100,displayName="Collector and logical topology views"
	Enabled *bool `json:"enabled,omitempty"`

	// Image configuration for the OVN collector container image.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=190,displayName="Image",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.enabled:true"
	Image CollectorImageSpec `json:"image,omitempty"`

	// ProbeNamespaces defines namespaces where collector is allowed to probe OVN pods.
	// Defaults to openshift-ovn-kubernetes and openshift-frr-k8s.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=180,displayName="Probe namespaces",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.enabled:true"
	ProbeNamespaces []string `json:"probeNamespaces,omitempty"`

	// Logging controls for the collector service.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=200,displayName="Logging",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.enabled:true"
	Logging CollectorLoggingSpec `json:"logging,omitempty"`

	// Cache controls collector-side snapshot caching.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=110,displayName="Cache",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.enabled:true"
	Cache CollectorCacheSpec `json:"cache,omitempty"`
}

// CollectorCacheSpec configures disk-backed caching of zone snapshots.
// Cached snapshots are served while younger than the TTL and recollected on
// expiry; on live-probe failure a stale cache entry is served (flagged
// SNAPSHOT_STALE) in preference to fixture data.
type CollectorCacheSpec struct {
	// Enabled toggles the snapshot cache. Defaults to true.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=120,displayName="Snapshot cache"
	Enabled *bool `json:"enabled,omitempty"`

	// TTLSeconds is how long a cached zone snapshot stays fresh. Defaults to 120.
	// +kubebuilder:validation:Minimum=30
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=130,displayName="Seconds a snapshot stays fresh",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.cache.enabled:true"
	TTLSeconds int32 `json:"ttlSeconds,omitempty"`

	// Storage selects the volume backing the cache directory.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=140,displayName="Storage",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.cache.enabled:true"
	Storage CollectorCacheStorageSpec `json:"storage,omitempty"`
}

type CollectorCacheStorageSpec struct {
	// Mode selects the cache backing. auto (the default) uses a PVC — the
	// managed claim, or claimName — and falls back to EmptyDir with a
	// Warning event when the claim cannot be provisioned. EmptyDir forces
	// ephemeral storage and never creates or mounts a PVC, even with
	// managed true. PVC requires persistent storage and never falls back;
	// provisioning failures are surfaced instead.
	// +kubebuilder:validation:Enum=auto;EmptyDir;PVC
	Mode string `json:"mode,omitempty"`

	// ClaimName names an existing PersistentVolumeClaim to mount instead of
	// the managed claim. Ignored when mode is EmptyDir.
	ClaimName string `json:"claimName,omitempty"`

	// Managed has the operator create and own the claim (RWO, owner-referenced
	// to the OvnRecon for garbage collection), so PVC caching needs no
	// pre-provisioned claim. Defaults to true; an explicit false removes a
	// previously managed claim. When claimName is empty a default of
	// "<collector>-cache" is used. Users who need RWX or special claim
	// settings should pre-create their own claim and set managed false.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=150,displayName="Operator-managed volume claim"
	Managed *bool `json:"managed,omitempty"`

	// Size of the managed claim. Defaults to 1Gi: deliberately generous, the
	// cache needs only a few MiB, but some provisioners enforce minimum sizes.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=160,displayName="Claim size",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.cache.storage.managed:true"
	Size string `json:"size,omitempty"`

	// StorageClassName for the managed claim; empty uses the cluster default.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=170,displayName="Claim storage class",xDescriptors="urn:alm:descriptor:com.tectonic.ui:fieldDependency:collector.cache.storage.managed:true"
	StorageClassName string `json:"storageClassName,omitempty"`
}

// CollectorLoggingSpec controls the collector service's log output.
type CollectorLoggingSpec struct {
	// Level sets the collector log verbosity. Defaults to info. At debug the
	// collector logs each probe command and cache decision; trace adds
	// per-request detail.
	// +kubebuilder:validation:Enum=error;warn;info;debug;trace
	Level string `json:"level,omitempty"`

	// IncludeProbeOutput logs the raw output of every ovn-nbctl/ovn-sbctl
	// probe command the collector runs. Verbose — each snapshot logs the
	// full northbound table dumps — so enable only while diagnosing
	// collection problems. Defaults to false.
	// +operator-sdk:csv:customresourcedefinitions:type=spec,order=210,displayName="Log raw probe output"
	IncludeProbeOutput bool `json:"includeProbeOutput,omitempty"`
}

// OvnReconStatus defines the observed state of OvnRecon.
type OvnReconStatus struct {
	// Conditions represent the latest available observations of an object's state
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Effective is the configuration the operator resolved and is acting on:
	// spec values where set, otherwise the operator's defaults and the images
	// the operator release declares. It is what an explicit spec would have to
	// say to reproduce the current behaviour, and the place to look when the
	// spec is sparse.
	// +optional
	Effective *EffectiveConfig `json:"effective,omitempty"`

	// MCP reports how the collector's MCP endpoint is registered with a
	// gateway. Absent while spec.mcp.enabled is off.
	// +optional
	MCP *MCPStatus `json:"mcp,omitempty"`
}

// MCPStatus is the observed state of the MCP gateway registration.
type MCPStatus struct {
	// ObservedGeneration is the spec generation this was resolved from.
	ObservedGeneration int64 `json:"observedGeneration"`
	// Mode is the gateway the operator resolved spec.mcp.gateway.mode to:
	// kuadrant, praxis or none. auto never appears here.
	Mode string `json:"mode"`
	// Registered reports whether the registration objects exist. It does not
	// say the gateway has accepted them; read the objects named in
	// registrations for that.
	Registered bool `json:"registered"`
	// Reason is the machine-readable outcome, the same value as the MCPReady
	// condition's reason.
	Reason string `json:"reason"`
	// Message explains the outcome.
	// +optional
	Message string `json:"message,omitempty"`
	// Registrations names the objects the operator created to register the
	// endpoint.
	// +optional
	Registrations []MCPRegistrationObject `json:"registrations,omitempty"`
	// Gateway names the gateway the endpoint is registered with.
	// +optional
	Gateway *MCPGatewayRef `json:"gateway,omitempty"`
	// Endpoint is the URL clients outside the cluster use to reach the
	// gateway's MCP endpoint: from an OpenShift Route in front of the Gateway
	// when there is one, else from the Gateway's public listener. Absent when
	// the operator could not work it out; message says where it came from or
	// why there is none.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`
}

// MCPRegistrationObject names one object created to register the endpoint.
type MCPRegistrationObject struct {
	// APIVersion of the object.
	APIVersion string `json:"apiVersion"`
	// Kind of the object.
	Kind string `json:"kind"`
	// Namespace of the object.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// Name of the object.
	Name string `json:"name"`
}

// MCPGatewayRef names the gateway an endpoint is registered with.
type MCPGatewayRef struct {
	// Namespace of the Gateway.
	Namespace string `json:"namespace"`
	// Name of the Gateway.
	Name string `json:"name"`
	// SectionName is the Gateway listener the backend route attaches to.
	// +optional
	SectionName string `json:"sectionName,omitempty"`
}

// EffectiveConfig is the resolved configuration for one generation of the spec.
type EffectiveConfig struct {
	// ObservedGeneration is the spec generation these values were resolved from.
	ObservedGeneration int64 `json:"observedGeneration"`
	// TargetNamespace is where the workload runs.
	TargetNamespace string `json:"targetNamespace"`
	// Operator is the resolved operator policy. Log and event policy follow
	// the primary OvnRecon, so these can differ from this object's spec.
	Operator EffectiveOperator `json:"operator"`
	// ConsolePlugin is the resolved console plugin configuration.
	ConsolePlugin EffectiveConsolePlugin `json:"consolePlugin"`
	// Collector is the resolved collector configuration.
	Collector EffectiveCollector `json:"collector"`
	// MCP is the resolved MCP configuration. Optional in the schema so a
	// status written by an older operator still validates during an upgrade.
	// +optional
	MCP EffectiveMCP `json:"mcp"`
}

// EffectiveMCP is the resolved spec.mcp. What the operator did with it is in
// status.mcp.
type EffectiveMCP struct {
	// Enabled reports whether the MCP endpoint is switched on.
	Enabled bool `json:"enabled"`
	// GatewayMode is the requested gateway mode: auto, kuadrant, praxis or none.
	GatewayMode string `json:"gatewayMode"`
	// Prefix is the tool prefix used at the gateway.
	Prefix string `json:"prefix"`
	// AuthMode is who authenticates callers: gateway or direct. Optional in
	// the schema so a status written by an older operator still validates.
	// +optional
	AuthMode string `json:"authMode,omitempty"`
}

type EffectiveOperator struct {
	// LogLevel the operator controller runs at.
	LogLevel string `json:"logLevel"`
	// EventMinType is the least severe Kubernetes Event type emitted.
	EventMinType string `json:"eventMinType"`
	// EventDedupeWindow suppresses repeat events with the same reason.
	EventDedupeWindow string `json:"eventDedupeWindow"`
}

type EffectiveConsolePlugin struct {
	// Enabled reports whether the plugin is registered with the console.
	Enabled bool `json:"enabled"`
	// DisplayName shown in the console.
	DisplayName string `json:"displayName"`
	// Image is the full plugin image reference the Deployment runs.
	Image string `json:"image"`
	// PullPolicy of the plugin container.
	PullPolicy string `json:"pullPolicy"`
	// LogLevel of the plugin backend.
	LogLevel string `json:"logLevel"`
	// AccessLog reports whether per-request access logging is on.
	AccessLog bool `json:"accessLog"`
	// Integration reports which contributions to other console pages are on.
	// The plugin reads these values, not the spec; an operator that predates
	// them leaves the field absent, which the plugin treats as all off.
	// Optional in the schema so a status written by an older operator still
	// validates while an upgrade rolls out.
	// +optional
	Integration EffectiveConsolePluginIntegration `json:"integration"`
}

type EffectiveConsolePluginIntegration struct {
	// ResourceTabs reports whether the "OVN Recon" tab is added to resource
	// details pages.
	ResourceTabs bool `json:"resourceTabs"`
	// ResourceActions reports whether the "Open in OVN Recon" action is added
	// to resource action menus.
	ResourceActions bool `json:"resourceActions"`
}

type EffectiveCollector struct {
	// Enabled reports whether the collector and logical topology views run.
	Enabled bool `json:"enabled"`
	// Image is the full collector image reference the Deployment runs.
	Image string `json:"image"`
	// PullPolicy of the collector container.
	PullPolicy string `json:"pullPolicy"`
	// ProbeNamespaces the collector may exec into.
	ProbeNamespaces []string `json:"probeNamespaces"`
	// LogLevel of the collector.
	LogLevel string `json:"logLevel"`
	// IncludeProbeOutput reports whether raw probe output is logged.
	IncludeProbeOutput bool `json:"includeProbeOutput"`
	// Cache is the resolved snapshot cache configuration.
	Cache EffectiveCollectorCache `json:"cache"`
}

type EffectiveCollectorCache struct {
	// Enabled reports whether snapshot caching is on.
	Enabled bool `json:"enabled"`
	// TTLSeconds is the freshness window after the floor was applied.
	TTLSeconds int32 `json:"ttlSeconds"`
	// Mode is the requested backing: auto, EmptyDir or PVC.
	Mode string `json:"mode"`
	// Backing is what the collector Deployment actually mounts, PVC or
	// EmptyDir, after any auto-mode fallback. Empty while the collector is
	// disabled.
	// +optional
	Backing string `json:"backing,omitempty"`
	// FallbackReason explains an auto-mode fallback to EmptyDir.
	// +optional
	FallbackReason string `json:"fallbackReason,omitempty"`
	// ClaimName is the PersistentVolumeClaim used or created for the cache.
	// +optional
	ClaimName string `json:"claimName,omitempty"`
	// Managed reports whether the operator creates and owns the claim.
	Managed bool `json:"managed"`
	// Size of the managed claim.
	// +optional
	Size string `json:"size,omitempty"`
	// StorageClassName of the managed claim; empty means the cluster default.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`
}

// +kubebuilder:resource:scope=Cluster
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:storageversion

// OvnRecon is the Schema for the ovnrecons API.
type OvnRecon struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OvnReconSpec   `json:"spec,omitempty"`
	Status OvnReconStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OvnReconList contains a list of OvnRecon.
type OvnReconList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OvnRecon `json:"items"`
}

func init() {
	SchemeBuilder.Register(&OvnRecon{}, &OvnReconList{})
}
