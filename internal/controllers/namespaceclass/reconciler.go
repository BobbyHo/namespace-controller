package namespaceclass

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/BobbyHo/namespace-controller/internal/controllers/namespace"
	"github.com/BobbyHo/namespace-controller/internal/k8sutils"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

const (
	// NamespaceClassLabel is the label key Namespaces use to opt into a NamespaceClass.
	NamespaceClassLabel = "namespaceclass.bobbyho.io/name"

	// finalizer blocks deletion of a NamespaceClass while Namespaces still reference it.
	finalizer = "namespaceclass.bobbyho.io/finalizer"
)

// Reconciler reconciles NamespaceClass resources.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	namespaceEventHandler *namespace.EventHandler

	iteration uint64
}

// Reconcile reconciles a NamespaceClass object.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.iteration++
	l := ctrl.LoggerFrom(ctx).WithValues("namespaceclass", req.Name, "iteration", r.iteration)

	var nc apiv1.NamespaceClass
	if err := r.Get(ctx, req.NamespacedName, &nc); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !nc.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, &nc)
	}

	// On first creation the finalizer is absent. Add it and continue in the same
	// reconcile pass: the resulting Update only changes ObjectMeta (not spec), so
	// Generation is unchanged and the UpdateFunc predicate would drop that event,
	// meaning returning early here would prevent the Namespace controller from
	// ever being signalled for a fresh create.
	if !controllerutil.ContainsFinalizer(&nc, finalizer) {
		l.Info("namespaceclass created, adding finalizer")
		controllerutil.AddFinalizer(&nc, finalizer)
		if err := r.Update(ctx, &nc); err != nil {
			return ctrl.Result{}, fmt.Errorf("adding finalizer to %s: %w", nc.Name, err)
		}
	}

	if !k8sutils.HasSpecChanged(&nc, nc.Status.ObservedResourceVersion) {
		l.Info("namespaceclass spec unchanged, skipping signal")
		return ctrl.Result{}, nil
	}

	l.Info("namespaceclass created or updated, signalling namespace controller")
	if err := r.signalReferencingNamespaces(ctx, &nc); err != nil {
		// Returning a non-nil error causes the work queue to requeue with
		// exponential backoff (default: 5 ms base, doubles up to 1000 s).
		l.Error(err, "failed to signal referencing namespaces, will retry with backoff")
		return ctrl.Result{}, err
	}

	nc.Status.ObservedResourceVersion = nc.ResourceVersion
	if err := r.Status().Update(ctx, &nc); err != nil {
		l.Error(err, "failed to update observed resource version, will retry with backoff")
		return ctrl.Result{}, fmt.Errorf("updating observed resource version for %s: %w", nc.Name, err)
	}
	return ctrl.Result{}, nil
}

// reconcileDelete blocks deletion while any Namespace still carries the class label.
// Once all references are gone it removes the finalizer, allowing the API server to
// garbage-collect the object.
func (r *Reconciler) reconcileDelete(ctx context.Context, nc *apiv1.NamespaceClass) (ctrl.Result, error) {
	l := ctrl.LoggerFrom(ctx).WithValues("namespaceclass", nc.Name)

	var nsList corev1.NamespaceList
	if err := r.List(ctx, &nsList, client.MatchingLabels{NamespaceClassLabel: nc.Name}); err != nil {
		return ctrl.Result{}, fmt.Errorf("listing namespaces referencing %s: %w", nc.Name, err)
	}

	if len(nsList.Items) > 0 {
		names := make([]string, len(nsList.Items))
		for i, ns := range nsList.Items {
			names[i] = ns.Name
		}
		err := fmt.Errorf("cannot delete NamespaceClass %s: namespaces still reference it: %v", nc.Name, names)
		l.Error(err, "deletion blocked, will retry with backoff")
		return ctrl.Result{}, err
	}

	controllerutil.RemoveFinalizer(nc, finalizer)
	if err := r.Update(ctx, nc); err != nil {
		return ctrl.Result{}, fmt.Errorf("removing finalizer from %s: %w", nc.Name, err)
	}
	l.Info("namespaceclass finalizer removed, deletion proceeding")
	return ctrl.Result{}, nil
}

// signalReferencingNamespaces lists every Namespace that references nc and sends
// a GenericEvent for each one so the Namespace controller re-reconciles them.
func (r *Reconciler) signalReferencingNamespaces(ctx context.Context, nc *apiv1.NamespaceClass) error {
	var nsList corev1.NamespaceList
	if err := r.List(ctx, &nsList, client.MatchingLabels{NamespaceClassLabel: nc.Name}); err != nil {
		return fmt.Errorf("listing namespaces for class %s: %w", nc.Name, err)
	}
	for _, ns := range nsList.Items {
		r.namespaceEventHandler.SignalNamespace(ns.Name)
	}
	return nil
}

func (r *Reconciler) setupNamespaceClassWatcher(c controller.Controller, m manager.Manager) error {
	predicates := predicate.TypedFuncs[*apiv1.NamespaceClass]{
		CreateFunc: func(_ event.TypedCreateEvent[*apiv1.NamespaceClass]) bool {
			return true
		},
		// Only reconcile spec changes and deletion; ignore status-only updates.
		UpdateFunc: func(e event.TypedUpdateEvent[*apiv1.NamespaceClass]) bool {
			return e.ObjectOld.Generation != e.ObjectNew.Generation ||
				e.ObjectOld.DeletionTimestamp != e.ObjectNew.DeletionTimestamp
		},
		DeleteFunc: func(_ event.TypedDeleteEvent[*apiv1.NamespaceClass]) bool {
			// Fires only if the object was deleted without a finalizer.
			return true
		},
		GenericFunc: func(_ event.TypedGenericEvent[*apiv1.NamespaceClass]) bool {
			return true
		},
	}

	return c.Watch(
		source.Kind(m.GetCache(), &apiv1.NamespaceClass{},
			handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, nc *apiv1.NamespaceClass) []reconcile.Request {
				return []reconcile.Request{
					{NamespacedName: types.NamespacedName{Name: nc.Name}},
				}
			}),
			predicates,
		),
	)
}

// SetupWithManager registers the NamespaceClass controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, namespaceEventHandler *namespace.EventHandler) error {
	nscController, err := controller.New("namespaceclass-controller", mgr, controller.Options{Reconciler: r})
	if err != nil {
		return err
	}

	if err := r.setupNamespaceClassWatcher(nscController, mgr); err != nil {
		return err
	}

	r.namespaceEventHandler = namespaceEventHandler
	return nil
}
