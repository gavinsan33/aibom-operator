# Getting Started

## Choose an install

| Your cluster | Install | Who enables a namespace |
|---|---|---|
| OpenShift 4.17+ | **The operator**, from OperatorHub (below) | The namespace's own admin, by creating an `AIBOMWorkloadNamespace` |
| Kubernetes 1.30+, or working from source | [The Helm charts](helm.md) | A cluster-admin, by labeling the namespace and installing a chart there |

Either can be managed from Git; see [Installing with Argo CD](argocd.md). The rest of this page installs the operator on OpenShift.

## Cluster requirements

| Dependency | Needed for | Required? | Without it |
|------------|-----------|-----------|------------|
| [cert-manager](https://cert-manager.io/) | Issues and renews the webhook's TLS certificate outside OpenShift (Helm install) | Only off OpenShift | The webhook chart can't issue its certificate, so the API server can't call it. On OpenShift the built-in service-ca operator issues it instead; set `tls.provider=cert-manager` to use cert-manager there. |
| Pull access to the discovery image | The `aibom-discovery` init container | Yes | Instrumented pods fail to start. Fail-open does not cover this. See below. |
| Prometheus Operator CRDs (`monitoring.coreos.com/v1` `PodMonitor`) | Scraping a serving engine's `/metrics` (vLLM, TGI, SGLang, LMDeploy) for inference performance | Yes, unless serving metrics are skipped | With the operator, the namespace is still enabled and its status notes that serving metrics aren't scraped; set `spec.vllmMetrics: false` to drop the note. With Helm, the namespace chart install fails outright; skip it with `--set vllmMetrics.enabled=false`. |
| OpenShift user-workload monitoring (`enableUserWorkload: true`) | Scraping those PodMonitors on OpenShift | For inference telemetry on OpenShift | The PodMonitor is created but never scraped, so inference telemetry comes back empty with no error. Off by default; see [Troubleshooting](troubleshooting.md#inference-telemetry-is-empty-on-openshift). |
| A Prometheus API endpoint (`prometheus.url`, or `AIBOM_PROMETHEUS_URL` with the operator) | All telemetry queries | For telemetry | Telemetry comes back empty. On OpenShift it defaults to Thanos Querier in `openshift-monitoring`. Elsewhere it is empty until you set it. |
| Read access to Prometheus for the postprocess ServiceAccount | Letting postprocess read those metrics | For telemetry, if Prometheus checks the token | Telemetry comes back empty. On OpenShift the operator and the webhook chart both bind `cluster-monitoring-view`. If your account can't create it, skip it with `--set monitoringAccess.enabled=false` and have a cluster-admin create it once by hand ([Troubleshooting](troubleshooting.md)). Elsewhere bind it yourself. |
| NVIDIA GPU Operator with dcgm-exporter, pod mapping enabled | GPU utilization, memory and power series | For GPU telemetry | GPU metrics are missing. Without pod mapping the `exported_pod` label doesn't exist and the metrics are simply absent. |
| NVIDIA Container Toolkit and driver on GPU nodes | `nvidia-smi` in the `aibom-discovery` init container | For GPU hardware fields | GPU fields read "Not available". |
| OpenShift `image.openshift.io` API, or egress to the image's registry | Source commit from image labels | No | That source-detection tier is skipped. Without an `Image` object the labels are read from the registry, anonymously, so private images are skipped too. |

Telemetry is collected only for pods with a detected GPU.

Instrumented pods pull the discovery image, `quay.io/project-aibom/aibom-discovery` at the installed version: a small UBI image (about 230 MB) with `python3`, `bash`, `lscpu` and `lsblk`. If the cluster can't reach Quay, for example because it has no egress, point the install at a copy it can pull: with the operator, set `AIBOM_DISCOVERY_IMAGE` and `AIBOM_DATASET_SIDECAR_IMAGE` in its Subscription ([Configuration](olm.md#configuration)); with Helm, set `image.discovery.repository` and `image.discovery.tag`.

Supported workload types are Job, JobSet, PyTorchJob and RayJob, plus any pod that requests a GPU (`nvidia.com/gpu`, `nvidia.com/gpu.shared`, `nvidia.com/mig-*` or `amd.com/gpu`). The Kubeflow Training Operator (PyTorchJob), JobSet and KubeRay are needed only if you run those kinds.

## Install the operator

As a cluster-admin, in the OpenShift console:

1. Go to **Operators → OperatorHub** and search for **Project AIBOM**.
2. Click **Install**. Keep the defaults: installation mode **All namespaces on the cluster**, and the suggested namespace `project-aibom`.
3. Wait until **Operators → Installed Operators** shows the operator as **Succeeded**.

"All namespaces" is the set of namespaces the operator watches, and the only mode it supports. It doesn't enable any of them: after install, no namespace is instrumented until one is opted in, as below.

Or from the command line:

```bash
oc create namespace project-aibom
oc apply -f - <<'YAML'
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: aibom-operator
  namespace: project-aibom
spec: {}   # All namespaces mode: watches every namespace, enables none
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: aibom-operator
  namespace: project-aibom
spec:
  name: aibom-operator
  channel: alpha
  source: community-operators
  sourceNamespace: openshift-marketplace
YAML
oc get csv -n project-aibom -w   # until PHASE is Succeeded
```

## Enable a namespace

Namespaces are opted in one at a time. An admin of the namespace, not necessarily a cluster-admin, creates one `AIBOMWorkloadNamespace` named `default` in it:

```bash
oc apply -n <namespace> -f - <<'YAML'
apiVersion: aibom.io/v1alpha1
kind: AIBOMWorkloadNamespace
metadata:
  name: default
YAML
oc get aibomns -n <namespace>   # READY should be True
```

The operator sets up the namespace and keeps it in step with the installed version, so there's nothing to re-run on upgrade. To opt out, delete it. See [Installing with OLM](olm.md) for configuration, upgrades and uninstalling.

## Verify

Submit a Job in the namespace, then check the pod:

```bash
oc get pod <pod-name> -n <namespace> -o jsonpath='{.spec.initContainers[*].name}'
# Should output: aibom-discovery
```

When the Job completes, the AIBOM appears as a custom resource:

Preferred: the `oc aibomrun` plugin from [`oc-aibomrun`](https://github.com/gavinsan33/oc-aibomrun) (a plugin subcommand, not built into `oc`), or the console plugin in the web UI:

```bash
# Requires the oc-aibomrun plugin
oc aibomrun list -n <namespace>
```

Fallback, with no plugin needed:

```bash
oc get aibomrun -n <namespace>
```
