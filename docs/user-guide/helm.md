# Installing with Helm

The Helm charts install Project AIBOM on Kubernetes, or on OpenShift where you'd rather not use the operator, and they're what the `just deploy` recipes use when working from source. On OpenShift, [the operator](olm.md) is the recommended install: it upgrades itself through OLM and lets each namespace's admins opt it in.

## Prerequisites

- The [cluster requirements](getting-started.md#cluster-requirements) in Getting Started.
- `helm` 3.x.
- A cluster-admin account. The webhook chart installs cluster-scoped RBAC, including ClusterRoleBindings for the `aibom-postprocess` ServiceAccount. The workload-namespace chart creates only namespaced RBAC, plus a RoleBinding in the webhook's namespace, so enabling each namespace also takes a cluster-admin.
- To work from source: Go 1.26+, [`just`](https://github.com/casey/just) (run `make install-just` if you don't have it), and `openssl` for local TLS certificates.

## Install the webhook

Both charts are published as OCI artifacts, so no checkout of this repository is needed:

```bash
helm upgrade --install aibom-webhook oci://quay.io/project-aibom/aibom-webhook \
  -n aibom-operator --create-namespace --kube-as-user=system:admin
```

The chart installs cluster-scoped RBAC, which a namespace-scoped admin cannot grant themselves, so run it as a cluster-admin. The commands here use `--kube-as-user=system:admin` to do that by impersonation, which needs impersonation rights and so won't work on managed clusters such as ROSA or ARO. There, log in as a cluster-admin user and drop `--kube-as-user=system:admin` from the `helm` commands and `--as=system:admin` from the `oc` commands.

Without `--version`, Helm installs the newest release. Pass `--version=X.Y.Z` to pin one, or `--devel` (or an exact `--version=X.Y.Z-dev.N.g<sha>`) for a dev build from `main` (see [Upgrading](../reference/upgrading.md#versions)).

To manage both charts from Argo CD or OpenShift GitOps instead, see [Installing with Argo CD](argocd.md#with-the-helm-charts).

The discovery image and other settings are chart values; see [Configuration](../reference/configuration.md).

Both charts detect OpenShift by its `image.openshift.io` API and choose these defaults from that (`platform: auto`). `helm template` without a cluster can't see the API and renders the non-OpenShift defaults, so when rendering offline set `platform=openshift` or `platform=kubernetes` explicitly.

## Kubernetes without OpenShift

The commands on this page use `oc`. `kubectl` takes the same arguments. Other differences:

- **No impersonation.** `system:admin` is an OpenShift identity. Run as a cluster-admin and drop `--kube-as-user=system:admin` and `--as=system:admin`.
- **Install cert-manager.** It issues the webhook's certificate; OpenShift uses its built-in service CA instead.
- **Set `prometheus.url`.** There is no default outside OpenShift.
- **Prometheus access.** Only needed if Prometheus checks the bearer token. The chart binds nothing here, so bind the webhook namespace's `aibom-postprocess` ServiceAccount to a ClusterRole that grants the access your Prometheus requires. Without the Prometheus Operator, also set `vllmMetrics.enabled=false` on the namespace chart.
- **TLS.** There is no service-ca bundle, so an HTTPS Prometheus must have a certificate the system trust store accepts.

```bash
helm upgrade --install aibom-webhook oci://quay.io/project-aibom/aibom-webhook \
  -n aibom-operator --create-namespace \
  --set prometheus.url=http://prometheus-operated.monitoring.svc:9090
kubectl label namespace <namespace> aibom.io/enabled=true --overwrite
helm upgrade --install aibom-ns-<namespace> oci://quay.io/project-aibom/aibom-workload-namespace \
  -n <namespace>
```

From a checkout, set `AIBOM_PLATFORM=kubernetes` and the `just` recipes use `kubectl` without impersonation, for example `AIBOM_PLATFORM=kubernetes just setup-namespace --namespace=<namespace>`. `just deploy-buildconfig` and the chart's `build.enabled` need OpenShift. The console plugin needs the OpenShift web console; `kubectl get aibomrun` works anywhere.

## Enable a workload namespace

Each namespace that runs instrumented workloads needs the `aibom.io/enabled` label, on OpenShift image pull access to the webhook's namespace (`aibom-operator`), the `aibom-scripts` ConfigMap, and RBAC that lets workload pods and the postprocess Job write their data through the Kubernetes API. The namespace must already exist.

```bash
oc label namespace <namespace> aibom.io/enabled=true --overwrite
helm upgrade --install aibom-ns-<namespace> oci://quay.io/project-aibom/aibom-workload-namespace \
  -n <namespace> --kube-as-user=system:admin
```

From a checkout, `just setup-namespace --namespace=<namespace>` does the same.

!!! note "Upgrading a namespace"
    Re-run the install whenever `scripts/aibom-scripts/*.py` changes. A stale `aibom-scripts` ConfigMap can fail pod startup for every instrumented workload in the namespace.

## Verify

Submit a Job in the namespace and check that its pod has the `aibom-discovery` init container, as in [Getting Started](getting-started.md#verify).

## Remove

Uninstall in reverse order, namespace first and then the webhook:

```bash
oc label namespace <namespace> aibom.io/enabled- --as=system:admin
helm uninstall aibom-ns-<namespace> -n <namespace> --kube-as-user=system:admin
helm uninstall aibom-webhook -n aibom-operator --kube-as-user=system:admin
```

The `AIBOM` and `AIBOMTelemetry` CRDs and any existing AIBOM resources are left in place.

## Working from source

```bash
just build                       # build
just test                        # all tests (Go + Python)
./scripts/generate-certs.sh      # self-signed TLS certs for local dev
just run                         # run locally
```

`just` with no arguments lists every recipe, including the `deploy*` recipes for installing from a checkout.
