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

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

func importCR() *ontologyv1alpha1.OntologyImport {
	return &ontologyv1alpha1.OntologyImport{
		ObjectMeta: metav1.ObjectMeta{Name: "ossie-sample", Namespace: "default"},
		Spec: ontologyv1alpha1.OntologyImportSpec{
			Source: ontologyv1alpha1.OssieSource{ConfigMapRef: ontologyv1alpha1.OssieConfigMapRef{Name: "ossie-model"}},
			Target: ontologyv1alpha1.ObjectRef{Name: "ontology-prod"},
		},
	}
}

func ossieConfigMap() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "ossie-model", Namespace: "default"},
		Data: map[string]string{
			"semantic_model.yaml": "semantic_model:\n  name: sample\n",
			"ontology.yaml":       "ontology:\n  name: sample\n",
			"mapping.yaml":        "mapping:\n  name: sample\n",
		},
	}
}

func newImportReconciler(t *testing.T, objs ...client.Object) (*OntologyImportReconciler, *fakeBackend) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := ontologyv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme core: %v", err)
	}
	fb, server := newFakeBackend()
	t.Cleanup(server.Close)
	return &OntologyImportReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objs...).
			WithStatusSubresource(&ontologyv1alpha1.OntologyImport{}).
			Build(),
		Scheme:  scheme,
		Backend: backend.New(server.URL, ""),
	}, fb
}

// TestImportOnceThenIdempotent covers the happy path: first reconcile
// imports, the second sees the same hash and performs no backend call.
func TestImportOnceThenIdempotent(t *testing.T) {
	cr := importCR()
	r, fb := newImportReconciler(t, cr, ossieConfigMap())

	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	if err := r.Get(context.Background(), reqFor("ossie-sample").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}
	if fb.importCalls != 1 {
		t.Errorf("expected exactly 1 import call, got %d", fb.importCalls)
	}
	if cond := meta.FindStatusCondition(cr.Status.Conditions, "Imported"); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Imported = %v, want True", cond)
	}
	if cond := meta.FindStatusCondition(cr.Status.Conditions, "Synced"); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Synced = %v, want True", cond)
	}
	if cr.Status.LastAppliedHash == "" {
		t.Error("LastAppliedHash not recorded")
	}
}

// TestConfigMapChangeReimports covers change detection: a modified document
// produces a new hash and a second import.
func TestConfigMapChangeReimports(t *testing.T) {
	cr := importCR()
	cm := ossieConfigMap()
	r, fb := newImportReconciler(t, cr, cm)

	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	cm.Data["semantic_model.yaml"] = "semantic_model:\n  name: sample\n  version: 2\n"
	if err := r.Update(context.Background(), cm); err != nil {
		t.Fatalf("update configmap: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	if fb.importCalls != 2 {
		t.Errorf("expected 2 import calls after change, got %d", fb.importCalls)
	}
}

// TestConflictSurfacesIntoStatus covers the 409 path: the backend's typed
// envelope is mirrored into status.conflicts and Imported=False.
func TestConflictSurfacesIntoStatus(t *testing.T) {
	cr := importCR()
	r, fb := newImportReconciler(t, cr, ossieConfigMap())
	fb.importConflict = true

	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if err := r.Get(context.Background(), reqFor("ossie-sample").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}
	if cond := meta.FindStatusCondition(cr.Status.Conditions, "Imported"); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ImportConflict" {
		t.Errorf("Imported = %v, want False/ImportConflict", cond)
	}
	if len(cr.Status.Conflicts) != 1 || cr.Status.Conflicts[0].Kind != "natural_name_conflict" {
		t.Errorf("Conflicts = %+v, want 1 natural_name_conflict", cr.Status.Conflicts)
	}
	if len(cr.Status.Conflicts[0].ExistingIds) != 1 || cr.Status.Conflicts[0].ExistingIds[0] != "term-1" {
		t.Errorf("ExistingIds = %v, want [term-1]", cr.Status.Conflicts[0].ExistingIds)
	}
}

// TestMissingConfigMapFailsSynced covers the source-missing path.
func TestMissingConfigMapFailsSynced(t *testing.T) {
	cr := importCR()
	r, fb := newImportReconciler(t, cr)

	if _, err := r.Reconcile(context.Background(), reqFor("ossie-sample")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if err := r.Get(context.Background(), reqFor("ossie-sample").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}
	if cond := meta.FindStatusCondition(cr.Status.Conditions, "Synced"); cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "SourceMissing" {
		t.Errorf("Synced = %v, want False/SourceMissing", cond)
	}
	if fb.importCalls != 0 {
		t.Errorf("expected no import without a source, got %d", fb.importCalls)
	}
}
