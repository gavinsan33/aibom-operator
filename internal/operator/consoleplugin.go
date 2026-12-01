package operator

import (
	"context"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	netv1ac "k8s.io/client-go/applyconfigurations/networking/v1"
)

// ConsolePluginName names the console plugin's Deployment, Service and
// ConsolePlugin, and is the name in the CSV's console.openshift.io/plugins
// annotation.
const (
	ConsolePluginName = "aibom-console-plugin"
	consolePluginPort = 9443
)

var consolePluginGVR = schema.GroupVersionResource{Group: "console.openshift.io", Version: "v1", Resource: "consoleplugins"}

// MinConsoleVersion is the oldest OpenShift whose console can load the
// plugin: the console version its SDK targets (the aibom-console-plugin
// repo's package.json). Bump it with the plugin image in the CSV.
var MinConsoleVersion = [2]int{4, 22}

var (
	clusterVersionGVR = schema.GroupVersionResource{Group: "config.openshift.io", Version: "v1", Resource: "clusterversions"}
	csvGVR            = schema.GroupVersionResource{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "clusterserviceversions"}
	versionPattern    = regexp.MustCompile(`^(\d+)\.(\d+)`)
)

// applyConsolePlugin registers the console plugin the bundle deploys, unless
// it's turned off (AIBOM_CONSOLE_PLUGIN=false) or the cluster's console is too
// old to load it; then it removes what an earlier run registered. The plugin's
// Deployment runs either way: the CSV defines it, and OLM can't leave one out.
func (o *Operator) applyConsolePlugin(ctx context.Context, opts metav1.ApplyOptions) error {
	if o.NoConsolePlugin {
		o.noteConsolePluginOnce(ctx, "", "console plugin turned off (AIBOM_CONSOLE_PLUGIN=false); not registering it")
		return o.removeConsolePlugin(ctx)
	}
	version, err := o.openShiftVersion(ctx)
	if apierrors.IsNotFound(err) {
		return nil // not OpenShift: no console to register with
	}
	if err != nil {
		return fmt.Errorf("read the OpenShift version: %w", err)
	}
	if version == "" {
		// A ClusterVersion with no desired release yet: say nothing and
		// change nothing until the next resync can tell.
		return nil
	}
	if !consoleSupportsPlugin(version) {
		o.noteConsolePluginOnce(ctx, "ConsolePluginUnsupported", fmt.Sprintf(
			"The AIBOM console plugin needs OpenShift %d.%d or later and this cluster runs %s, so it isn't registered and enabling it in the console has no effect. "+
				"Use oc aibomrun or oc get aiboms instead, or upgrade the cluster; set AIBOM_CONSOLE_PLUGIN=false in the Subscription to stop this warning.",
			MinConsoleVersion[0], MinConsoleVersion[1], version))
		return o.removeConsolePlugin(ctx)
	}
	return o.registerConsolePlugin(ctx, opts)
}

// registerConsolePlugin mirrors the console chart's consoleplugin.yaml and
// networkpolicy.yaml. The ConsolePlugin only registers the plugin: enabling
// it in the console is the checkbox OLM shows on install, from the CSV
// annotation.
func (o *Operator) registerConsolePlugin(ctx context.Context, opts metav1.ApplyOptions) error {
	cp := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "console.openshift.io/v1",
		"kind":       "ConsolePlugin",
		"metadata": map[string]any{
			"name":   ConsolePluginName,
			"labels": map[string]any{managedByLabel: fieldManager},
		},
		"spec": map[string]any{
			"displayName": "AIBOM Console Plugin",
			"i18n":        map[string]any{"loadType": "Preload"},
			"backend": map[string]any{
				"type": "Service",
				"service": map[string]any{
					"name":      ConsolePluginName,
					"namespace": o.SystemNamespace,
					"port":      int64(consolePluginPort),
					"basePath":  "/",
				},
			},
		},
	}}
	if _, err := o.Dynamic.Resource(consolePluginGVR).Apply(ctx, ConsolePluginName, cp, opts); err != nil {
		return fmt.Errorf("apply ConsolePlugin: %w", err)
	}

	// The console pods fetch the plugin's assets over its Service. In an
	// ingress-isolated namespace those fetches are dropped, and an enabled
	// plugin the console can't load breaks the console dashboard.
	np := netv1ac.NetworkPolicy(ConsolePluginName+"-console-ingress", o.SystemNamespace).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithSpec(netv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{"app": ConsolePluginName})).
			WithPolicyTypes("Ingress").
			WithIngress(netv1ac.NetworkPolicyIngressRule().
				WithFrom(netv1ac.NetworkPolicyPeer().WithNamespaceSelector(
					metav1ac.LabelSelector().WithMatchLabels(map[string]string{"kubernetes.io/metadata.name": "openshift-console"}))).
				WithPorts(netv1ac.NetworkPolicyPort().WithProtocol("TCP").WithPort(intstr.FromInt32(consolePluginPort)))))
	if _, err := o.Kube.NetworkingV1().NetworkPolicies(o.SystemNamespace).Apply(ctx, np, opts); err != nil {
		return fmt.Errorf("apply NetworkPolicy %s: %w", ConsolePluginName+"-console-ingress", err)
	}
	return nil
}

func (o *Operator) removeConsolePlugin(ctx context.Context) error {
	if err := o.Dynamic.Resource(consolePluginGVR).Delete(ctx, ConsolePluginName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete ConsolePlugin: %w", err)
	}
	err := o.Kube.NetworkingV1().NetworkPolicies(o.SystemNamespace).Delete(ctx, ConsolePluginName+"-console-ingress", metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete NetworkPolicy %s: %w", ConsolePluginName+"-console-ingress", err)
	}
	return nil
}

// openShiftVersion is the cluster's OpenShift version, from the ClusterVersion
// object's desired release (the one it's running or upgrading to). NotFound
// means the cluster isn't OpenShift.
func (o *Operator) openShiftVersion(ctx context.Context) (string, error) {
	cv, err := o.Dynamic.Resource(clusterVersionGVR).Get(ctx, "version", metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	version, _, _ := unstructured.NestedString(cv.Object, "status", "desired", "version")
	return version, nil
}

// consoleSupportsPlugin reports whether an OpenShift version (e.g. 4.22.3,
// 4.23.0-ec.1) is at least MinConsoleVersion. An unparseable one isn't.
func consoleSupportsPlugin(version string) bool {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > MinConsoleVersion[0] || (major == MinConsoleVersion[0] && minor >= MinConsoleVersion[1])
}

// noteConsolePluginOnce logs why the plugin isn't registered, once per
// process rather than on every resync. With a reason, it also posts a Warning
// event on the operator's CSV, which the console shows on the operator's
// Events tab, where an admin who enabled the plugin and sees nothing will
// look. OLM names the CSV in OPERATOR_CONDITION_NAME. A failed post is
// retried on the next resync rather than dropped.
func (o *Operator) noteConsolePluginOnce(ctx context.Context, reason, message string) {
	if o.consolePluginNoted {
		return
	}
	log.Printf("operator: %s", message)
	csvName := os.Getenv("OPERATOR_CONDITION_NAME")
	if reason == "" || csvName == "" {
		o.consolePluginNoted = true
		return
	}
	csv, err := o.Dynamic.Resource(csvGVR).Namespace(o.SystemNamespace).Get(ctx, csvName, metav1.GetOptions{})
	if err != nil {
		log.Printf("operator: can't post the console plugin warning on CSV %s, retrying on the next resync: %v", csvName, err)
		return
	}
	now := metav1.Now()
	event := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{GenerateName: csvName + ".", Namespace: o.SystemNamespace},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: "operators.coreos.com/v1alpha1", Kind: "ClusterServiceVersion",
			Name: csvName, Namespace: o.SystemNamespace, UID: csv.GetUID(),
		},
		Type: corev1.EventTypeWarning, Reason: reason, Message: message,
		Source:         corev1.EventSource{Component: fieldManager},
		FirstTimestamp: now, LastTimestamp: now, Count: 1,
	}
	if _, err := o.Kube.CoreV1().Events(o.SystemNamespace).Create(ctx, event, metav1.CreateOptions{}); err != nil {
		log.Printf("operator: can't post the console plugin warning, retrying on the next resync: %v", err)
		return
	}
	o.consolePluginNoted = true
}
