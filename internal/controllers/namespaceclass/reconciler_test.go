package namespaceclass

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/BobbyHo/namespace-controller/internal/controllers/namespace"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func newTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = apiv1.AddToScheme(s)
	return s
}

// newTestReconciler wires up a Reconciler with a fake client and a buffered
// event channel. The channel is returned so tests can assert on signals sent.
func newTestReconciler(c client.Client, ch chan event.GenericEvent) *Reconciler {
	return &Reconciler{
		Client: c,
		Scheme: newTestScheme(),
		namespaceEventHandler: &namespace.EventHandler{
			Reconciliation: ch,
		},
	}
}

// reconcileOnce calls Reconcile and fails the test on any error.
func reconcileOnce(t *testing.T, r *Reconciler, name string) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: name},
	})
	if err != nil {
		t.Fatalf("reconcile returned unexpected error: %v", err)
	}
	return result
}

// getNamespaceClass fetches a NamespaceClass by name and fails the test if absent.
func getNamespaceClass(ctx context.Context, t *testing.T, c client.Client, name string) *apiv1.NamespaceClass {
	t.Helper()
	nc := &apiv1.NamespaceClass{}
	if err := c.Get(ctx, types.NamespacedName{Name: name}, nc); err != nil {
		t.Fatalf("failed to get NamespaceClass %q: %v", name, err)
	}
	return nc
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestReconcile_NotFound(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).Build()
	r := newTestReconciler(c, make(chan event.GenericEvent, 10))

	result := reconcileOnce(t, r, "my-class")

	if result.Requeue || result.RequeueAfter != 0 {
		t.Errorf("expected no requeue, got %+v", result)
	}
}

func TestReconcile_AddsFinalizer(t *testing.T) {
	ctx := context.Background()
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{Name: "my-class"},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc).
		WithStatusSubresource(&apiv1.NamespaceClass{}).
		Build()
	r := newTestReconciler(c, ch)

	reconcileOnce(t, r, "my-class")

	updated := getNamespaceClass(ctx, t, c, "my-class")
	if !controllerutil.ContainsFinalizer(updated, finalizer) {
		t.Errorf("expected finalizer %q to be present after reconcile", finalizer)
	}
}

func TestReconcile_FirstCreate_SignalsAndUpdatesStatus(t *testing.T) {
	ctx := context.Background()
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{Name: "my-class"},
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "my-ns",
			Labels: map[string]string{NamespaceClassLabel: "my-class"},
		},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc, ns).
		WithStatusSubresource(&apiv1.NamespaceClass{}).
		Build()
	r := newTestReconciler(c, ch)

	reconcileOnce(t, r, "my-class")

	// Referencing namespace should have been signalled.
	if len(ch) != 1 {
		t.Fatalf("expected 1 signal on the channel, got %d", len(ch))
	}
	sig := <-ch
	if sig.Object.GetName() != "my-ns" {
		t.Errorf("expected signal for namespace %q, got %q", "my-ns", sig.Object.GetName())
	}

	// ObservedResourceVersion must be set so the next reconcile skips the signal.
	updated := getNamespaceClass(ctx, t, c, "my-class")
	if updated.Status.ObservedResourceVersion == "" {
		t.Error("expected ObservedResourceVersion to be set after reconcile")
	}
}

func TestReconcile_SpecUnchanged_SkipsSignal(t *testing.T) {
	// Build the fake client with a NamespaceClass that already has a finalizer and
	// an ObservedResourceVersion matching its current ResourceVersion.
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "my-class",
			ResourceVersion: "1",
			Finalizers:      []string{finalizer},
		},
		Status: apiv1.NamespaceClassStatus{
			ObservedResourceVersion: "1",
		},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc).
		WithStatusSubresource(&apiv1.NamespaceClass{}).
		Build()
	r := newTestReconciler(c, ch)

	reconcileOnce(t, r, "my-class")

	if len(ch) > 0 {
		t.Errorf("expected no signal when spec is unchanged, got %d", len(ch))
	}
}

func TestReconcile_SpecChanged_SignalsReferencingNamespaces(t *testing.T) {
	ctx := context.Background()
	// Finalizer present but ObservedResourceVersion is stale (empty) → HasSpecChanged returns true.
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "my-class",
			Finalizers: []string{finalizer},
		},
	}
	ns1 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "ns-one",
			Labels: map[string]string{NamespaceClassLabel: "my-class"},
		},
	}
	ns2 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "ns-two",
			Labels: map[string]string{NamespaceClassLabel: "my-class"},
		},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc, ns1, ns2).
		WithStatusSubresource(&apiv1.NamespaceClass{}).
		Build()
	r := newTestReconciler(c, ch)

	reconcileOnce(t, r, "my-class")

	if len(ch) != 2 {
		t.Fatalf("expected 2 signals (one per referencing namespace), got %d", len(ch))
	}

	signalled := map[string]bool{}
	for i := 0; i < 2; i++ {
		sig := <-ch
		signalled[sig.Object.GetName()] = true
	}
	for _, name := range []string{"ns-one", "ns-two"} {
		if !signalled[name] {
			t.Errorf("expected signal for namespace %q", name)
		}
	}

	// ObservedResourceVersion must be updated.
	updated := getNamespaceClass(ctx, t, c, "my-class")
	if updated.Status.ObservedResourceVersion == "" {
		t.Error("expected ObservedResourceVersion to be set after reconcile")
	}
}

func TestReconcile_Delete_RemovesFinalizer(t *testing.T) {
	ctx := context.Background()
	now := metav1.Now()
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "my-class",
			Finalizers:        []string{finalizer},
			DeletionTimestamp: &now,
		},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc).
		Build()
	r := newTestReconciler(c, ch)

	reconcileOnce(t, r, "my-class")

	// After the finalizer is removed the fake client may garbage-collect the object.
	// Either outcome (deleted or finalizer absent) satisfies the assertion.
	updated := &apiv1.NamespaceClass{}
	err := c.Get(ctx, types.NamespacedName{Name: "my-class"}, updated)
	if err == nil && controllerutil.ContainsFinalizer(updated, finalizer) {
		t.Errorf("expected finalizer %q to be removed", finalizer)
	}
}

func TestReconcile_Delete_BlockedByReferencingNamespace(t *testing.T) {
	ctx := context.Background()
	now := metav1.Now()
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "my-class",
			Finalizers:        []string{finalizer},
			DeletionTimestamp: &now,
		},
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "my-ns",
			Labels: map[string]string{NamespaceClassLabel: "my-class"},
		},
	}
	ch := make(chan event.GenericEvent, 10)
	c := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(nc, ns).
		Build()
	r := newTestReconciler(c, ch)

	result := reconcileOnce(t, r, "my-class")

	if result.RequeueAfter != 30*time.Second {
		t.Errorf("expected RequeueAfter 30s, got %v", result.RequeueAfter)
	}

	// Finalizer must still be present — deletion is blocked.
	updated := getNamespaceClass(ctx, t, c, "my-class")
	if !controllerutil.ContainsFinalizer(updated, finalizer) {
		t.Errorf("expected finalizer %q to remain while namespace still references the class", finalizer)
	}
}
