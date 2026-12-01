package operator

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"

	"github.com/gavinsan33/aibom-webhook-service/internal/watcher"
	aibomscripts "github.com/gavinsan33/aibom-webhook-service/scripts/aibom-scripts"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
)

// Binding is one RoleBinding the operator creates in a workload namespace.
// Each mirrors a Role/RoleBinding pair in the aibom-workload-namespace chart
// (ChartRole names the Role), with the rules moved to a ClusterRole in the
// bundle so the operator can grant them with `bind` alone.
// TestBundleClusterRolesMatchChart keeps the two in step.
type Binding struct {
	Name, ClusterRole, ChartRole string
	// SubjectSA is a ServiceAccount in the system namespace; empty means every
	// ServiceAccount in the workload namespace.
	SubjectSA string
}

var Bindings = []Binding{
	{Name: "aibom-webhook", ClusterRole: "aibom-workload-webhook", ChartRole: "aibom-webhook", SubjectSA: webhookSA},
	{Name: "aibom-postprocess", ClusterRole: "aibom-workload-postprocess", ChartRole: "aibom-postprocess", SubjectSA: postprocessSA},
	{Name: "aibom-webhook-discovery-hmac-key-reader", ClusterRole: "aibom-workload-discovery-key-reader", ChartRole: "aibom-discovery-hmac-key-reader", SubjectSA: webhookSA},
	{Name: "aibom-webhook-dataset-hmac-key-reader", ClusterRole: "aibom-workload-dataset-key-reader", ChartRole: "aibom-dataset-hmac-key-reader", SubjectSA: webhookSA},
	{Name: "aibom-workload-data", ClusterRole: "aibom-workload-data", ChartRole: "aibom-workload-data"},
	{Name: "aibom-workload-inferenceservices", ClusterRole: "aibom-workload-inferenceservices", ChartRole: "aibom-workload-inferenceservices"},
}

// Reconcile brings one AIBOMWorkloadNamespace's namespace in line with it.
// The signing keys aren't created here: the webhook creates any missing key
// when it admits the namespace's first instrumented pod and never replaces
// one, which is the behavior a GitOps install needs anyway.
func (o *Operator) Reconcile(ctx context.Context, cr *unstructured.Unstructured) error {
	if cr.GetName() != CRName {
		return nil // the CRD rejects other names; nothing to do if one slips through
	}
	if cr.GetDeletionTimestamp() != nil {
		if !slices.Contains(cr.GetFinalizers(), Finalizer) {
			return nil
		}
		if err := o.optOut(ctx, cr.GetNamespace()); err != nil {
			return err
		}
		return o.patchFinalizers(ctx, cr, slices.DeleteFunc(slices.Clone(cr.GetFinalizers()), func(f string) bool { return f == Finalizer }))
	}
	// The webhook's own namespace is never opted in: the watcher's postprocess
	// Jobs run there and must not be instrumented, and opting in would grant
	// every ServiceAccount there, the postprocess one included, the workload
	// roles.
	if cr.GetNamespace() == o.SystemNamespace {
		return o.setReady(ctx, cr, metav1.ConditionFalse, "SystemNamespace",
			"the operator's own namespace can't be enabled; create the AIBOMWorkloadNamespace in a namespace that runs workloads")
	}
	if !slices.Contains(cr.GetFinalizers(), Finalizer) {
		if err := o.patchFinalizers(ctx, cr, append(cr.GetFinalizers(), Finalizer)); err != nil {
			return err
		}
	}

	message, err := o.apply(ctx, cr)
	if err != nil {
		if serr := o.setReady(ctx, cr, metav1.ConditionFalse, "ApplyFailed", err.Error()); serr != nil {
			return fmt.Errorf("%w (and recording status: %v)", err, serr)
		}
		return err
	}
	return o.setReady(ctx, cr, metav1.ConditionTrue, "Enabled", message)
}

// apply creates or updates everything in the namespace, then opts it in. The
// label goes last so the webhook never instruments a pod in a namespace whose
// RBAC and scripts aren't there yet. It returns a note for the status.
func (o *Operator) apply(ctx context.Context, cr *unstructured.Unstructured) (string, error) {
	ns := cr.GetNamespace()
	owner := metav1ac.OwnerReference().
		WithAPIVersion(cr.GetAPIVersion()).WithKind(cr.GetKind()).
		WithName(cr.GetName()).WithUID(cr.GetUID()).
		WithController(true).WithBlockOwnerDeletion(true)
	opts := metav1.ApplyOptions{FieldManager: fieldManager, Force: true}

	scripts, err := scriptsData()
	if err != nil {
		return "", err
	}
	cm := corev1ac.ConfigMap(scriptsConfigMap, ns).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithOwnerReferences(owner).
		WithData(scripts)
	if _, err := o.Kube.CoreV1().ConfigMaps(ns).Apply(ctx, cm, opts); err != nil {
		return "", fmt.Errorf("apply ConfigMap %s: %w", scriptsConfigMap, err)
	}

	for _, b := range Bindings {
		subject := rbacv1ac.Subject().WithKind("Group").WithAPIGroup("rbac.authorization.k8s.io").WithName("system:serviceaccounts:" + ns)
		if b.SubjectSA != "" {
			subject = rbacv1ac.Subject().WithKind("ServiceAccount").WithName(b.SubjectSA).WithNamespace(o.SystemNamespace)
		}
		rb := rbacv1ac.RoleBinding(b.Name, ns).
			WithLabels(map[string]string{managedByLabel: fieldManager}).
			WithOwnerReferences(owner).
			WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup("rbac.authorization.k8s.io").WithKind("ClusterRole").WithName(b.ClusterRole)).
			WithSubjects(subject)
		if _, err := o.Kube.RbacV1().RoleBindings(ns).Apply(ctx, rb, opts); err != nil {
			return "", fmt.Errorf("apply RoleBinding %s: %w", b.Name, err)
		}
	}

	message := "namespace is enabled"
	vllmMetrics, found, _ := unstructured.NestedBool(cr.Object, "spec", "vllmMetrics")
	pm := o.Dynamic.Resource(podMonitorGVR).Namespace(ns)
	if vllmMetrics || !found {
		_, err := pm.Apply(ctx, podMonitorName, podMonitor(ns, cr), metav1.ApplyOptions{FieldManager: fieldManager, Force: true})
		if apierrors.IsNotFound(err) {
			message = "namespace is enabled; serving-engine metrics aren't scraped because the Prometheus Operator's PodMonitor API isn't installed (set spec.vllmMetrics: false to silence this)"
		} else if err != nil {
			return "", fmt.Errorf("apply PodMonitor %s: %w", podMonitorName, err)
		}
	} else if err := pm.Delete(ctx, podMonitorName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("delete PodMonitor %s: %w", podMonitorName, err)
	}

	label := corev1ac.Namespace(ns).WithLabels(map[string]string{enabledLabel: "true"})
	if _, err := o.Kube.CoreV1().Namespaces().Apply(ctx, label, opts); err != nil {
		return "", fmt.Errorf("label namespace: %w", err)
	}
	return message, nil
}

// optOut withdraws our hold on the opt-in label, then releases our Job and
// Pod finalizers in the namespace, since the webhook loses its RoleBinding
// there (garbage-collected with the AIBOMWorkloadNamespace) and couldn't
// release them itself. Applying the Namespace with no labels drops only the
// fields this field manager owns: a label someone else also set, say a
// cluster-admin with `oc label`, stays.
func (o *Operator) optOut(ctx context.Context, ns string) error {
	empty := corev1ac.Namespace(ns)
	_, err := o.Kube.CoreV1().Namespaces().Apply(ctx, empty, metav1.ApplyOptions{FieldManager: fieldManager, Force: true})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove namespace label: %w", err)
	}
	if _, _, err := watcher.StripFinalizers(ctx, o.Kube, ns); err != nil {
		return fmt.Errorf("release finalizers: %w", err)
	}
	return nil
}

func (o *Operator) patchFinalizers(ctx context.Context, cr *unstructured.Unstructured, finalizers []string) error {
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"finalizers":      finalizers,
		"resourceVersion": cr.GetResourceVersion(),
	}})
	updated, err := o.Dynamic.Resource(GVR).Namespace(cr.GetNamespace()).Patch(ctx, cr.GetName(), types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("update finalizers: %w", err)
	}
	cr.SetFinalizers(updated.GetFinalizers())
	cr.SetResourceVersion(updated.GetResourceVersion())
	return nil
}

// setReady records the Ready condition, writing only when it changed so a
// status update doesn't requeue the object forever.
func (o *Operator) setReady(ctx context.Context, cr *unstructured.Unstructured, status metav1.ConditionStatus, reason, message string) error {
	conditions, _, _ := unstructured.NestedSlice(cr.Object, "status", "conditions")
	transition := metav1.Now().UTC().Format("2006-01-02T15:04:05Z")
	for _, c := range conditions {
		m, _ := c.(map[string]any)
		if m["type"] != "Ready" || m["status"] != string(status) {
			continue
		}
		if m["reason"] == reason && m["message"] == message && m["observedGeneration"] == cr.GetGeneration() {
			return nil
		}
		if t, ok := m["lastTransitionTime"].(string); ok {
			transition = t // same status, so no transition
		}
	}
	ready := map[string]any{
		"type":               "Ready",
		"status":             string(status),
		"reason":             reason,
		"message":            message,
		"observedGeneration": cr.GetGeneration(),
		"lastTransitionTime": transition,
	}
	if err := unstructured.SetNestedSlice(cr.Object, []any{ready}, "status", "conditions"); err != nil {
		return err
	}
	_, err := o.Dynamic.Resource(GVR).Namespace(cr.GetNamespace()).UpdateStatus(ctx, cr, metav1.UpdateOptions{})
	return err
}

func scriptsData() (map[string]string, error) {
	names, err := fs.Glob(aibomscripts.FS, "*.py")
	if err != nil {
		return nil, err
	}
	data := map[string]string{}
	for _, name := range names {
		b, err := aibomscripts.FS.ReadFile(name)
		if err != nil {
			return nil, err
		}
		data[name] = string(b)
	}
	return data, nil
}

// podMonitor is the chart's monitoring.yaml: one endpoint per serving
// engine's default metrics port, dropping init (native sidecar) containers so
// llm-d's routing sidecar doesn't double-count vLLM. IMPLEMENTATION_NOTES.md's
// Inference Performance Telemetry explains the ports.
func podMonitor(ns string, cr *unstructured.Unstructured) *unstructured.Unstructured {
	var endpoints []any
	for _, port := range []int64{8000, 8200, 80, 8080, 30000, 23333} {
		endpoints = append(endpoints, map[string]any{
			"targetPort": port,
			"path":       "/metrics",
			"interval":   "30s",
			"relabelings": []any{map[string]any{
				"sourceLabels": []any{"__meta_kubernetes_pod_container_init"},
				"regex":        "true",
				"action":       "drop",
			}},
		})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1",
		"kind":       "PodMonitor",
		"metadata": map[string]any{
			"name":      podMonitorName,
			"namespace": ns,
			"labels":    map[string]any{managedByLabel: fieldManager},
			"ownerReferences": []any{map[string]any{
				"apiVersion":         cr.GetAPIVersion(),
				"kind":               cr.GetKind(),
				"name":               cr.GetName(),
				"uid":                string(cr.GetUID()),
				"controller":         true,
				"blockOwnerDeletion": true,
			}},
		},
		"spec": map[string]any{
			"selector":            map[string]any{"matchLabels": map[string]any{"aibom.io/instrumented": "true"}},
			"podMetricsEndpoints": endpoints,
		},
	}}
}
