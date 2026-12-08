# Installing from the Console

This walks through installing Project AIBOM from the OpenShift console and opting a namespace in. You need to be a cluster-admin for steps 1 to 3; step 4 only needs the `admin` role in the namespace. For the command-line install, configuration and uninstalling, see [Installing with OLM](olm.md).

## 1. Find the operator

Go to **Ecosystem → Software Catalog** (**Operators → OperatorHub** in older consoles), search for `aibom`, and click the **Project AIBOM** tile.

![Software Catalog search for aibom](../assets/olm-console/olm-guide-1.png){ .screenshot }

## 2. Start the install

Click **Install**. Keep the **alpha** channel and the latest version.

![Project AIBOM catalog page with the Install button](../assets/olm-console/olm-guide-2.png){ .screenshot }

## 3. Choose the install options

Keep the defaults: **All namespaces on the cluster** and the recommended namespace `aibom-operator`. Under **Console plugin** choose **Enable** to get the AIBOM views in the console, then click **Install** and wait until the operator shows as **Succeeded**.

![Install form with the console plugin enabled](../assets/olm-console/olm-guide-3.png){ .screenshot }

!!! note "Installing enables no namespaces"
    Right after install no namespace is instrumented and no pod is touched. A namespace is enabled only once it has an `AIBOMWorkloadNamespace`, which the next step creates.

## 4. Open the AIBOM Workload Namespace tab

Go to **Ecosystem → Installed Operators → Project AIBOM**, open the **AIBOM Workload Namespace** tab and click **Create AIBOMWorkloadNamespace**.

![Operator details page with the Create AIBOMWorkloadNamespace button](../assets/olm-console/olm-guide-4.png){ .screenshot }

## 5. Opt the namespace in

Select the namespace you want to track in the **Project** dropdown at the top. Keep the name `default`, leave **vllmMetrics** checked (uncheck it on a cluster without the Prometheus Operator), and click **Create**.

![Create AIBOMWorkloadNamespace form](../assets/olm-console/olm-guide-5.png){ .screenshot }

The namespace is enabled once `oc get aibomns -n YOUR-NAMESPACE` shows `READY` as `True`. From then on every Job run there gets an AIBOM; [verify it](getting-started.md#verify) with a test Job.
