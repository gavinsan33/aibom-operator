<p align="center">
  <img src=".github/logo.svg" alt="" width="128">
</p>

<h1 align="center">AIBOM Operator</h1>

<p align="center"><strong>Automatic, signed AIBOMs for AI workloads on Kubernetes and OpenShift</strong></p>

<p align="center">
  <a href="https://gavinsan33.github.io/project-aibom/aibom-operator/"><img src="https://img.shields.io/badge/docs-Project%20AIBOM-00897b?logo=materialformkdocs&logoColor=white" alt="Documentation"></a>
  <a href="https://github.com/gavinsan33/aibom-operator/actions/workflows/test.yml"><img src="https://img.shields.io/github/actions/workflow/status/gavinsan33/aibom-operator/test.yml?branch=main&label=tests" alt="Tests"></a>
  <a href="https://github.com/gavinsan33/aibom-operator/tags"><img src="https://img.shields.io/github/v/tag/gavinsan33/aibom-operator?sort=semver&label=version" alt="Version"></a>
  <a href="https://gavinsan33.github.io/project-aibom/aibom-operator/"><img src="https://img.shields.io/badge/Kubernetes-1.30%2B-3f51b5?logo=kubernetes&logoColor=white" alt="Kubernetes 1.30+"></a>
  <a href="https://github.com/gavinsan33/aibom-operator/blob/main/LICENSE"><img src="https://img.shields.io/github/license/gavinsan33/aibom-operator" alt="License"></a>
</p>

A Kubernetes mutating admission webhook that automatically instruments AI workloads with AIBOM (AI Bill of Materials) metadata collection. When a pod is created in an opted-in namespace, the webhook injects hardware discovery, dataset detection, and tracking labels. No changes to the user's manifests are required.

When the workload finishes, a postprocess Job compiles everything (hardware, datasets, model and training config, git provenance, Prometheus telemetry) into a signed, immutable `AIBOM` custom resource in the workload's namespace. To browse, filter, and compare AIBOMs, use the companion tools:

- [`oc-aibomrun`](https://github.com/gavinsan33/oc-aibomrun): a `kubectl`/`oc` plugin (`oc aibomrun list|describe|diff|compare|graph|export`). It also verifies the AIBOM's signature.
- [`aibom-console-plugin`](https://github.com/gavinsan33/aibom-console-plugin): an OpenShift web console plugin with list, detail, and compare views and telemetry charts.

**Full documentation lives on the [docs site](https://gavinsan33.github.io/project-aibom/aibom-operator/).** This README only covers what the project does and how to install it.

## How It Works

1. A namespace is opted in: with the operator, its admin creates an `AIBOMWorkloadNamespace`; with the Helm charts, a cluster-admin labels it `aibom.io/enabled=true` and installs the namespace chart there
2. Either way, the namespace gets the `aibom-scripts` ConfigMap and the RBAC the webhook and workloads need
3. A user submits a Job, JobSet, PyTorchJob, or RayJob (or any pod requesting a GPU: `nvidia.com/gpu`, MIG, `nvidia.com/gpu.shared` or `amd.com/gpu`) in that namespace
4. The API server calls the webhook, which injects an `aibom-discovery` init container (hardware snapshot), dataset detection hooks, a dataset-signing sidecar, and an `aibom.io/instrumented: "true"` label. The user's YAML is untouched
5. When the Job completes (or the pod is deleted, for long-running pods like KServe predictors), the watcher creates a postprocess Job that compiles and creates the `AIBOM`

The webhook always fails open (`failurePolicy: Ignore`): if the service is down or unreachable, pods are created normally, without an AIBOM. See [Troubleshooting](https://gavinsan33.github.io/project-aibom/aibom-operator/user-guide/troubleshooting/).

## Prerequisites

- OpenShift 4.17+, or Kubernetes 1.30+ with [cert-manager](https://cert-manager.io/) installed.
- Cluster-admin to install. With the operator, namespace admins enable their own namespaces after that.
- To build from source: Go 1.26+ and [`just`](https://github.com/casey/just) (`make install-just`)

## Setup

| Your cluster | Install |
|---|---|
| OpenShift | The operator, from OperatorHub. Namespace admins opt in with an `AIBOMWorkloadNamespace`. |
| Kubernetes, or working from source | The Helm charts, published to Quay as OCI artifacts. See [Installing with Helm](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/helm/). |
| Either, from Git | See [Installing with Argo CD](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/argocd/). |

### OpenShift

Install **Project AIBOM** from **Operators → OperatorHub** in the console with the defaults (suggested namespace `project-aibom`). That enables no namespaces: each one is opted in by one of its admins:

```bash
# 1. Enable a namespace
oc apply -n <namespace> -f - <<'YAML'
apiVersion: aibom.io/v1alpha1
kind: AIBOMWorkloadNamespace
metadata:
  name: default
YAML
oc get aibomns -n <namespace>   # READY should be True

# 2. Verify: submit a Job, then check the pod for the init container
oc get pod <pod-name> -n <namespace> -o jsonpath='{.spec.initContainers[*].name}'
# Should output: aibom-discovery
```

The operator keeps each enabled namespace in step with its version, so there's nothing to re-run on upgrade. See [Installing with OLM](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/olm/) for the command-line install.

### Kubernetes

```bash
# 1. Install the webhook
helm upgrade --install aibom-webhook oci://quay.io/project-aibom/aibom-webhook \
  -n project-aibom --create-namespace \
  --set prometheus.url=<prometheus-url>

# 2. Enable a workload namespace (it must already exist)
kubectl label namespace <namespace> aibom.io/enabled=true --overwrite
helm upgrade --install aibom-ns-<namespace> oci://quay.io/project-aibom/aibom-workload-namespace \
  -n <namespace>
```

Re-run step 2 whenever you upgrade; a stale `aibom-scripts` ConfigMap can fail pod startup in the namespace. The same charts work on OpenShift; see [Installing with Helm](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/helm/), including [Kubernetes without OpenShift](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/helm/#kubernetes-without-openshift) for the other differences.

Without a published chart, `just deploy`, `just deploy-buildconfig`, and `just setup-namespace` do the same from a checkout; see [Development](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/reference/development/).

### Reading AIBOMs

After a workload completes:

Preferred: the `oc aibomrun` plugin (install [`oc-aibomrun`](https://github.com/gavinsan33/oc-aibomrun) first; `aibomrun` is a plugin subcommand, not a built-in `oc` one), or the console plugin in the web UI:

```bash
# Requires the oc-aibomrun plugin
oc aibomrun list -n <namespace>
oc aibomrun describe <name> -n <namespace>
oc aibomrun export <name> -n <namespace> -o cyclonedx   # CycloneDX 1.6 JSON on stdout
```

Fallback, with no plugin needed (standard `oc`/`kubectl` on the `AIBOM` custom resource):

```bash
oc get aibomrun -n <namespace>
oc get aibomrun <name> -n <namespace> -o yaml
```

## Documentation

- [Getting Started](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/getting-started/): choose an install, cluster requirements, verify
- [Installing with OLM](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/olm/): the operator for OpenShift: install, enable namespaces, configuration, upgrades, uninstalling
- [Installing with Helm](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/helm/): the charts, for Kubernetes and working from source
- [Annotations](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/annotations/): optional `aibom.io/*` experiment metadata
- [Troubleshooting](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/user-guide/troubleshooting/)
- [Detected Fields](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/CAPABILITIES/): every field the pipeline can populate, and how
- [AIBOM Schema](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/reference/schema/): how AIBOMs are stored
- [Configuration](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/reference/configuration/): webhook flags and chart values
- [Development](https://gavinsan33.github.io/project-aibom/aibom-webhook-service/reference/development/): building, `just` recipes, publishing, repo layout
