package schedule

import "testing"
import "time"

func TestDueOncePerCalendarDay(t *testing.T) {
	loc := time.FixedZone("MSK", 3*60*60)
	// 2026-12-08 08:59 MSK
	early := time.Date(2026, 12, 8, 8, 59, 30, 0, loc)
	if Due(early, loc, 9, 0, "") {
		t.Fatal("before the slot")
	}
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, loc)
	if !Due(at, loc, 9, 0, "") {
		t.Fatal("at the slot")
	}
	later := time.Date(2026, 12, 8, 18, 15, 0, 0, loc)
	if !Due(later, loc, 9, 0, "") {
		t.Fatal("overdue same day should still fire")
	}
	if Due(later, loc, 9, 0, "2026-12-08") {
		t.Fatal("already succeeded today")
	}
	nextDay := time.Date(2026, 12, 9, 9, 5, 0, 0, loc)
	if !Due(nextDay, loc, 9, 0, "2026-12-08") {
		t.Fatal("next calendar day")
	}
}

func TestNext(t *testing.T) {
	loc := time.FixedZone("MSK", 3*60*60)
	early := time.Date(2026, 12, 8, 8, 0, 0, 0, loc)
	want := time.Date(2026, 12, 8, 9, 30, 0, 0, loc)
	if got := Next(early, loc, 9, 30, ""); !got.Equal(want) {
		t.Fatalf("next = %s", got)
	}
	done := time.Date(2026, 12, 8, 12, 0, 0, 0, loc)
	tomorrow := time.Date(2026, 12, 9, 9, 30, 0, 0, loc)
	if got := Next(done, loc, 9, 30, "2026-12-08"); !got.Equal(tomorrow) {
		t.Fatalf("next after success = %s", got)
	}
	if Date(done, loc) != "2026-12-08" {
		t.Fatal(Date(done, loc))
	}
}

func TestMinuteBoundary(t *testing.T) {
	loc := time.FixedZone("UTC", 0)
	almost := time.Date(2026, 1, 2, 7, 14, 59, 0, loc)
	if Due(almost, loc, 7, 15, "") {
		t.Fatal("one minute early")
	}
	hit := time.Date(2026, 1, 2, 7, 15, 0, 0, loc)
	if !Due(hit, loc, 7, 15, "") {
		t.Fatal("on the minute")
	}
}
