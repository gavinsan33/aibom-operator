package operator

import (
	"context"
	"fmt"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	admissionv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"
	netv1ac "k8s.io/client-go/applyconfigurations/networking/v1"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"
)

// bootstrap applies the cluster-wide objects the aibom-webhook chart creates
// but an OLM bundle can't carry. They mirror the chart's
// webhook-configuration.yaml, networkpolicy.yaml and the monitoring binding
// in postprocess.yaml, with the chart's defaults.
//
// OLM doesn't delete these on uninstall, since it didn't create them; the
// OLM install docs list them for removal.
func (o *Operator) bootstrap(ctx context.Context) error {
	opts := metav1.ApplyOptions{FieldManager: fieldManager, Force: true}

	if _, err := o.Kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Apply(ctx, o.webhookConfiguration(), opts); err != nil {
		return fmt.Errorf("apply MutatingWebhookConfiguration: %w", err)
	}

	// The API server, not a pod, calls the webhook, so without this an
	// ingress-isolated namespace silently drops admission (and the webhook
	// fails open). See the chart's networkpolicy.yaml.
	np := netv1ac.NetworkPolicy("aibom-webhook-admission", o.SystemNamespace).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithSpec(netv1ac.NetworkPolicySpec().
			WithPodSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{"app": webhookName})).
			WithPolicyTypes("Ingress").
			WithIngress(netv1ac.NetworkPolicyIngressRule().WithPorts(
				netv1ac.NetworkPolicyPort().WithProtocol("TCP").WithPort(intstr.FromInt32(8443)))))
	if _, err := o.Kube.NetworkingV1().NetworkPolicies(o.SystemNamespace).Apply(ctx, np, opts); err != nil {
		return fmt.Errorf("apply NetworkPolicy: %w", err)
	}

	// Telemetry reads from the platform Thanos Querier. A CSV can only bind
	// roles it defines, so the operator binds OpenShift's own
	// cluster-monitoring-view. Elsewhere the role doesn't exist and the
	// binding grants nothing.
	crb := rbacv1ac.ClusterRoleBinding(monitoringBinding).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup("rbac.authorization.k8s.io").WithKind("ClusterRole").WithName("cluster-monitoring-view")).
		WithSubjects(rbacv1ac.Subject().WithKind("ServiceAccount").WithName(postprocessSA).WithNamespace(o.SystemNamespace))
	if _, err := o.Kube.RbacV1().ClusterRoleBindings().Apply(ctx, crb, opts); err != nil {
		return fmt.Errorf("apply ClusterRoleBinding %s: %w", monitoringBinding, err)
	}
	return nil
}

// webhookConfiguration is the chart's webhook-configuration.yaml with
// tls.provider=service-ca: the service-ca operator fills in caBundle, which is
// left out here so the two field managers don't fight over it.
func (o *Operator) webhookConfiguration() *admissionv1ac.MutatingWebhookConfigurationApplyConfiguration {
	rule := func(group string, resource string, ops ...admissionv1.OperationType) *admissionv1ac.RuleWithOperationsApplyConfiguration {
		return admissionv1ac.RuleWithOperations().WithOperations(ops...).
			WithAPIGroups(group).WithAPIVersions("v1").WithResources(resource).WithScope(admissionv1.NamespacedScope)
	}
	return admissionv1ac.MutatingWebhookConfiguration(webhookName).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithAnnotations(map[string]string{"service.beta.openshift.io/inject-cabundle": "true"}).
		WithWebhooks(admissionv1ac.MutatingWebhook().
			WithName(fmt.Sprintf("%s.%s.svc", webhookName, o.SystemNamespace)).
			WithAdmissionReviewVersions("v1").
			WithSideEffects(admissionv1.SideEffectClassNone).
			WithFailurePolicy(admissionv1.Ignore).
			WithReinvocationPolicy(admissionv1.NeverReinvocationPolicy).
			WithNamespaceSelector(metav1ac.LabelSelector().WithMatchLabels(map[string]string{enabledLabel: "true"})).
			WithRules(
				rule("", "pods", admissionv1.Create),
				rule("batch", "jobs", admissionv1.Create, admissionv1.Update),
				rule("", "configmaps", admissionv1.Create, admissionv1.Update),
			).
			WithClientConfig(admissionv1ac.WebhookClientConfig().WithService(
				admissionv1ac.ServiceReference().WithName(webhookName).WithNamespace(o.SystemNamespace).
					WithPath("/mutate").WithPort(443))))
}
