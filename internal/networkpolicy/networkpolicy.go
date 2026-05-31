package networkpolicy

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/BobbyHo/namespace-controller/internal/k8sutils"
	apiv1 "github.com/BobbyHo/namespace-controller/pkg/api/v1"
)

const (
	// ManagedByClassLabel identifies the NamespaceClass that created a NetworkPolicy.
	// Value is the NamespaceClass name (e.g. "managed-by-namespaceclass: public-network").
	ManagedByClassLabel = "managed-by-namespaceclass"

	namePrefix = "namespaceclass-"
)

// PolicyName returns the NetworkPolicy name for a given NamespaceClass.
func PolicyName(className string) string {
	return namePrefix + className
}

// Build constructs the desired NetworkPolicy for a Namespace from a NamespaceClass spec.
// An empty PodSelector is used so the policy applies to all pods in the namespace.
// Each NetworkRule in the spec contributes one ingress rule and/or one egress rule.
// The NetworkPolicy's OwnerReference is set to the Namespace so that Kubernetes
// garbage-collects it automatically when the Namespace is deleted.
func Build(ns *corev1.Namespace, nc *apiv1.NamespaceClass) *networkingv1.NetworkPolicy {
	isController := true
	np := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PolicyName(nc.Name),
			Namespace: ns.Name,
			Labels: map[string]string{
				ManagedByClassLabel: nc.Name,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "v1",
					Kind:       "Namespace",
					Name:       ns.Name,
					UID:        ns.UID,
					Controller: &isController,
				},
			},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
		},
	}

	if nc.Spec.Security == nil {
		return np
	}

	for _, rule := range nc.Spec.Security.NetworkRules {
		if len(rule.Ingress) > 0 {
			peers := make([]networkingv1.NetworkPolicyPeer, 0, len(rule.Ingress))
			for _, cidr := range rule.Ingress {
				peers = append(peers, networkingv1.NetworkPolicyPeer{
					IPBlock: &networkingv1.IPBlock{CIDR: string(cidr)},
				})
			}
			np.Spec.Ingress = append(np.Spec.Ingress, networkingv1.NetworkPolicyIngressRule{From: peers})
			np.Spec.PolicyTypes = addPolicyType(np.Spec.PolicyTypes, networkingv1.PolicyTypeIngress)
		}

		if len(rule.Egress) > 0 {
			peers := make([]networkingv1.NetworkPolicyPeer, 0, len(rule.Egress))
			for _, cidr := range rule.Egress {
				peers = append(peers, networkingv1.NetworkPolicyPeer{
					IPBlock: &networkingv1.IPBlock{CIDR: string(cidr)},
				})
			}
			np.Spec.Egress = append(np.Spec.Egress, networkingv1.NetworkPolicyEgressRule{To: peers})
			np.Spec.PolicyTypes = addPolicyType(np.Spec.PolicyTypes, networkingv1.PolicyTypeEgress)
		}
	}

	return np
}

// Apply creates or updates a NetworkPolicy to match the desired state.
// It skips the Update call when labels and spec are already identical.
func Apply(ctx context.Context, c client.Client, desired *networkingv1.NetworkPolicy) error {
	return k8sutils.CreateOrUpdate(ctx, c, desired, func(existing client.Object) {
		np := existing.(*networkingv1.NetworkPolicy)
		np.Labels = desired.Labels
		np.Spec = desired.Spec
	})
}

// DeleteStale removes any NetworkPolicies in namespace whose ManagedByClassLabel
// value differs from currentClass. Called when a Namespace switches classes.
func DeleteStale(ctx context.Context, c client.Client, namespace, currentClass string) error {
	var npList networkingv1.NetworkPolicyList
	if err := c.List(ctx, &npList,
		client.InNamespace(namespace),
		client.HasLabels{ManagedByClassLabel},
	); err != nil {
		return fmt.Errorf("listing managed network policies in %s: %w", namespace, err)
	}
	for i := range npList.Items {
		np := &npList.Items[i]
		if np.Labels[ManagedByClassLabel] != currentClass {
			if err := c.Delete(ctx, np); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("deleting stale network policy %s/%s: %w", np.Namespace, np.Name, err)
			}
		}
	}
	return nil
}

// DeleteAll removes NetworkPolicies in namespace that carry the ManagedByClassLabel key.
// Called when the namespaceclass label is removed from a Namespace; the old class name
// is no longer known, so we identify managed policies by label key existence.
func DeleteAll(ctx context.Context, c client.Client, namespace string) error {
	var npList networkingv1.NetworkPolicyList
	if err := c.List(ctx, &npList,
		client.InNamespace(namespace),
		client.HasLabels{ManagedByClassLabel},
	); err != nil {
		return fmt.Errorf("listing managed network policies in %s: %w", namespace, err)
	}
	for i := range npList.Items {
		np := &npList.Items[i]
		if err := c.Delete(ctx, np); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("deleting network policy %s/%s: %w", np.Namespace, np.Name, err)
		}
	}
	return nil
}

func addPolicyType(types []networkingv1.PolicyType, pt networkingv1.PolicyType) []networkingv1.PolicyType {
	for _, t := range types {
		if t == pt {
			return types
		}
	}
	return append(types, pt)
}
