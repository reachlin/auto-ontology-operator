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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	"github.com/reachlin/auto-ontology-operator/internal/backend"
)

// ossieKeys are the three documents of an Apache Ossie export, in canonical
// order; the hash and the zip are built over whichever keys exist.
var ossieKeys = []string{"semantic_model.yaml", "ontology.yaml", "mapping.yaml"}

// OntologyImportReconciler reconciles a OntologyImport object: it watches
// the ConfigMap, re-imports the Ossie documents on change, and mirrors the
// backend's conflict envelope into status for a human to resolve.
type OntologyImportReconciler struct {
	client.Client
	Scheme  *runtime.Scheme
	Backend *backend.Client
}

// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyimports,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyimports/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=ontologyimports/finalizers,verbs=update
// +kubebuilder:rbac:groups=core,resources=configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile detects changes in the referenced ConfigMap and imports them.
// The loop is idempotent: the same document hashes to the same value, so a
// steady state performs no backend calls at all.
func (r *OntologyImportReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var cr ontologyv1alpha1.OntologyImport
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Load the ConfigMap and pick the import document. The backend accepts
	// exactly one Ossie YAML document — the semantic model (its datasets
	// carry the terms and mappings) — so that key is preferred; a lone
	// other key is accepted as-is.
	configMap := &corev1.ConfigMap{}
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: cr.Namespace,
		Name:      cr.Spec.Source.ConfigMapRef.Name,
	}, configMap); err != nil {
		return r.setSynced(ctx, &cr, false, "SourceMissing", fmt.Sprintf("ConfigMap %s/%s: %v", cr.Namespace, cr.Spec.Source.ConfigMapRef.Name, err))
	}

	document, hash, err := buildImportDocument(configMap.Data)
	if err != nil {
		return r.setSynced(ctx, &cr, false, "SourceInvalid", err.Error())
	}

	// No change since the last successful import: nothing to do.
	if cr.Status.LastAppliedHash == hash && meta.IsStatusConditionTrue(cr.Status.Conditions, "Imported") {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Synced",
			Status:  metav1.ConditionTrue,
			Reason:  "UpToDate",
			Message: "ConfigMap matches the last applied import",
		})
		if err := r.Status().Update(ctx, &cr); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
	}

	// Import via the backend. Before P4 instanceRef addressing lands, the
	// single configured backend URL applies.
	if err := r.Backend.ImportModel(document, cr.Spec.Replace); err != nil {
		if conflictErr, ok := err.(*backend.ImportConflictError); ok {
			cr.Status.Conflicts = nil
			for _, c := range conflictErr.Conflicts {
				cr.Status.Conflicts = append(cr.Status.Conflicts, ontologyv1alpha1.OntologyImportConflict{
					Kind:        c.Kind,
					ExistingIds: c.ExistingIds,
					EntityType:  c.EntityType,
					ProposedId:  c.ProposedId,
					Path:        c.Path,
				})
			}
			log.Info("Import refused by the backend; conflicts surfaced for review", "conflicts", len(cr.Status.Conflicts))
			meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
				Type:    "Imported",
				Status:  metav1.ConditionFalse,
				Reason:  "ImportConflict",
				Message: conflictErr.Error(),
			})
			meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
				Type:    "Synced",
				Status:  metav1.ConditionFalse,
				Reason:  "ImportConflict",
				Message: "Fix the conflicts in the source document; the next ConfigMap change re-imports",
			})
			if err := r.Status().Update(ctx, &cr); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
		}
		return r.setSynced(ctx, &cr, false, "ImportFailed", fmt.Sprintf("Could not import model: %v", err))
	}

	now := metav1.Now()
	cr.Status.LastAppliedHash = hash
	cr.Status.LastImportAt = &now
	cr.Status.Conflicts = nil
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Imported",
		Status:  metav1.ConditionTrue,
		Reason:  "ImportSucceeded",
		Message: "The backend accepted the Ossie document",
	})
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Synced",
		Status:  metav1.ConditionTrue,
		Reason:  "UpToDate",
		Message: "ConfigMap matches the last applied import",
	})
	if err := r.Status().Update(ctx, &cr); err != nil {
		return ctrl.Result{}, err
	}
	log.Info("Imported Ossie document", "hash", hash[:12])
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// buildImportDocument picks the document the backend imports: the semantic
// model when present (it carries the datasets), else the single available
// key. Returns the document bytes and its sha256.
func buildImportDocument(data map[string]string) ([]byte, string, error) {
	key := ""
	if _, ok := data["semantic_model.yaml"]; ok {
		key = "semantic_model.yaml"
	} else {
		present := []string{}
		for _, candidate := range ossieKeys {
			if _, ok := data[candidate]; ok {
				present = append(present, candidate)
			}
		}
		switch len(present) {
		case 0:
			return nil, "", fmt.Errorf("ConfigMap has none of the Ossie keys (%v)", ossieKeys)
		case 1:
			key = present[0]
		default:
			return nil, "", fmt.Errorf("ConfigMap has %v but no semantic_model.yaml; add the semantic model document", present)
		}
	}
	content := []byte(data[key])
	hash := sha256.Sum256(content)
	return content, hex.EncodeToString(hash[:]), nil
}

// setSynced records a non-fatal sync failure (missing/invalid source or
// backend error) and requeues.
func (r *OntologyImportReconciler) setSynced(ctx context.Context, cr *ontologyv1alpha1.OntologyImport, ok bool, reason, message string) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	log.Info(message)
	status := metav1.ConditionFalse
	if ok {
		status = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Synced",
		Status:  status,
		Reason:  reason,
		Message: message,
	})
	if err := r.Status().Update(ctx, cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *OntologyImportReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&ontologyv1alpha1.OntologyImport{}).
		Named("ontologyimport").
		Complete(r)
}
