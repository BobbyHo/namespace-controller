package namespace

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// EventHandler holds the reconciliation channel through which the NamespaceClass
// controller notifies the Namespace controller of class changes.
type EventHandler struct {
	Reconciliation chan event.GenericEvent
}

// SignalNamespace enqueues a GenericEvent for the given namespace, causing the
// Namespace controller to re-reconcile it.
func (h *EventHandler) SignalNamespace(namespaceName string) {
	h.Reconciliation <- event.GenericEvent{
		Object: &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: namespaceName,
			},
		},
	}
}
