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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

// fakeBackend mimics the subset of the auto-ontology REST API the controller
// talks to, with a small in-memory state and per-call counters so tests can
// assert exactly which calls the controller made.
type fakeBackend struct {
	mu sync.Mutex

	connections map[string]bool // database name -> exists
	databases   []backend.Database
	compRunning bool
	compStatus  backend.CompilationStatus

	createCalls    int
	deleteCalls    []string
	triggerCalls   int
	statusCalls    int
	databasesCalls int
	importCalls    int
	importConflict bool // when set, /api/model/import answers the typed 409 envelope
}

func newFakeBackend() (*fakeBackend, *httptest.Server) {
	fb := &fakeBackend{connections: map[string]bool{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fb.mu.Lock()
		defer fb.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/connections":
			var body struct {
				Connection struct {
					Database string `json:"database"`
				} `json:"connection"`
			}
			_ = jsonDecode(r, &body)
			fb.createCalls++
			fb.connections[body.Connection.Database] = true
			writeJSON(w, http.StatusCreated, map[string]any{"data": map[string]any{"database_name": body.Connection.Database}})
		case r.Method == http.MethodDelete && len(r.URL.Path) > len("/api/connections/"):
			name := r.URL.Path[len("/api/connections/"):]
			fb.deleteCalls = append(fb.deleteCalls, name)
			delete(fb.connections, name)
			writeJSON(w, http.StatusOK, map[string]any{"data": nil})
		case r.Method == http.MethodPost && r.URL.Path == "/api/model/import":
			fb.importCalls++
			if fb.importConflict {
				writeJSON(w, http.StatusConflict, map[string]any{
					"detail": map[string]any{
						"code": "model_import_conflict",
						"conflicts": []map[string]any{
							{
								"kind":         "natural_name_conflict",
								"existing_ids": []string{"term-1"},
								"entity_type":  "term",
								"proposed_id":  "term-1-new",
								"path":         []string{"semantic_layer", "terms", "0"},
							},
						},
						"resolution": "Rename the incoming term or reuse the existing id",
					},
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/connections":
			data := []map[string]any{}
			for name := range fb.connections {
				data = append(data, map[string]any{"database_name": name})
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": data})
		case r.Method == http.MethodPost && r.URL.Path == "/api/semantic-compilation/trigger":
			fb.triggerCalls++
			writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/semantic-compilation/status":
			fb.statusCalls++
			writeJSON(w, http.StatusOK, fb.compStatus)
		case r.Method == http.MethodGet && r.URL.Path == "/api/datasources/dbs":
			fb.databasesCalls++
			writeJSON(w, http.StatusOK, map[string]any{"data": fb.databases})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/tables/"):
			writeJSON(w, http.StatusOK, map[string]any{"count": 51})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/schemas/"):
			// The real backend returns schemas with tables_count per schema.
			writeJSON(w, http.StatusOK, map[string]any{"schemas": []map[string]any{
				{"id": "s1", "tables_count": 51},
				{"id": "s2", "tables_count": 51},
			}})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
		}
	}))
	return fb, server
}

// newTestReconciler wires a fake k8s client (with the CR and Secret) to a
// reconciler pointed at the fake backend.
func newTestReconciler(t *testing.T, objs ...client.Object) (*OntologyConnectionReconciler, *fakeBackend) {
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
	return &OntologyConnectionReconciler{
		Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objs...).
			// The reconciler writes status conditions; the fake client must
			// know the status subresource to serve those updates.
			WithStatusSubresource(&ontologyv1alpha1.OntologyConnection{}).
			Build(),
		Scheme:  scheme,
		Backend: backend.New(server.URL, ""),
	}, fb
}

func connectionCR() *ontologyv1alpha1.OntologyConnection {
	return &ontologyv1alpha1.OntologyConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "wwi", Namespace: "default"},
		Spec: ontologyv1alpha1.OntologyConnectionSpec{
			Dialect:                   "postgresql",
			ConnectionStringSecretRef: ontologyv1alpha1.SecretKeyRef{Name: "wwi-dsn"},
		},
	}
}

func dsnSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "wwi-dsn", Namespace: "default"},
		Data:       map[string][]byte{"connection-string": []byte("postgresql://user:pass@db:5432/wwi")},
	}
}

func reqFor(name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: name}}
}

func conditionOf(cr *ontologyv1alpha1.OntologyConnection, condType string) *metav1.Condition {
	return meta.FindStatusCondition(cr.Status.Conditions, condType)
}

// TestConnectionCreatedAndIngested covers the happy path: Secret present,
// backend creates the connection, catalog reports ingestion, conditions flip.
func TestConnectionCreatedAndIngested(t *testing.T) {
	cr := connectionCR()
	r, fb := newTestReconciler(t, cr, dsnSecret())
	fb.databases = []backend.Database{
		{ID: "db1", Name: "wwi", NumOfSchemas: 5, Pulled: "2026-12-09T12:00:00Z"},
	}

	// First pass: adds the finalizer and requeues.
	if _, err := r.Reconcile(context.Background(), reqFor("wwi")); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	// Second pass: creates the connection and observes ingestion.
	if _, err := r.Reconcile(context.Background(), reqFor("wwi")); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	// Re-fetch the CR: the reconciler updates the stored object, not the
	// test's original pointer.
	if err := r.Get(context.Background(), reqFor("wwi").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}

	if fb.createCalls != 1 {
		t.Errorf("expected 1 connection create call, got %d", fb.createCalls)
	}
	if got := conditionOf(cr, "Ready"); got == nil || got.Status != metav1.ConditionTrue {
		t.Errorf("Ready condition = %v, want True", got)
	}
	if got := conditionOf(cr, "Ingested"); got == nil || got.Status != metav1.ConditionTrue {
		t.Errorf("Ingested condition = %v, want True", got)
	}
	if cr.Status.IngestedTables != 102 { // 2 schemas x 51 tables from the fake
		t.Errorf("IngestedTables = %d, want 102", cr.Status.IngestedTables)
	}
}

// TestMissingSecretFailsReady covers the error path: no Secret -> Ready=False
// with a SecretUnavailable reason, and no backend create call.
func TestMissingSecretFailsReady(t *testing.T) {
	cr := connectionCR()
	r, fb := newTestReconciler(t, cr)

	if _, err := r.Reconcile(context.Background(), reqFor("wwi")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), reqFor("wwi")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	// Re-fetch: conditions live on the stored object.
	if err := r.Get(context.Background(), reqFor("wwi").NamespacedName, cr); err != nil {
		t.Fatalf("re-fetch: %v", err)
	}

	if got := conditionOf(cr, "Ready"); got == nil || got.Status != metav1.ConditionFalse || got.Reason != "SecretUnavailable" {
		t.Errorf("Ready condition = %v, want False/SecretUnavailable", got)
	}
	if fb.createCalls != 0 {
		t.Errorf("expected no create call without a Secret, got %d", fb.createCalls)
	}
}

// TestDeletionRemovesBackendConnection covers the finalizer path: a CR with a
// deletion timestamp triggers a backend DELETE and drops the finalizer.
func TestDeletionRemovesBackendConnection(t *testing.T) {
	cr := connectionCR()
	cr.Finalizers = []string{ontologyConnectionFinalizer}
	now := metav1.Now()
	cr.DeletionTimestamp = &now
	r, fb := newTestReconciler(t, cr, dsnSecret())
	fb.connections["wwi"] = true

	if _, err := r.Reconcile(context.Background(), reqFor("wwi")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if len(fb.deleteCalls) != 1 || fb.deleteCalls[0] != "wwi" {
		t.Errorf("delete calls = %v, want [wwi]", fb.deleteCalls)
	}
	// With the finalizer removed, the fake client GCs the object — the same
	// end state as a real cluster after the garbage collector runs.
	var gone ontologyv1alpha1.OntologyConnection
	if err := r.Get(context.Background(), reqFor("wwi").NamespacedName, &gone); err == nil {
		t.Errorf("expected CR to be gone after finalizer removal, still present")
	}
}
