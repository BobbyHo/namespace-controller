package namespace_test

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/BobbyHo/namespace-controller/internal/controllers/namespace"
	"github.com/BobbyHo/namespace-controller/internal/networkpolicy"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func newScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = apiv1.AddToScheme(s)
	return s
}

func newReconciler(c client.Client) *namespace.Reconciler {
	return &namespace.Reconciler{
		Client: c,
		Scheme: newScheme(),
	}
}

func reconcileOnce(t *testing.T, r *namespace.Reconciler, name string) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: name},
	})
	if err != nil {
		t.Fatalf("reconcile returned unexpected error: %v", err)
	}
	return result
}

// testNamespace builds a Namespace with the given class label (empty string omits the label).
func testNamespace(name, className string) *corev1.Namespace {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			UID:  types.UID("uid-" + name),
		},
	}
	if className != "" {
		ns.Labels = map[string]string{namespace.NamespaceClassLabel: className}
	}
	return ns
}

// testClass builds a NamespaceClass with one ingress rule.
func testClass(name string) *apiv1.NamespaceClass {
	return &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: apiv1.NamespaceClassSpec{
			Security: &apiv1.SecuritySpec{
				NetworkRules: []apiv1.NetworkRule{
					{Ingress: []apiv1.CIDR{"10.0.0.0/8"}},
				},
			},
		},
	}
}

// managedPolicy returns a NetworkPolicy owned by a given class.
func managedPolicy(name, ns, className string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels:    map[string]string{networkpolicy.ManagedByClassLabel: className},
		},
	}
}

func getNetworkPolicy(ctx context.Context, t *testing.T, c client.Client, ns, name string) *networkingv1.NetworkPolicy {
	t.Helper()
	np := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, np); err != nil {
		t.Fatalf("expected NetworkPolicy %s/%s to exist: %v", ns, name, err)
	}
	return np
}

func assertPolicyAbsent(ctx context.Context, t *testing.T, c client.Client, ns, name string) {
	t.Helper()
	np := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, np); err == nil {
		t.Errorf("expected NetworkPolicy %s/%s to be absent, but it still exists", ns, name)
	}
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestReconcile_NamespaceNotFound(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(newScheme()).Build()
	r := newReconciler(c)

	result := reconcileOnce(t, r, "my-ns")

	if result.Requeue || result.RequeueAfter != 0 {
		t.Errorf("expected no requeue, got %+v", result)
	}
}

func TestReconcile_NamespaceTerminating_Skips(t *testing.T) {
	now := metav1.Now()
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "my-ns",
			DeletionTimestamp: &now,
			// Finalizer required so the fake client keeps the object alive.
			Finalizers: []string{"test"},
			Labels:     map[string]string{namespace.NamespaceClassLabel: "my-class"},
		},
	}
	nc := testClass("my-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, nc).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	// No NetworkPolicy should be created for a terminating namespace.
	assertPolicyAbsent(context.Background(), t, c, "my-ns", networkpolicy.PolicyName("my-class"))
}

func TestReconcile_ClassLabelAbsent_DeletesManagedPolicies(t *testing.T) {
	ctx := context.Background()
	// Namespace has no class label but a managed policy exists from a previous class.
	ns := testNamespace("my-ns", "")
	existing := managedPolicy(networkpolicy.PolicyName("old-class"), "my-ns", "old-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, existing).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	assertPolicyAbsent(ctx, t, c, "my-ns", networkpolicy.PolicyName("old-class"))
}

func TestReconcile_ClassLabelAbsent_PreservesUnmanagedPolicies(t *testing.T) {
	ctx := context.Background()
	ns := testNamespace("my-ns", "")
	unmanaged := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "user-policy", Namespace: "my-ns"},
	}
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, unmanaged).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	getNetworkPolicy(ctx, t, c, "my-ns", "user-policy")
}

func TestReconcile_NamespaceClassNotFound_Skips(t *testing.T) {
	// Namespace references a class that doesn't exist in the store.
	ns := testNamespace("my-ns", "missing-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns).Build()
	r := newReconciler(c)

	result := reconcileOnce(t, r, "my-ns")

	if result.Requeue || result.RequeueAfter != 0 {
		t.Errorf("expected no requeue, got %+v", result)
	}
	// No policy should be created when the class is missing.
	assertPolicyAbsent(context.Background(), t, c, "my-ns", networkpolicy.PolicyName("missing-class"))
}

func TestReconcile_CreatesNetworkPolicy(t *testing.T) {
	ctx := context.Background()
	ns := testNamespace("my-ns", "my-class")
	nc := testClass("my-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, nc).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	np := getNetworkPolicy(ctx, t, c, "my-ns", networkpolicy.PolicyName("my-class"))

	// Label
	if np.Labels[networkpolicy.ManagedByClassLabel] != "my-class" {
		t.Errorf("expected label %s=my-class, got %v", networkpolicy.ManagedByClassLabel, np.Labels)
	}

	// Owner reference points to the Namespace.
	if len(np.OwnerReferences) != 1 {
		t.Fatalf("expected 1 owner reference, got %d", len(np.OwnerReferences))
	}
	ref := np.OwnerReferences[0]
	if ref.Kind != "Namespace" || ref.Name != "my-ns" || ref.UID != ns.UID {
		t.Errorf("unexpected owner reference: %+v", ref)
	}

	// Spec: one ingress rule from the class definition.
	if len(np.Spec.Ingress) != 1 {
		t.Fatalf("expected 1 ingress rule, got %d", len(np.Spec.Ingress))
	}
	if len(np.Spec.Ingress[0].From) != 1 || np.Spec.Ingress[0].From[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Errorf("unexpected ingress rule: %+v", np.Spec.Ingress[0])
	}
}

func TestReconcile_UpdatesNetworkPolicyOnSpecChange(t *testing.T) {
	ctx := context.Background()
	ns := testNamespace("my-ns", "my-class")
	nc := testClass("my-class")

	// Pre-existing policy with an outdated (empty) spec.
	stalePolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      networkpolicy.PolicyName("my-class"),
			Namespace: "my-ns",
			Labels:    map[string]string{networkpolicy.ManagedByClassLabel: "my-class"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, nc, stalePolicy).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	np := getNetworkPolicy(ctx, t, c, "my-ns", networkpolicy.PolicyName("my-class"))
	if len(np.Spec.Ingress) != 1 {
		t.Errorf("expected stale policy spec to be updated with 1 ingress rule, got %d", len(np.Spec.Ingress))
	}
}

func TestReconcile_SwitchesClass_DeletesStaleCreatesNew(t *testing.T) {
	ctx := context.Background()
	// Namespace has been re-labelled from old-class to new-class.
	ns := testNamespace("my-ns", "new-class")
	oldClass := testClass("old-class")
	newClass := testClass("new-class")
	stalePolicy := managedPolicy(networkpolicy.PolicyName("old-class"), "my-ns", "old-class")

	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(ns, oldClass, newClass, stalePolicy).Build()
	r := newReconciler(c)

	reconcileOnce(t, r, "my-ns")

	// Old policy is gone.
	assertPolicyAbsent(ctx, t, c, "my-ns", networkpolicy.PolicyName("old-class"))

	// New policy exists.
	getNetworkPolicy(ctx, t, c, "my-ns", networkpolicy.PolicyName("new-class"))
}
