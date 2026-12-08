package operator

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

const (
	bundleDir = "../../bundle/manifests/"
	chartDir  = "../../charts/aibom-workload-namespace/templates/"
)

// chartRoles parses the namespace chart's Roles, dropping template lines and
// filling in the signing-key names signing.yaml sets with variables.
func chartRoles(t *testing.T) map[string]rbacv1.Role {
	t.Helper()
	roles := map[string]rbacv1.Role{}
	for _, f := range []string{"webhook-access.yaml", "rbac.yaml", "signing.yaml"} {
		raw, err := os.ReadFile(chartDir + f)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.NewReplacer("{{ $secretName }}", "aibom-discovery-hmac-key", "{{ $datasetSecretName }}", "aibom-dataset-hmac-key").Replace(string(raw))
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if !strings.Contains(l, "{{") {
				lines = append(lines, l)
			}
		}
		for _, doc := range strings.Split(strings.Join(lines, "\n"), "\n---\n") {
			var r rbacv1.Role
			if err := yaml.Unmarshal([]byte(doc), &r); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if r.Kind == "Role" {
				roles[r.Name] = r
			}
		}
	}
	return roles
}

// The operator grants the chart's per-namespace Roles as ClusterRoles in the
// bundle. A rule added to one and not the other leaves the OLM and Helm
// installs with different permissions.
func TestBundleClusterRolesMatchChart(t *testing.T) {
	roles := chartRoles(t)
	if len(roles) != len(Bindings) {
		t.Errorf("chart has %d Roles, operator binds %d: add the new one to Bindings and the bundle", len(roles), len(Bindings))
	}
	for _, b := range Bindings {
		raw, err := os.ReadFile(bundleDir + b.ClusterRole + "_rbac.authorization.k8s.io_v1_clusterrole.yaml")
		if err != nil {
			t.Fatal(err)
		}
		var cr rbacv1.ClusterRole
		if err := yaml.Unmarshal(raw, &cr); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(cr.Rules, roles[b.ChartRole].Rules) {
			t.Errorf("bundle ClusterRole %s doesn't match the chart's %s Role:\nbundle: %+v\nchart:  %+v", b.ClusterRole, b.ChartRole, cr.Rules, roles[b.ChartRole].Rules)
		}
	}
}

// chartTemplateDocs parses a webhook-chart template's documents, dropping
// template lines.
func chartTemplateDocs(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile("../../charts/aibom-webhook/templates/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		if !strings.Contains(l, "{{") {
			lines = append(lines, l)
		}
	}
	return strings.Split(strings.Join(lines, "\n"), "\n---\n")
}

func bundleClusterRole(t *testing.T, name string) rbacv1.ClusterRole {
	t.Helper()
	raw, err := os.ReadFile(bundleDir + name + "_rbac.authorization.k8s.io_v1_clusterrole.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cr rbacv1.ClusterRole
	if err := yaml.Unmarshal(raw, &cr); err != nil {
		t.Fatal(err)
	}
	return cr
}

// The webhook's own-namespace permissions: the chart's postprocess.yaml Role,
// which the operator binds as a ClusterRole.
func TestBundleSystemClusterRoleMatchesChart(t *testing.T) {
	var chart rbacv1.Role
	for _, doc := range chartTemplateDocs(t, "postprocess.yaml") {
		var r rbacv1.Role
		if err := yaml.Unmarshal([]byte(doc), &r); err == nil && r.Kind == "Role" && r.Name == "aibom-webhook" {
			chart = r
		}
	}
	if chart.Name == "" {
		t.Fatal("no aibom-webhook Role in charts/aibom-webhook/templates/postprocess.yaml")
	}
	if got := bundleClusterRole(t, SystemClusterRole); !reflect.DeepEqual(got.Rules, chart.Rules) {
		t.Errorf("bundle %s doesn't match the chart's aibom-webhook Role:\nbundle: %+v\nchart:  %+v", SystemClusterRole, got.Rules, chart.Rules)
	}
}

func TestBundleViewClusterRoleMatchesChart(t *testing.T) {
	var chart rbacv1.ClusterRole
	if err := yaml.Unmarshal([]byte(chartTemplateDocs(t, "aibom-view-clusterrole.yaml")[0]), &chart); err != nil {
		t.Fatal(err)
	}
	got := bundleClusterRole(t, "aibom-view")
	if !reflect.DeepEqual(got.Rules, chart.Rules) || !reflect.DeepEqual(got.Labels, chart.Labels) {
		t.Errorf("bundle aibom-view doesn't match the chart's")
	}
}

// OLM bundles take one object per file, so the chart's two-CRD file is
// copied into the bundle as two files.
func TestBundleCRDsMatchChart(t *testing.T) {
	raw, err := os.ReadFile("../../charts/aibom-webhook/crds/aibom-crd.yaml")
	if err != nil {
		t.Fatal(err)
	}
	docs := strings.Split(string(raw), "\n---\n")
	for i, name := range []string{"aibom.io_aiboms.yaml", "aibom.io_aibomtelemetries.yaml"} {
		bundle, err := os.ReadFile(bundleDir + name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Trim(string(bundle), "\n") != strings.Trim(docs[i], "\n") {
			t.Errorf("bundle/manifests/%s differs from document %d of charts/aibom-webhook/crds/aibom-crd.yaml; copy it over", name, i+1)
		}
	}
}

// The operator and the aibom-webhook chart create the same records policy, so
// both installs protect AIBOMs the same way.
func TestRecordsPolicyMatchesChart(t *testing.T) {
	raw, err := os.ReadFile("../../charts/aibom-webhook/templates/admission-policy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(raw), `{{ include "aibom-webhook.namespace" . }}`, "aibom-operator")
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.Contains(l, "{{") {
			lines = append(lines, l)
		}
	}
	var chart admissionv1.ValidatingAdmissionPolicy
	if err := yaml.Unmarshal([]byte(strings.Split(strings.Join(lines, "\n"), "\n---\n")[0]), &chart); err != nil {
		t.Fatal(err)
	}

	applied, err := json.Marshal((&Operator{SystemNamespace: "aibom-operator"}).recordsPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var op admissionv1.ValidatingAdmissionPolicy
	if err := json.Unmarshal(applied, &op); err != nil {
		t.Fatal(err)
	}
	if chart.Name != op.Name || !reflect.DeepEqual(chart.Spec, op.Spec) {
		t.Errorf("chart admission-policy.yaml and the operator's records policy differ:\nchart:    %+v\noperator: %+v", chart.Spec, op.Spec)
	}
}

// The console enables plugins by name, so the CSV's annotation, the bundle's
// Service and the ConsolePlugin the operator creates must agree.
func TestBundleConsolePluginName(t *testing.T) {
	csv, err := os.ReadFile(bundleDir + "aibom-operator.clusterserviceversion.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(csv), `console.openshift.io/plugins: '["`+ConsolePluginName+`"]'`) {
		t.Errorf("CSV's console.openshift.io/plugins annotation doesn't name %s", ConsolePluginName)
	}
	if _, err := os.Stat(bundleDir + ConsolePluginName + "_v1_service.yaml"); err != nil {
		t.Error(err)
	}
	// The plugin's image is pinned (it isn't restamped by just bundle) in
	// relatedImages and in its Deployment; a bump has to change both.
	tags := map[string]bool{}
	for _, m := range regexp.MustCompile(`aibom-console-plugin:(\S+)`).FindAllStringSubmatch(string(csv), -1) {
		tags[m[1]] = true
	}
	if len(tags) != 1 {
		t.Errorf("the CSV pins the console plugin at %d different tags, want one: %v", len(tags), tags)
	}
}
