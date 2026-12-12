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

// OssieConfigMapRef points at the ConfigMap holding the three Ossie
// documents of an import (semantic_model.yaml, ontology.yaml, mapping.yaml).
type OssieConfigMapRef struct {
	// Name of the ConfigMap in the same namespace.
	// +kubebuilder:validation:Required
	Name string `json:"name"`
}

// OssieSource describes where the Ossie documents come from. Currently a
// ConfigMap; other sources (URL via the fork's watched-source feature)
// would be alternative branches of this struct.
type OssieSource struct {
	// ConfigMapRef names the ConfigMap holding the Ossie documents.
	// +kubebuilder:validation:Required
	ConfigMapRef OssieConfigMapRef `json:"configMapRef"`
}

// OntologyImportConflict mirrors one entry of the backend's typed 409
// conflict envelope. The operator never auto-resolves conflicts; it surfaces
// them here and in events for a human to fix in the source document.
type OntologyImportConflict struct {
	// Kind is the backend's conflict classification.
	Kind string `json:"kind"`

	// ExistingIds are the object ids already present in the target instance.
	ExistingIds []string `json:"existingIds,omitempty"`

	// EntityType names the conflicting object type, when the backend reports it.
	// +optional
	EntityType string `json:"entityType,omitempty"`

	// ProposedId is the id the incoming document wanted, when reported.
	// +optional
	ProposedId string `json:"proposedId,omitempty"`

	// Path locates the conflicting object inside the document.
	// +optional
	Path []string `json:"path,omitempty"`
}

// OntologyImportSpec defines the desired state of an Ossie document import
// into one auto-ontology instance.
type OntologyImportSpec struct {
	// Source references the ConfigMap holding the Ossie documents.
	// +kubebuilder:validation:Required
	Source OssieSource `json:"source"`

	// Target names the AutoOntology instance to import into. Before P4
	// (instanceRef addressing) the operator's single backend URL applies.
	// +kubebuilder:validation:Required
	Target ObjectRef `json:"target"`

	// Replace requests the backend's replace semantics instead of merge.
	// Immutable after creation: flipping merge/replace mid-flight is a
	// destructive accident; delete and recreate the CR to change it.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="replace is immutable; delete and recreate the resource to change it"
	Replace bool `json:"replace,omitempty"`
}

// OntologyImportStatus defines the observed state of OntologyImport.
type OntologyImportStatus struct {
	// conditions represent the current state of the import.
	// Standard condition types:
	// - "Imported": the backend accepted the document
	// - "Synced": lastAppliedHash matches the current ConfigMap hash
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// LastAppliedHash is the sha256 of the imported documents.
	// +optional
	LastAppliedHash string `json:"lastAppliedHash,omitempty"`

	// LastImportAt records the last successful import.
	// +optional
	LastImportAt *metav1.Time `json:"lastImportAt,omitempty"`

	// Conflicts mirrors the backend's 409 envelope, when the last import
	// was refused.
	// +optional
	Conflicts []OntologyImportConflict `json:"conflicts,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Imported",type=string,JSONPath=".status.conditions[?(@.type=='Imported')].status"
// +kubebuilder:printcolumn:name="Synced",type=string,JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="Conflicts",type=integer,JSONPath=".status.conflicts.length()"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// OntologyImport is the Schema for the ontologyimports API
type OntologyImport struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OntologyImportSpec   `json:"spec,omitempty"`
	Status OntologyImportStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OntologyImportList contains a list of OntologyImport
type OntologyImportList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OntologyImport `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(scheme *runtime.Scheme) error {
		scheme.AddKnownTypes(SchemeGroupVersion, &OntologyImport{}, &OntologyImportList{})
		return nil
	})
}
