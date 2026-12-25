package scheduler

import (
	"testing"
	"time"
)

func TestSchedulerWindowsAndPriority(t *testing.T) {
	svc := NewService()

	_, err := svc.Save(Rule{
		ID:            "work-limit",
		Name:          "Work Hours Limit",
		Enabled:       true,
		Days:          []int{int(time.Monday), int(time.Tuesday)},
		StartTime:     "09:00",
		EndTime:       "17:00",
		Action:        "limit",
		DownloadLimit: 2 * 1024 * 1024,
		Priority:      10,
	})
	if err != nil {
		t.Fatalf("Save work-limit: %v", err)
	}

	_, err = svc.Save(Rule{
		ID:        "night-pause",
		Name:      "Overnight Pause",
		Enabled:   true,
		Days:      []int{int(time.Monday)},
		StartTime: "23:00",
		EndTime:   "06:00",
		Action:    "pause",
		Priority:  20,
	})
	if err != nil {
		t.Fatalf("Save night-pause: %v", err)
	}

	// Monday 10:30 -> work-limit
	mon1030 := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC) // Monday
	if mon1030.Weekday() != time.Monday {
		t.Fatalf("expected Monday, got %v", mon1030.Weekday())
	}
	if r := svc.Evaluate(mon1030); r == nil || r.ID != "work-limit" {
		t.Fatalf("expected work-limit at Mon 10:30, got %+v", r)
	}

	// Monday 23:30 -> night-pause
	mon2330 := time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC)
	if r := svc.Evaluate(mon2330); r == nil || r.ID != "night-pause" {
		t.Fatalf("expected night-pause at Mon 23:30, got %+v", r)
	}

	// Tuesday 02:00 (overnight continuation from Monday 23:00) -> night-pause
	tue0200 := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	if r := svc.Evaluate(tue0200); r == nil || r.ID != "night-pause" {
		t.Fatalf("expected night-pause at Tue 02:00, got %+v", r)
	}

	// Wednesday 10:30 -> nil
	wed1030 := time.Date(2026, 12, 23, 10, 30, 0, 0, time.UTC)
	if r := svc.Evaluate(wed1030); r != nil {
		t.Fatalf("expected nil at Wed 10:30, got %+v", r)
	}

	// Options round-trip
	opts := svc.SaveToOptions()
	svc2 := NewService()
	svc2.LoadFromOptions(opts)
	if len(svc2.List()) != 2 {
		t.Fatalf("expected 2 rules after reload, got %d", len(svc2.List()))
	}
	if !svc2.Delete("work-limit") || len(svc2.List()) != 1 {
		t.Fatalf("expected delete to leave 1 rule")
	}
}
