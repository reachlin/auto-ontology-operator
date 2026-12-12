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
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"helm.sh/helm/v3/pkg/release"

	ontologyv1alpha1 "github.com/reachlin/auto-ontology-operator/api/v1alpha1"
	helmclient "github.com/reachlin/auto-ontology-operator/internal/helm"
)

// autoOntologyFinalizer protects the helm release: deleting the CR must
// uninstall the release before the CR disappears.
const autoOntologyFinalizer = "ontology.the42.dev/finalizer"

// AutoOntologyReconciler reconciles a AutoOntology object by managing a helm
// release of the embedded auto-ontology chart: install on create, upgrade on
// spec change, uninstall on delete, and rollout state mirrored into
// conditions.
type AutoOntologyReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	Helm   *helmclient.Client
}

// RBAC: the CRs, plus everything the embedded chart creates in target
// namespaces (Deployments, Services, StatefulSets, Secrets, ConfigMaps,
// Jobs, PVCs, ServiceAccounts, Roles/Bindings, Ingresses) and the Events
// the controller emits.
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=autoontologies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=autoontologies/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=ontology.the42.dev,resources=autoontologies/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments;statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=services;secrets;configmaps;serviceaccounts;pods;persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile drives the helm release towards the CR's declared state.
// The loop is idempotent: every step re-checks current state before acting.
func (r *AutoOntologyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var cr ontologyv1alpha1.AutoOntology
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Deletion: uninstall the release (helm removes the workloads), then
	// drop the finalizer. A missing release is not an error — idempotent.
	if !cr.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(&cr, autoOntologyFinalizer) {
			if err := r.Helm.Uninstall(cr.Namespace, cr.Name); err != nil && !isReleaseNotFound(err) {
				log.Error(err, "Failed to uninstall helm release", "release", cr.Name)
				return ctrl.Result{}, err
			}
			controllerutil.RemoveFinalizer(&cr, autoOntologyFinalizer)
			if err := r.Update(ctx, &cr); err != nil {
				return ctrl.Result{}, err
			}
			log.Info("Uninstalled helm release", "release", cr.Name)
		}
		return ctrl.Result{}, nil
	}

	// Ensure the finalizer exists before creating the release.
	if !controllerutil.ContainsFinalizer(&cr, autoOntologyFinalizer) {
		controllerutil.AddFinalizer(&cr, autoOntologyFinalizer)
		if err := r.Update(ctx, &cr); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	chrt, err := r.Helm.LoadChart()
	if err != nil {
		return r.setFailed(ctx, &cr, "ChartLoadFailed", fmt.Sprintf("Could not load embedded chart: %v", err))
	}

	values, err := r.buildValues(ctx, &cr)
	if err != nil {
		return r.setFailed(ctx, &cr, "ValuesInvalid", fmt.Sprintf("Could not build chart values: %v", err))
	}

	// Install on first sight, upgrade on spec drift. Helm deduplicates: an
	// upgrade with unchanged values/chart is a no-op release (nil, nil).
	status, statusErr := r.Helm.Status(cr.Namespace, cr.Name)
	var rel *release.Release
	switch {
	case isReleaseNotFound(statusErr):
		rel, err = r.Helm.Install(cr.Namespace, cr.Name, chrt, values)
		if err != nil {
			return r.setFailed(ctx, &cr, "InstallFailed", fmt.Sprintf("Helm install failed: %v", err))
		}
		log.Info("Installed helm release", "release", cr.Name, "chart", rel.Chart.Metadata.Version)
	case statusErr != nil:
		return r.setFailed(ctx, &cr, "ReleaseStatusFailed", fmt.Sprintf("Could not read release status: %v", err))
	default:
		rel, err = r.Helm.Upgrade(cr.Namespace, cr.Name, chrt, values)
		if err != nil {
			return r.setFailed(ctx, &cr, "UpgradeFailed", fmt.Sprintf("Helm upgrade failed: %v", err))
		}
	}

	// After an unchanged upgrade, helm reports no release; the pre-upgrade
	// status still describes the deployed state.
	deployed := status == release.StatusDeployed
	if rel != nil {
		deployed = rel.Info.Status == release.StatusDeployed
	}
	if deployed {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Deployed",
			Status:  metav1.ConditionTrue,
			Reason:  "ReleaseDeployed",
			Message: "Helm release deployed",
		})
		cr.Status.Version = cr.Spec.Version
		if rel != nil {
			cr.Status.ChartVersion = rel.Chart.Metadata.Version
		}
	}

	// Healthy reflects the actual rollout: every Deployment owned by the
	// release must be Available. The chart labels its workloads with
	// app.kubernetes.io/instance=<release name>.
	healthy, err := r.deploymentsHealthy(ctx, cr.Namespace, cr.Name)
	if err != nil {
		return ctrl.Result{}, err
	}
	if healthy {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Healthy",
			Status:  metav1.ConditionTrue,
			Reason:  "RolloutComplete",
			Message: "All deployments of the release are available",
		})
	} else {
		meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
			Type:    "Healthy",
			Status:  metav1.ConditionFalse,
			Reason:  "RolloutInProgress",
			Message: "Waiting for deployments to become available",
		})
	}

	if err := r.Status().Update(ctx, &cr); err != nil {
		return ctrl.Result{}, err
	}

	// Poll faster while the rollout is still converging.
	if !healthy {
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}
	return ctrl.Result{RequeueAfter: 5 * time.Minute}, nil
}

// buildValues merges the CR spec into the chart's values: images, postgres
// storage, model endpoints (keys resolved from Secrets), appUrl, and the
// passthrough block last so it wins.
func (r *AutoOntologyReconciler) buildValues(ctx context.Context, cr *ontologyv1alpha1.AutoOntology) (map[string]any, error) {
	values := map[string]any{}

	if cr.Spec.Image != nil {
		if cr.Spec.Image.Backend != "" {
			values["backend"] = map[string]any{"image": map[string]any{"repository": cr.Spec.Image.Backend, "tag": ""}}
		}
		if cr.Spec.Image.Frontend != "" {
			values["frontend"] = map[string]any{"image": map[string]any{"repository": cr.Spec.Image.Frontend, "tag": ""}}
		}
		if cr.Spec.Image.MCP != "" {
			values["mcp"] = map[string]any{"image": map[string]any{"repository": cr.Spec.Image.MCP, "tag": ""}}
		}
	}
	// spec.version pins the tag everywhere an image is not overridden.
	if cr.Spec.Version != "" {
		for _, section := range []string{"backend", "frontend", "mcp"} {
			if _, ok := values[section]; !ok {
				values[section] = map[string]any{"image": map[string]any{"tag": cr.Spec.Version}}
			}
		}
	}

	if cr.Spec.Postgres != nil {
		pg := map[string]any{}
		if cr.Spec.Postgres.Storage != "" {
			pg["persistence"] = map[string]any{"size": cr.Spec.Postgres.Storage}
		}
		if cr.Spec.Postgres.StorageClass != "" {
			pg["persistence"] = map[string]any{"storageClass": cr.Spec.Postgres.StorageClass}
		}
		values["postgres"] = pg
	}

	// Bootstrap credentials from the referenced Secret — chart values only,
	// never logged.
	creds := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{
		Namespace: cr.Namespace,
		Name:      cr.Spec.Credentials.SecretRef.Name,
	}, creds); err != nil {
		return nil, fmt.Errorf("credentials secret: %w", err)
	}
	requireCred := func(key string) (string, error) {
		value, ok := creds.Data[key]
		if !ok || len(value) == 0 {
			return "", fmt.Errorf("credentials secret %s/%s has no key %q", cr.Namespace, creds.Name, key)
		}
		return string(value), nil
	}
	if v, err := requireCred("postgres-password"); err != nil {
		return nil, err
	} else {
		values["postgresPassword"] = v
	}
	if v, err := requireCred("admin-email"); err != nil {
		return nil, err
	} else {
		values["adminEmail"] = v
	}
	if v, err := requireCred("admin-password"); err != nil {
		return nil, err
	} else {
		values["adminPassword"] = v
	}

	// Model endpoints: the chart models a default triplet plus embed
	// endpoint/model (embed key falls back to the default key).
	if ep, ok := cr.Spec.ModelEndpoints["default"]; ok {
		if ep.Endpoint != "" {
			values["defaultModelsEndpoint"] = ep.Endpoint
		}
		if ep.Model != "" {
			values["defaultModelsModel"] = ep.Model
		}
		if ep.SecretRef != nil {
			key, err := r.secretValue(ctx, cr.Namespace, *ep.SecretRef)
			if err != nil {
				return nil, fmt.Errorf("default model key: %w", err)
			}
			values["defaultModelsApiKey"] = key
		}
	}
	if ep, ok := cr.Spec.ModelEndpoints["embed"]; ok {
		if ep.Endpoint != "" {
			values["embedEndpoint"] = ep.Endpoint
		}
		if ep.Model != "" {
			values["embedModel"] = ep.Model
		}
		// The chart has no embedApiKey; a distinct key lands via the
		// passthrough values once the fork chart gains one.
	}

	if cr.Spec.Ingress != nil && cr.Spec.Ingress.Host != "" {
		values["appUrl"] = "https://" + cr.Spec.Ingress.Host
	}

	// Passthrough block wins over everything above.
	for key, raw := range cr.Spec.Values {
		var decoded any
		if err := json.Unmarshal(raw.Raw, &decoded); err != nil {
			return nil, fmt.Errorf("values.%s: %w", key, err)
		}
		values[key] = decoded
	}
	return values, nil
}

// secretValue resolves one Secret key.
func (r *AutoOntologyReconciler) secretValue(ctx context.Context, namespace string, ref ontologyv1alpha1.SecretKeyRef) (string, error) {
	key := ref.Key
	if key == "" {
		key = "api-key"
	}
	secret := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, secret); err != nil {
		return "", err
	}
	value, ok := secret.Data[key]
	if !ok || len(value) == 0 {
		return "", fmt.Errorf("secret %s/%s has no key %q", namespace, ref.Name, key)
	}
	return string(value), nil
}

// deploymentsHealthy reports whether every Deployment carrying the release's
// helm instance label is Available.
func (r *AutoOntologyReconciler) deploymentsHealthy(ctx context.Context, namespace, releaseName string) (bool, error) {
	deployments := &appsv1.DeploymentList{}
	if err := r.List(ctx, deployments, client.InNamespace(namespace), client.MatchingLabels{
		"app.kubernetes.io/instance": releaseName,
	}); err != nil {
		return false, err
	}
	if len(deployments.Items) == 0 {
		// Right after install the Deployments may not exist yet.
		return false, nil
	}
	for _, deploy := range deployments.Items {
		available := false
		for _, cond := range deploy.Status.Conditions {
			if cond.Type == appsv1.DeploymentAvailable && cond.Status == corev1.ConditionTrue {
				available = true
			}
		}
		if !available {
			return false, nil
		}
	}
	return true, nil
}

// setFailed records a failure condition and returns without error so the
// normal requeue path retries.
func (r *AutoOntologyReconciler) setFailed(ctx context.Context, cr *ontologyv1alpha1.AutoOntology, reason, message string) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	log.Info(message)
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Deployed",
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: message,
	})
	meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{
		Type:    "Healthy",
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: message,
	})
	if err := r.Status().Update(ctx, cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// isReleaseNotFound reports whether the helm SDK error means "no release".
func isReleaseNotFound(err error) bool {
	return err != nil && (err.Error() == "release: not found")
}

// SetupWithManager sets up the controller with the Manager.
func (r *AutoOntologyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&ontologyv1alpha1.AutoOntology{}).
		Named("autoontology").
		Complete(r)
}
