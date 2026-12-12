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

// SecretKeyRef references a Secret key in the same namespace as the resource.
type SecretKeyRef struct {
	// Name of the Secret.
	Name string `json:"name"`

	// Key within the Secret. Defaults to "connection-string".
	// +optional
	Key string `json:"key,omitempty"`
}

// OntologyConnectionSpec defines the desired state of a source-database
// connection in the auto-ontology backend.
type OntologyConnectionSpec struct {
	// Dialect of the source database, e.g. postgresql, mysql, snowflake.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=64
	Dialect string `json:"dialect"`

	// ConnectionStringSecretRef references a Secret holding the full
	// SQLAlchemy-style connection string. Never inline credentials.
	// +kubebuilder:validation:Required
	ConnectionStringSecretRef SecretKeyRef `json:"connectionStringSecretRef"`

	// TableAllow optionally restricts ingestion to matching tables.
	// +optional
	TableAllow []string `json:"tableAllow,omitempty"`

	// TableDeny optionally excludes matching tables from ingestion.
	// +optional
	TableDeny []string `json:"tableDeny,omitempty"`
}

// OntologyConnectionStatus defines the observed state of OntologyConnection.
type OntologyConnectionStatus struct {
	// conditions represent the current state of the connection.
	// Standard condition types:
	// - "Ready": the connection exists in the backend
	// - "Ingested": the backend has ingested the catalog for this database
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// IngestedTables is the number of tables ingested for this database.
	// +optional
	IngestedTables int `json:"ingestedTables,omitempty"`

	// IngestedSchemas is the number of schemas ingested for this database.
	// +optional
	IngestedSchemas int `json:"ingestedSchemas,omitempty"`

	// LastIngestAt is when the backend last pulled the catalog.
	// +optional
	LastIngestAt *metav1.Time `json:"lastIngestAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Ingested",type=string,JSONPath=".status.conditions[?(@.type=='Ingested')].status"
// +kubebuilder:printcolumn:name="Tables",type=integer,JSONPath=".status.ingestedTables"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// OntologyConnection is the Schema for the ontologyconnections API
type OntologyConnection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   OntologyConnectionSpec   `json:"spec,omitempty"`
	Status OntologyConnectionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// OntologyConnectionList contains a list of OntologyConnection
type OntologyConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []OntologyConnection `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(scheme *runtime.Scheme) error {
		scheme.AddKnownTypes(SchemeGroupVersion, &OntologyConnection{}, &OntologyConnectionList{})
		return nil
	})
}
