// Package v1alpha1 contains the operator's Kubernetes API.
// +kubebuilder:object:generate=true
// +groupName=nodered-flow-operator.simone201.github.io
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	GroupVersion  = schema.GroupVersion{Group: "nodered-flow-operator.simone201.github.io", Version: "v1alpha1"}
	schemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}
	AddToScheme   = schemeBuilder.AddToScheme
)

func init() {
	schemeBuilder.Register(&NodeRedFlow{}, &NodeRedFlowList{}, &NodeRedDestination{}, &NodeRedDestinationList{})
}

type LocalReference struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$"
	Name string `json:"name"`
}

type ConfigMapReference struct {
	LocalReference `json:",inline"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern="^[-._a-zA-Z0-9]+$"
	Key string `json:"key,omitempty"`
}

type DestinationAuth struct {
	// +kubebuilder:validation:Enum=Bearer;Password
	Type      string         `json:"type"`
	SecretRef LocalReference `json:"secretRef"`
}

// +kubebuilder:validation:XValidation:rule="!has(self.auth) && !has(self.caConfigMapRef) || self.adminURL.startsWith('https://')",message="authentication and custom CA trust require HTTPS"
type NodeRedDestinationSpec struct {
	// AdminURL is the base URL of the Node-RED Admin API.
	// +kubebuilder:validation:Pattern="^https?://"
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="adminURL is immutable"
	AdminURL string           `json:"adminURL"`
	Auth     *DestinationAuth `json:"auth,omitempty"`
	// CAConfigMapRef adds a PEM CA to system trust. Its key defaults to ca.crt.
	CAConfigMapRef *ConfigMapReference `json:"caConfigMapRef,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:path=nodereddestinations,shortName=nrd
type NodeRedDestination struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              NodeRedDestinationSpec `json:"spec"`
}

// +kubebuilder:object:root=true
type NodeRedDestinationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NodeRedDestination `json:"items"`
}

type RetentionPolicy string

const (
	RetentionRetain RetentionPolicy = "Retain"
	RetentionDelete RetentionPolicy = "Delete"
)

// +kubebuilder:validation:XValidation:rule="has(self.adoptTabID) == has(oldSelf.adoptTabID) && (!has(self.adoptTabID) || self.adoptTabID == oldSelf.adoptTabID)",message="adoptTabID is immutable"
type NodeRedFlowSpec struct {
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="destinationRef is immutable"
	DestinationRef LocalReference `json:"destinationRef"`
	// ConfigMapRef points to a single-tab editor export. Its key defaults to flow.json.
	ConfigMapRef ConfigMapReference `json:"configMapRef"`
	Label        *string            `json:"label,omitempty"`
	Description  *string            `json:"description,omitempty"`
	Disabled     *bool              `json:"disabled,omitempty"`
	// AdoptTabID explicitly authorizes ownership of an existing tab.
	// +kubebuilder:validation:Pattern="^[a-zA-Z0-9._-]+$"
	// +kubebuilder:validation:MaxLength=128
	AdoptTabID string `json:"adoptTabID,omitempty"`
	// RetentionPolicy controls whether deletion retains or removes the Node-RED tab.
	// +kubebuilder:default=Retain
	// +kubebuilder:validation:Enum=Retain;Delete
	RetentionPolicy RetentionPolicy `json:"retentionPolicy,omitempty"`
}

type NodeRedFlowStatus struct {
	// DestinationUID binds cleanup to the original destination.
	DestinationUID string `json:"destinationUID,omitempty"`
	// TabID records a confirmed deployment.
	TabID string `json:"tabID,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=noderedflows,shortName=nrf
// +kubebuilder:printcolumn:name="Synced",type=string,JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="Tab",type=string,JSONPath=".status.tabID"
type NodeRedFlow struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              NodeRedFlowSpec   `json:"spec"`
	Status            NodeRedFlowStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type NodeRedFlowList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NodeRedFlow `json:"items"`
}
