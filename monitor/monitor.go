// Package monitor exposes optional read-only queue, workflow, and model-field
// diagnostic modules for Flint panels.
package monitor

import (
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/modules/modelfields"
	monitormod "github.com/gratiflow/flint-go/internal/modules/monitor"
	"github.com/gratiflow/flint-go/internal/modules/workflowmonitor"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	// QueuesView permits reading the configured queue snapshots.
	QueuesView = monitormod.QueuesView
	// QueuesRetry permits triggering an idempotent retry on an external queue job.
	QueuesRetry = monitormod.QueuesRetry
	// QueueViewSummary allows showing a queue's name, counts and health.
	QueueViewSummary = monitormod.QueueViewSummary
	// QueueInspectJobs allows linking and reading jobs after summary access.
	QueueInspectJobs = monitormod.QueueInspectJobs
	// QueueRetryJob allows external job retry after summary and inspection access.
	QueueRetryJob = monitormod.QueueRetryJob
	// HealthView permits reading the service health page and dashboard widget.
	HealthView = monitormod.HealthView
	// HealthOK indicates a healthy service check.
	HealthOK = monitormod.HealthOK
	// HealthWarning indicates a degraded or warning service check.
	HealthWarning = monitormod.HealthWarning
	// HealthFailed indicates a failed service check.
	HealthFailed = monitormod.HealthFailed
	// HealthSkipped indicates a skipped service check.
	HealthSkipped = monitormod.HealthSkipped
	// WorkflowsView permits reading configured workflow runs.
	WorkflowsView = workflowmonitor.View
	// WorkflowsErrorsView permits reading workflow failure diagnostics.
	WorkflowsErrorsView = workflowmonitor.ErrorsView
	// ModelFieldsView is the permission registered for the model field map with Access.
	ModelFieldsView = modelfields.View
	// AdminInvitationWorkflowName is the native Laravel Workflow name for Flint admin invitations.
	AdminInvitationWorkflowName = "flint.admin-invitation.v1"
)

// AdminInvitationScenario returns the built-in workflow monitor metadata for
// Flint's administrator invitation workflow so hosts do not copy internal step names.
func AdminInvitationScenario() WorkflowScenario {
	return WorkflowScenario{
		Title: "Administrator invitation",
		Steps: map[string]string{
			"queue delivery":      "Queue invitation email",
			"settle invitation 1": "Confirm invitation state",
		},
		SafeErrors: map[string]string{
			"administrator invitation did not reach a terminal state": "Invitation state could not be confirmed",
		},
	}
}

type (
	// QueueOptions configures read-only queue monitoring targets and optional snapshots.
	QueueOptions = monitormod.QueueMonitorOptions
	// QueueTarget names a native queue with optional summary and inspection restrictions.
	QueueTarget = monitormod.QueueMonitorTarget
	// QueuePolicy narrows global permissions on a native queue and its health checks.
	QueuePolicy = monitormod.QueuePolicy
	// QueueSnapshot reports queue depth and optional timing from a host source.
	QueueSnapshot = monitormod.QueueSnapshot
	// QueueSnapshotSource reads one queue from a host-owned backend.
	QueueSnapshotSource = monitormod.QueueSnapshotSource
	// ExternalQueueAttempt records one historical execution attempt of an external job.
	ExternalQueueAttempt = monitormod.ExternalQueueAttempt
	// ExternalQueueJob is a safe projection of one job in a host-owned external queue.
	ExternalQueueJob = monitormod.ExternalQueueJob
	// ExternalQueueAdapter connects an inspectable external queue to the queue monitor.
	ExternalQueueAdapter = monitormod.ExternalQueueAdapter
	// QueueAction names an operation checked by QueuePolicy.Authorize or ExternalQueueAdapter.Authorize.
	QueueAction = monitormod.QueueAction
	// HealthStatus classifies one service health reading.
	HealthStatus = monitormod.HealthStatus
	// HealthCheckResult is one service or background worker health reading.
	HealthCheckResult = monitormod.HealthCheckResult
	// HealthSource reads health checks from a host dependency or background worker.
	HealthSource = monitormod.HealthSource
	// HealthConfig configures the built-in read-only service health module.
	HealthConfig = monitormod.HealthConfig
	// QueueHealthConfig configures a QueueHealthSource that monitors queue depth and lag.
	QueueHealthConfig = monitormod.QueueHealthConfig
	// WorkflowConfig controls which native runs a panel may show.
	WorkflowConfig = workflowmonitor.Config
	// WorkflowScenario describes an explicitly visible workflow type.
	WorkflowScenario = workflowmonitor.Scenario
)

// Queues exposes read-only depths from Laravel's configured queue drivers,
// optional host-owned queue snapshots, and external queue adapters.
func Queues(options QueueOptions) panelweb.Module {
	return monitormod.QueueModule(options)
}

// Health adds a read-only service health page and optional dashboard monitor
// widget backed by host-provided health sources.
func Health(cfg HealthConfig) panelweb.Module {
	return monitormod.HealthModule(cfg)
}

// QueueHealthSource returns a read-only HealthSource that checks native Laravel
// queue targets and optional host queue snapshots for worker lag and stalls.
func QueueHealthSource(cfg QueueHealthConfig) HealthSource {
	return monitormod.QueueHealthSource(cfg)
}

// Workflows adds optional read-only views of the native Laravel journal.
func Workflows(cfg WorkflowConfig) panelweb.Module {
	return monitormod.WorkflowModule(cfg)
}

// ModelFields installs an optional read-only diagnostic page. Authorize must
// explicitly permit disclosure of a resource's storage metadata.
func ModelFields(authorize func(r *web.Request, resource string) bool) panelweb.Module {
	module := modelfields.New(authorize, nil)
	panelweb.SetModuleFeature(&module, modelfields.Feature{Authorize: authorize})
	return module
}
