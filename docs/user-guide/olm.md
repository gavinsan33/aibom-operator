# Installing with OLM

On OpenShift, Project AIBOM can be installed as an operator through the Operator Lifecycle Manager (OLM) instead of the Helm charts. A cluster-admin installs the operator once, and after that a namespace's own admins opt it in by creating an `AIBOMWorkloadNamespace` in it, with no cluster-admin step per namespace.

The operator runs the same webhook and watcher as the `aibom-webhook` chart. A second Deployment, `aibom-operator`, does what the `aibom-workload-namespace` chart does in a Helm install, for each namespace that opts in.

The OLM install needs OpenShift, since it relies on the service-ca operator for the webhook's certificate. On Kubernetes, use [the Helm charts](helm.md).

## Install the operator

!!! note "Accounts that can only impersonate a cluster-admin"
    The console installs as your own account, so if you can impersonate `system:admin` but don't hold `cluster-admin` yourself, it fails with `cannot create resource "operatorgroups"`. Use the command-line install below instead, adding `--as=system:admin` to each `oc` command.

As a cluster-admin, in the OpenShift console (with screenshots in [Installing from the Console](olm-console.md)):

1. Go to **Operators → OperatorHub** (**Ecosystem → Software Catalog** in newer consoles) and search for **Project AIBOM**.
2. Click **Install**. Keep the defaults: installation mode **All namespaces on the cluster**, and the suggested namespace `aibom-operator`.
3. Wait until **Operators → Installed Operators** (**Ecosystem → Installed Operators** in newer consoles) shows the operator as **Succeeded**.

Or from the command line:

```bash
oc create namespace aibom-operator
oc apply -f - <<'YAML'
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
YAML
oc get csv -n aibom-operator -w   # until PHASE is Succeeded
oc get deployments -n aibom-operator   # aibom-webhook, aibom-operator and aibom-console-plugin
```

!!! note "Installing enables no namespaces"
    **All namespaces** is the only install mode the operator supports, and it's the set of namespaces the operator watches for `AIBOMWorkloadNamespace` objects, not the set it instruments: right after install, no namespace is enabled and no pod is touched. A namespace is enabled only once an `AIBOMWorkloadNamespace` exists in it, which takes an admin of that namespace, and disabled again when it's deleted.

To manage the operator and the namespace opt-ins from Git, see [Installing with Argo CD](argocd.md#with-the-operator).

### Installing a version that isn't in the catalog

To try a release still under review, or a build from `just bundle --push`, install its bundle image with [`operator-sdk`](https://sdk.operatorframework.io/docs/installation/), which creates a temporary catalog, OperatorGroup and Subscription:

```bash
oc create namespace aibom-operator
operator-sdk run bundle quay.io/project-aibom/aibom-operator-bundle:<version> -n aibom-operator
```

## Enable the console plugin

The operator deploys the [AIBOM console plugin](https://gavinsan33.github.io/project-aibom/aibom-console-plugin/), so there's no separate chart to install. Choose **Enable** under **Console plugin** on the install page, or later on the operator's details page (**Console plugin: Disabled** → **Enabled**). The console reloads with the AIBOM views once the plugin's pods are ready.

The **Console plugin** toggle appears only for cluster-admins, since it edits the cluster-wide `Console` operator config. Without it, for example if you can only impersonate `system:admin`, enable the plugin from the command line:

```bash
oc get consoles.operator.openshift.io cluster -o json --as=system:admin \
  | jq '.spec.plugins = ((.spec.plugins // []) - ["aibom-console-plugin"] + ["aibom-console-plugin"])' \
  | oc apply -f - --as=system:admin
```

and disable it with:

```bash
oc get consoles.operator.openshift.io cluster -o json --as=system:admin \
  | jq '.spec.plugins -= ["aibom-console-plugin"]' \
  | oc apply -f - --as=system:admin
```

The plugin needs OpenShift 4.22 or later, the console version its SDK targets. On an older cluster the operator doesn't register it, so enabling it has no effect, and it posts a `ConsolePluginUnsupported` warning on the operator's **Events** tab saying so; use `oc aibomrun` or `oc get aiboms` instead. After a cluster upgrade to 4.22 the operator registers it on its next resync, within 10 minutes.

To turn the plugin off, set `AIBOM_CONSOLE_PLUGIN=false` in the Subscription (see [Configuration](#configuration)). The operator then unregisters it. Its pods keep running, since the CSV defines the Deployment, but serve nothing the console loads.

## Opt a namespace in

Namespaces are opted in one at a time. An admin of the namespace, not necessarily a cluster-admin, creates one `AIBOMWorkloadNamespace` in it, which must be named `default`:

```yaml
apiVersion: aibom.io/v1alpha1
kind: AIBOMWorkloadNamespace
metadata:
  name: default    # <- do not change
  namespace: YOUR-NAMESPACE-HERE
spec:
  vllmMetrics: true   # the default; set false on a cluster without the Prometheus Operator
```

Or in the console, with the project selected: **Installed Operators → Project AIBOM → AIBOM Workload Namespace → Create**, keeping the name `default`. Select the project before opening the tab. With **All Projects** selected it lists every namespace's `AIBOMWorkloadNamespace`, so anyone who can't list them cluster-wide gets a permission error there, though they can still create one in their own project. The `admin` role already includes OLM's read access in its namespace, so a namespace admin needs no extra role such as `aggregate-olm-view`. A `cannot create resource "aibomworkloadnamespaces"` error means you don't have the `admin` role in that namespace (check with `oc auth can-i create rolebindings -n YOUR-NAMESPACE-HERE`); a cluster-admin can grant it with `oc adm policy add-role-to-user admin YOUR-USER -n YOUR-NAMESPACE-HERE`, or opt the namespace in for you.

The operator then creates the `aibom-scripts` ConfigMap, the RoleBindings for the webhook, the postprocess Job and the namespace's pods, and the serving-engine PodMonitor, and labels the namespace `aibom.io/enabled=true` once the rest is in place. Check it with:

```bash
oc get aibomns -n team-a
```

`READY` is `True` once the namespace is enabled; then [verify](getting-started.md#verify) it with a Job. The operator keeps the namespace in step with the installed version, so there's nothing to re-run on upgrade. If the PodMonitor API isn't installed, the namespace is still enabled and the condition's message says that serving-engine metrics aren't scraped (`oc get aibomns -n team-a -o wide`).

The signing keys aren't created up front: the webhook creates any missing key when it admits the namespace's first instrumented pod, and never replaces one after that. See [Signing Keys](../reference/signing.md).

The operator's own namespace (`aibom-operator`) can't be enabled: an `AIBOMWorkloadNamespace` there stays `Ready=False`, since the webhook's postprocess Jobs run there.

Only namespace admins can create, change or delete an `AIBOMWorkloadNamespace`, since opting in or out changes who can do what in the namespace: the operator creates RoleBindings there. An admission policy (`aibom-workload-namespaces`) checks that the requester can create RoleBindings in the namespace, which `admin` can and `edit` can't, so it holds even though OLM gives `edit` write access to the CRD. Anyone with `view` can see it.

AIBOMs and their telemetry are read-only to everyone in the namespace, as with the Helm install: an admission policy (`aibom-records`) lets only the postprocess Job write them, and only someone with that right across the whole cluster, such as a cluster-admin, change or delete one. Deleting the namespace still deletes its AIBOMs.

### Opting out

Delete the `AIBOMWorkloadNamespace`. The operator removes the `aibom.io/enabled` label (unless someone else also set it, in which case it stays), releases the webhook's finalizers from the namespace's Jobs and pods so none are left `Terminating`, and the objects it created are garbage-collected. Existing AIBOMs stay.

## What the operator manages

Besides each opted-in namespace's objects, the operator creates these, since an OLM bundle can't carry them:

- the `aibom-webhook` MutatingWebhookConfiguration;
- the `aibom-records` and `aibom-workload-namespaces` admission policies and their bindings;
- the `aibom-postprocess-monitoring-view` ClusterRoleBinding, which lets postprocess Jobs query Prometheus;
- the `aibom-webhook` RoleBinding and the `aibom-webhook-admission` NetworkPolicy in `aibom-operator`;
- the `aibom-console-plugin` ConsolePlugin and its `aibom-console-plugin-console-ingress` NetworkPolicy, on OpenShift 4.22 or later unless the plugin is turned off.

It applies all of them at startup and again every 10 minutes, along with every enabled namespace's objects. It doesn't watch them, so a manual edit lasts until the next pass and is then undone; change them through the [configuration](#configuration) below instead. Creating or deleting an `AIBOMWorkloadNamespace` takes effect straight away.

## Configuration

An OLM install has no Helm values. The settings the webhook chart exposes as values are environment variables instead, named `AIBOM_` plus the webhook's flag name in upper case with underscores, set in the Subscription's `spec.config.env`:

```yaml
spec:
  config:
    env:
      - name: AIBOM_PROMETHEUS_URL
        value: https://thanos-querier.openshift-monitoring.svc:9091
      - name: AIBOM_REGISTRY_LABEL_LOOKUP
        value: "false"
```

| Helm value | Environment variable |
|---|---|
| `prometheus.url` | `AIBOM_PROMETHEUS_URL` |
| `gitProvenance.registryLookup` | `AIBOM_REGISTRY_LABEL_LOOKUP` |
| `webhook.trustedJobControllerIdentity` | `AIBOM_TRUSTED_JOB_CONTROLLER_IDENTITY` |
| `watcher.enabled` | `AIBOM_ENABLE_WATCHER` |
| `image.postprocess.*` | `AIBOM_POSTPROCESS_IMAGE` |
| `image.discovery.*` | `AIBOM_DISCOVERY_IMAGE` and `AIBOM_DATASET_SIDECAR_IMAGE` |
| `debug.keepPostprocessJobs` | `AIBOM_DEBUG_KEEP_POSTPROCESS_JOBS` |
| `debug.telemetryAllPods` | `AIBOM_DEBUG_TELEMETRY_ALL_PODS` |
| Installing the `aibom-console` chart | `AIBOM_CONSOLE_PLUGIN` (`true` by default; `false` turns the plugin off) |

OLM applies the variables to every Deployment; the operator and the console plugin ignore the webhook's. Some chart values have no equivalent, because the OLM install fixes them:

- `tls.provider` is always the service-ca operator.
- `webhook.failurePolicy`, `reinvocationPolicy` and `namespaceSelectorLabel` keep the chart's defaults (`Ignore`, `Never`, `aibom.io/enabled=true`).
- `networkPolicy.enabled` and `monitoringAccess.enabled` are always on.
- `cacheImages` and `build` aren't available: nodes pull the injected images from Quay, or from a mirror if you set the image variables above.

## Moving from the Helm charts

Uninstall the Helm releases first, every namespace's `aibom-workload-namespace` release, then `aibom-webhook` and the `aibom-console` plugin release, and then install the operator. The two installs create objects with the same names, and the RoleBindings the operator creates point at ClusterRoles rather than the chart's Roles, which an existing RoleBinding can't be changed to. The AIBOM CRDs and existing AIBOMs are left in place by `helm uninstall` and kept by the operator.

## Uninstalling

Opt every namespace out first, while the operator is still running, so it can release finalizers:

```bash
oc delete aibomworkloadnamespaces --all -A
```

Then uninstall the operator from the console, which also disables the console plugin, or [disable the plugin from the command line](#enable-the-console-plugin) and delete the operator's Subscription and CSV. The console's uninstall dialog doesn't offer to delete the operator's instances, since that would delete every AIBOM record. OLM doesn't remove what the operator itself created, so delete those by hand:

```bash
oc delete mutatingwebhookconfiguration aibom-webhook
oc delete clusterrolebinding aibom-postprocess-monitoring-view
oc delete consoleplugin aibom-console-plugin
oc delete networkpolicy aibom-webhook-admission aibom-console-plugin-console-ingress -n aibom-operator
oc delete rolebinding aibom-webhook -n aibom-operator
oc delete validatingadmissionpolicybinding aibom-records aibom-workload-namespaces
oc delete validatingadmissionpolicy aibom-records aibom-workload-namespaces
```

OLM also leaves the bundle's ClusterRoles, which carry its `olm.owner` label but no owner reference:

```bash
oc delete clusterrole aibom-system-webhook aibom-view aibom-workload-webhook aibom-workload-postprocess \
  aibom-workload-data aibom-workload-inferenceservices aibom-workload-discovery-key-reader \
  aibom-workload-dataset-key-reader aibom-workload-namespace-admin aibom-workload-namespace-view
```

As with Helm, the CRDs and existing AIBOMs are left in place. To remove them too, which deletes every AIBOM record:

```bash
oc delete crd aiboms.aibom.io aibomtelemetries.aibom.io aibomworkloadnamespaces.aibom.io
```
