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
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

// SemanticCompilationReconciler reconciles a SemanticCompilation object:
// the CR declares that the backend should compile the semantic layer, and the
// controller triggers runs and mirrors the backend's state into conditions.
type SemanticCompilationReconciler struct {
	client.Client
	Scheme  *runtime.Scheme
	Backend *backend.Client
}

// +kubebuilder:rbac:groups=ontology.the42.dev,resources=semanticcompilations,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=semanticcompilations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=semanticcompilations/finalizers,verbs=update

// Reconcile triggers a compilation run and mirrors the backend's reported
// state into the CR's status conditions.
//
// The backend runs compilation asynchronously; the trigger endpoint is
// idempotent (it asks the scheduler to run "now"). While the backend reports
// running, this controller requeues on a short interval to track progress.
// When suspended, the CR only mirrors state and never triggers new runs.
func (r *SemanticCompilationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	// Re-fetch before acting (cache may be stale).
	var cr ontologyv1alpha1.SemanticCompilation
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Suspend pauses triggering; an in-flight run is never cancelled (the
	// backend has no cancel semantic, and cancelling mid-compile leaves a
	// half-written layer).
	if !cr.Spec.Suspend {
		if err := r.Backend.TriggerCompilation(); err != nil {
			log.Error(err, "Failed to trigger compilation")
			meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
				Type:    "Running",
				Status:  metav1.ConditionFalse,
				Reason:  "TriggerFailed",
				Message: err.Error(),
			})
			if serr := r.Status().Update(ctx, &cr); serr != nil {
				return ctrl.Result{}, serr
			}
			return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
		}
	}

	// Mirror the backend state. The backend's timestamps are strings; parse
	// leniently so a malformed value degrades to "no signal" instead of
	// failing the reconcile.
	status, err := r.Backend.GetCompilationStatus()
	if err != nil {
		log.Error(err, "Failed to read compilation status")
		return ctrl.Result{RequeueAfter: 30 * time.Second}, err
	}

	if status.Running {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Running",
			Status:  metav1.ConditionTrue,
			Reason:  "CompilationInFlight",
			Message: "A semantic compilation pass is running",
		})
	} else {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Running",
			Status:  metav1.ConditionFalse,
			Reason:  "CompilationIdle",
			Message: "No compilation pass is running",
		})
	}

	// Succeeded reflects the latest terminal outcome. A newer failure wins
	// over an older success — the backend reports both timestamps, and the
	// most recent one is the truth about the current state of the layer.
	if t, err := time.Parse(time.RFC3339, status.LastSuccessAt); err == nil {
		mt := metav1.NewTime(t)
		cr.Status.LastSuccessAt = &mt
	}
	if t, err := time.Parse(time.RFC3339, status.LastFailureAt); err == nil {
		mt := metav1.NewTime(t)
		cr.Status.LastFailureAt = &mt
	}
	switch {
	case cr.Status.LastFailureAt != nil &&
		(cr.Status.LastSuccessAt == nil || cr.Status.LastFailureAt.After(cr.Status.LastSuccessAt.Time)):
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Succeeded",
			Status:  metav1.ConditionFalse,
			Reason:  "CompilationFailed",
			Message: "The most recent compilation pass failed; see backend logs for details",
		})
	case cr.Status.LastSuccessAt != nil:
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Succeeded",
			Status:  metav1.ConditionTrue,
			Reason:  "CompilationSucceeded",
			Message: "The most recent compilation pass succeeded",
		})
	default:
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Succeeded",
			Status:  metav1.ConditionUnknown,
			Reason:  "NoPassRecorded",
			Message: "The backend has not recorded a completed pass yet",
		})
	}

	if err := r.Status().Update(ctx, &cr); err != nil {
		return ctrl.Result{}, err
	}

	// Track faster while a pass is in flight; slow heartbeat otherwise.
	if status.Running {
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *SemanticCompilationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&ontologyv1alpha1.SemanticCompilation{}).
		Named("semanticcompilation").
		Complete(r)
}
