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
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

// ontologyConnectionFinalizer protects the backend connection from leaking
// when the CR is deleted: the finalizer blocks deletion until the controller
// has removed the corresponding connection via the backend API.
const ontologyConnectionFinalizer = "ontology.the42.dev/finalizer"

// OntologyConnectionReconciler reconciles a OntologyConnection object against
// the auto-ontology backend: the CR is the declarative source of truth for a
// source-database connection; the backend REST API is the system of record.
type OntologyConnectionReconciler struct {
	client.Client
	Scheme  *runtime.Scheme
	Backend *backend.Client
}

// RBAC for the CRs this controller manages, the Secrets it reads (connection
// strings are never inline in the spec), and the Events it emits.
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyconnections,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyconnections/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyconnections/finalizers,verbs=update
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile moves the backend's connection for this resource towards the
// desired state. The loop is idempotent: every step is safe to re-run, and
// each backend call checks current state before acting.
//
// Steps:
//  1. Deletion in progress -> remove the backend connection, drop the finalizer.
//  2. Ensure the finalizer exists (before any backend write).
//  3. Resolve the connection string from the referenced Secret.
//  4. Create the backend connection if it does not exist yet.
//  5. Observe ingestion state and refresh status conditions.
//
// Failures land in conditions (Ready/Ingested) and are retried via a short
// requeue; success requeues on a slower cadence to keep the status fresh.
func (r *OntologyConnectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	// Re-fetch the CR before acting: the informer cache can be stale and
	// concurrent updates (finalizer, status) change the object under us.
	var cr ontologyv1alpha1.OntologyConnection
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Deletion path: clean up the external resource before releasing the
	// finalizer, so a CR delete never orphans a backend connection.
	if !cr.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(&cr, ontologyConnectionFinalizer) {
			if err := r.Backend.DeleteConnection(cr.Name); err != nil {
				log.Error(err, "Failed to delete backend connection", "database", cr.Name)
				return ctrl.Result{}, err
			}
			controllerutil.RemoveFinalizer(&cr, ontologyConnectionFinalizer)
			if err := r.Update(ctx, &cr); err != nil {
				return ctrl.Result{}, err
			}
			log.Info("Deleted backend connection", "database", cr.Name)
		}
		return ctrl.Result{}, nil
	}

	// Add the finalizer before any backend write so cleanup is always
	// possible. This Update triggers another reconcile event.
	if !controllerutil.ContainsFinalizer(&cr, ontologyConnectionFinalizer) {
		controllerutil.AddFinalizer(&cr, ontologyConnectionFinalizer)
		if err := r.Update(ctx, &cr); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// Connection strings live in Secrets, never in the spec: the spec only
	// references them, so `kubectl get` output and RBAC stay credential-free.
	dsn, err := r.connectionString(ctx, &cr)
	if err != nil {
		return r.setFailed(ctx, &cr, "SecretUnavailable", fmt.Sprintf("Could not read connection string: %v", err))
	}

	// The backend API takes structured connection fields, not a DSN; parse
	// the Secret's DSN into that shape before creating the connection.
	// The backend uses the database name as the catalog identity, so the CR
	// name must equal the DSN's database path — anything else would create
	// two identities for one database.
	connReq, err := backend.ParsePostgresDSN(dsn)
	if err != nil {
		return r.setFailed(ctx, &cr, "SecretInvalid", fmt.Sprintf("Could not parse connection string: %v", err))
	}
	if connReq.Database != cr.Name {
		return r.setFailed(ctx, &cr, "SecretInvalid",
			fmt.Sprintf("DSN database %q does not match resource name %q; rename the resource to the database name", connReq.Database, cr.Name))
	}
	connReq.Database = cr.Name
	connReq.TableAllow = cr.Spec.TableAllow
	connReq.TableDeny = cr.Spec.TableDeny

	if err := r.ensureConnection(ctx, &cr, connReq); err != nil {
		return r.setFailed(ctx, &cr, "ConnectionCreateFailed", fmt.Sprintf("Could not create backend connection: %v", err))
	}

	if err := r.observeIngestion(ctx, &cr); err != nil {
		// Ingestion lags connection creation by design (the backend ingests
		// asynchronously after a connection change). Degrade to Unknown and
		// retry on the next pass instead of failing the Ready condition.
		log.Info("Ingest status unavailable, will retry", "database", cr.Name, "err", err)
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Ingested",
			Status:  metav1.ConditionUnknown,
			Reason:  "IngestStatusUnavailable",
			Message: err.Error(),
		})
	}

	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Ready",
		Status:  metav1.ConditionTrue,
		Reason:  "ConnectionReady",
		Message: "Connection exists in the auto-ontology backend",
	})

	if err := r.Status().Update(ctx, &cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 60 * time.Second}, nil
}

// connectionString resolves the Secret holding the full SQLAlchemy-style
// connection string. The key name defaults to "connection-string".
func (r *OntologyConnectionReconciler) connectionString(ctx context.Context, cr *ontologyv1alpha1.OntologyConnection) (string, error) {
	ref := cr.Spec.ConnectionStringSecretRef
	key := ref.Key
	if key == "" {
		key = "connection-string"
	}
	secret := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: ref.Name}, secret); err != nil {
		return "", err
	}
	dsn, ok := secret.Data[key]
	if !ok || len(dsn) == 0 {
		return "", fmt.Errorf("secret %s/%s has no key %q", cr.Namespace, ref.Name, key)
	}
	return string(dsn), nil
}

// ensureConnection creates the backend connection when it is missing. The
// request carries connection credentials but they are never logged — the
// backend's own responses echo them, so log statements in this function carry
// names and dialects only.
// (Deep-diffing an existing connection's payload is a later phase: for now
// presence is the reconciled state.)
func (r *OntologyConnectionReconciler) ensureConnection(ctx context.Context, cr *ontologyv1alpha1.OntologyConnection, req backend.ConnectionRequest) error {
	log := logf.FromContext(ctx)
	connections, err := r.Backend.ListConnections()
	if err != nil {
		return err
	}
	for _, conn := range connections {
		if conn.DatabaseName == cr.Name {
			return nil
		}
	}
	if err := r.Backend.CreateConnection(req); err != nil {
		return err
	}
	log.Info("Created backend connection", "database", cr.Name, "dialect", cr.Spec.Dialect)
	return nil
}

// observeIngestion fills the Ingested condition and the schema/table counts
// from the catalog API. Table counting is best-effort: it walks
// schemas -> tables and tolerates a missing count until the next pass.
func (r *OntologyConnectionReconciler) observeIngestion(ctx context.Context, cr *ontologyv1alpha1.OntologyConnection) error {
	log := logf.FromContext(ctx)
	databases, err := r.Backend.ListDatabases()
	if err != nil {
		return err
	}
	for _, db := range databases {
		if db.Name != cr.Name {
			continue
		}
		cr.Status.IngestedSchemas = db.NumOfSchemas
		if db.Pulled != "" {
			if t, err := time.Parse(time.RFC3339, db.Pulled); err == nil {
				mt := metav1.NewTime(t)
				cr.Status.LastIngestAt = &mt
			}
		}
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Ingested",
			Status:  metav1.ConditionTrue,
			Reason:  "CatalogIngested",
			Message: fmt.Sprintf("Catalog ingested %d schemas at %s", db.NumOfSchemas, db.Pulled),
		})
		if tables, err := r.Backend.CountTables(db.ID); err == nil {
			cr.Status.IngestedTables = tables
		} else {
			log.Info("Could not count tables, will retry", "database", cr.Name, "err", err)
		}
		return nil
	}
	return fmt.Errorf("database %q not yet ingested", cr.Name)
}

// setFailed records a failure in the status conditions and returns without
// error so the normal requeue path retries on a short interval. Conditions
// carry the reason/message for `kubectl describe`-style debugging.
func (r *OntologyConnectionReconciler) setFailed(ctx context.Context, cr *ontologyv1alpha1.OntologyConnection, reason, message string) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	log.Info(message)
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Ready",
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: message,
	})
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Ingested",
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: message,
	})
	if err := r.Status().Update(ctx, cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *OntologyConnectionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&ontologyv1alpha1.OntologyConnection{}).
		Named("ontologyconnection").
		Complete(r)
}
