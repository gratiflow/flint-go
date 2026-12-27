package monitor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/queue"
)

const (
	defaultQueueHealthWarnLag = 2 * time.Minute
	defaultQueueHealthFailLag = 10 * time.Minute
	defaultQueueName          = "default"
)

// QueueHealthConfig configures a read-only [HealthSource] that checks native
// Laravel queue targets and optional host queue snapshots for stalled workers
// based on the age of the oldest pending/eligible job.
type QueueHealthConfig struct {
	// ID uniquely identifies this HealthSource (defaults to "queues").
	ID string
	// Title labels the source on the Health page (defaults to "Queues").
	Title string
	// WarnLag marks a queue with pending work older than WarnLag as HealthWarning.
	// Zero defaults to 2 minutes.
	WarnLag time.Duration
	// FailLag marks a queue with pending work older than FailLag as HealthFailed.
	// Zero defaults to 10 minutes (below the 15-minute import confirmation window).
	FailLag time.Duration
	// Targets lists native Laravel queues to inspect.
	Targets []QueueMonitorTarget
	// Snapshots lists optional host-owned queue snapshot sources to inspect.
	Snapshots []QueueSnapshotSource
}

// QueueHealthSource builds an explicit opt-in [HealthSource] that reports
// queue depth and oldest-job lag so stalled workers are visible in monitor.Health.
func QueueHealthSource(cfg QueueHealthConfig) HealthSource {
	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		id = "queues"
	}
	title := strings.TrimSpace(cfg.Title)
	if title == "" {
		title = QueuesTitle
	}
	warnLag := cfg.WarnLag
	if warnLag <= 0 {
		warnLag = defaultQueueHealthWarnLag
	}
	failLag := cfg.FailLag
	if failLag <= 0 {
		failLag = defaultQueueHealthFailLag
	}
	if failLag < warnLag {
		failLag = warnLag
	}
	targets := slices.Clone(cfg.Targets)
	snapshots := slices.Clone(cfg.Snapshots)

	return HealthSource{
		ID:    id,
		Title: title,
		Read: func(ctx context.Context) ([]HealthCheckResult, error) {
			now := safeNow(ctx)
			results := make([]HealthCheckResult, 0, len(targets)+len(snapshots))
			if len(targets) > 0 {
				native, ok := safeQueueManager(ctx)
				for _, target := range targets {
					if !ok || native == nil {
						results = append(results, unavailableNativeQueueHealth(target, now))
						continue
					}
					results = append(results, checkNativeQueueHealth(ctx, native, target, now, warnLag, failLag))
				}
			}
			for _, src := range snapshots {
				results = append(results, checkSnapshotQueueHealth(ctx, src, now, warnLag, failLag))
			}
			return results, nil
		},
	}
}

func checkNativeQueueHealth(
	ctx context.Context,
	native *queue.Queue,
	target QueueMonitorTarget,
	now time.Time,
	warnLag, failLag time.Duration,
) HealthCheckResult {
	label := strings.TrimSpace(target.Title)
	conn := strings.TrimSpace(target.Connection)
	if conn == "" {
		conn = native.DefaultConnection()
	}
	queueName := strings.TrimSpace(target.Queue)
	if queueName == "" {
		if def, ok := native.QueueOf(conn); ok && def != "" {
			queueName = def
		} else {
			queueName = defaultQueueName
		}
	}
	name := conn + ":" + queueName
	if label == "" {
		label = name
	}
	res := HealthCheckResult{Name: name, Label: label, CheckedAt: now}
	if err := native.CheckConnection(conn); err != nil {
		res.Status = HealthFailed
		res.Summary = "Queue connection unavailable"
		return res
	}
	counts, supported, err := native.Sizes(ctx, conn, queueName)
	if err != nil {
		res.Status = HealthFailed
		res.Summary = "Queue status unavailable"
		return res
	}
	if !supported {
		res.Status = HealthSkipped
		res.Summary = "Driver does not report queue sizes"
		return res
	}
	return classifyQueueLag(res, counts.Pending, counts.Reserved, counts.OldestPending, now, warnLag, failLag)
}

func checkSnapshotQueueHealth(
	ctx context.Context,
	src QueueSnapshotSource,
	now time.Time,
	warnLag, failLag time.Duration,
) HealthCheckResult {
	name := strings.TrimSpace(src.Backend) + ":" + strings.TrimSpace(src.Title)
	label := strings.TrimSpace(src.Title)
	if label == "" {
		label = name
	}
	res := HealthCheckResult{Name: name, Label: label, CheckedAt: now}
	if src.Read == nil {
		res.Status = HealthFailed
		res.Summary = "Queue snapshot reader is not configured"
		return res
	}
	snap, err := src.Read(ctx)
	if err != nil {
		res.Status = HealthFailed
		res.Summary = "Queue snapshot unavailable"
		return res
	}
	return classifySnapshotQueueHealth(res, snap, now, warnLag, failLag)
}

func classifySnapshotQueueHealth(
	res HealthCheckResult,
	snap QueueSnapshot,
	now time.Time,
	warnLag, failLag time.Duration,
) HealthCheckResult {
	hasReady := snap.Ready != nil && *snap.Ready >= 0
	hasActive := snap.Active != nil && *snap.Active >= 0
	hasOldest := !snap.OldestEligibleAt.IsZero()
	if !hasReady && !hasActive && !hasOldest {
		res.Status = HealthSkipped
		res.Summary = "Queue snapshot reported no metrics"
		return res
	}
	var ready, active int64
	if hasReady {
		ready = *snap.Ready
	}
	if hasActive {
		active = *snap.Active
	}
	oldest := snap.OldestEligibleAt
	if (!hasReady || ready > 0) && !oldest.IsZero() && now.After(oldest) {
		lag := now.Sub(oldest)
		prefix := "Oldest job waiting"
		if hasReady {
			prefix = fmt.Sprintf("%d pending; oldest job waiting", ready)
		}
		switch {
		case lag >= failLag:
			res.Status = HealthFailed
			res.Summary = fmt.Sprintf("%s %s", prefix, lag.Round(time.Second))
			return res
		case lag >= warnLag:
			res.Status = HealthWarning
			res.Summary = fmt.Sprintf("%s %s", prefix, lag.Round(time.Second))
			return res
		}
	}
	res.Status = HealthOK
	switch {
	case hasReady && hasActive:
		res.Summary = fmt.Sprintf("%d pending, %d active", ready, active)
	case hasReady:
		res.Summary = fmt.Sprintf("%d pending, active unknown", ready)
	case hasActive:
		res.Summary = fmt.Sprintf("pending unknown, %d active", active)
	default:
		res.Summary = "Queue lag within threshold; counts unknown"
	}
	return res
}

func classifyQueueLag(
	res HealthCheckResult,
	ready, active int64,
	oldest time.Time,
	now time.Time,
	warnLag, failLag time.Duration,
) HealthCheckResult {
	if ready > 0 && !oldest.IsZero() && now.After(oldest) {
		lag := now.Sub(oldest)
		switch {
		case lag >= failLag:
			res.Status = HealthFailed
			res.Summary = fmt.Sprintf("%d pending; oldest job waiting %s", ready, lag.Round(time.Second))
			return res
		case lag >= warnLag:
			res.Status = HealthWarning
			res.Summary = fmt.Sprintf("%d pending; oldest job waiting %s", ready, lag.Round(time.Second))
			return res
		}
	}
	res.Status = HealthOK
	res.Summary = fmt.Sprintf("%d pending, %d active", ready, active)
	return res
}

func unavailableNativeQueueHealth(target QueueMonitorTarget, now time.Time) HealthCheckResult {
	conn := strings.TrimSpace(target.Connection)
	if conn == "" {
		conn = defaultQueueName
	}
	queueName := strings.TrimSpace(target.Queue)
	if queueName == "" {
		queueName = defaultQueueName
	}
	name := conn + ":" + queueName
	label := strings.TrimSpace(target.Title)
	if label == "" {
		label = name
	}
	return HealthCheckResult{
		Name:      name,
		Label:     label,
		Status:    HealthFailed,
		Summary:   "Queue manager unavailable",
		CheckedAt: now,
	}
}

func safeQueueManager(ctx context.Context) (q *queue.Queue, ok bool) {
	if ctx == nil {
		return nil, false
	}
	defer func() {
		if recover() != nil {
			q = nil
			ok = false
		}
	}()
	return queue.From(ctx), true
}

func safeNow(ctx context.Context) (now time.Time) {
	if ctx == nil {
		return time.Now().UTC()
	}
	defer func() {
		if recover() != nil {
			now = time.Now().UTC()
		}
	}()
	return date.Now(ctx)
}
