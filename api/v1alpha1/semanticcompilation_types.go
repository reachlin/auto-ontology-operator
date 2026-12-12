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

// SemanticCompilationSpec defines the desired state of a semantic compilation
// run in the auto-ontology backend.
type SemanticCompilationSpec struct {
	// DatabaseName targets one database; empty compiles every database.
	// +optional
	DatabaseName string `json:"databaseName,omitempty"`

	// Suspend pauses triggering new runs (existing runs are not cancelled).
	// +optional
	Suspend bool `json:"suspend,omitempty"`
}

// SemanticCompilationStatus defines the observed state of SemanticCompilation.
type SemanticCompilationStatus struct {
	// conditions represent the current state of the compilation.
	// Standard condition types:
	// - "Running": a compile pass is in flight
	// - "Succeeded": the last pass finished successfully
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// LastSuccessAt is the backend's last successful pass.
	// +optional
	LastSuccessAt *metav1.Time `json:"lastSuccessAt,omitempty"`

	// LastFailureAt is the backend's last failed pass.
	// +optional
	LastFailureAt *metav1.Time `json:"lastFailureAt,omitempty"`

	// LastFailureMessage carries the backend's failure detail, if any.
	// +optional
	LastFailureMessage string `json:"lastFailureMessage,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Running",type=string,JSONPath=".status.conditions[?(@.type=='Running')].status"
// +kubebuilder:printcolumn:name="Succeeded",type=string,JSONPath=".status.conditions[?(@.type=='Succeeded')].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// SemanticCompilation is the Schema for the semanticcompilations API
type SemanticCompilation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SemanticCompilationSpec   `json:"spec,omitempty"`
	Status SemanticCompilationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SemanticCompilationList contains a list of SemanticCompilation
type SemanticCompilationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SemanticCompilation `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(scheme *runtime.Scheme) error {
		scheme.AddKnownTypes(SchemeGroupVersion, &SemanticCompilation{}, &SemanticCompilationList{})
		return nil
	})
}
