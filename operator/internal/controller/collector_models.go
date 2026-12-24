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

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

// The derived-model sidecar (ovn-recon-khy.10.1): a second container in the
// collector pod that runs the plugin's own pure models under Node. The
// collector's MCP tools that need a derived model call it over a Unix socket
// on a volume the two containers share; it has no port and reads nothing from
// the cluster. Nothing but the MCP server uses it, so it exists only while
// spec.mcp.enabled is on.
const (
	// collectorModelsContainer is the sidecar's container name.
	collectorModelsContainer = "models"
	// collectorModelsRepositorySuffix turns a collector repository into the
	// sidecar's: the two are built from one commit and published side by side.
	collectorModelsRepositorySuffix = "-models"
	// collectorModelsRelatedImageEnv is the OLM declaration of the sidecar
	// image, read as RELATED_IMAGE_COLLECTOR is.
	collectorModelsRelatedImageEnv = "RELATED_IMAGE_COLLECTOR_MODELS"
	// collectorModelsVolume holds the socket and nothing else.
	collectorModelsVolume = "models-socket"
	// collectorModelsSocketDir is where both containers mount that volume.
	collectorModelsSocketDir = "/run/ovn-recon-models"
	// collectorModelsSocket is the socket's path in both containers.
	collectorModelsSocket = collectorModelsSocketDir + "/models.sock"
	// collectorModelsSocketEnv tells the collector where to call the sidecar;
	// unset, the collector has no sidecar and its model tools say so.
	collectorModelsSocketEnv = "COLLECTOR_MODELS_SOCKET"
	// modelsSocketEnv tells the sidecar where to listen.
	modelsSocketEnv = "MODELS_SOCKET"
)

// What get_network_config reads, with the collector's ServiceAccount: nine
// objects, each by name, and nothing else. The names are the collector's
// (collector/internal/netconfig); collector_models_test.go keeps them equal.
const (
	// networkConfigNamespace is where the Cluster Network Operator keeps the
	// ConfigMaps below.
	networkConfigNamespace = "openshift-network-operator"
)

// networkConfigConfigMaps are the Cluster Network Operator's ConfigMaps the
// tool reads. They are optional: a cluster without one answers 404.
var networkConfigConfigMaps = []string{
	"applied-cluster",
	"gateway-mode-config",
	"mtu",
	"ovn-kubernetes-config-overrides",
}

// networkConfigClusterRules are the cluster-scoped objects the tool reads.
func networkConfigClusterRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups:     []string{"operator.openshift.io"},
			Resources:     []string{"networks"},
			ResourceNames: []string{"cluster"},
			Verbs:         []string{"get"},
		},
		{
			APIGroups:     []string{"config.openshift.io"},
			Resources:     []string{"networks", "featuregates", "infrastructures"},
			ResourceNames: []string{"cluster"},
			Verbs:         []string{"get"},
		},
		{
			APIGroups:     []string{"config.openshift.io"},
			Resources:     []string{"clusteroperators"},
			ResourceNames: []string{"network"},
			Verbs:         []string{"get"},
		},
	}
}

// networkConfigConfigMapRules is the ConfigMap read. It is granted by a
// RoleBinding in networkConfigNamespace, never cluster-wide.
func networkConfigConfigMapRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{{
		APIGroups:     []string{""},
		Resources:     []string{"configmaps"},
		ResourceNames: append([]string(nil), networkConfigConfigMaps...),
		Verbs:         []string{"get"},
	}}
}

// collectorNetworkConfigRoleName names the ClusterRole (and its
// ClusterRoleBinding) for the cluster-scoped objects.
func collectorNetworkConfigRoleName(ovnRecon *reconv1beta1.OvnRecon) string {
	return collectorName(ovnRecon) + "-network-config"
}

// collectorNetworkConfigMapsRoleName names the ClusterRole for the ConfigMaps
// and the RoleBinding that grants it in networkConfigNamespace. It is a
// ClusterRole only so the operator needs no Role permissions; it is never
// bound cluster-wide.
func collectorNetworkConfigMapsRoleName(ovnRecon *reconv1beta1.OvnRecon) string {
	return collectorName(ovnRecon) + "-network-config-configmaps"
}

// collectorModelsEnabledFor reports whether the collector pod carries the
// sidecar: only the MCP server calls it.
func collectorModelsEnabledFor(ovnRecon *reconv1beta1.OvnRecon) bool {
	return mcpEnabledFor(ovnRecon)
}

// collectorModelsImageFor resolves the sidecar image, following the
// collector's: with nothing pinned on the CR it is the image the operator
// release declares (RELATED_IMAGE_COLLECTOR_MODELS, which mirrored installs
// rewrite); otherwise the collector's repository with "-models" appended, at
// the collector's tag. The two must be the same build, since they share a
// wire contract, so there is no separate setting for it.
func collectorModelsImageFor(ovnRecon *reconv1beta1.OvnRecon) string {
	spec := ovnRecon.Spec
	if repositoryIsUnset(spec.Collector.Image.Repository, defaultCollectorRepository) &&
		spec.Collector.Image.Tag == "" && spec.ConsolePlugin.Image.Tag == "" {
		if related := relatedImageFor(collectorModelsRelatedImageEnv); related != "" {
			return related
		}
	}
	return composeImage(collectorImageRepositoryFor(ovnRecon)+collectorModelsRepositorySuffix, collectorImageTagFor(ovnRecon))
}

// collectorModelsVolumeFor is the socket's volume: node memory, since it
// holds one socket and must not outlive the pod.
func collectorModelsVolumeFor() corev1.Volume {
	return corev1.Volume{
		Name: collectorModelsVolume,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: ptr.To(resource.MustParse("1Mi")),
			},
		},
	}
}

func collectorModelsVolumeMount() corev1.VolumeMount {
	return corev1.VolumeMount{Name: collectorModelsVolume, MountPath: collectorModelsSocketDir}
}

// collectorModelsContainerFor is the sidecar. It has no port, no credentials
// of its own to use and a read-only root filesystem; the socket volume is the
// only place it writes.
//
// It carries no probes on purpose. A readiness probe would take the whole pod
// out of the Service when the sidecar is unwell, and with it every REST route
// and the twelve tools that do not need it; the collector reports an
// unreachable sidecar in the answer of the tool that asked. The process exits
// on a fault, which restarts the container.
func collectorModelsContainerFor(ovnRecon *reconv1beta1.OvnRecon) corev1.Container {
	return corev1.Container{
		Name:            collectorModelsContainer,
		Image:           collectorModelsImageFor(ovnRecon),
		ImagePullPolicy: collectorImagePullPolicyFor(ovnRecon),
		Env: []corev1.EnvVar{
			{Name: modelsSocketEnv, Value: collectorModelsSocket},
		},
		VolumeMounts: []corev1.VolumeMount{collectorModelsVolumeMount()},
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: ptr.To(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
			ReadOnlyRootFilesystem: ptr.To(true),
			RunAsNonRoot:           ptr.To(true),
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10m"),
				corev1.ResourceMemory: resource.MustParse("48Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("200m"),
				corev1.ResourceMemory: resource.MustParse("192Mi"),
			},
		},
	}
}

// reconcileCollectorNetworkConfigAccess grants the collector's ServiceAccount
// the nine reads get_network_config makes while the MCP server is on, and
// takes them away when it is off.
func (r *OvnReconReconciler) reconcileCollectorNetworkConfigAccess(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) error {
	if !collectorModelsEnabledFor(ovnRecon) {
		return r.deleteCollectorNetworkConfigAccess(ctx, ovnRecon)
	}

	subjects := []rbacv1.Subject{{
		Kind:      rbacv1.ServiceAccountKind,
		Name:      collectorServiceAccountName(ovnRecon),
		Namespace: targetNamespace(ovnRecon),
	}}
	labels := labelsForOvnRecon(ovnRecon.Name)

	roles := map[string][]rbacv1.PolicyRule{
		collectorNetworkConfigRoleName(ovnRecon):     networkConfigClusterRules(),
		collectorNetworkConfigMapsRoleName(ovnRecon): networkConfigConfigMapRules(),
	}
	for name, rules := range roles {
		clusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, clusterRole, func() error {
			ensureManagedLabels(clusterRole, labels)
			if err := setManagedOwner(ovnRecon, clusterRole, r.Scheme); err != nil {
				return err
			}
			clusterRole.Rules = rules
			return nil
		}); err != nil {
			return err
		}
	}

	clusterBinding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: collectorNetworkConfigRoleName(ovnRecon)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, clusterBinding, func() error {
		ensureManagedLabels(clusterBinding, labels)
		if err := setManagedOwner(ovnRecon, clusterBinding, r.Scheme); err != nil {
			return err
		}
		clusterBinding.Subjects = subjects
		clusterBinding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     collectorNetworkConfigRoleName(ovnRecon),
		}
		return nil
	}); err != nil {
		return err
	}

	// A cluster without the Cluster Network Operator has no such namespace and
	// no ConfigMaps to read; the tool then names them as not read.
	if err := r.Get(ctx, client.ObjectKey{Name: networkConfigNamespace}, &corev1.Namespace{}); err != nil {
		if errors.IsNotFound(err) {
			log.FromContext(ctx).Info("Cluster Network Operator namespace does not exist; skipping RoleBinding", "namespace", networkConfigNamespace)
			return nil
		}
		return err
	}
	roleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      collectorNetworkConfigMapsRoleName(ovnRecon),
			Namespace: networkConfigNamespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, roleBinding, func() error {
		ensureManagedLabels(roleBinding, labels)
		if err := setManagedOwner(ovnRecon, roleBinding, r.Scheme); err != nil {
			return err
		}
		roleBinding.Subjects = subjects
		roleBinding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     collectorNetworkConfigMapsRoleName(ovnRecon),
		}
		return nil
	})
	return err
}

// deleteCollectorNetworkConfigAccess removes what
// reconcileCollectorNetworkConfigAccess created; absent objects are fine.
func (r *OvnReconReconciler) deleteCollectorNetworkConfigAccess(ctx context.Context, ovnRecon *reconv1beta1.OvnRecon) error {
	objects := []client.Object{
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{
			Name:      collectorNetworkConfigMapsRoleName(ovnRecon),
			Namespace: networkConfigNamespace,
		}},
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: collectorNetworkConfigRoleName(ovnRecon)}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: collectorNetworkConfigRoleName(ovnRecon)}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: collectorNetworkConfigMapsRoleName(ovnRecon)}},
	}
	for _, object := range objects {
		if err := r.Delete(ctx, object); err != nil && !errors.IsNotFound(err) {
			return err
		}
	}
	return nil
}
