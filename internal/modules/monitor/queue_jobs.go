package monitor

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"go.laravel.com/web"
)

const (
	QueueJobsPage = "Flint/Monitor/QueueJobs"
	Reserved      = "Reserved"
	Pending       = "Pending"
	Delayed       = "Delayed"
	delayMinutes  = "In {minutes} min"
	delayHours    = "In {hours} h {minutes} min"
)

// QueueJob contains only the visible projection. Raw queue envelopes stay in the handler.
type QueueJob struct {
	ID                                         int64
	Attempts                                   int
	AvailableAt                                time.Time
	Status, Delay                              string
	Wake, WorkflowUnavailable, Obsolete        bool
	WorkflowTitle, WorkflowURL, WorkflowStatus string
	Remove                                     *JobAction
}

type JobAction struct {
	URL          string `json:"url"`
	Confirmation string `json:"confirmation"`
}

func EligibilityDelay(ctx context.Context, delay time.Duration) string {
	minutes := int64(delay / time.Minute)
	switch {
	case minutes < 1:
		return monitorText(ctx, "In less than a minute")
	case minutes < 60:
		return monitorText(ctx, delayMinutes, "{minutes}", strconv.FormatInt(minutes, 10))
	default:
		return monitorText(ctx, delayHours,
			"{hours}", strconv.FormatInt(minutes/60, 10), "{minutes}", fmt.Sprintf("%02d", minutes%60))
	}
}

func RenderQueueJobs(title, queuesURL, nextURL string, jobs []QueueJob) *web.Response {
	s := screen{
		Title: cell{Text: title}, Description: queuedTasksTitle,
		Columns: []string{"Job ID", "Task", statusKey, "Eligible from", attemptsColumn, workflowKey, "Actions"},
		Empty:   "No queued tasks",
		Rows:    make([][]cell, 0, len(jobs)),
		Links:   []cell{{Key: QueuesTitle, URL: queuesURL}},
	}
	if nextURL != "" {
		s.Links = append(s.Links, cell{Key: "Next page", URL: nextURL})
	}
	for _, job := range jobs {
		s.Rows = append(s.Rows, job.cells())
	}
	return render(QueueJobsPage, s)
}

func (j QueueJob) cells() []cell {
	task := cell{Key: "Application task"}
	if j.Wake {
		task.Key = "Workflow wake-up"
	}
	if j.Obsolete {
		task.Note = &cell{Key: "The workflow has finished; this wake-up does no work."}
	}
	available := cell{Time: j.AvailableAt.UTC().Format(time.RFC3339), LocalTime: true}
	if j.Delay != "" {
		available.Note = &cell{Text: j.Delay}
	}
	var linked, action cell
	if j.WorkflowUnavailable {
		linked.Key = "Workflow status unavailable"
	} else if j.WorkflowURL != "" {
		linked = cell{
			Text: j.WorkflowTitle, URL: j.WorkflowURL,
			Note: &cell{Key: statusCell(j.WorkflowStatus).Key},
		}
	}
	if j.Remove != nil {
		action = cell{Key: "Remove queued wake-up", Remove: j.Remove}
	}
	return []cell{
		number(j.ID), task, {Key: j.Status}, available, number(int64(j.Attempts)), linked, action,
	}
}
