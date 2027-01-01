// Package monitor renders the panel's queue and workflow pages from authorized data.
package monitor

import (
	"strconv"

	"go.laravel.com/inertia"
	"go.laravel.com/web"
)

const (
	statusKey        = "Status"
	unknownStatus    = "Unknown status"
	queuedTasksTitle = "Queued tasks"
	attemptsColumn   = "Attempts"
)

type Action struct {
	URL            string `json:"url"`
	ConfirmTitle   string `json:"confirmTitle,omitempty"`
	ConfirmMessage string `json:"confirmMessage,omitempty"`
	ConfirmLabel   string `json:"confirmLabel,omitempty"`
	Danger         bool   `json:"danger,omitzero"`
}

type AttemptNote struct {
	Attempt  int    `json:"attempt"`
	FailedAt string `json:"failedAt,omitempty"`
	Error    string `json:"error,omitempty"`
}

type cell struct {
	Text      string        `json:"text,omitempty"`
	Key       string        `json:"key,omitempty"`
	URL       string        `json:"url,omitempty"`
	Time      string        `json:"time,omitempty"`
	LocalTime bool          `json:"localTime,omitzero"`
	Tone      string        `json:"tone,omitempty"`
	Remove    *JobAction    `json:"remove,omitempty"`
	Action    *Action       `json:"action,omitempty"`
	Note      *cell         `json:"note,omitempty"`
	History   []AttemptNote `json:"history,omitempty"`
}

type table struct {
	Description string   `json:"description"`
	Columns     []string `json:"columns"`
	Rows        [][]cell `json:"rows"`
}

type screen struct {
	Snapshots   *table   `json:"snapshots,omitempty"`
	Title       cell     `json:"title"`
	Description string   `json:"description"`
	Columns     []string `json:"columns"`
	Rows        [][]cell `json:"rows"`
	Empty       string   `json:"empty,omitempty"`
	Links       []cell   `json:"links,omitempty"`
	Highlights  []cell   `json:"highlights,omitempty"`
}

func render(page string, data screen) *web.Response {
	return inertia.Render(page, inertia.Props{"monitor": data}).WithHeader("Cache-Control", "private, no-store")
}

func number(n int64) cell { return cell{Text: strconv.FormatInt(n, 10)} }

func statusCell(value string) cell {
	const (
		neutral = "neutral"
		active  = "active"
	)
	labels := map[string]cell{
		"pending":   {Key: Pending, Tone: neutral},
		"waiting":   {Key: "Waiting", Tone: neutral},
		"running":   {Key: "Running", Tone: active},
		"completed": {Key: "Completed", Tone: active},
		"ok":        {Key: "Healthy", Tone: active},
		"warning":   {Key: "Warning", Tone: "warning"},
		"skipped":   {Key: "Skipped", Tone: neutral},
		"failed":    {Key: "Failed", Tone: "danger"},
		"cancelled": {Key: "Cancelled", Tone: neutral},
	}
	if label, ok := labels[value]; ok {
		return label
	}
	return cell{Key: unknownStatus, Tone: neutral}
}
