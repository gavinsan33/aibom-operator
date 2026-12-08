# Development and Publishing

Building from source, alternative deploy recipes, image/chart publishing, and repository layout.

## Deploying with `just` recipes

There are three ways to get images into the cluster — pick whichever fits:

| Situation | Recipe |
|---|---|
| Default — `.github/workflows/images.yml` already builds the images on every push to `main` | `just deploy` |
| No egress to quay.io, or no external registry account | `just deploy-buildconfig` (in-cluster OpenShift BuildConfig) |
| Iterating locally, don't want to wait on Quay or a git push | `just deploy-local --repo=<repo>` |

The recipes target OpenShift: they call `oc` and impersonate `system:admin`. Set `AIBOM_PLATFORM=kubernetes` to use `kubectl` with your own credentials instead. `just deploy-buildconfig` works only on OpenShift.

If your account doesn't have cluster-scoped permission to create/patch CRDs, pass `--skip-crds` to any of the three; the `AIBOM` and `AIBOMTelemetry` CRDs and the `aibom-operator` namespace must then already exist (created once via `oc apply -f charts/aibom-webhook/crds/aibom-crd.yaml` and `oc create namespace aibom-operator`).

```bash
# Default: pull whatever images.yml most recently built and pushed
just deploy

# Pin to an immutable SHA tag instead of the mutable "latest" Quay keeps overwriting
just deploy --version=<sha>

# Point at a different quay.io org/user than the values.yaml default
just deploy --repo=quay.io/<your-org>

# Or, build the images in-cluster from source instead (no quay.io dependency)
just deploy-buildconfig

# Roll back: rebuilds and redeploys that exact historical commit
just deploy-buildconfig --version=<older-sha>

# Or, build locally and push to quay.io yourself — for iterating without
# waiting on a CI build or pushing a commit
just deploy-local --repo=quay.io/<your-org>

# Set up a workload namespace (label, image pull access, scripts ConfigMap)
just setup-namespace --namespace=my-ai-workloads

# Verify: submit a Job, check the pod for the init container
oc get pod <pod-name> -n my-ai-workloads -o jsonpath='{.spec.initContainers[*].name}'
# Should output: aibom-discovery

# Check dataset detector env vars
oc get pod <pod-name> -n my-ai-workloads -o jsonpath='{.spec.containers[0].env[*].name}'
# Should include: AIBOM_DATASET_DETECT AIBOM_DATASET_OUTPUT POD_NAME POD_NAMESPACE PYTHONPATH
```

To remove a workload namespace's setup: `just uninstall-namespace --namespace=<ns>` (runs `helm uninstall aibom-ns-<ns>` and removes the `aibom.io/enabled` label, after a confirmation prompt).

To remove the deployment: `just undeploy` (runs `helm uninstall aibom-webhook`, after a confirmation prompt). Helm installs CRDs once but never upgrades or removes them automatically, so `just deploy`/`deploy-buildconfig`/`deploy-local` each explicitly `oc apply -f charts/aibom-webhook/crds/aibom-crd.yaml` before the `helm upgrade --install` step (skipped along with everything else cluster-scoped when `--skip-crds` is passed — see that flag's own note above). `helm uninstall` still leaves the CRD (and any AIBOM custom resources) in place regardless.

## Image builds

`.github/workflows/images.yml` rebuilds the three images (`aibom-operator`, `aibom-postprocess`, `aibom-discovery`) on every push to `main` and pushes them to `quay.io/project-aibom` as `latest` and `<short-sha>`. `just deploy` with no arguments deploys `latest`, and `--version=<sha>` deploys or rolls back to a specific commit's build. It uses the same Quay robot secrets as the release workflow (see below). Quay's own GitHub build triggers aren't used: GitHub rejects the deploy key they generate as too short.

## Releases and chart publishing

**Releases.** Push a `vX.Y.Z` tag. `.github/workflows/release.yml` builds the three images as `quay.io/project-aibom/aibom-operator:X.Y.Z`, `.../aibom-postprocess:X.Y.Z` and `.../aibom-discovery:X.Y.Z`, then runs `just chart-push --version=X.Y.Z`, which packages both charts with `version` and `appVersion` set to `X.Y.Z` (embedding `scripts/aibom-scripts/*.py` into the workload-namespace chart so it doesn't need `--set-file`) and pushes them to `oci://quay.io/project-aibom`, then attaches both chart tarballs to a GitHub release for the tag. The workflow fails before pushing anything if an image tag already exists, and `chart-push --version` refuses a chart version that's already published, so a release is only ever pushed once. The `version` in both `Chart.yaml` files is unused and never needs bumping.

**Dev builds.** `.github/workflows/chart-publish.yml` runs `just chart-push` on every push to `main` that touches `charts/aibom-webhook/**`, `charts/aibom-workload-namespace/**` or `scripts/aibom-scripts/**`. It publishes a dev build versioned from the latest release tag: the next patch, the commits since the tag and the SHA (e.g. `0.1.1-dev.5.gabc1234` five commits after `v0.1.0`, `-dirty`-suffixed for an uncommitted tree). Newer builds sort higher, and all sort below the next release. Their images are `latest`, built by `images.yml`. The hyphen makes it a SemVer prerelease, so `helm install` with no `--version` skips it. Run `just chart-push` by hand the same way, after `helm registry login quay.io`.

**One-time setup.** Create a Quay robot account with push access to the three image repos and the two chart repos (used by all three workflows), and add its username and token as the `QUAY_ROBOT_USERNAME`/`QUAY_ROBOT_TOKEN` repo secrets (Settings → Secrets and variables → Actions). Make all five repos public, or arrange pull credentials, so installs can pull anonymously.

## Publishing the operator to OperatorHub

Each release also publishes the OLM bundle: `release.yml` runs `just bundle --version=X.Y.Z`, which stamps the version and image tags into a copy of `bundle/` under `dist/bundle` and validates it, before any image is pushed, then pushes it as `quay.io/project-aibom/aibom-operator-bundle:X.Y.Z` and attaches the directory to the GitHub release as `aibom-operator-bundle-X.Y.Z.tgz`. The Quay robot needs push access to that repo too. `test.yml` validates `bundle/` on every push and pull request.

OpenShift's Community Operators catalog is built from [redhat-openshift-ecosystem/community-operators-prod](https://github.com/redhat-openshift-ecosystem/community-operators-prod), as a file-based catalog. To submit a release:

1. In your clone of your fork of that repository, run `just olm-submit --version=X.Y.Z --into=<clone>` from this repository. It takes the bundle from the release, validates it, and writes `operators/aibom-operator/X.Y.Z/` with a `release-config.yaml` that adds it to the `alpha` channel, replacing the newest version already submitted. On the first submission it also writes `ci.yaml` and `catalog-templates/basic.yaml` from `olm/`, and the pipeline's FBC `Makefile`. It doesn't commit or push; it prints the commands. Without `--into` it writes to `dist/community-operators` for looking over, and `--from=dist/bundle` submits a local `just bundle --version=X.Y.Z` build instead.
2. Commit with a DCO sign-off (`git commit -s`, with your real name, matching the author), push, and open a pull request with one version in it. Their pipeline lints and installs the bundle on OpenShift.
3. The first pull request is reviewed by a maintainer. After that, a pull request from someone listed in `reviewers` in `olm/ci.yaml` merges automatically once the pipeline passes.
4. Merging publishes the bundle; the pipeline then opens a second pull request adding it to the catalog templates, which puts it in OperatorHub once that merges and the catalogs are rebuilt.

`olm/ci.yaml` maps the template to the OpenShift versions the operator supports (4.17 and later); add new versions there and in the submitted copy as they ship.

## Local testing (without a cluster)

```bash
# Start the server
just run

# In another terminal, send a test admission review
curl -sk -X POST https://localhost:8443/mutate \
  -H "Content-Type: application/json" \
  -d '{
    "apiVersion": "admission.k8s.io/v1",
    "kind": "AdmissionReview",
    "request": {
      "uid": "test",
      "resource": {"group": "", "version": "v1", "resource": "pods"},
      "object": {
        "apiVersion": "v1",
        "kind": "Pod",
        "metadata": {
          "name": "test-pod",
          "namespace": "default",
          "ownerReferences": [{"kind": "Job", "name": "my-job", "apiVersion": "batch/v1", "uid": "abc"}]
        },
        "spec": {
          "containers": [{"name": "train", "image": "pytorch:latest"}]
        }
      }
    }
  }'

# Health check
curl -sk https://localhost:8443/healthz
```

## Project Structure

```
cmd/webhook/main.go                # Entrypoint: TLS, HTTP server, watcher, graceful shutdown
internal/
  webhook/
    handler.go                      # AdmissionReview HTTP handler
    mutator.go                      # Pod matching + JSON patch construction
    handler_test.go                 # Unit tests
  watcher/
    watcher.go                      # Job completion watcher + postprocess Job creation
    watcher_test.go                 # Unit tests
  config/config.go                  # Configuration struct
  aibomdata/aibomdata.go            # Shared postprocess Job/ConfigMap naming convention
postprocess/
  postprocess.py                    # AIBOM compiler; creates the AIBOM CR directly (runs in postprocess Job)
  Dockerfile                        # Postprocess container image; also COPYs in scripts/aibom-scripts/k8s_api.py
charts/
  aibom-webhook/                    # Cluster-level install: namespace, CRD, RBAC, certs, Deployment/Service,
    crds/aibom-crd.yaml               # webhook config, OpenShift BuildConfig/ImageStream (just deploy/undeploy)
    templates/
      serviceaccount.yaml
      clusterrole.yaml
      clusterrolebinding.yaml
      certificates.yaml             # cert-manager Issuer + Certificate (off OpenShift; service-ca on it)
      deployment.yaml                # Deployment + Service
      webhook-configuration.yaml
      build.yaml                    # OpenShift BuildConfig + ImageStream
  aibom-workload-namespace/         # Per-namespace install: RBAC + scripts ConfigMap (just setup-namespace)
    templates/
      rbac.yaml
      signing.yaml                   # HMAC keys + the watcher's read access to them
      webhook-access.yaml            # the webhook's writes in this namespace
      scripts-configmap.yaml
      monitoring.yaml                # serving-engine PodMonitor
scripts/
  generate-certs.sh                 # Self-signed TLS cert generation for local dev only (cluster deploy uses service-ca or cert-manager)
  remote-build-sha.sh                # Resolves the short SHA `just deploy`'s --version defaults to (justfile helper)
  aibom-scripts/
    generate_snapshot.py             # Hardware discovery script (from coldpress)
    runtime_detector.py               # Dataset detection + training runtime hooks (from coldpress)
    k8s_api.py                       # Stdlib-only in-cluster REST client shared by these scripts
    dataset_sidecar.py               # Signs + publishes dataset detection data from outside the app container
examples/
  vllm-inference.yaml               # Example JobSet: vLLM server + guidellm benchmark
  vllm-inference-rhoai.yaml         # Same model via a RHOAI/KServe InferenceService
  granite-lora-finetune.yaml        # Example Job: single-GPU LoRA fine-tuning via trl sft
  granite-lora-finetune-multigpu.yaml  # Same, but 2 GPUs via trl's --num_processes passthrough
  granite-lora-finetune-raw-trainer.yaml  # Same, but via raw transformers.Trainer + peft.LoraConfig (no CLI at all)
tests/
  postprocess/test_postprocess.py   # Unit tests for postprocess.py's CLI-arg detectors and compile_aibom
  aibom_scripts/                    # Unit tests for runtime_detector.py's hooks (fake torch/datasets/transformers/peft modules)
pyproject.toml                      # pytest config (pythonpath into postprocess/ and scripts/aibom-scripts/)
requirements-dev.txt                # Test-only deps (pytest, pyyaml, cryptography, rfc8785) — production scripts stay dependency-free
Dockerfile                          # Multi-stage build (UBI micro)
justfile                            # Build, test, deploy recipes (just test, just test go, just test python)
Makefile                            # Bootstrap only: `make install-just` installs the just task runner
```
