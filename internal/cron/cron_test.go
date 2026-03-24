package cron

import (
	"context"
	"testing"
	"time"

	"github.com/opencode-ai/opencode/internal/pubsub"
)

func TestParseCronField(t *testing.T) {
	tests := []struct {
		name     string
		field    string
		min, max int
		wantLen  int
		wantErr  bool
	}{
		{"star", "*", 0, 59, 60, false},
		{"step", "*/15", 0, 59, 4, false},
		{"single", "5", 0, 59, 1, false},
		{"range", "1-5", 0, 59, 5, false},
		{"list", "1,3,5", 0, 59, 3, false},
		{"out of range", "60", 0, 59, 0, true},
		{"bad step", "*/0", 0, 59, 0, true},
		{"bad value", "abc", 0, 59, 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set, err := parseCronField(tt.field, tt.min, tt.max)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseCronField(%q) error = %v, wantErr = %v", tt.field, err, tt.wantErr)
				return
			}
			if !tt.wantErr && len(set) != tt.wantLen {
				t.Errorf("parseCronField(%q) len = %d, want %d", tt.field, len(set), tt.wantLen)
			}
		})
	}
}

func TestNextFireTime_Duration(t *testing.T) {
	now := time.Now()
	next, err := nextFireTime("1m", now)
	if err != nil {
		t.Fatal(err)
	}
	if next.Before(now.Add(1 * time.Minute)) {
		t.Errorf("next fire time %v is before now+1m %v", next, now.Add(1*time.Minute))
	}
	// With jitter, should be within 1m + maxJitter
	if next.After(now.Add(1*time.Minute + maxJitter + time.Second)) {
		t.Errorf("next fire time %v is too far in the future", next)
	}
}

func TestNextFireTime_TooShort(t *testing.T) {
	_, err := nextFireTime("5s", time.Now())
	if err == nil {
		t.Error("expected error for interval < 10s")
	}
}

func TestNextFireTime_CronExpression(t *testing.T) {
	now := time.Date(2026, 3, 23, 12, 0, 0, 0, time.UTC)
	next, err := nextFireTime("30 * * * *", now)
	if err != nil {
		t.Fatal(err)
	}
	// Next :30 after 12:00 should be 12:30 (plus jitter)
	if next.Hour() != 12 || next.Minute() != 30 {
		t.Errorf("expected 12:30, got %02d:%02d", next.Hour(), next.Minute())
	}
}

func TestNextFireTime_Invalid(t *testing.T) {
	_, err := nextFireTime("not a schedule", time.Now())
	if err == nil {
		t.Error("expected error for invalid schedule")
	}
}

func TestScheduler_CreateAndList(t *testing.T) {
	s := NewScheduler()

	job, err := s.Create("1h", "test prompt", true, DefaultExpiry)
	if err != nil {
		t.Fatal(err)
	}
	if job.ID == "" {
		t.Error("expected non-empty job ID")
	}
	if !job.Recurring {
		t.Error("expected recurring job")
	}

	jobs := s.List()
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if jobs[0].ID != job.ID {
		t.Errorf("job ID mismatch: %s != %s", jobs[0].ID, job.ID)
	}
}

func TestScheduler_Delete(t *testing.T) {
	s := NewScheduler()

	job, err := s.Create("1h", "test", true, DefaultExpiry)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(job.ID); err != nil {
		t.Fatal(err)
	}

	if len(s.List()) != 0 {
		t.Error("expected no jobs after delete")
	}

	if err := s.Delete("nonexistent"); err == nil {
		t.Error("expected error deleting nonexistent job")
	}
}

func TestScheduler_FiresEvent(t *testing.T) {
	s := NewScheduler()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s.Start(ctx)
	defer s.Stop()

	ch := s.Subscribe(ctx)

	// Create a job that fires almost immediately (10s is the minimum)
	_, err := s.Create("10s", "fire now", false, DefaultExpiry)
	if err != nil {
		t.Fatal(err)
	}

	// Wait for the event with a timeout
	select {
	case event := <-ch:
		if event.Type != pubsub.CreatedEvent {
			t.Errorf("expected created event, got %s", event.Type)
		}
		if event.Payload.Prompt != "fire now" {
			t.Errorf("expected 'fire now', got %q", event.Payload.Prompt)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("timeout waiting for cron event")
	}

	// Non-recurring job should be removed after firing
	time.Sleep(100 * time.Millisecond)
	if len(s.List()) != 0 {
		t.Error("expected non-recurring job to be removed after firing")
	}
}

func TestScheduler_Expiry(t *testing.T) {
	s := NewScheduler()

	// Create a job with very short expiry
	s.mu.Lock()
	s.seq++
	id := "cron_test_expire"
	s.jobs[id] = &Job{
		ID:        id,
		Schedule:  "1h",
		Prompt:    "should expire",
		Recurring: true,
		ExpiresAt: time.Now().Add(-1 * time.Second), // Already expired
		NextFire:  time.Now().Add(1 * time.Hour),
		CreatedAt: time.Now(),
	}
	s.mu.Unlock()

	// Tick should remove expired job
	s.tick(time.Now())

	if len(s.List()) != 0 {
		t.Error("expected expired job to be removed")
	}
}

func TestScheduler_EmptyPrompt(t *testing.T) {
	s := NewScheduler()
	_, err := s.Create("1h", "", true, DefaultExpiry)
	if err == nil {
		t.Error("expected error for empty prompt")
	}
}
