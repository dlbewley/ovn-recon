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
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Label key/value stamped on every resource this operator creates. These are
// the source of truth for both labelsForOvnRecon and the informer filter in
// ManagerCacheOptions: if the two ever drift, managed objects become invisible
// to the cache and the operator fights itself.
const (
	ManagedByLabelKey   = "app.kubernetes.io/name"
	ManagedByLabelValue = "ovn-recon"
)

// The other label keys and component values that Deployment selectors, Service
// selectors and the NetworkPolicy match pods on.
const (
	instanceLabelKey   = "app.kubernetes.io/instance"
	componentLabelKey  = "app.kubernetes.io/component"
	componentPlugin    = "plugin"
	componentCollector = "collector"
)

// deploymentReadinessBackstop bounds how long a missed Deployment event can
// leave an OvnRecon reporting a stale Available condition. The watch is the
// real readiness signal; this only covers the case where it does not arrive.
const deploymentReadinessBackstop = 2 * time.Minute

// ManagedResourceSelector matches only resources created by this operator.
func ManagedResourceSelector() labels.Selector {
	return labels.SelectorFromSet(labels.Set{ManagedByLabelKey: ManagedByLabelValue})
}

// ensureManagedLabels applies the desired labels to a managed object and then
// re-asserts the cache filter label, which must survive every write.
//
// A label-filtered informer treats an object that lost the filter label as
// deleted: the next CreateOrUpdate sees NotFound, issues a Create, and fails
// with AlreadyExists on every reconcile from then on. Callers merge rather than
// replace so that labels added by other controllers or by an admin are kept.
//
// Objects the operator writes but does not cache — the ConsolePlugin, and the
// Console it patches but does not own — do not need this.
func ensureManagedLabels(obj client.Object, desired map[string]string) {
	merged := mergeStringMap(obj.GetLabels(), desired)
	merged[ManagedByLabelKey] = ManagedByLabelValue
	obj.SetLabels(merged)
}

// ManagerCacheOptions returns the manager's informer policy.
//
// Without an explicit Cache, controller-runtime lazily spawns a *cluster-wide*
// informer (LIST+WATCH over every object of that type, in every namespace) the
// first time the cached client touches a type. OvnRecon is cluster-scoped with
// a per-CR target namespace, so DefaultNamespaces scoping is not viable; the
// label the operator already stamps on everything it creates is.
//
// Cached here, label-filtered:
//
//   - appsv1.Deployment - read on every reconcile by checkDeploymentReady and
//     by the plugin/collector CreateOrUpdate paths.
//   - corev1.Service    - read on every reconcile by the plugin/collector
//     CreateOrUpdate paths.
//
// Everything else is either served by an existing informer or read live; see
// ManagerClientOptions.
func ManagerCacheOptions() cache.Options {
	selector := ManagedResourceSelector()
	return cache.Options{
		ByObject: map[client.Object]cache.ByObject{
			&appsv1.Deployment{}: {Label: selector},
			&corev1.Service{}:    {Label: selector},
		},
		// ReaderFailOnMissingInformer is deliberately left off. It would turn
		// an unconfigured cached read into a loud error instead of a silent
		// cluster-wide informer, but it also makes every future cached type an
		// outage rather than a regression. Revisit under the T7 validation
		// bead once the informer footprint is measured.
	}
}

// ManagerClientOptions returns the cached client's read policy.
//
// Uncached (always a live API read):
//
//   - corev1.Namespace      - existence checks only (ensureTargetNamespaceExists,
//     the collector probe-namespace loop). The Namespace informer that backs the
//     probe-namespace watch is metadata-only, so it cannot serve typed reads.
//   - corev1.ServiceAccount,
//     rbacv1.ClusterRole,
//     rbacv1.RoleBinding,
//     rbacv1.ClusterRoleBinding - collector access controls, written rarely and read
//     only inside CreateOrUpdate. Not worth a cluster-wide informer.
//   - corev1.PersistentVolumeClaim - one cache claim read per collector
//     reconcile. A cached read would lazily spawn a cluster-wide PVC
//     informer for a single object.
//   - storagev1.StorageClass - auto-mode viability check for the managed
//     cache claim; same cluster-wide-informer argument, and the objects are
//     not this operator's to label-scope.
//   - networkingv1.NetworkPolicy - the collector's one policy, read only
//     inside CreateOrUpdate.
//
// Unstructured is pinned to false (also the controller-runtime default) so the
// ConsolePlugin (console.openshift.io/v1) and Console (operator.openshift.io/v1)
// reads keep bypassing the cache. This is what makes the unstructured access in
// ovnrecon_controller.go safe today, and pinning it explicitly stops a future
// flip of that flag from silently creating two more cluster-wide informers.
//
// Not listed, and cached on purpose:
//
//   - reconv1beta1.OvnRecon - the For() informer already exists. It is left
//     unfiltered so primaryInstance() sees every CR in the cluster, including
//     CRs created before the operator started stamping labels.
func ManagerClientOptions() client.Options {
	return client.Options{
		Cache: &client.CacheOptions{
			Unstructured: false,
			DisableFor: []client.Object{
				&corev1.Namespace{},
				&corev1.ServiceAccount{},
				&rbacv1.ClusterRole{},
				&rbacv1.RoleBinding{},
				&rbacv1.ClusterRoleBinding{},
				&corev1.PersistentVolumeClaim{},
				&storagev1.StorageClass{},
				&networkingv1.NetworkPolicy{},
			},
		},
	}
}
