package k8sutils_test

import (
	"context"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/BobbyHo/namespace-controller/internal/k8sutils"
)

func newScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	return s
}

// basePolicy returns a minimal NetworkPolicy for use across tests.
func basePolicy() *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-policy",
			Namespace: "default",
			Labels:    map[string]string{"managed-by": "controller"},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
		},
	}
}

func getPolicy(ctx context.Context, t *testing.T, c client.Client) *networkingv1.NetworkPolicy {
	t.Helper()
	got := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Name: "test-policy", Namespace: "default"}, got); err != nil {
		t.Fatalf("failed to get policy: %v", err)
	}
	return got
}

func TestCreateOrUpdate_Creates(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).Build()

	desired := basePolicy()
	err := k8sutils.CreateOrUpdate(ctx, c, desired, func(e client.Object) {
		np := e.(*networkingv1.NetworkPolicy)
		np.Labels = desired.Labels
		np.Spec = desired.Spec
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := getPolicy(ctx, t, c)
	if got.Labels["managed-by"] != "controller" {
		t.Errorf("label not set: got %v", got.Labels)
	}
}

func TestCreateOrUpdate_SkipsUpdateWhenUnchanged(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(basePolicy()).Build()

	before := getPolicy(ctx, t, c)
	beforeRV := before.ResourceVersion

	// mutate sets identical labels and spec — no diff, no Update.
	err := k8sutils.CreateOrUpdate(ctx, c, basePolicy(), func(e client.Object) {
		np := e.(*networkingv1.NetworkPolicy)
		np.Labels = map[string]string{"managed-by": "controller"}
		np.Spec = networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{}}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// The fake client increments ResourceVersion on every Update call.
	// If it stayed the same, Update was skipped.
	after := getPolicy(ctx, t, c)
	if after.ResourceVersion != beforeRV {
		t.Errorf("expected no update (ResourceVersion unchanged), but it changed %s → %s",
			beforeRV, after.ResourceVersion)
	}
}

func TestCreateOrUpdate_UpdatesOnLabelChange(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(basePolicy()).Build()

	before := getPolicy(ctx, t, c)
	beforeRV := before.ResourceVersion

	err := k8sutils.CreateOrUpdate(ctx, c, basePolicy(), func(e client.Object) {
		e.SetLabels(map[string]string{"managed-by": "controller", "env": "staging"})
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	after := getPolicy(ctx, t, c)
	if after.ResourceVersion == beforeRV {
		t.Error("expected Update to be called (ResourceVersion should have changed)")
	}
	if after.Labels["env"] != "staging" {
		t.Errorf("expected label env=staging, got %v", after.Labels)
	}
}

func TestCreateOrUpdate_UpdatesOnSpecChange(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(basePolicy()).Build()

	before := getPolicy(ctx, t, c)
	beforeRV := before.ResourceVersion

	newSpec := networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{
			{From: []networkingv1.NetworkPolicyPeer{
				{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8"}},
			}},
		},
	}

	err := k8sutils.CreateOrUpdate(ctx, c, basePolicy(), func(e client.Object) {
		e.(*networkingv1.NetworkPolicy).Spec = newSpec
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	after := getPolicy(ctx, t, c)
	if after.ResourceVersion == beforeRV {
		t.Error("expected Update to be called (ResourceVersion should have changed)")
	}
	if len(after.Spec.Ingress) != 1 {
		t.Errorf("expected 1 ingress rule, got %d", len(after.Spec.Ingress))
	}
	if after.Spec.Ingress[0].From[0].IPBlock.CIDR != "10.0.0.0/8" {
		t.Errorf("unexpected CIDR: %s", after.Spec.Ingress[0].From[0].IPBlock.CIDR)
	}
}
