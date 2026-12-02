package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	reconv1beta1 "github.com/dlbewley/ovn-recon-operator/api/v1beta1"
)

func TestDeleteCollectorDeploymentKeepsService(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add apps/v1 scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core/v1 scheme: %v", err)
	}

	ovnRecon := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"},
		Spec: reconv1beta1.OvnReconSpec{
			TargetNamespace: "ovn-recon",
		},
	}

	collectorDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ovn-recon-collector",
			Namespace: "ovn-recon",
		},
	}
	collectorService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ovn-recon-collector",
			Namespace: "ovn-recon",
		},
	}

	reconciler := &OvnReconReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(collectorDeployment, collectorService).
			Build(),
		Scheme: scheme,
	}

	if err := reconciler.deleteCollectorDeployment(context.Background(), ovnRecon); err != nil {
		t.Fatalf("deleteCollectorDeployment failed: %v", err)
	}

	deployment := &appsv1.Deployment{}
	err := reconciler.Get(context.Background(), types.NamespacedName{Name: "ovn-recon-collector", Namespace: "ovn-recon"}, deployment)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected collector deployment to be deleted, got err=%v", err)
	}

	service := &corev1.Service{}
	err = reconciler.Get(context.Background(), types.NamespacedName{Name: "ovn-recon-collector", Namespace: "ovn-recon"}, service)
	if err != nil {
		t.Fatalf("expected collector service to remain, got err=%v", err)
	}
}

func TestDeleteCollectorResourcesRemovesService(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add apps/v1 scheme: %v", err)
	}
	if err := networkingv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add networking scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core/v1 scheme: %v", err)
	}

	ovnRecon := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"},
		Spec: reconv1beta1.OvnReconSpec{
			TargetNamespace: "ovn-recon",
		},
	}

	collectorDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ovn-recon-collector",
			Namespace: "ovn-recon",
		},
	}
	collectorService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ovn-recon-collector",
			Namespace: "ovn-recon",
		},
	}

	reconciler := &OvnReconReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(collectorDeployment, collectorService, DesiredCollectorNetworkPolicy(ovnRecon, nil)).
			Build(),
		Scheme: scheme,
	}

	if err := reconciler.deleteCollectorResources(context.Background(), ovnRecon); err != nil {
		t.Fatalf("deleteCollectorResources failed: %v", err)
	}

	policy := &networkingv1.NetworkPolicy{}
	if err := reconciler.Get(context.Background(), types.NamespacedName{Name: "ovn-recon-collector", Namespace: "ovn-recon"}, policy); !apierrors.IsNotFound(err) {
		t.Fatalf("expected collector NetworkPolicy to be deleted, got err=%v", err)
	}

	deployment := &appsv1.Deployment{}
	err := reconciler.Get(context.Background(), types.NamespacedName{Name: "ovn-recon-collector", Namespace: "ovn-recon"}, deployment)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected collector deployment to be deleted, got err=%v", err)
	}

	service := &corev1.Service{}
	err = reconciler.Get(context.Background(), types.NamespacedName{Name: "ovn-recon-collector", Namespace: "ovn-recon"}, service)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected collector service to be deleted during full cleanup, got err=%v", err)
	}
}

func TestReconcileCollectorAccessControlsSkipsMissingProbeNamespace(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core/v1 scheme: %v", err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add rbac/v1 scheme: %v", err)
	}
	// setManagedOwner resolves the owner's GVK from the scheme, so the CR type
	// must be registered here just as it is in cmd/main.go.
	if err := reconv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add recon/v1beta1 scheme: %v", err)
	}

	targetNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"}}
	ovnNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openshift-ovn-kubernetes"}}
	ovnRecon := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"},
		Spec: reconv1beta1.OvnReconSpec{
			TargetNamespace: "ovn-recon",
			Collector: reconv1beta1.CollectorSpec{
				ProbeNamespaces: []string{"openshift-ovn-kubernetes", "openshift-frr-k8s"},
			},
		},
	}

	reconciler := &OvnReconReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(targetNamespace, ovnNamespace).
			Build(),
		Scheme: scheme,
	}

	if err := reconciler.reconcileCollectorAccessControls(context.Background(), ovnRecon); err != nil {
		t.Fatalf("reconcileCollectorAccessControls failed: %v", err)
	}

	ovnRoleBinding := &rbacv1.RoleBinding{}
	if err := reconciler.Get(
		context.Background(),
		types.NamespacedName{Name: collectorRoleBindingName(ovnRecon), Namespace: "openshift-ovn-kubernetes"},
		ovnRoleBinding,
	); err != nil {
		t.Fatalf("expected OVN namespace rolebinding to be created: %v", err)
	}

	frrRoleBinding := &rbacv1.RoleBinding{}
	err := reconciler.Get(
		context.Background(),
		types.NamespacedName{Name: collectorRoleBindingName(ovnRecon), Namespace: "openshift-frr-k8s"},
		frrRoleBinding,
	)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected no rolebinding in missing FRR namespace, got err=%v", err)
	}
}

func TestReconcileCollectorAccessControlsCreatesRoleBindingWhenProbeNamespaceAppears(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core/v1 scheme: %v", err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add rbac/v1 scheme: %v", err)
	}
	// setManagedOwner resolves the owner's GVK from the scheme, so the CR type
	// must be registered here just as it is in cmd/main.go.
	if err := reconv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add recon/v1beta1 scheme: %v", err)
	}

	targetNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"}}
	ovnNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openshift-ovn-kubernetes"}}
	ovnRecon := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "ovn-recon"},
		Spec: reconv1beta1.OvnReconSpec{
			TargetNamespace: "ovn-recon",
			Collector: reconv1beta1.CollectorSpec{
				ProbeNamespaces: []string{"openshift-ovn-kubernetes", "openshift-frr-k8s"},
			},
		},
	}

	reconciler := &OvnReconReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(targetNamespace, ovnNamespace).
			Build(),
		Scheme: scheme,
	}

	if err := reconciler.reconcileCollectorAccessControls(context.Background(), ovnRecon); err != nil {
		t.Fatalf("initial reconcileCollectorAccessControls failed: %v", err)
	}
	frrRoleBinding := &rbacv1.RoleBinding{}
	err := reconciler.Get(
		context.Background(),
		types.NamespacedName{Name: collectorRoleBindingName(ovnRecon), Namespace: "openshift-frr-k8s"},
		frrRoleBinding,
	)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected no rolebinding before FRR namespace exists, got err=%v", err)
	}

	if err := reconciler.Create(
		context.Background(),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openshift-frr-k8s"}},
	); err != nil {
		t.Fatalf("failed to create FRR namespace: %v", err)
	}

	if err := reconciler.reconcileCollectorAccessControls(context.Background(), ovnRecon); err != nil {
		t.Fatalf("second reconcileCollectorAccessControls failed: %v", err)
	}
	if err := reconciler.Get(
		context.Background(),
		types.NamespacedName{Name: collectorRoleBindingName(ovnRecon), Namespace: "openshift-frr-k8s"},
		frrRoleBinding,
	); err != nil {
		t.Fatalf("expected FRR namespace rolebinding after namespace appears: %v", err)
	}
}

func TestProbeNamespaceEventEnqueuesMatchingOvnRecon(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core/v1 scheme: %v", err)
	}
	if err := reconv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add recon/v1beta1 scheme: %v", err)
	}

	enabled := true
	disabled := false
	matching := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "matching"},
		Spec: reconv1beta1.OvnReconSpec{
			Collector: reconv1beta1.CollectorSpec{
				Enabled:         &enabled,
				ProbeNamespaces: []string{"openshift-ovn-kubernetes", "openshift-frr-k8s"},
			},
		},
	}
	defaultProbeNamespaces := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "default-probe-namespaces"},
		Spec: reconv1beta1.OvnReconSpec{
			Collector: reconv1beta1.CollectorSpec{
				Enabled: &enabled,
			},
		},
	}
	disabledMatch := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "disabled-match"},
		Spec: reconv1beta1.OvnReconSpec{
			Collector: reconv1beta1.CollectorSpec{
				Enabled:         &disabled,
				ProbeNamespaces: []string{"openshift-frr-k8s"},
			},
		},
	}
	otherNamespace := &reconv1beta1.OvnRecon{
		ObjectMeta: metav1.ObjectMeta{Name: "other-namespace"},
		Spec: reconv1beta1.OvnReconSpec{
			Collector: reconv1beta1.CollectorSpec{
				Enabled:         &enabled,
				ProbeNamespaces: []string{"custom-probe"},
			},
		},
	}

	reconciler := &OvnReconReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(matching, defaultProbeNamespaces, disabledMatch, otherNamespace).
			Build(),
		Scheme: scheme,
	}

	requests := reconciler.reconcileRequestsForProbeNamespace(
		context.Background(),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "openshift-frr-k8s"}},
	)

	if len(requests) != 2 {
		t.Fatalf("expected two matching reconcile requests, got %#v", requests)
	}
	got := map[string]bool{}
	for _, request := range requests {
		got[request.Name] = true
	}
	if !got["matching"] || !got["default-probe-namespaces"] {
		t.Fatalf("unexpected reconcile requests: %#v", requests)
	}
	if got["disabled-match"] || got["other-namespace"] {
		t.Fatalf("unexpected disabled or nonmatching reconcile request: %#v", requests)
	}
}
