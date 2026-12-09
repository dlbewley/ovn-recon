package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

// KubernetesExecRunnerFactory creates node-scoped runners that execute probe commands in-cluster.
type KubernetesExecRunnerFactory struct {
	clientset        kubernetes.Interface
	restConfig       *rest.Config
	targetNamespaces []string
	logger           *slog.Logger
}

// NewKubernetesExecRunnerFactory builds a runner factory for in-cluster pod exec.
func NewKubernetesExecRunnerFactory(
	clientset kubernetes.Interface,
	restConfig *rest.Config,
	targetNamespaces []string,
	logger *slog.Logger,
) *KubernetesExecRunnerFactory {
	if logger == nil {
		logger = slog.Default()
	}
	return &KubernetesExecRunnerFactory{
		clientset:        clientset,
		restConfig:       restConfig,
		targetNamespaces: targetNamespaces,
		logger:           logger,
	}
}

// RunnerForNode returns a runner that prefers pods scheduled on the target node.
func (f *KubernetesExecRunnerFactory) RunnerForNode(nodeName string) (Runner, error) {
	if f.clientset == nil || f.restConfig == nil {
		return nil, fmt.Errorf("kubernetes client is not configured")
	}
	if strings.TrimSpace(nodeName) == "" {
		return nil, fmt.Errorf("node name is required")
	}
	return &KubernetesExecRunner{
		clientset:        f.clientset,
		restConfig:       f.restConfig,
		targetNamespaces: slices.Clone(f.targetNamespaces),
		nodeName:         nodeName,
		logger:           f.logger.With("node", nodeName),
	}, nil
}

// NodeLocalRunnerForNode returns a runner that executes only in pods
// scheduled on the target node, never falling back to another node's pod.
// A zone snapshot can be read from any pod that reaches the zone's
// databases, but a command that reads the host itself (ovs-appctl against
// ovs-vswitchd, ovn-recon-1tw.7) would answer about the wrong machine from
// another node's pod, so it fails instead.
func (f *KubernetesExecRunnerFactory) NodeLocalRunnerForNode(nodeName string) (Runner, error) {
	runner, err := f.RunnerForNode(nodeName)
	if err != nil {
		return nil, err
	}
	kubeRunner := runner.(*KubernetesExecRunner)
	kubeRunner.nodeLocal = true
	return kubeRunner, nil
}

// frrContainerName is the container of a node's frr-k8s pod that runs the
// FRR daemons and vtysh.
const frrContainerName = "frr"

// ErrNoExecTarget says the node has no running container a node-local
// runner may use, and that every namespace was read to find that out: a
// node without an frr-k8s pod, for one. A namespace that could not be
// listed is an ordinary error instead, because the pod may be there.
var ErrNoExecTarget = errors.New("no exec target on the node")

// FRRRunnerForNode returns a runner that executes only in the frr
// container of the node's own frr-k8s pod, where vtysh reaches the node's
// FRR daemons (ovn-recon-az0.4). A node without one fails with
// ErrNoExecTarget.
func (f *KubernetesExecRunnerFactory) FRRRunnerForNode(nodeName string) (Runner, error) {
	runner, err := f.NodeLocalRunnerForNode(nodeName)
	if err != nil {
		return nil, err
	}
	runner.(*KubernetesExecRunner).containerNames = []string{frrContainerName}
	return runner, nil
}

// HostNetworkRunnerForNode returns a runner that executes only in
// host-networked pods on the node, so a command that reads the kernel (ip
// route) answers about the node and never about a pod's own network
// namespace (ovn-recon-az0.4). The frr container goes first, then the
// node's other host-networked containers (ovnkube-node's, in practice).
func (f *KubernetesExecRunnerFactory) HostNetworkRunnerForNode(nodeName string) (Runner, error) {
	runner, err := f.NodeLocalRunnerForNode(nodeName)
	if err != nil {
		return nil, err
	}
	runner.(*KubernetesExecRunner).hostNetworkOnly = true
	return runner, nil
}

// ListNodes discovers probeable nodes: the nodes hosting running pods in the
// first target namespace that has any. Namespace order encodes preference,
// matching exec target resolution, so the OVN namespace is the authority for
// which nodes have a zone to probe.
func (f *KubernetesExecRunnerFactory) ListNodes(ctx context.Context) ([]string, error) {
	if f.clientset == nil {
		return nil, fmt.Errorf("kubernetes client is not configured")
	}

	for _, namespace := range f.targetNamespaces {
		namespace = strings.TrimSpace(namespace)
		if namespace == "" {
			continue
		}

		podList, err := f.clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			FieldSelector: "status.phase=Running",
		})
		if err != nil {
			f.logger.Warn("failed to list pods for node discovery; trying next namespace", "namespace", namespace, "error", err)
			continue
		}

		seen := map[string]bool{}
		nodes := []string{}
		for _, pod := range podList.Items {
			node := pod.Spec.NodeName
			if node == "" || seen[node] {
				continue
			}
			seen[node] = true
			nodes = append(nodes, node)
		}
		if len(nodes) > 0 {
			slices.Sort(nodes)
			return nodes, nil
		}
	}

	return nil, fmt.Errorf("no running pods found in namespaces %q", strings.Join(f.targetNamespaces, ","))
}

// KubernetesExecRunner executes OVN commands inside a selected pod/container.
type KubernetesExecRunner struct {
	clientset        kubernetes.Interface
	restConfig       *rest.Config
	targetNamespaces []string
	nodeName         string
	logger           *slog.Logger
	execPod          podExecFunc

	// nodeLocal drops the other nodes' pods from the exec targets
	// (NodeLocalRunnerForNode).
	nodeLocal bool
	// containerNames, when set, keeps only containers so named
	// (FRRRunnerForNode).
	containerNames []string
	// hostNetworkOnly keeps only pods that share the node's network
	// namespace (HostNetworkRunnerForNode).
	hostNetworkOnly bool

	// cachedTargets memoizes exec target resolution for this runner's
	// lifetime (one snapshot collection): the NB transact, the SB chassis
	// query and any fallback list share one pod listing instead of listing
	// per command.
	cachedTargets []execTarget
}

// Run executes a command in a target pod and returns stdout.
func (r *KubernetesExecRunner) Run(ctx context.Context, command []string) (string, error) {
	if len(command) == 0 {
		return "", fmt.Errorf("empty command")
	}

	if r.cachedTargets == nil {
		targets, err := r.resolveExecTargets(ctx)
		if err != nil {
			return "", err
		}
		r.cachedTargets = targets
	}
	targets := orderTargetsForCommand(r.cachedTargets, command)

	var lastErr error
	for _, target := range targets {
		execPod := r.execInPod
		if r.execPod != nil {
			execPod = r.execPod
		}
		stdout, stderr, execErr := execPod(ctx, target.namespace, target.podName, target.containerName, command)
		if execErr == nil {
			r.logger.Debug(
				"probe command executed successfully",
				"namespace", target.namespace,
				"pod", target.podName,
				"container", target.containerName,
				"command", strings.Join(command, " "),
				"stdoutBytes", len(stdout),
			)
			return stdout, nil
		}

		lastErr = fmt.Errorf("%w; stderr=%s", execErr, strings.TrimSpace(stderr))
		r.logger.Debug(
			"probe command execution attempt failed",
			"namespace", target.namespace,
			"pod", target.podName,
			"container", target.containerName,
			"command", strings.Join(command, " "),
			"error", execErr,
			"stderr", strings.TrimSpace(stderr),
		)
	}

	if lastErr == nil {
		return "", fmt.Errorf("no exec targets were resolved")
	}
	return "", fmt.Errorf("probe exec failed on all targets: %w", lastErr)
}

type execTarget struct {
	namespace     string
	podName       string
	containerName string
}

// orderTargetsForCommand fronts the container the command's database lives
// in (ovn-nbctl or the NB socket -> nbdb, ovn-sbctl or the SB socket ->
// sbdb), so the exec loop stops burning failed attempts on the ovnkube-node
// pod's other containers. ovs-appctl goes to ovn-controller, which mounts
// the host's /var/run/openvswitch and so reaches ovs-vswitchd
// (ovn-recon-1tw.7). The kernel route read (sh -c 'ip ...') goes to the frr
// container first and to ovn-controller next (ovn-recon-az0.4).
func orderTargetsForCommand(targets []execTarget, command []string) []execTarget {
	if len(command) == 0 {
		return targets
	}
	var preferred string
	switch command[0] {
	case "sh":
		return frontContainers(targets, frrContainerName, "ovn-controller")
	case "ovn-nbctl":
		preferred = "nbdb"
	case "ovn-sbctl":
		preferred = "sbdb"
	case "ovs-appctl":
		preferred = "ovn-controller"
	case "ovsdb-client":
		for _, arg := range command[1:] {
			switch {
			case strings.Contains(arg, "ovnnb_db.sock"):
				preferred = "nbdb"
			case strings.Contains(arg, "ovnsb_db.sock"):
				preferred = "sbdb"
			}
		}
		if preferred == "" {
			return targets
		}
	default:
		return targets
	}

	return frontContainers(targets, preferred)
}

// frontContainers moves the containers named in preferred to the front, in
// that order, keeping every other target after them.
func frontContainers(targets []execTarget, preferred ...string) []execTarget {
	ordered := make([]execTarget, 0, len(targets))
	for _, name := range preferred {
		for _, target := range targets {
			if target.containerName == name {
				ordered = append(ordered, target)
			}
		}
	}
	for _, target := range targets {
		if !slices.Contains(preferred, target.containerName) {
			ordered = append(ordered, target)
		}
	}
	return ordered
}

type podExecFunc func(context.Context, string, string, string, []string) (string, string, error)

func (r *KubernetesExecRunner) resolveExecTargets(ctx context.Context) ([]execTarget, error) {
	var preferred []execTarget
	var fallback []execTarget
	unread := false

	for _, namespace := range r.targetNamespaces {
		namespace = strings.TrimSpace(namespace)
		if namespace == "" {
			continue
		}

		podList, err := r.clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			FieldSelector: "status.phase=Running",
		})
		if err != nil {
			r.logProbeNamespaceListError(namespace, err)
			// A namespace that does not exist holds no pod; any other
			// failure leaves the question open.
			unread = unread || !apierrors.IsNotFound(err)
			continue
		}
		if len(podList.Items) == 0 {
			r.logger.Warn("probe namespace has no running pods; skipping", "namespace", namespace)
			continue
		}

		for _, pod := range podList.Items {
			if r.hostNetworkOnly && !pod.Spec.HostNetwork {
				continue
			}
			targets := podExecTargets(namespace, &pod)
			if len(r.containerNames) > 0 {
				targets = slices.DeleteFunc(targets, func(target execTarget) bool {
					return !slices.Contains(r.containerNames, target.containerName)
				})
			}
			if len(targets) == 0 {
				continue
			}

			if pod.Spec.NodeName == r.nodeName {
				preferred = append(preferred, targets...)
			} else {
				fallback = append(fallback, targets...)
			}
		}
	}

	if r.nodeLocal {
		if len(preferred) == 0 {
			err := fmt.Errorf(
				"no running pods on node %q in namespaces %q",
				r.nodeName,
				strings.Join(r.targetNamespaces, ","),
			)
			if unread {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %w", ErrNoExecTarget, err)
		}
		return preferred, nil
	}

	if len(preferred) == 0 && len(fallback) == 0 {
		return nil, fmt.Errorf(
			"no running pods available for probe in namespaces %q on node %q",
			strings.Join(r.targetNamespaces, ","),
			r.nodeName,
		)
	}

	if len(preferred) > 0 {
		return append(preferred, fallback...), nil
	}
	return fallback, nil
}

func (r *KubernetesExecRunner) logProbeNamespaceListError(namespace string, err error) {
	switch {
	case apierrors.IsNotFound(err):
		r.logger.Warn("probe namespace does not exist; skipping", "namespace", namespace, "reason", "notFound", "error", err)
	case apierrors.IsForbidden(err):
		r.logger.Warn("probe namespace is not readable; skipping", "namespace", namespace, "reason", "forbidden", "error", err)
	default:
		r.logger.Warn("failed to list pods for probe namespace; skipping", "namespace", namespace, "reason", "listFailed", "error", err)
	}
}

func podExecTargets(namespace string, pod *corev1.Pod) []execTarget {
	targets := make([]execTarget, 0, len(pod.Spec.Containers))
	for _, container := range pod.Spec.Containers {
		targets = append(targets, execTarget{
			namespace:     namespace,
			podName:       pod.Name,
			containerName: container.Name,
		})
	}
	return targets
}

func (r *KubernetesExecRunner) execInPod(
	ctx context.Context,
	namespace string,
	podName string,
	containerName string,
	command []string,
) (string, string, error) {
	req := r.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(namespace).
		Name(podName).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: containerName,
			Command:   command,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)

	executor, err := remotecommand.NewSPDYExecutor(r.restConfig, "POST", req.URL())
	if err != nil {
		return "", "", fmt.Errorf("create spdy executor: %w", err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdout: &stdout,
		Stderr: &stderr,
	}); err != nil {
		return stdout.String(), stderr.String(), err
	}

	return stdout.String(), stderr.String(), nil
}
