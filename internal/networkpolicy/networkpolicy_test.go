package networkpolicy_test

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/BobbyHo/namespace-controller/internal/networkpolicy"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

func newScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	return s
}

// managedPolicy returns a NetworkPolicy labelled with ManagedByClassLabel set to className.
func managedPolicy(name, namespace, className string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    map[string]string{networkpolicy.ManagedByClassLabel: className},
		},
	}
}

// testNamespace returns a Namespace with a fixed UID for use across tests.
func testNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			UID:  types.UID("test-uid-1234"),
		},
	}
}

// testClass builds a NamespaceClass with the given name and optional security rules.
func testClass(name string, rules ...apiv1.NetworkRule) *apiv1.NamespaceClass {
	nc := &apiv1.NamespaceClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}
	if len(rules) > 0 {
		nc.Spec.Security = &apiv1.SecuritySpec{NetworkRules: rules}
	}
	return nc
}

func TestBuild_NameAndNamespace(t *testing.T) {
	np := networkpolicy.Build(testNamespace("my-ns"), testClass("my-class"))

	if np.Name != "namespaceclass-my-class" {
		t.Errorf("expected name %q, got %q", "namespaceclass-my-class", np.Name)
	}
	if np.Namespace != "my-ns" {
		t.Errorf("expected namespace %q, got %q", "my-ns", np.Namespace)
	}
}

func TestBuild_ManagedByLabel(t *testing.T) {
	np := networkpolicy.Build(testNamespace("my-ns"), testClass("my-class"))

	val, ok := np.Labels[networkpolicy.ManagedByClassLabel]
	if !ok {
		t.Fatalf("expected label %q to be present", networkpolicy.ManagedByClassLabel)
	}
	if val != "my-class" {
		t.Errorf("expected label value %q, got %q", "my-class", val)
	}
}

func TestBuild_OwnerReference(t *testing.T) {
	ns := testNamespace("my-ns")
	np := networkpolicy.Build(ns, testClass("my-class"))

	if len(np.OwnerReferences) != 1 {
		t.Fatalf("expected 1 owner reference, got %d", len(np.OwnerReferences))
	}
	ref := np.OwnerReferences[0]

	if ref.APIVersion != "v1" {
		t.Errorf("expected APIVersion %q, got %q", "v1", ref.APIVersion)
	}
	if ref.Kind != "Namespace" {
		t.Errorf("expected Kind %q, got %q", "Namespace", ref.Kind)
	}
	if ref.Name != ns.Name {
		t.Errorf("expected owner Name %q, got %q", ns.Name, ref.Name)
	}
	if ref.UID != ns.UID {
		t.Errorf("expected owner UID %q, got %q", ns.UID, ref.UID)
	}
	if ref.Controller == nil || !*ref.Controller {
		t.Error("expected Controller to be true")
	}
}

func TestBuild_EmptyPodSelector(t *testing.T) {
	np := networkpolicy.Build(testNamespace("my-ns"), testClass("my-class"))

	if np.Spec.PodSelector.MatchLabels != nil || np.Spec.PodSelector.MatchExpressions != nil {
		t.Errorf("expected empty PodSelector (applies to all pods), got %+v", np.Spec.PodSelector)
	}
}

func TestBuild_NoSecuritySpec(t *testing.T) {
	np := networkpolicy.Build(testNamespace("my-ns"), testClass("my-class"))

	if len(np.Spec.Ingress) != 0 {
		t.Errorf("expected no ingress rules, got %d", len(np.Spec.Ingress))
	}
	if len(np.Spec.Egress) != 0 {
		t.Errorf("expected no egress rules, got %d", len(np.Spec.Egress))
	}
	if len(np.Spec.PolicyTypes) != 0 {
		t.Errorf("expected no PolicyTypes, got %v", np.Spec.PolicyTypes)
	}
}

func TestBuild_IngressOnly(t *testing.T) {
	nc := testClass("my-class", apiv1.NetworkRule{
		Ingress: []apiv1.CIDR{"10.0.0.0/8", "192.168.0.0/16"},
	})
	np := networkpolicy.Build(testNamespace("my-ns"), nc)

	if len(np.Spec.Ingress) != 1 {
		t.Fatalf("expected 1 ingress rule, got %d", len(np.Spec.Ingress))
	}
	peers := np.Spec.Ingress[0].From
	if len(peers) != 2 {
		t.Fatalf("expected 2 ingress peers, got %d", len(peers))
	}
	if peers[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Errorf("expected first peer CIDR %q, got %q", "10.0.0.0/8", peers[0].IPBlock.CIDR)
	}
	if peers[1].IPBlock.CIDR != "192.168.0.0/16" {
		t.Errorf("expected second peer CIDR %q, got %q", "192.168.0.0/16", peers[1].IPBlock.CIDR)
	}

	if len(np.Spec.Egress) != 0 {
		t.Errorf("expected no egress rules, got %d", len(np.Spec.Egress))
	}
	assertPolicyTypes(t, np, networkingv1.PolicyTypeIngress)
}

func TestBuild_EgressOnly(t *testing.T) {
	nc := testClass("my-class", apiv1.NetworkRule{
		Egress: []apiv1.CIDR{"10.0.0.0/8"},
	})
	np := networkpolicy.Build(testNamespace("my-ns"), nc)

	if len(np.Spec.Egress) != 1 {
		t.Fatalf("expected 1 egress rule, got %d", len(np.Spec.Egress))
	}
	peers := np.Spec.Egress[0].To
	if len(peers) != 1 || peers[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Errorf("unexpected egress peers: %+v", peers)
	}

	if len(np.Spec.Ingress) != 0 {
		t.Errorf("expected no ingress rules, got %d", len(np.Spec.Ingress))
	}
	assertPolicyTypes(t, np, networkingv1.PolicyTypeEgress)
}

func TestBuild_IngressAndEgressInSingleRule(t *testing.T) {
	nc := testClass("my-class", apiv1.NetworkRule{
		Ingress: []apiv1.CIDR{"10.0.0.0/8"},
		Egress:  []apiv1.CIDR{"172.16.0.0/12"},
	})
	np := networkpolicy.Build(testNamespace("my-ns"), nc)

	if len(np.Spec.Ingress) != 1 {
		t.Errorf("expected 1 ingress rule, got %d", len(np.Spec.Ingress))
	}
	if len(np.Spec.Egress) != 1 {
		t.Errorf("expected 1 egress rule, got %d", len(np.Spec.Egress))
	}
	assertPolicyTypes(t, np, networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress)
}

func TestBuild_MultipleRules(t *testing.T) {
	nc := testClass("my-class",
		apiv1.NetworkRule{Ingress: []apiv1.CIDR{"10.0.0.0/8"}},
		apiv1.NetworkRule{Ingress: []apiv1.CIDR{"192.168.0.0/16"}},
		apiv1.NetworkRule{Egress: []apiv1.CIDR{"172.16.0.0/12"}},
	)
	np := networkpolicy.Build(testNamespace("my-ns"), nc)

	if len(np.Spec.Ingress) != 2 {
		t.Errorf("expected 2 ingress rules, got %d", len(np.Spec.Ingress))
	}
	if len(np.Spec.Egress) != 1 {
		t.Errorf("expected 1 egress rule, got %d", len(np.Spec.Egress))
	}
	// Ingress and Egress each appear exactly once in PolicyTypes despite multiple rules.
	assertPolicyTypes(t, np, networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress)
}

func TestBuild_PolicyTypesNotDuplicated(t *testing.T) {
	// Two rules both contribute ingress — PolicyTypeIngress should still appear only once.
	nc := testClass("my-class",
		apiv1.NetworkRule{Ingress: []apiv1.CIDR{"10.0.0.0/8"}},
		apiv1.NetworkRule{Ingress: []apiv1.CIDR{"192.168.0.0/16"}},
	)
	np := networkpolicy.Build(testNamespace("my-ns"), nc)

	ingressCount := 0
	for _, pt := range np.Spec.PolicyTypes {
		if pt == networkingv1.PolicyTypeIngress {
			ingressCount++
		}
	}
	if ingressCount != 1 {
		t.Errorf("expected PolicyTypeIngress exactly once, found %d times in %v", ingressCount, np.Spec.PolicyTypes)
	}
}

// ---------------------------------------------------------------------------
// DeleteStale tests
// ---------------------------------------------------------------------------

func TestDeleteStale_NoPoliciesExist(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteStale_KeepsCurrentClassPolicy(t *testing.T) {
	ctx := context.Background()
	current := managedPolicy("namespaceclass-current", "my-ns", "current-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(current).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyExists(ctx, t, c, "my-ns", "namespaceclass-current")
}

func TestDeleteStale_DeletesStaleClassPolicy(t *testing.T) {
	ctx := context.Background()
	stale := managedPolicy("namespaceclass-old", "my-ns", "old-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(stale).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-old")
}

func TestDeleteStale_DeletesStaleKeepsCurrent(t *testing.T) {
	ctx := context.Background()
	current := managedPolicy("namespaceclass-current", "my-ns", "current-class")
	stale := managedPolicy("namespaceclass-old", "my-ns", "old-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(current, stale).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyExists(ctx, t, c, "my-ns", "namespaceclass-current")
	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-old")
}

func TestDeleteStale_IgnoresPoliciesWithoutManagedLabel(t *testing.T) {
	ctx := context.Background()
	// A policy that exists but carries no managed-by-namespaceclass label.
	unmanaged := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "user-defined-policy",
			Namespace: "my-ns",
		},
	}
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(unmanaged).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The unmanaged policy must not be touched.
	assertPolicyExists(ctx, t, c, "my-ns", "user-defined-policy")
}

func TestDeleteStale_DoesNotDeletePoliciesInOtherNamespaces(t *testing.T) {
	ctx := context.Background()
	// Same class label, but lives in a different namespace.
	otherNS := managedPolicy("namespaceclass-old", "other-ns", "old-class")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(otherNS).Build()

	if err := networkpolicy.DeleteStale(ctx, c, "my-ns", "current-class"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Policy in other-ns must be untouched.
	assertPolicyExists(ctx, t, c, "other-ns", "namespaceclass-old")
}

// assertPolicyExists fails the test if the named NetworkPolicy is not found.
func assertPolicyExists(ctx context.Context, t *testing.T, c client.Client, namespace, name string) {
	t.Helper()
	np := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, np); err != nil {
		t.Errorf("expected policy %s/%s to exist, got error: %v", namespace, name, err)
	}
}

// assertPolicyAbsent fails the test if the named NetworkPolicy still exists.
func assertPolicyAbsent(ctx context.Context, t *testing.T, c client.Client, namespace, name string) {
	t.Helper()
	np := &networkingv1.NetworkPolicy{}
	err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, np)
	if err == nil {
		t.Errorf("expected policy %s/%s to be deleted, but it still exists", namespace, name)
	}
}

// ---------------------------------------------------------------------------
// DeleteAll tests
// ---------------------------------------------------------------------------

func TestDeleteAll_NoPoliciesExist(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteAll_DeletesSingleManagedPolicy(t *testing.T) {
	ctx := context.Background()
	p := managedPolicy("namespaceclass-foo", "my-ns", "foo")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(p).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-foo")
}

func TestDeleteAll_DeletesAllManagedPolicies(t *testing.T) {
	ctx := context.Background()
	// Two managed policies from different classes — both should be removed.
	p1 := managedPolicy("namespaceclass-foo", "my-ns", "foo")
	p2 := managedPolicy("namespaceclass-bar", "my-ns", "bar")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(p1, p2).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-foo")
	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-bar")
}

func TestDeleteAll_IgnoresPoliciesWithoutManagedLabel(t *testing.T) {
	ctx := context.Background()
	unmanaged := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "user-defined-policy",
			Namespace: "my-ns",
		},
	}
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(unmanaged).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyExists(ctx, t, c, "my-ns", "user-defined-policy")
}

func TestDeleteAll_DeletesManagedLeavesUnmanaged(t *testing.T) {
	ctx := context.Background()
	managed := managedPolicy("namespaceclass-foo", "my-ns", "foo")
	unmanaged := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "user-defined-policy",
			Namespace: "my-ns",
		},
	}
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(managed, unmanaged).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyAbsent(ctx, t, c, "my-ns", "namespaceclass-foo")
	assertPolicyExists(ctx, t, c, "my-ns", "user-defined-policy")
}

func TestDeleteAll_DoesNotDeletePoliciesInOtherNamespaces(t *testing.T) {
	ctx := context.Background()
	otherNS := managedPolicy("namespaceclass-foo", "other-ns", "foo")
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(otherNS).Build()

	if err := networkpolicy.DeleteAll(ctx, c, "my-ns"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assertPolicyExists(ctx, t, c, "other-ns", "namespaceclass-foo")
}

// assertPolicyTypes checks that np.Spec.PolicyTypes contains exactly the given types (in any order).
func assertPolicyTypes(t *testing.T, np *networkingv1.NetworkPolicy, want ...networkingv1.PolicyType) {
	t.Helper()
	if len(np.Spec.PolicyTypes) != len(want) {
		t.Errorf("expected PolicyTypes %v, got %v", want, np.Spec.PolicyTypes)
		return
	}
	index := make(map[networkingv1.PolicyType]bool, len(np.Spec.PolicyTypes))
	for _, pt := range np.Spec.PolicyTypes {
		index[pt] = true
	}
	for _, w := range want {
		if !index[w] {
			t.Errorf("expected PolicyType %q to be present, got %v", w, np.Spec.PolicyTypes)
		}
	}
}
