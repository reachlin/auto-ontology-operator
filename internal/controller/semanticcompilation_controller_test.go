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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

// conditionOfCompilation finds a condition on a SemanticCompilation CR.
func conditionOfCompilation(cr *ontologyv1alpha1.SemanticCompilation, condType string) *metav1.Condition {
	return meta.FindStatusCondition(cr.Status.Conditions, condType)
}

func compilationCR() *ontologyv1alpha1.SemanticCompilation {
	return &ontologyv1alpha1.SemanticCompilation{
		ObjectMeta: metav1.ObjectMeta{Name: "compile-all", Namespace: "default"},
	}
}

func newCompilationReconciler(t *testing.T, objs ...client.Object) (*SemanticCompilationReconciler, *fakeBackend) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := ontologyv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	fb, server := newFakeBackend()
	t.Cleanup(server.Close)
	return &SemanticCompilationReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objs...).
			// The reconciler writes status conditions; the fake client must
			// know the status subresource to serve those updates.
			WithStatusSubresource(&ontologyv1alpha1.SemanticCompilation{}).
			Build(),
		Scheme:  scheme,
		Backend: backend.New(server.URL, ""),
	}, fb
}

// TestCompilationTriggerAndSuccess covers the happy path: the controller
// triggers a run, the backend reports a successful pass, Succeeded=True.
func TestCompilationTriggerAndSuccess(t *testing.T) {
	cr := compilationCR()
	r, fb := newCompilationReconciler(t, cr)
	fb.compStatus = backend.CompilationStatus{
		Calculated:    true,
		Running:       false,
		LastSuccessAt: "2026-12-09T12:00:00Z",
	}

	if _, err := r.Reconcile(context.Background(), reqFor("compile-all")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	// Re-fetch: conditions live on the stored object.
	if err := r.Get(context.Background(), reqFor("compile-all").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}

	if fb.triggerCalls != 1 {
		t.Errorf("expected 1 trigger call, got %d", fb.triggerCalls)
	}
	cond := conditionOfCompilation(cr, "Succeeded")
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Succeeded condition = %v, want True", cond)
	}
}

// TestCompilationFailureSurfacesInStatus covers the failure path: a newer
// failed pass flips Succeeded to False.
func TestCompilationFailureSurfacesInStatus(t *testing.T) {
	cr := compilationCR()
	r, fb := newCompilationReconciler(t, cr)
	fb.compStatus = backend.CompilationStatus{
		Calculated:    true,
		Running:       false,
		LastSuccessAt: "2026-12-09T11:00:00Z",
		LastFailureAt: "2026-12-09T12:00:00Z",
	}

	if _, err := r.Reconcile(context.Background(), reqFor("compile-all")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	// Re-fetch: conditions live on the stored object.
	if err := r.Get(context.Background(), reqFor("compile-all").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}

	cond := conditionOfCompilation(cr, "Succeeded")
	if cond == nil || cond.Status != metav1.ConditionFalse {
		t.Errorf("Succeeded condition = %v, want False (newer failure)", cond)
	}
}

// TestSuspendedCompilationDoesNotTrigger covers the suspend switch: while
// suspended the controller mirrors state but never triggers a new run.
func TestSuspendedCompilationDoesNotTrigger(t *testing.T) {
	cr := compilationCR()
	cr.Spec.Suspend = true
	r, fb := newCompilationReconciler(t, cr)

	if _, err := r.Reconcile(context.Background(), reqFor("compile-all")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if fb.triggerCalls != 0 {
		t.Errorf("expected no trigger while suspended, got %d", fb.triggerCalls)
	}
}
