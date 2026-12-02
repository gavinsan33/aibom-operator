package operator

import (
	"context"
	"fmt"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	admissionv1ac "k8s.io/client-go/applyconfigurations/admissionregistration/v1"
)

// ValidatingAdmissionPolicies enforced by the API server itself, so unlike
// the webhook (failurePolicy: Ignore) they hold while the webhook is down.
// OLM gives every namespace's edit and admin roles full write on each CRD a
// CSV owns, which RBAC can't take back; these policies restore what the Helm
// install grants. IMPLEMENTATION_NOTES.md's OLM Operator section explains them.
const (
	RecordsPolicy           = "aibom-records"
	WorkloadNamespacePolicy = "aibom-workload-namespaces"
)

// RecordsPolicyExpression lets only the postprocess Job write AIBOMs and their
// telemetry. Anyone with the same right cluster-wide (cluster-admins, the
// garbage collector, the namespace controller deleting a namespace) is
// allowed too; a grant that covers only one namespace, like OLM's aggregated
// edit role, isn't. The aibom-webhook chart's admission-policy.yaml has the
// same expression; TestRecordsPolicyMatchesChart keeps them equal.
func RecordsPolicyExpression(systemNamespace string) string {
	return fmt.Sprintf("request.userInfo.username == 'system:serviceaccount:%s:%s' || "+
		"authorizer.group('aibom.io').resource(request.resource.resource).check(variables.verb).allowed()",
		systemNamespace, postprocessSA)
}

const (
	recordsVerbExpression = "request.operation == 'CREATE' ? 'create' : request.operation == 'DELETE' ? 'delete' : 'update'"
	recordsMessage        = "AIBOMs and their telemetry are written only by the AIBOM postprocess Job; changing or deleting them needs that right cluster-wide"

	// Opting a namespace in or out changes who can do what in it (the
	// operator creates RoleBindings there), so it takes the namespace's admin
	// role, the one that can create RoleBindings, not edit. A namespace being
	// deleted is exempt, or the namespace controller couldn't remove it. So is
	// an update that leaves the spec alone on an object already being deleted
	// (the DELETE was checked), or the garbage collector couldn't drop the
	// foregroundDeletion finalizer and the object would hang in Terminating.
	workloadNamespaceExpression = "has(namespaceObject.metadata.deletionTimestamp) || " +
		"(request.operation == 'UPDATE' && has(oldObject.metadata.deletionTimestamp) && object.spec == oldObject.spec) || " +
		"authorizer.group('rbac.authorization.k8s.io').resource('rolebindings').namespace(request.namespace).check('create').allowed()"
	workloadNamespaceMessage = "opting a namespace in or out of AIBOM collection needs its admin role (the right to create RoleBindings in it), since it changes who can do what there"
)

func (o *Operator) recordsPolicy() *admissionv1ac.ValidatingAdmissionPolicyApplyConfiguration {
	return admissionv1ac.ValidatingAdmissionPolicy(RecordsPolicy).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithSpec(admissionv1ac.ValidatingAdmissionPolicySpec().
			WithFailurePolicy(admissionv1.Fail).
			WithMatchConstraints(admissionv1ac.MatchResources().WithResourceRules(
				admissionv1ac.NamedRuleWithOperations().
					WithAPIGroups("aibom.io").WithAPIVersions("*").
					WithOperations(admissionv1.Create, admissionv1.Update, admissionv1.Delete).
					WithResources("aiboms", "aibomtelemetries"))).
			WithVariables(admissionv1ac.Variable().WithName("verb").WithExpression(recordsVerbExpression)).
			WithValidations(admissionv1ac.Validation().
				WithExpression(RecordsPolicyExpression(o.SystemNamespace)).
				WithMessage(recordsMessage).
				WithReason(metav1.StatusReasonForbidden)))
}

func workloadNamespacePolicy() *admissionv1ac.ValidatingAdmissionPolicyApplyConfiguration {
	return admissionv1ac.ValidatingAdmissionPolicy(WorkloadNamespacePolicy).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithSpec(admissionv1ac.ValidatingAdmissionPolicySpec().
			WithFailurePolicy(admissionv1.Fail).
			WithMatchConstraints(admissionv1ac.MatchResources().WithResourceRules(
				admissionv1ac.NamedRuleWithOperations().
					WithAPIGroups("aibom.io").WithAPIVersions("*").
					WithOperations(admissionv1.Create, admissionv1.Update, admissionv1.Delete).
					WithResources("aibomworkloadnamespaces"))).
			WithValidations(admissionv1ac.Validation().
				WithExpression(workloadNamespaceExpression).
				WithMessage(workloadNamespaceMessage).
				WithReason(metav1.StatusReasonForbidden)))
}

func policyBinding(policy string) *admissionv1ac.ValidatingAdmissionPolicyBindingApplyConfiguration {
	return admissionv1ac.ValidatingAdmissionPolicyBinding(policy).
		WithLabels(map[string]string{managedByLabel: fieldManager}).
		WithSpec(admissionv1ac.ValidatingAdmissionPolicyBindingSpec().
			WithPolicyName(policy).
			WithValidationActions(admissionv1.Deny))
}

func (o *Operator) applyPolicies(ctx context.Context, opts metav1.ApplyOptions) error {
	client := o.Kube.AdmissionregistrationV1()
	for _, p := range []*admissionv1ac.ValidatingAdmissionPolicyApplyConfiguration{o.recordsPolicy(), workloadNamespacePolicy()} {
		if _, err := client.ValidatingAdmissionPolicies().Apply(ctx, p, opts); err != nil {
			return fmt.Errorf("apply ValidatingAdmissionPolicy %s: %w", *p.Name, err)
		}
		if _, err := client.ValidatingAdmissionPolicyBindings().Apply(ctx, policyBinding(*p.Name), opts); err != nil {
			return fmt.Errorf("apply ValidatingAdmissionPolicyBinding %s: %w", *p.Name, err)
		}
	}
	return nil
}
