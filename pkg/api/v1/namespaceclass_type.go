package v1

import (
	"encoding/json"
	"fmt"
	"net"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CIDR represents an IP address range in CIDR notation (e.g. "10.0.0.0/8" or "2001:db8::/32").
// Validated at decode time via net.ParseCIDR in UnmarshalJSON (runs at API server admission).
// MaxLength=43 is the longest valid CIDR: "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128".
// +kubebuilder:validation:MaxLength=43
type CIDR string

// IPNet parses the CIDR and returns the equivalent net.IPNet.
func (c CIDR) IPNet() (*net.IPNet, error) {
	_, ipnet, err := net.ParseCIDR(string(c))
	return ipnet, err
}

// HasHostBits reports whether the CIDR has host bits set beyond the prefix length
// (e.g. "192.168.1.1/24" instead of "192.168.1.0/24"). net.ParseCIDR silently
// masks host bits, so callers must check this explicitly when precision matters.
func (c CIDR) HasHostBits() bool {
	ip, ipnet, err := net.ParseCIDR(string(c))
	if err != nil {
		return false
	}
	return !ip.Equal(ipnet.IP)
}

// UnmarshalJSON validates the CIDR string via net.ParseCIDR at decode time.
func (c *CIDR) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if _, _, err := net.ParseCIDR(s); err != nil {
		return fmt.Errorf("invalid CIDR %q: %w", s, err)
	}
	*c = CIDR(s)
	return nil
}

// NamespaceClassSpec defines the configuration applied to every namespace that
// references this class via the "namespaceclass.bobbyho.io/name" label.
type NamespaceClassSpec struct {
	// Security defines network isolation rules for namespaces of this class.
	// The controller translates these rules into NetworkPolicy objects.
	Security *SecuritySpec `json:"security,omitempty"`
}

// SecuritySpec defines network access rules for a namespace class.
type SecuritySpec struct {
	// NetworkRules is the list of network rules applied to namespaces of this class.
	// Each rule defines the allowed ingress and egress CIDR ranges.
	// +kubebuilder:validation:MaxItems=20
	NetworkRules []NetworkRule `json:"networkRules,omitempty"`
}

// NetworkRule defines allowed ingress and egress IP CIDR ranges for a single rule.
type NetworkRule struct {
	// Ingress is the list of IP CIDRs from which incoming traffic is allowed.
	// +kubebuilder:validation:MaxItems=20
	Ingress []CIDR `json:"ingress,omitempty"`
	// Egress is the list of IP CIDRs to which outgoing traffic is allowed.
	// +kubebuilder:validation:MaxItems=20
	Egress []CIDR `json:"egress,omitempty"`
}

// NamespaceClassStatus defines the observed state of NamespaceClass.
type NamespaceClassStatus struct {
	// ObservedResourceVersion is the ResourceVersion of the NamespaceClass at the
	// time it was last successfully reconciled. The reconciler uses this to detect
	// spec changes and skip signalling the Namespace controller when nothing has changed.
	ObservedResourceVersion string `json:"observedResourceVersion,omitempty"`

	// Conditions represent the latest available observations of the NamespaceClass state.
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// NamespaceClassConditionType is a type alias for NamespaceClass condition types.
type NamespaceClassConditionType string

const (
	// NamespaceClassReady indicates that the resource templates in the spec are
	// valid and the class is ready to be applied to namespaces.
	NamespaceClassReady NamespaceClassConditionType = "Ready"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=nsc

// NamespaceClass is the Schema for the namespaceclasses API.
// Namespaces opt into a class by setting the label
// "namespaceclass.bobbyho.io/name: <class-name>".
type NamespaceClass struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NamespaceClassSpec   `json:"spec,omitempty"`
	Status NamespaceClassStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// NamespaceClassList contains a list of NamespaceClass.
type NamespaceClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NamespaceClass `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NamespaceClass{}, &NamespaceClassList{})
}
