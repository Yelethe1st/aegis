package controller

import (
	"context"
	"reflect"

	platform "github.com/Yelethe1st/aegis/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// readiness is the Ready condition Aegis reports for an application.
type readiness struct {
	status  metav1.ConditionStatus
	reason  string
	message string
}

func notReady(reason, message string) readiness {
	return readiness{status: metav1.ConditionFalse, reason: reason, message: message}
}

// deploymentReadiness reports whether dep's current revision has rolled out
// the desired replica count. A Deployment whose status lags its generation is
// never considered ready.
func deploymentReadiness(dep *appsv1.Deployment, desired int32) readiness {
	for _, c := range dep.Status.Conditions {
		if c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse && c.Reason == "ProgressDeadlineExceeded" {
			return notReady(platform.ReasonRolloutFailed, "Deployment exceeded its progress deadline")
		}
	}
	s := dep.Status
	if s.ObservedGeneration >= dep.Generation && s.UpdatedReplicas == desired && s.AvailableReplicas == desired && s.Replicas == desired {
		return readiness{status: metav1.ConditionTrue, reason: platform.ReasonAvailable, message: "Desired replicas are available"}
	}
	return notReady(platform.ReasonProgressing, "Waiting for the current Deployment revision to become available")
}

// setStatus patches app's status, skipping the API call when nothing changed,
// and records an Event when the Ready condition's status or reason changes.
func (r *ApplicationReconciler) setStatus(ctx context.Context, app *platform.PlatformApplication, ready readiness, readyReplicas int32) error {
	before := app.DeepCopy()
	previous := meta.FindStatusCondition(before.Status.Conditions, platform.ConditionReady)
	app.Status.ObservedGeneration = app.Generation
	app.Status.ReadyReplicas = readyReplicas
	app.Status.URL = ""
	if app.Spec.Exposed() && r.Exposure.Available {
		app.Status.URL = r.Exposure.URL(app)
	}
	app.Status.Database = nil
	if app.Spec.Database != nil && r.Databases.Available {
		app.Status.Database = &platform.DatabaseStatus{BackupName: backupName(app)}
	}
	meta.SetStatusCondition(&app.Status.Conditions, metav1.Condition{
		Type:               platform.ConditionReady,
		Status:             ready.status,
		Reason:             ready.reason,
		Message:            ready.message,
		ObservedGeneration: app.Generation,
	})
	if reflect.DeepEqual(before.Status, app.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, app, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return err
	}
	if previous == nil || previous.Status != ready.status || previous.Reason != ready.reason {
		eventType := corev1.EventTypeNormal
		if ready.status == metav1.ConditionFalse && ready.reason != platform.ReasonProgressing {
			eventType = corev1.EventTypeWarning
		}
		r.Recorder.Eventf(app, nil, eventType, ready.reason, platform.EventActionReconcile, "%s", ready.message)
	}
	return nil
}
