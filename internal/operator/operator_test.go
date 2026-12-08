package operator

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const testNS = "team-a"

func newCR(spec map[string]any) *unstructured.Unstructured {
	cr := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aibom.io/v1alpha1",
		"kind":       "AIBOMWorkloadNamespace",
		"metadata":   map[string]any{"name": CRName, "namespace": testNS, "uid": "cr-uid", "generation": int64(1)},
		"spec":       spec,
	}}
	return cr
}

func newOperator(t *testing.T, cr *unstructured.Unstructured, kubeObjs ...runtime.Object) *Operator {
	return newOperatorWithDynamic(t, []runtime.Object{cr}, kubeObjs...)
}

func newOperatorWithDynamic(t *testing.T, dynObjs []runtime.Object, kubeObjs ...runtime.Object) *Operator {
	t.Helper()
	kubeObjs = append(kubeObjs, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNS}})
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		GVR:               "AIBOMWorkloadNamespaceList",
		podMonitorGVR:     "PodMonitorList",
		clusterVersionGVR: "ClusterVersionList",
		csvGVR:            "ClusterServiceVersionList",
		consolePluginGVR:  "ConsolePluginList",
	}, dynObjs...)
	return &Operator{Kube: fake.NewClientset(kubeObjs...), Dynamic: dyn, SystemNamespace: "aibom-operator"}
}

func get(t *testing.T, o *Operator) *unstructured.Unstructured {
	t.Helper()
	cr, err := o.Dynamic.Resource(GVR).Namespace(testNS).Get(context.Background(), CRName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return cr
}

func TestReconcileEnablesNamespace(t *testing.T) {
	ctx := context.Background()
	o := newOperator(t, newCR(map[string]any{}))
	if err := o.Reconcile(ctx, get(t, o)); err != nil {
		t.Fatal(err)
	}

	cr := get(t, o)
	if !slices.Contains(cr.GetFinalizers(), Finalizer) {
		t.Errorf("finalizers = %v, want %s", cr.GetFinalizers(), Finalizer)
	}
	conditions, _, _ := unstructured.NestedSlice(cr.Object, "status", "conditions")
	if len(conditions) != 1 || conditions[0].(map[string]any)["status"] != "True" {
		t.Errorf("conditions = %v, want Ready=True", conditions)
	}
	// The fake dynamic client answers an apply of a new object with NotFound,
	// which a real API server only does when the PodMonitor API is missing.
	if msg, _ := conditions[0].(map[string]any)["message"].(string); !strings.Contains(msg, "PodMonitor API isn't installed") {
		t.Errorf("Ready message = %q, want the missing-PodMonitor note", msg)
	}

	ns, _ := o.Kube.CoreV1().Namespaces().Get(ctx, testNS, metav1.GetOptions{})
	if ns.Labels[enabledLabel] != "true" {
		t.Errorf("namespace labels = %v, want %s=true", ns.Labels, enabledLabel)
	}
	cm, err := o.Kube.CoreV1().ConfigMaps(testNS).Get(ctx, scriptsConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{"generate_snapshot.py", "runtime_detector.py", "k8s_api.py", "dataset_sidecar.py"} {
		if cm.Data[script] == "" {
			t.Errorf("aibom-scripts has no %s", script)
		}
	}
	if len(cm.OwnerReferences) != 1 || cm.OwnerReferences[0].UID != "cr-uid" {
		t.Errorf("ConfigMap owners = %v, want the AIBOMWorkloadNamespace", cm.OwnerReferences)
	}
	for _, b := range Bindings {
		rb, err := o.Kube.RbacV1().RoleBindings(testNS).Get(ctx, b.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("RoleBinding %s: %v", b.Name, err)
		}
		if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != b.ClusterRole {
			t.Errorf("RoleBinding %s roleRef = %v", b.Name, rb.RoleRef)
		}
		s := rb.Subjects[0]
		if b.SubjectSA != "" && (s.Name != b.SubjectSA || s.Namespace != "aibom-operator") {
			t.Errorf("RoleBinding %s subject = %v", b.Name, s)
		}
		if b.SubjectSA == "" && s.Name != "system:serviceaccounts:"+testNS {
			t.Errorf("RoleBinding %s subject = %v", b.Name, s)
		}
	}
	// A second pass changes nothing, so it doesn't requeue itself.
	before := get(t, o).GetResourceVersion()
	if err := o.Reconcile(ctx, get(t, o)); err != nil {
		t.Fatal(err)
	}
	if after := get(t, o).GetResourceVersion(); after != before {
		t.Errorf("resourceVersion changed on a no-op reconcile: %s -> %s", before, after)
	}
}

func TestReconcileWithoutVLLMMetricsRemovesPodMonitor(t *testing.T) {
	ctx := context.Background()
	existing := podMonitor(testNS, newCR(nil))
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{"vllmMetrics": false}), existing})
	cr := get(t, o)
	if err := o.Reconcile(ctx, cr); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Dynamic.Resource(podMonitorGVR).Namespace(testNS).Get(ctx, podMonitorName, metav1.GetOptions{}); err == nil {
		t.Error("PodMonitor still exists with vllmMetrics: false")
	}
}

func TestDeletionOptsOutAndReleasesFinalizers(t *testing.T) {
	ctx := context.Background()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "train", Namespace: testNS,
		Finalizers: []string{"aibom.io/log-extraction", "other.io/keep"}}}
	other := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "train", Namespace: "elsewhere",
		Finalizers: []string{"aibom.io/log-extraction"}}}
	o := newOperator(t, newCR(map[string]any{}), job, other)
	if err := o.Reconcile(ctx, get(t, o)); err != nil {
		t.Fatal(err)
	}

	cr := get(t, o)
	now := metav1.Now()
	cr.SetDeletionTimestamp(&now)
	if err := o.Reconcile(ctx, cr); err != nil {
		t.Fatal(err)
	}

	if slices.Contains(get(t, o).GetFinalizers(), Finalizer) {
		t.Error("operator finalizer still on the AIBOMWorkloadNamespace")
	}
	ns, _ := o.Kube.CoreV1().Namespaces().Get(ctx, testNS, metav1.GetOptions{})
	if _, ok := ns.Labels[enabledLabel]; ok {
		t.Errorf("namespace labels = %v, want %s removed", ns.Labels, enabledLabel)
	}
	got, _ := o.Kube.BatchV1().Jobs(testNS).Get(ctx, "train", metav1.GetOptions{})
	if !slices.Equal(got.Finalizers, []string{"other.io/keep"}) {
		t.Errorf("job finalizers = %v, want only other.io/keep", got.Finalizers)
	}
	got, _ = o.Kube.BatchV1().Jobs("elsewhere").Get(ctx, "train", metav1.GetOptions{})
	if len(got.Finalizers) != 1 {
		t.Errorf("job in another namespace lost its finalizer: %v", got.Finalizers)
	}
}

func TestDeletionKeepsALabelSomeoneElseSet(t *testing.T) {
	ctx := context.Background()
	o := newOperator(t, newCR(map[string]any{}))
	ns, _ := o.Kube.CoreV1().Namespaces().Get(ctx, testNS, metav1.GetOptions{})
	ns.Labels = map[string]string{enabledLabel: "true"}
	if _, err := o.Kube.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{FieldManager: "kubectl-label"}); err != nil {
		t.Fatal(err)
	}
	if err := o.Reconcile(ctx, get(t, o)); err != nil {
		t.Fatal(err)
	}
	cr := get(t, o)
	now := metav1.Now()
	cr.SetDeletionTimestamp(&now)
	if err := o.Reconcile(ctx, cr); err != nil {
		t.Fatal(err)
	}
	ns, _ = o.Kube.CoreV1().Namespaces().Get(ctx, testNS, metav1.GetOptions{})
	if ns.Labels[enabledLabel] != "true" {
		t.Errorf("namespace labels = %v, want the admin's %s=true kept", ns.Labels, enabledLabel)
	}
}

func TestBootstrapRegistersWebhook(t *testing.T) {
	ctx := context.Background()
	o := newOperator(t, newCR(map[string]any{}))
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	mwc, err := o.Kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Get(ctx, webhookName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w := mwc.Webhooks[0]
	if w.Name != "aibom-webhook.aibom-operator.svc" || w.ClientConfig.Service.Namespace != "aibom-operator" ||
		w.NamespaceSelector.MatchLabels[enabledLabel] != "true" || len(w.Rules) != 3 {
		t.Errorf("unexpected webhook: %+v", w)
	}
	if _, err := o.Kube.NetworkingV1().NetworkPolicies("aibom-operator").Get(ctx, "aibom-webhook-admission", metav1.GetOptions{}); err != nil {
		t.Error(err)
	}
	if _, err := o.Kube.RbacV1().ClusterRoleBindings().Get(ctx, monitoringBinding, metav1.GetOptions{}); err != nil {
		t.Error(err)
	}
	for _, name := range []string{RecordsPolicy, WorkloadNamespacePolicy} {
		if _, err := o.Kube.AdmissionregistrationV1().ValidatingAdmissionPolicies().Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Errorf("policy %s: %v", name, err)
		}
		b, err := o.Kube.AdmissionregistrationV1().ValidatingAdmissionPolicyBindings().Get(ctx, name, metav1.GetOptions{})
		if err != nil || b.Spec.PolicyName != name {
			t.Errorf("binding %s: %v %+v", name, err, b)
		}
	}
	rb, err := o.Kube.RbacV1().RoleBindings("aibom-operator").Get(ctx, webhookName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rb.RoleRef.Name != SystemClusterRole || rb.Subjects[0].Name != webhookSA || rb.Subjects[0].Namespace != "aibom-operator" {
		t.Errorf("unexpected system RoleBinding: %+v", rb)
	}
}

func TestSystemNamespaceIsNeverEnabled(t *testing.T) {
	ctx := context.Background()
	cr := newCR(map[string]any{})
	cr.SetNamespace("aibom-operator")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "aibom-operator"}}
	o := newOperatorWithDynamic(t, []runtime.Object{cr}, ns)
	got, err := o.Dynamic.Resource(GVR).Namespace("aibom-operator").Get(ctx, CRName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Reconcile(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _ = o.Dynamic.Resource(GVR).Namespace("aibom-operator").Get(ctx, CRName, metav1.GetOptions{})
	conditions, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
	if len(conditions) != 1 || conditions[0].(map[string]any)["reason"] != "SystemNamespace" {
		t.Errorf("conditions = %v, want Ready=False SystemNamespace", conditions)
	}
	if n, _ := o.Kube.CoreV1().Namespaces().Get(ctx, "aibom-operator", metav1.GetOptions{}); n.Labels[enabledLabel] != "" {
		t.Errorf("system namespace was labeled: %v", n.Labels)
	}
	if rbs, _ := o.Kube.RbacV1().RoleBindings("aibom-operator").List(ctx, metav1.ListOptions{}); len(rbs.Items) != 0 {
		t.Errorf("RoleBindings created in the system namespace: %d", len(rbs.Items))
	}
}

func TestReadyTransitionTimeChangesOnlyWithStatus(t *testing.T) {
	ctx := context.Background()
	o := newOperator(t, newCR(map[string]any{}))
	cr := get(t, o)
	_ = unstructured.SetNestedSlice(cr.Object, []any{map[string]any{
		"type": "Ready", "status": "True", "reason": "Enabled", "message": "old",
		"observedGeneration": int64(1), "lastTransitionTime": "2020-01-01T00:00:00Z",
	}}, "status", "conditions")
	if err := o.setReady(ctx, cr, metav1.ConditionTrue, "Enabled", "new"); err != nil {
		t.Fatal(err)
	}
	conditions, _, _ := unstructured.NestedSlice(get(t, o).Object, "status", "conditions")
	c := conditions[0].(map[string]any)
	if c["message"] != "new" || c["lastTransitionTime"] != "2020-01-01T00:00:00Z" {
		t.Errorf("condition = %v, want the new message and the old transition time", c)
	}
}

func clusterVersion(version string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "config.openshift.io/v1", "kind": "ClusterVersion",
		"metadata": map[string]any{"name": "version"},
		"status":   map[string]any{"desired": map[string]any{"version": version}},
	}}
}

func existingConsolePlugin() *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "console.openshift.io/v1", "kind": "ConsolePlugin",
		"metadata": map[string]any{"name": ConsolePluginName},
	}}
}

// captureConsolePluginApply records the ConsolePlugin apply, which the fake
// dynamic client can't perform for a new object.
func captureConsolePluginApply(t *testing.T, o *Operator) *map[string]any {
	t.Helper()
	applied := map[string]any(nil)
	o.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("patch", "consoleplugins", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if err := json.Unmarshal(a.(k8stesting.PatchAction).GetPatch(), &applied); err != nil {
			t.Fatal(err)
		}
		return true, &unstructured.Unstructured{Object: applied}, nil
	})
	return &applied
}

func TestConsoleSupportsPlugin(t *testing.T) {
	for version, want := range map[string]bool{
		"4.22.3": true, "4.22.0-0.nightly-2026-11-01": true, "4.23.0-ec.1": true, "5.0.1": true,
		"4.21.9": false, "4.17.0": false, "3.11.0": false, "": false, "garbage": false,
	} {
		if got := consoleSupportsPlugin(version); got != want {
			t.Errorf("consoleSupportsPlugin(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestConsolePluginSkippedOnOldConsole(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OPERATOR_CONDITION_NAME", "aibom-operator.v1.2.3")
	csv := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "operators.coreos.com/v1alpha1", "kind": "ClusterServiceVersion",
		"metadata": map[string]any{"name": "aibom-operator.v1.2.3", "namespace": "aibom-operator", "uid": "csv-uid"},
	}}
	np := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: ConsolePluginName + "-console-ingress", Namespace: "aibom-operator"}}
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{}), clusterVersion("4.21.9"), existingConsolePlugin(), csv}, np)
	applied := captureConsolePluginApply(t, o)
	for range 2 { // a resync mustn't post the warning again
		if err := o.bootstrap(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if *applied != nil {
		t.Error("ConsolePlugin applied on OpenShift 4.21")
	}
	if _, err := o.Dynamic.Resource(consolePluginGVR).Get(ctx, ConsolePluginName, metav1.GetOptions{}); err == nil {
		t.Error("an earlier ConsolePlugin wasn't removed")
	}
	if _, err := o.Kube.NetworkingV1().NetworkPolicies("aibom-operator").Get(ctx, ConsolePluginName+"-console-ingress", metav1.GetOptions{}); err == nil {
		t.Error("the plugin's NetworkPolicy wasn't removed")
	}
	events, _ := o.Kube.CoreV1().Events("aibom-operator").List(ctx, metav1.ListOptions{})
	if len(events.Items) != 1 {
		t.Fatalf("want one warning event, got %d", len(events.Items))
	}
	e := events.Items[0]
	if e.Type != corev1.EventTypeWarning || e.Reason != "ConsolePluginUnsupported" || e.InvolvedObject.UID != "csv-uid" ||
		!strings.Contains(e.Message, "4.22") || !strings.Contains(e.Message, "4.21.9") {
		t.Errorf("unexpected event: %+v", e)
	}
}

func TestConsolePluginTurnedOff(t *testing.T) {
	ctx := context.Background()
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{}), clusterVersion("4.22.3"), existingConsolePlugin()})
	o.NoConsolePlugin = true
	applied := captureConsolePluginApply(t, o)
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if *applied != nil {
		t.Error("ConsolePlugin applied while turned off")
	}
	if _, err := o.Dynamic.Resource(consolePluginGVR).Get(ctx, ConsolePluginName, metav1.GetOptions{}); err == nil {
		t.Error("an earlier ConsolePlugin wasn't removed")
	}
	if events, _ := o.Kube.CoreV1().Events("aibom-operator").List(ctx, metav1.ListOptions{}); len(events.Items) != 0 {
		t.Errorf("turning it off on purpose shouldn't warn, got %d events", len(events.Items))
	}
}

func TestConsolePluginSkippedOffOpenShift(t *testing.T) {
	o := newOperator(t, newCR(map[string]any{}))
	applied := captureConsolePluginApply(t, o)
	if err := o.bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *applied != nil {
		t.Error("ConsolePlugin applied with no ClusterVersion")
	}
}

func TestBootstrapRegistersConsolePlugin(t *testing.T) {
	ctx := context.Background()
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{}), clusterVersion("4.22.3")})
	applied := captureConsolePluginApply(t, o)
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	svc, _, _ := unstructured.NestedMap(*applied, "spec", "backend", "service")
	if svc["name"] != ConsolePluginName || svc["namespace"] != "aibom-operator" || svc["port"] != float64(consolePluginPort) {
		t.Errorf("unexpected ConsolePlugin backend: %+v", svc)
	}
	if _, err := o.Kube.NetworkingV1().NetworkPolicies("aibom-operator").Get(ctx, ConsolePluginName+"-console-ingress", metav1.GetOptions{}); err != nil {
		t.Error(err)
	}
}

func TestConsolePluginLeftAloneWithoutAVersion(t *testing.T) {
	ctx := context.Background()
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{}), clusterVersion(""), existingConsolePlugin()})
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Dynamic.Resource(consolePluginGVR).Get(ctx, ConsolePluginName, metav1.GetOptions{}); err != nil {
		t.Error("a ConsolePlugin was removed while the OpenShift version was unknown")
	}
	if events, _ := o.Kube.CoreV1().Events("aibom-operator").List(ctx, metav1.ListOptions{}); len(events.Items) != 0 {
		t.Errorf("warned about an unknown version: %d events", len(events.Items))
	}
}

// A warning that couldn't be posted (the CSV not readable yet) is retried on
// the next resync instead of being dropped.
func TestConsolePluginWarningRetried(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OPERATOR_CONDITION_NAME", "aibom-operator.v1.2.3")
	o := newOperatorWithDynamic(t, []runtime.Object{newCR(map[string]any{}), clusterVersion("4.21.9")})
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if events, _ := o.Kube.CoreV1().Events("aibom-operator").List(ctx, metav1.ListOptions{}); len(events.Items) != 0 {
		t.Fatalf("posted an event with no CSV to attach it to")
	}
	csv := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "operators.coreos.com/v1alpha1", "kind": "ClusterServiceVersion",
		"metadata": map[string]any{"name": "aibom-operator.v1.2.3", "namespace": "aibom-operator", "uid": "csv-uid"},
	}}
	if _, err := o.Dynamic.Resource(csvGVR).Namespace("aibom-operator").Create(ctx, csv, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := o.bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if events, _ := o.Kube.CoreV1().Events("aibom-operator").List(ctx, metav1.ListOptions{}); len(events.Items) != 1 {
		t.Errorf("want the warning posted on the retry, got %d events", len(events.Items))
	}
}
