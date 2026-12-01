// Package operator is the OLM install's controller. It sets up what OLM's
// bundle format can't ship (the MutatingWebhookConfiguration, the admission
// NetworkPolicy, the cluster-monitoring-view binding) and turns each
// AIBOMWorkloadNamespace into the objects the aibom-workload-namespace chart
// creates in a Helm install, so a namespace owner can opt in without a
// cluster-admin.
//
// It runs as its own ServiceAccount, not the webhook's: it creates
// RoleBindings and labels namespaces cluster-wide, which the webhook's
// deliberately read-only ClusterRole (#148) must not be able to do.
// Per-namespace permissions are RoleBindings to fixed ClusterRoles shipped in
// the bundle, so this identity needs only `bind` on those names, not
// `escalate` or the permissions themselves.
package operator

import (
	"context"
	"fmt"
	"log"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
)

const (
	// CRName is the only name an AIBOMWorkloadNamespace may have (the CRD
	// enforces it), so a namespace has at most one.
	CRName = "default"
	// Finalizer holds the AIBOMWorkloadNamespace until its namespace is opted
	// out and our Job and Pod finalizers there are released.
	Finalizer    = "aibom.io/workload-namespace"
	fieldManager = "aibom-operator"

	webhookName       = "aibom-webhook"
	webhookSA         = "aibom-webhook"
	postprocessSA     = "aibom-postprocess"
	enabledLabel      = "aibom.io/enabled"
	managedByLabel    = "app.kubernetes.io/managed-by"
	scriptsConfigMap  = "aibom-scripts"
	podMonitorName    = "aibom-vllm-metrics"
	resyncPeriod      = 10 * time.Minute
	monitoringBinding = "aibom-postprocess-monitoring-view"
	// SystemClusterRole holds the webhook's permissions in its own namespace.
	SystemClusterRole = "aibom-system-webhook"
)

var (
	GVR           = schema.GroupVersionResource{Group: "aibom.io", Version: "v1alpha1", Resource: "aibomworkloadnamespaces"}
	podMonitorGVR = schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: "v1", Resource: "podmonitors"}
)

type Operator struct {
	Kube            kubernetes.Interface
	Dynamic         dynamic.Interface
	SystemNamespace string
	// NoConsolePlugin skips registering the console plugin (--console-plugin=false).
	NoConsolePlugin bool

	consolePluginNoted bool
}

// Run sets up the cluster-wide objects, then reconciles AIBOMWorkloadNamespaces
// until ctx is done. A bootstrap failure is returned, so the pod restarts with
// backoff instead of running with no webhook registered.
//
// ponytail: one worker and no leader election, so run one replica; owned
// objects aren't watched, the resync repairs drift within resyncPeriod (the
// first bootstrap repeats on the same period).
func (o *Operator) Run(ctx context.Context) error {
	if err := o.bootstrap(ctx); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	go wait.UntilWithContext(ctx, func(ctx context.Context) {
		if err := o.bootstrap(ctx); err != nil {
			log.Printf("operator: bootstrap: %v", err)
		}
	}, resyncPeriod)

	factory := dynamicinformer.NewDynamicSharedInformerFactory(o.Dynamic, resyncPeriod)
	informer := factory.ForResource(GVR)
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]())
	enqueue := func(obj any) {
		if key, err := cache.DeletionHandlingMetaNamespaceKeyFunc(obj); err == nil {
			queue.Add(key)
		}
	}
	if _, err := informer.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    enqueue,
		UpdateFunc: func(_, obj any) { enqueue(obj) },
		DeleteFunc: enqueue,
	}); err != nil {
		return err
	}
	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), informer.Informer().HasSynced) {
		return ctx.Err()
	}
	go func() { <-ctx.Done(); queue.ShutDown() }()
	log.Printf("operator: reconciling AIBOMWorkloadNamespaces")

	for {
		key, quit := queue.Get()
		if quit {
			return nil
		}
		err := o.reconcileKey(ctx, informer.Lister(), key)
		if err != nil {
			// A conflict only means the cached copy was older than our own
			// last write (each finalizer or status update requeues the
			// object); the retry reads the current one.
			if !apierrors.IsConflict(err) {
				log.Printf("operator: %s: %v", key, err)
			}
			queue.AddRateLimited(key)
		} else {
			queue.Forget(key)
		}
		queue.Done(key)
	}
}

func (o *Operator) reconcileKey(ctx context.Context, lister cache.GenericLister, key string) error {
	ns, name, err := cache.SplitMetaNamespaceKey(key)
	if err != nil {
		return nil
	}
	obj, err := lister.ByNamespace(ns).Get(name)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return o.Reconcile(ctx, obj.(*unstructured.Unstructured).DeepCopy())
}
