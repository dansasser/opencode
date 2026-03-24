package cron

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opencode-ai/opencode/internal/logging"
	"github.com/opencode-ai/opencode/internal/pubsub"
)

const (
	DefaultExpiry = 7 * 24 * time.Hour
	maxJitter     = 5 * time.Second
)

type CronEvent struct {
	JobID  string
	Prompt string
}

type Job struct {
	ID        string
	Schedule  string
	Prompt    string
	Recurring bool
	ExpiresAt time.Time
	NextFire  time.Time
	CreatedAt time.Time
}

type Scheduler struct {
	*pubsub.Broker[CronEvent]
	jobs   map[string]*Job
	mu     sync.RWMutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	seq    int
}

func NewScheduler() *Scheduler {
	return &Scheduler{
		Broker: pubsub.NewBroker[CronEvent](),
		jobs:   make(map[string]*Job),
	}
}

func (s *Scheduler) Start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Add(1)
	go s.run(ctx)
}

func (s *Scheduler) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	s.Broker.Shutdown()
}

func (s *Scheduler) run(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.tick(now)
		}
	}
}

func (s *Scheduler) tick(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var expired []string
	for id, job := range s.jobs {
		if now.After(job.ExpiresAt) {
			expired = append(expired, id)
			continue
		}
		if now.After(job.NextFire) || now.Equal(job.NextFire) {
			s.Publish(pubsub.CreatedEvent, CronEvent{
				JobID:  job.ID,
				Prompt: job.Prompt,
			})
			logging.Info("Cron job fired", "job_id", job.ID, "prompt", truncate(job.Prompt, 60))
			if job.Recurring {
				next, err := nextFireTime(job.Schedule, now)
				if err != nil {
					logging.Error("Failed to compute next fire time", "job_id", job.ID, "error", err)
					expired = append(expired, id)
					continue
				}
				job.NextFire = next
			} else {
				expired = append(expired, id)
			}
		}
	}
	for _, id := range expired {
		delete(s.jobs, id)
		logging.Info("Cron job removed", "job_id", id)
	}
}

func (s *Scheduler) Create(schedule, prompt string, recurring bool, expiry time.Duration) (*Job, error) {
	if prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	if expiry <= 0 {
		expiry = DefaultExpiry
	}

	now := time.Now()
	next, err := nextFireTime(schedule, now)
	if err != nil {
		return nil, fmt.Errorf("invalid schedule %q: %w", schedule, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	id := fmt.Sprintf("cron_%d", s.seq)

	job := &Job{
		ID:        id,
		Schedule:  schedule,
		Prompt:    prompt,
		Recurring: recurring,
		ExpiresAt: now.Add(expiry),
		NextFire:  next,
		CreatedAt: now,
	}
	s.jobs[id] = job
	logging.Info("Cron job created", "job_id", id, "schedule", schedule, "recurring", recurring)
	return job, nil
}

func (s *Scheduler) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.jobs[id]; !ok {
		return fmt.Errorf("job %q not found", id)
	}
	delete(s.jobs, id)
	logging.Info("Cron job deleted", "job_id", id)
	return nil
}

func (s *Scheduler) List() []*Job {
	s.mu.RLock()
	defer s.mu.RUnlock()

	jobs := make([]*Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		cp := *job
		jobs = append(jobs, &cp)
	}
	sort.Slice(jobs, func(i, j int) bool {
		return jobs[i].NextFire.Before(jobs[j].NextFire)
	})
	return jobs
}

// nextFireTime computes the next fire time from a schedule expression.
// Supports two formats:
//   - Simple interval: "30s", "5m", "1h", "2h30m"
//   - 5-field cron: "*/5 * * * *" (min hour dom month dow)
//
// A small jitter is added to avoid exact :00/:30 marks.
func nextFireTime(schedule string, from time.Time) (time.Time, error) {
	schedule = strings.TrimSpace(schedule)

	// Try simple interval first
	if d, err := time.ParseDuration(schedule); err == nil {
		if d < 10*time.Second {
			return time.Time{}, fmt.Errorf("interval must be at least 10s")
		}
		jitter := time.Duration(rand.Int63n(int64(maxJitter)))
		return from.Add(d).Add(jitter), nil
	}

	// Try 5-field cron expression
	fields := strings.Fields(schedule)
	if len(fields) != 5 {
		return time.Time{}, fmt.Errorf("expected duration (e.g. 5m, 1h) or 5-field cron expression")
	}

	return nextCronTime(fields, from)
}

// nextCronTime finds the next time matching a 5-field cron expression.
// Fields: minute hour day-of-month month day-of-week
// Supports: numbers, *, */N, ranges (1-5), lists (1,3,5)
func nextCronTime(fields []string, from time.Time) (time.Time, error) {
	minuteSet, err := parseCronField(fields[0], 0, 59)
	if err != nil {
		return time.Time{}, fmt.Errorf("minute field: %w", err)
	}
	hourSet, err := parseCronField(fields[1], 0, 23)
	if err != nil {
		return time.Time{}, fmt.Errorf("hour field: %w", err)
	}
	domSet, err := parseCronField(fields[2], 1, 31)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-month field: %w", err)
	}
	monthSet, err := parseCronField(fields[3], 1, 12)
	if err != nil {
		return time.Time{}, fmt.Errorf("month field: %w", err)
	}
	dowSet, err := parseCronField(fields[4], 0, 6)
	if err != nil {
		return time.Time{}, fmt.Errorf("day-of-week field: %w", err)
	}

	// Start searching from the next minute
	t := from.Truncate(time.Minute).Add(time.Minute)
	limit := from.Add(366 * 24 * time.Hour)

	for t.Before(limit) {
		if !monthSet[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !domSet[t.Day()] || !dowSet[int(t.Weekday())] {
			t = t.Add(24 * time.Hour)
			t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
			continue
		}
		if !hourSet[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !minuteSet[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		jitter := time.Duration(rand.Int63n(int64(maxJitter)))
		return t.Add(jitter), nil
	}
	return time.Time{}, fmt.Errorf("no matching time found within a year")
}

// parseCronField parses a single cron field into a set of allowed values.
func parseCronField(field string, min, max int) (map[int]bool, error) {
	set := make(map[int]bool)

	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			for i := min; i <= max; i++ {
				set[i] = true
			}
			continue
		}
		if strings.HasPrefix(part, "*/") {
			step, err := strconv.Atoi(strings.TrimPrefix(part, "*/"))
			if err != nil || step <= 0 {
				return nil, fmt.Errorf("invalid step %q", part)
			}
			for i := min; i <= max; i += step {
				set[i] = true
			}
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err := strconv.Atoi(bounds[0])
			if err != nil {
				return nil, fmt.Errorf("invalid range start %q", bounds[0])
			}
			hi, err := strconv.Atoi(bounds[1])
			if err != nil {
				return nil, fmt.Errorf("invalid range end %q", bounds[1])
			}
			if lo < min || hi > max || lo > hi {
				return nil, fmt.Errorf("range %d-%d out of bounds (%d-%d)", lo, hi, min, max)
			}
			for i := lo; i <= hi; i++ {
				set[i] = true
			}
			continue
		}
		val, err := strconv.Atoi(part)
		if err != nil {
			return nil, fmt.Errorf("invalid value %q", part)
		}
		if val < min || val > max {
			return nil, fmt.Errorf("value %d out of bounds (%d-%d)", val, min, max)
		}
		set[val] = true
	}
	return set, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
