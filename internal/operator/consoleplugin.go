package operator

import (
	"context"
	"fmt"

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

// applyConsolePlugin registers the console plugin the bundle deploys. It
// mirrors the console chart's consoleplugin.yaml and networkpolicy.yaml. The
// ConsolePlugin only registers the plugin: enabling it in the console is the
// checkbox OLM shows on install, from the CSV annotation. Off OpenShift the
// kind doesn't exist and the plugin is skipped.
func (o *Operator) applyConsolePlugin(ctx context.Context, opts metav1.ApplyOptions) error {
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
		if apierrors.IsNotFound(err) {
			return nil
		}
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
