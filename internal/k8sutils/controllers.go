package k8sutils

import (
	"context"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// HasSpecChanged returns true when the object's current ResourceVersion differs
// from the observedResourceVersion recorded in its status, indicating the spec
// has been created or updated since the controller last processed it.
func HasSpecChanged(obj client.Object, observedResourceVersion string) bool {
	return obj.GetResourceVersion() != observedResourceVersion
}

// CreateOrUpdate creates obj if it does not exist, or updates it only when
// labels or the "Spec" field have changed — avoiding spurious writes on every reconcile.
// mutate is called with the existing object (already fetched from the API server) and
// should copy the desired labels and spec onto it before this function performs the diff.
func CreateOrUpdate(ctx context.Context, c client.Client, desired client.Object, mutate func(existing client.Object)) error {
	existing := desired.DeepCopyObject().(client.Object)
	err := c.Get(ctx, types.NamespacedName{Name: desired.GetName(), Namespace: desired.GetNamespace()}, existing)
	if apierrors.IsNotFound(err) {
		return c.Create(ctx, desired)
	}
	if err != nil {
		return err
	}

	// Snapshot state before mutation so we can diff.
	preMutateLabels := existing.GetLabels()
	preMutateSpec := specField(existing)

	mutate(existing)

	labelsChanged := !reflect.DeepEqual(preMutateLabels, existing.GetLabels())
	specChanged := !reflect.DeepEqual(preMutateSpec, specField(existing))
	if !labelsChanged && !specChanged {
		return nil
	}
	return c.Update(ctx, existing)
}

// specField extracts the value of the "Spec" field from obj via reflection.
// Returns nil if the field does not exist.
func specField(obj client.Object) any {
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	f := v.FieldByName("Spec")
	if !f.IsValid() {
		return nil
	}
	return f.Interface()
}
