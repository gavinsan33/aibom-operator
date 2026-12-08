# Installing with Argo CD

Argo CD, including OpenShift GitOps, can manage either install:

- **The operator** (OpenShift). Argo CD syncs OLM's install objects and one small `AIBOMWorkloadNamespace` per namespace, and the operator does the rest. This is the simpler setup; see [With the operator](#with-the-operator).
- **The Helm charts** (OpenShift or Kubernetes). Argo CD renders both charts, which needs a few values set and broader rights; see [With the Helm charts](#with-the-helm-charts).

## With the operator

Split it into two Applications: one, owned by a cluster-admin, for the operator, and one per team or namespace for the opt-ins. See [Installing with OLM](olm.md) for what the operator does.

The operator's Application installs it through OLM:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: aibom-operator
---
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: aibom-operator
  namespace: aibom-operator
spec: {}   # All namespaces mode: watches every namespace, enables none
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: aibom-operator
  namespace: aibom-operator
spec:
  name: aibom-operator
  channel: alpha
  source: community-operators
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
  config:
    env:                        # settings, in place of Helm values
      - name: AIBOM_REGISTRY_LABEL_LOOKUP
        value: "false"
```

Each namespace's Application holds one object:

```yaml
apiVersion: aibom.io/v1alpha1
kind: AIBOMWorkloadNamespace
metadata:
  name: default    # <- do not change
  namespace: YOUR-NAMESPACE-HERE
spec:
  vllmMetrics: true
```

None of the Helm workarounds below apply: there's no `platform` or `signing.createKeys` to set, the operator labels the namespace, keeps its scripts at the operator's version, and releases finalizers when an `AIBOMWorkloadNamespace` is pruned. Argo CD only compares the fields in Git, so the finalizer, status and namespace label the operator adds don't show as drift.

What it does need:

- **Rights to install an operator** for the first Application: creating an OperatorGroup and a Subscription in `aibom-operator`. Argo CD instances that install operators usually have cluster-admin; OLM itself creates the CRDs, ClusterRoles and webhook, so Argo CD needs no rights on those.
- **Rights to create `AIBOMWorkloadNamespace` objects** for the others. The operator adds that permission to each namespace's `admin` role, so on OpenShift GitOps labeling a namespace `argocd.argoproj.io/managed-by=<instance>` is enough, since the OpenShift GitOps operator then gives the instance `admin` there. A team's own Argo CD instance with `admin` in its namespaces works the same way.
- **Ordering.** The `AIBOMWorkloadNamespace` CRD exists only once OLM has installed the operator, so a namespace Application that syncs first fails its dry run. Keep the opt-ins in separate Applications with `syncPolicy.retry`, or, in a single Application, put them in a later sync wave with the `SkipDryRunOnMissingResource=true` sync option.
- **Enabling the console plugin.** The **Console plugin** checkbox is on OLM's install page in the console, which a Subscription from Git skips, so the plugin is deployed but not enabled. A cluster-admin enables it once with the command in [Enable the console plugin](olm.md#enable-the-console-plugin). Don't manage the `Console` object in Git for this: other operators add their plugins to the same list.
- **Automatic install plans.** With `installPlanApproval: Manual`, each upgrade waits for someone to approve its InstallPlan outside Git. Use `Automatic`, or `Manual` with `startingCSV` if you want to choose versions yourself.

To upgrade, OLM follows the Subscription's channel; nothing changes in Git. To remove everything, prune the namespace Applications first, so the operator can opt each namespace out, then the operator's. Pruning the Subscription doesn't uninstall the operator: delete its CSV and the objects OLM leaves behind as described in [Uninstalling](olm.md#uninstalling).

## With the Helm charts

Both charts can be managed by Argo CD instead of `helm` commands. The webhook is one Application, and each workload namespace gets its own Application, which an ApplicationSet can generate. Argo CD renders charts without reading objects from the cluster, so two values should be set:

- **`platform`**, on both charts. `auto` detects OpenShift from the cluster's API versions, which Argo CD passes to the render, but setting `openshift` or `kubernetes` keeps the result independent of how Argo CD is configured.
- **`signing.createKeys: false`**, on the namespace chart. The chart reuses existing signing keys by reading them from the cluster, so under Argo CD every sync would replace them, and data from pods running at that moment would fail verification. With it off, the webhook creates any missing key when it admits the namespace's first instrumented pod, and never changes it after that. See [Signing Keys](../reference/signing.md).

Nothing secret goes into Git: the webhook generates the HMAC keys, and the watcher generates the compiled-AIBOM key.

### Permissions

The webhook chart creates CRDs, ClusterRoles, ClusterRoleBindings and a MutatingWebhookConfiguration, and the namespace chart creates a RoleBinding in the webhook's namespace. The Argo CD instance that syncs them needs rights to create all of these, plus the Deployments, Jobs, Services, ServiceAccounts, ImageStreams, PodMonitors and NetworkPolicies the charts put in `aibom-operator` and each workload namespace.

On OpenShift GitOps that is normally the default `openshift-gitops` instance, and out of the box it can't sync either chart. Its controller can create RBAC objects, Namespaces and ConfigMaps, but not CRDs or MutatingWebhookConfigurations, and it has no other rights in a namespace unless that namespace is labeled as managed by it. Grant one of:

- **cluster-admin**, the simplest:

    ```bash
    oc create clusterrolebinding openshift-gitops-cluster-admin --clusterrole=cluster-admin \
      --serviceaccount=openshift-gitops:openshift-gitops-argocd-application-controller
    ```

    Anyone who can create Applications in the `openshift-gitops` project then effectively has cluster-admin.

- **Only what the charts need.** A ClusterRole for the two missing cluster-scoped kinds:

    ```bash
    oc create clusterrole aibom-argocd \
      --verb='*' --resource=customresourcedefinitions.apiextensions.k8s.io,mutatingwebhookconfigurations.admissionregistration.k8s.io
    oc create clusterrolebinding aibom-argocd --clusterrole=aibom-argocd \
      --serviceaccount=openshift-gitops:openshift-gitops-argocd-application-controller
    ```

    Then label `aibom-operator` and every workload namespace with `argocd.argoproj.io/managed-by=openshift-gitops` before its first sync. The OpenShift GitOps operator then grants the instance admin rights in that namespace. The label can go in the ApplicationSet's `managedNamespaceMetadata` next to `aibom.io/enabled`, but the GitOps operator grants the rights only after the namespace exists, so the first sync can fail. Add a `syncPolicy.retry` or sync again.

### The webhook

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: aibom-webhook
  namespace: openshift-gitops
spec:
  project: default
  source:
    repoURL: quay.io/project-aibom
    chart: aibom-webhook
    targetRevision: <version>
    helm:
      valuesObject:
        platform: openshift
  destination:
    server: https://kubernetes.default.svc
    namespace: aibom-operator
  syncPolicy:
    automated:
      prune: true
    syncOptions:
      - CreateNamespace=true
```

Add any other values you'd pass to `helm`, as listed in [Configuration](../reference/configuration.md). On Kubernetes without OpenShift, set `platform: kubernetes` and install cert-manager first, as in [Installing with Helm](helm.md#kubernetes-without-openshift).

To upgrade, change `targetRevision`. Argo CD applies the chart's CRDs as part of the sync, so the separate CRD step in [Upgrading](../reference/upgrading.md) isn't needed. Check with `oc get crd aiboms.aibom.io -o yaml` after an upgrade if a release notes a CRD change.

### Workload namespaces

One Application per namespace, generated from a list. Adding a namespace to the list enables it:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: aibom-namespaces
  namespace: openshift-gitops
spec:
  generators:
    - list:
        elements:
          - ns: team-a
          - ns: team-b
  template:
    metadata:
      name: 'aibom-ns-{{ns}}'
    spec:
      project: default
      source:
        repoURL: quay.io/project-aibom
        chart: aibom-workload-namespace
        targetRevision: <version>
        helm:
          valuesObject:
            platform: openshift
            signing:
              createKeys: false
      destination:
        server: https://kubernetes.default.svc
        namespace: '{{ns}}'
      syncPolicy:
        automated:
          prune: true
        syncOptions:
          - CreateNamespace=true
        managedNamespaceMetadata:
          labels:
            aibom.io/enabled: "true"
```

`managedNamespaceMetadata` adds the `aibom.io/enabled` label, which plain Helm can't. It applies only when Argo CD creates the namespace (`CreateNamespace=true`); label an existing namespace yourself or manage the Namespace object in Git. Set `aibomSystemNamespace` if the webhook isn't in `aibom-operator`, and `vllmMetrics.enabled: false` on a cluster without the Prometheus Operator.

Keep `targetRevision` the same as the webhook's. A namespace that syncs before the webhook exists binds Roles to a ServiceAccount that isn't there yet, which starts working once the webhook syncs.

### Moving an existing namespace to `createKeys: false`

A namespace whose Application already synced with `createKeys: true` has the two key Secrets in its managed resources. With pruning on, switching to `false` deletes them, and the webhook creates new keys at the next pod admission. Pods running at that moment lose their hardware and dataset data from their AIBOMs once. To avoid that, switch while nothing is running, or sync that change with pruning off and the Secrets stay in place, no longer managed by Argo CD.

### Removing

Delete the namespace Applications first, then the webhook's. The webhook chart's uninstall cleanup, which removes the webhook's finalizers from Jobs and pods, is a Helm `post-delete` hook, and Argo CD doesn't run it. Delete running instrumented workloads before removing the webhook, or afterwards run the cleanup by hand as a cluster-admin:

```bash
helm template aibom-webhook oci://quay.io/project-aibom/aibom-webhook --version <version> \
  -n aibom-operator --set platform=openshift \
  --show-only templates/finalizer-cleanup-hook.yaml | oc apply -f -
```

That applies the hook's own Job, ServiceAccount, ClusterRole and ClusterRoleBinding; the ClusterRole grants only `get`, `list` and `patch` on Jobs and Pods. Once the Job has succeeded, delete it and those RBAC objects with the same command and `oc delete -f -`. As with Helm, the CRDs and existing AIBOMs are left in place.
