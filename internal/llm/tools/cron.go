package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/opencode-ai/opencode/internal/cron"
)

const (
	CronCreateToolName = "cron_create"
	CronDeleteToolName = "cron_delete"
	CronListToolName   = "cron_list"

	cronCreateDescription = `Schedule a recurring or one-shot job that fires a prompt into the agent on a cron schedule.

WHEN TO USE:
- When you need to perform a task on a recurring schedule (heartbeat, monitoring, periodic checks)
- When you need to set a delayed one-shot task

SCHEDULE FORMAT:
- Simple interval: "30s", "5m", "1h", "2h30m" (minimum 10s)
- 5-field cron: "*/5 * * * *" (minute hour day-of-month month day-of-week)

EXAMPLES:
- schedule: "1h", prompt: "Check build status", recurring: true — runs every hour
- schedule: "*/15 * * * *", prompt: "Run tests", recurring: true — runs every 15 minutes
- schedule: "5m", prompt: "Remind me to commit", recurring: false — fires once in 5 minutes

NOTES:
- Jobs auto-expire after 7 days by default (configurable via expires_hours)
- Non-recurring jobs fire once then are removed
- Small jitter is added to avoid exact :00/:30 marks`

	cronDeleteDescription = `Cancel a scheduled cron job by its ID.

Use cron_list first to find job IDs if needed.`

	cronListDescription = `List all scheduled cron jobs with their IDs, schedules, next fire times, and expiry.

Returns a formatted table of all active jobs, sorted by next fire time.`
)

// cron_create

type CronCreateParams struct {
	Schedule     string `json:"schedule"`
	Prompt       string `json:"prompt"`
	Recurring    bool   `json:"recurring"`
	ExpiresHours int    `json:"expires_hours"`
}

type cronCreateTool struct {
	scheduler *cron.Scheduler
}

func NewCronCreateTool(scheduler *cron.Scheduler) BaseTool {
	return &cronCreateTool{scheduler: scheduler}
}

func (t *cronCreateTool) Info() ToolInfo {
	return ToolInfo{
		Name:        CronCreateToolName,
		Description: cronCreateDescription,
		Parameters: map[string]any{
			"schedule": map[string]any{
				"type":        "string",
				"description": "Schedule expression: duration (e.g. '5m', '1h') or 5-field cron (e.g. '*/10 * * * *')",
			},
			"prompt": map[string]any{
				"type":        "string",
				"description": "The prompt text to inject into the agent when the job fires",
			},
			"recurring": map[string]any{
				"type":        "boolean",
				"description": "If true, the job repeats on schedule. If false, it fires once.",
			},
			"expires_hours": map[string]any{
				"type":        "integer",
				"description": "Hours until the job auto-expires. Defaults to 168 (7 days).",
			},
		},
		Required: []string{"schedule", "prompt"},
	}
}

func (t *cronCreateTool) Run(ctx context.Context, call ToolCall) (ToolResponse, error) {
	var params CronCreateParams
	if err := json.Unmarshal([]byte(call.Input), &params); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error parsing parameters: %s", err)), nil
	}

	if params.Schedule == "" {
		return NewTextErrorResponse("schedule is required"), nil
	}
	if params.Prompt == "" {
		return NewTextErrorResponse("prompt is required"), nil
	}

	expiry := cron.DefaultExpiry
	if params.ExpiresHours > 0 {
		expiry = time.Duration(params.ExpiresHours) * time.Hour
	}

	job, err := t.scheduler.Create(params.Schedule, params.Prompt, params.Recurring, expiry)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("failed to create job: %s", err)), nil
	}

	return NewTextResponse(fmt.Sprintf(
		"Created job %s\n  Schedule: %s\n  Recurring: %v\n  Next fire: %s\n  Expires: %s",
		job.ID,
		job.Schedule,
		job.Recurring,
		job.NextFire.Format(time.RFC3339),
		job.ExpiresAt.Format(time.RFC3339),
	)), nil
}

// cron_delete

type CronDeleteParams struct {
	JobID string `json:"job_id"`
}

type cronDeleteTool struct {
	scheduler *cron.Scheduler
}

func NewCronDeleteTool(scheduler *cron.Scheduler) BaseTool {
	return &cronDeleteTool{scheduler: scheduler}
}

func (t *cronDeleteTool) Info() ToolInfo {
	return ToolInfo{
		Name:        CronDeleteToolName,
		Description: cronDeleteDescription,
		Parameters: map[string]any{
			"job_id": map[string]any{
				"type":        "string",
				"description": "The ID of the cron job to delete",
			},
		},
		Required: []string{"job_id"},
	}
}

func (t *cronDeleteTool) Run(ctx context.Context, call ToolCall) (ToolResponse, error) {
	var params CronDeleteParams
	if err := json.Unmarshal([]byte(call.Input), &params); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("error parsing parameters: %s", err)), nil
	}

	if params.JobID == "" {
		return NewTextErrorResponse("job_id is required"), nil
	}

	if err := t.scheduler.Delete(params.JobID); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("failed to delete job: %s", err)), nil
	}

	return NewTextResponse(fmt.Sprintf("Deleted job %s", params.JobID)), nil
}

// cron_list

type cronListTool struct {
	scheduler *cron.Scheduler
}

func NewCronListTool(scheduler *cron.Scheduler) BaseTool {
	return &cronListTool{scheduler: scheduler}
}

func (t *cronListTool) Info() ToolInfo {
	return ToolInfo{
		Name:        CronListToolName,
		Description: cronListDescription,
		Parameters:  map[string]any{},
		Required:    []string{},
	}
}

func (t *cronListTool) Run(ctx context.Context, call ToolCall) (ToolResponse, error) {
	jobs := t.scheduler.List()
	if len(jobs) == 0 {
		return NewTextResponse("No scheduled jobs."), nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("%-10s %-15s %-10s %-25s %-25s %s\n",
		"ID", "Schedule", "Recurring", "Next Fire", "Expires", "Prompt"))
	b.WriteString(strings.Repeat("-", 120) + "\n")

	for _, job := range jobs {
		prompt := job.Prompt
		if len(prompt) > 40 {
			prompt = prompt[:40] + "..."
		}
		b.WriteString(fmt.Sprintf("%-10s %-15s %-10v %-25s %-25s %s\n",
			job.ID,
			job.Schedule,
			job.Recurring,
			job.NextFire.Format(time.RFC3339),
			job.ExpiresAt.Format(time.RFC3339),
			prompt,
		))
	}

	return NewTextResponse(b.String()), nil
}
