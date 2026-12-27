package bootstrap

import (
	"context"
	"strings"
	"time"

	"go.laravel.com/config"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
	"github.com/gratiflow/flint-go/monitor"
)

func monitoringModules(
	env *config.Env, independent, hasAccess bool, modules []flint.Module, sources []monitor.QueueSnapshotSource,
) (configured []flint.Module, demo bool) {
	monitorWorkflows := independent && hasAccess && env.Bool("FLINT_WORKFLOW_MONITOR", true)
	monitorQueues := independent && hasAccess && env.Bool("FLINT_QUEUE_MONITOR", true)
	monitorHealth := independent && hasAccess && env.Bool("FLINT_HEALTH_MONITOR", false)
	monitorDemo := monitorWorkflows && monitorQueues && monitoringDemoEnabled(env)
	const group = "starter.monitoring"
	if monitorWorkflows || monitorQueues || monitorHealth {
		modules = append(modules, flint.Module{
			ID: group, Navigation: []flint.Navigation{{
				ID: group, Group: true, Title: "Monitoring", Titles: map[string]string{"ru": "Мониторинг"},
				Parent: flint.HomeDestination, Order: 84,
			}},
		})
	}
	add := func(m flint.Module) {
		for index, item := range m.Navigation {
			if item.Parent == flint.HomeDestination {
				m.Navigation[index].Parent = group
			}
		}
		modules = append(modules, m)
	}
	var policy *monitor.WorkflowConfig
	if monitorWorkflows {
		scenarios := map[string]monitor.WorkflowScenario{
			"flint.admin-invitation.v1": {
				Title: "Administrator invitation",
				Steps: map[string]string{"queue delivery": "Queue invitation email", "settle invitation 1": "Confirm invitation state"},
				SafeErrors: map[string]string{
					"administrator invitation did not reach a terminal state": "Invitation state could not be confirmed",
				},
			},
		}
		if monitorDemo {
			scenarios[seeders.MonitorScenario] = monitor.WorkflowScenario{
				Title:      "Demo order",
				Steps:      map[string]string{seeders.MonitorStep: "Prepare demo order"},
				SafeErrors: map[string]string{seeders.MonitorError: "Demo warehouse unavailable"},
			}
		}
		policy = &monitor.WorkflowConfig{Scenarios: scenarios, DefaultJournalSummary: true}
		add(monitor.Workflows(*policy))
	}
	var targets []monitor.QueueTarget
	if monitorQueues || monitorHealth {
		targets = []monitor.QueueTarget{{Title: "Default queue", DatabaseJobs: true, Workflows: policy}}
		if monitorDemo {
			targets = append(targets, monitor.QueueTarget{
				Title: "Demo jobs", DatabaseJobs: true, Workflows: policy, Connection: databaseDriver, Queue: seeders.MonitorQueue,
			})
		}
		if monitorDemo && len(sources) == 0 {
			sources = monitoringDemoSnapshots()
		}
	}
	if monitorQueues {
		add(monitor.Queues(monitor.QueueOptions{Targets: targets, Snapshots: sources}))
	}
	if monitorHealth {
		add(monitor.Health(monitor.HealthConfig{
			Sources: []monitor.HealthSource{
				monitor.QueueHealthSource(monitor.QueueHealthConfig{
					ID:        "starter-queues",
					Title:     "Queues",
					WarnLag:   2 * time.Minute,
					FailLag:   10 * time.Minute,
					Targets:   targets,
					Snapshots: sources,
				}),
			},
		}))
	}
	return modules, monitorDemo
}

// The disposable monitoring demo uses labeled synthetic data, never an Outbox worker.
func monitoringDemoSnapshots() []monitor.QueueSnapshotSource {
	return []monitor.QueueSnapshotSource{{
		Backend: "Outbox (demo fixture)", Title: "Demo delivery",
		Read: func(context.Context) (monitor.QueueSnapshot, error) {
			ready, active := int64(4), int64(0)
			return monitor.QueueSnapshot{Ready: &ready, Active: &active}, nil
		},
	}}
}

func monitoringDemoEnabled(env *config.Env) bool {
	return env.Bool("FLINT_MONITOR_DEMO", false) &&
		env.String("APP_ENV", "") == string(config.Local) &&
		env.String("QUEUE_CONNECTION", "") == databaseDriver &&
		env.String("WORKFLOW_STORE", "") == databaseDriver &&
		strings.HasPrefix(env.String("DATABASE_URL", ""), "sqlite:") &&
		env.String("DB_CONNECTION", "") == "" &&
		env.String("DB_WRITE_URL", "") == "" &&
		len(env.List("DB_READ_HOSTS")) == 0 &&
		env.String("DB_QUEUE_CONNECTION", "") == "" &&
		env.String("DB_WORKFLOW_CONNECTION", "") == ""
}
