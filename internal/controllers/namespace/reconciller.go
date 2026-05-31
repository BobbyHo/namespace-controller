package namespace

import (
	"context"
	"fmt"
	"reflect"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	logutil "github.com/BobbyHo/namespace-controller/internal/log"
	"github.com/BobbyHo/namespace-controller/internal/networkpolicy"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

const (
	// NamespaceClassLabel is the label key Namespaces use to opt into a NamespaceClass.
	NamespaceClassLabel = "namespaceclass.bobbyho.io/name"
)

// Reconciler reconciles Namespace objects.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	iteration uint64
}

// Reconcile reconciles a Namespace: creates or updates the NetworkPolicy derived
// from its NamespaceClass, or cleans up if the class label is removed.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.iteration++
	l := ctrl.LoggerFrom(ctx).WithValues("namespace", req.Name, "iteration", r.iteration)

	var ns corev1.Namespace
	if err := r.Get(ctx, req.NamespacedName, &ns); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !ns.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	className := ns.Labels[NamespaceClassLabel]
	if className == "" {
		l.Info("class label absent or removed, deleting managed network policies")
		if err := networkpolicy.DeleteAll(ctx, r.Client, req.Name); err != nil {
			l.Error(err, "failed to delete managed network policies, will retry with backoff")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	var nc apiv1.NamespaceClass
	if err := r.Get(ctx, types.NamespacedName{Name: className}, &nc); err != nil {
		if apierrors.IsNotFound(err) {
			l.Info("referenced NamespaceClass not found", "class", className)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("getting NamespaceClass %s: %w", className, err)
	}

	l.Info("reconciling network policies", "class", className)

	warnAmbiguousCIDRs(l, &nc)

	// Delete stale NetworkPolicies left behind from a previous class before applying the new one.
	if err := networkpolicy.DeleteStale(ctx, r.Client, req.Name, className); err != nil {
		l.Error(err, "failed to delete stale network policies, will retry with backoff")
		return ctrl.Result{}, err
	}

	desired := networkpolicy.Build(&ns, &nc)
	if err := networkpolicy.Apply(ctx, r.Client, desired); err != nil {
		if apierrors.IsConflict(err) {
			l.Info("conflict applying network policy, requeueing", "reason", err.Error())
			return ctrl.Result{Requeue: true}, nil
		}
		l.Error(err, "failed to apply network policy, will retry with backoff")
		return ctrl.Result{}, err
	}

	l.Info("network policies reconciled successfully", "class", className)
	return ctrl.Result{}, nil
}

// warnAmbiguousCIDRs logs a warning for every CIDR in the class that has host
// bits set (e.g. "192.168.1.1/24"). The API server and net.ParseCIDR both accept
// these silently, but the effective network address differs from what was written,
// which is almost always a misconfiguration.
func warnAmbiguousCIDRs(l logr.Logger, nc *apiv1.NamespaceClass) {
	if nc.Spec.Security == nil {
		return
	}
	for i, rule := range nc.Spec.Security.NetworkRules {
		for _, cidr := range rule.Ingress {
			if cidr.HasHostBits() {
				logutil.Warn(l, "CIDR has host bits set; effective network address differs from written value",
					"cidr", string(cidr), "direction", "ingress", "ruleIndex", i)
			}
		}
		for _, cidr := range rule.Egress {
			if cidr.HasHostBits() {
				logutil.Warn(l, "CIDR has host bits set; effective network address differs from written value",
					"cidr", string(cidr), "direction", "egress", "ruleIndex", i)
			}
		}
	}
}

func (r *Reconciler) setupNamespaceWatcher(c controller.Controller, mgr ctrl.Manager) error {
	predicates := predicate.TypedFuncs[*corev1.Namespace]{
		CreateFunc: func(e event.TypedCreateEvent[*corev1.Namespace]) bool {
			val, ok := e.Object.GetLabels()[NamespaceClassLabel]
			return ok && val != ""
		},
		UpdateFunc: func(e event.TypedUpdateEvent[*corev1.Namespace]) bool {
			oldVal := e.ObjectOld.GetLabels()[NamespaceClassLabel]
			newVal := e.ObjectNew.GetLabels()[NamespaceClassLabel]
			// Reconcile whenever the class label changes: added, removed, or switched.
			return oldVal != newVal
		},
		DeleteFunc: func(_ event.TypedDeleteEvent[*corev1.Namespace]) bool {
			return false
		},
		GenericFunc: func(_ event.TypedGenericEvent[*corev1.Namespace]) bool {
			return true
		},
	}

	return c.Watch(
		source.Kind(mgr.GetCache(), &corev1.Namespace{},
			handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, ns *corev1.Namespace) []reconcile.Request {
				return []reconcile.Request{
					{NamespacedName: types.NamespacedName{Name: ns.Name}},
				}
			}),
			predicates,
		),
	)
}

// setupNetworkPolicyWatcher watches managed NetworkPolicies and requeues the owning
// Namespace whenever one is created with the ManagedByClassLabel, or when an existing
// one loses that label, or when its labels/spec drift from the desired state.
//
// handler.EnqueueRequestForOwner cannot be used here because Namespace is cluster-scoped
// and Kubernetes prohibits namespaced resources from declaring a cluster-scoped owner.
// Instead, TypedEnqueueRequestsFromMapFunc maps np.GetNamespace() → the Namespace request,
// which achieves the same reconcile trigger.
func (r *Reconciler) setupNetworkPolicyWatcher(c controller.Controller, mgr ctrl.Manager) error {
	predicates := predicate.TypedFuncs[*networkingv1.NetworkPolicy]{
		CreateFunc: func(e event.TypedCreateEvent[*networkingv1.NetworkPolicy]) bool {
			_, ok := e.Object.GetLabels()[networkpolicy.ManagedByClassLabel]
			return ok
		},
		UpdateFunc: func(e event.TypedUpdateEvent[*networkingv1.NetworkPolicy]) bool {
			_, oldHasLabel := e.ObjectOld.GetLabels()[networkpolicy.ManagedByClassLabel]
			_, newHasLabel := e.ObjectNew.GetLabels()[networkpolicy.ManagedByClassLabel]
			// Label was removed from a previously-managed policy — clean up.
			if oldHasLabel && !newHasLabel {
				return true
			}
			// Drift in labels or spec on a managed policy — reconcile to restore desired state.
			if !reflect.DeepEqual(e.ObjectOld.GetLabels(), e.ObjectNew.GetLabels()) {
				return true
			}
			return !reflect.DeepEqual(e.ObjectOld.Spec, e.ObjectNew.Spec)
		},
		DeleteFunc: func(e event.TypedDeleteEvent[*networkingv1.NetworkPolicy]) bool {
			// Requeue if a managed policy was deleted externally so we can recreate it.
			_, ok := e.Object.GetLabels()[networkpolicy.ManagedByClassLabel]
			return ok
		},
		GenericFunc: func(_ event.TypedGenericEvent[*networkingv1.NetworkPolicy]) bool {
			return false
		},
	}

	return c.Watch(
		source.Kind(mgr.GetCache(), &networkingv1.NetworkPolicy{},
			handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, np *networkingv1.NetworkPolicy) []reconcile.Request {
				// The NetworkPolicy lives in namespace "foo"; the Namespace object is also named "foo".
				return []reconcile.Request{
					{NamespacedName: types.NamespacedName{Name: np.GetNamespace()}},
				}
			}),
			predicates,
		),
	)
}

// SetupWithManager registers the Namespace controller with the Manager and wires
// the generic event channel through which the NamespaceClass controller signals
// that a class definition has changed.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, eventHandler *EventHandler) error {
	nsController, err := controller.New("namespace-controller", mgr, controller.Options{Reconciler: r})
	if err != nil {
		return err
	}

	if err := r.setupNamespaceWatcher(nsController, mgr); err != nil {
		return err
	}

	if err := r.setupNetworkPolicyWatcher(nsController, mgr); err != nil {
		return err
	}

	// Create the channel the NamespaceClass controller uses to signal this controller,
	// then hand it to the EventHandler so the NamespaceClass reconciler can send on it.
	nsClassEvents := make(chan event.GenericEvent)
	eventHandler.Reconciliation = nsClassEvents

	return nsController.Watch(
		source.Channel[client.Object](nsClassEvents,
			handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
				return []reconcile.Request{
					{NamespacedName: types.NamespacedName{Name: obj.GetName()}},
				}
			}),
		),
	)
}
