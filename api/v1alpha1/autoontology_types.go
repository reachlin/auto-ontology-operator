/*
Copyright 2026 reachlin.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ObjectRef names an object, optionally in another namespace. Used by
// instanceRef-style fields (the P4 addressing model).
type ObjectRef struct {
	// Name of the referenced object.
	Name string `json:"name"`

	// Namespace of the referenced object; empty = the referencing CR's
	// namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// AutoOntologyImages overrides the images the embedded chart deploys.
// Defaults come from the vendored chart (ghcr.io/reachlin images, tag from
// spec.version).
type AutoOntologyImages struct {
	// Backend serves the API and ingestion service.
	// +optional
	Backend string `json:"backend,omitempty"`

	// Frontend serves the web console.
	// +optional
	Frontend string `json:"frontend,omitempty"`

	// MCP serves the read-only agent interface.
	// +optional
	MCP string `json:"mcp,omitempty"`
}

// ModelEndpoint declares one model role: where it lives and which Secret
// holds its API key. The operator never sees the key itself — it maps the
// reference into the chart values.
type ModelEndpoint struct {
	// Endpoint is the OpenAI-compatible base URL.
	Endpoint string `json:"endpoint,omitempty"`

	// Model is the model name to request.
	Model string `json:"model,omitempty"`

	// SecretRef references the Secret key holding the API key.
	// +optional
	SecretRef *SecretKeyRef `json:"secretRef,omitempty"`
}

// PostgresSpec configures the bundled Postgres.
type PostgresSpec struct {
	// Storage requests this PVC size (e.g. "20Gi").
	// +optional
	Storage string `json:"storage,omitempty"`

	// StorageClass names the PVC storage class; empty = cluster default.
	// +optional
	StorageClass string `json:"storageClass,omitempty"`
}

// IngressSpec exposes the web console.
type IngressSpec struct {
	// Host is the FQDN the console is served on.
	Host string `json:"host,omitempty"`

	// TLSSecret names an existing TLS Secret for the host.
	// +optional
	TLSSecret string `json:"tlsSecret,omitempty"`
}

// CredentialsSpec references a Secret holding the chart's bootstrap
// credentials. Keys: postgres-password, admin-email, admin-password
// (the controller maps them into chart values without ever logging them).
type CredentialsSpec struct {
	// SecretRef names the Secret in the same namespace.
	SecretRef SecretKeyRef `json:"secretRef"`
}

// AutoOntologySpec defines the desired state of an auto-ontology deployment.
// The operator owns the whole stack: Postgres, backend, ingestion, frontend
// and MCP, installed from the helm chart embedded in the operator binary.
type AutoOntologySpec struct {
	// Version pins the image tag for all components (overridden per-image).
	// +kubebuilder:validation:Required
	Version string `json:"version"`

	// Credentials references the bootstrap Secret (postgres/admin
	// passwords); never inline them in the spec.
	// +kubebuilder:validation:Required
	Credentials CredentialsSpec `json:"credentials"`

	// Image overrides per component.
	// +optional
	Image *AutoOntologyImages `json:"image,omitempty"`

	// Postgres configures the bundled database.
	// +optional
	Postgres *PostgresSpec `json:"postgres,omitempty"`

	// ModelEndpoints maps role -> endpoint configuration. Known roles:
	// default (reasoning/non-reasoning fallback), embed, rerank.
	// +optional
	ModelEndpoints map[string]ModelEndpoint `json:"modelEndpoints,omitempty"`

	// Ingress exposes the web console; empty = no ingress.
	// +optional
	Ingress *IngressSpec `json:"ingress,omitempty"`

	// Values is a passthrough escape hatch merged into the chart values
	// (arbitrary chart keys the CRD does not model yet).
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Values map[string]runtime.RawExtension `json:"values,omitempty"`
}

// AutoOntologyStatus defines the observed state of AutoOntology.
type AutoOntologyStatus struct {
	// conditions represent the current state of the deployment.
	// Standard condition types:
	// - "Deployed": a helm release exists for the CR
	// - "Healthy": all Deployments of the release are Available
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Version is the deployed spec.version.
	// +optional
	Version string `json:"version,omitempty"`

	// ChartVersion is the version of the embedded chart.
	// +optional
	ChartVersion string `json:"chartVersion,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=".spec.version"
// +kubebuilder:printcolumn:name="Deployed",type=string,JSONPath=".status.conditions[?(@.type=='Deployed')].status"
// +kubebuilder:printcolumn:name="Healthy",type=string,JSONPath=".status.conditions[?(@.type=='Healthy')].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// AutoOntology is the Schema for the autoontologies API
type AutoOntology struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AutoOntologySpec   `json:"spec,omitempty"`
	Status AutoOntologyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AutoOntologyList contains a list of AutoOntology
type AutoOntologyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AutoOntology `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(scheme *runtime.Scheme) error {
		scheme.AddKnownTypes(SchemeGroupVersion, &AutoOntology{}, &AutoOntologyList{})
		return nil
	})
}
