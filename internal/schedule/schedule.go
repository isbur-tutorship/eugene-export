// Package schedule decides when the in-process daily sync is due.
// The serve process checks the local clock; cron is not required.
package schedule

import "time"

// LastSuccessMetaKey is the SQLite meta key holding YYYY-MM-DD of the last
// successful scheduled sync, in the schedule timezone.
const LastSuccessMetaKey = "last_success_date"

// Due reports whether local time is at or past hour:minute and today's
// successful run has not been recorded yet.
func Due(now time.Time, loc *time.Location, hour, minute int, lastSuccess string) bool {
	local := now.In(loc)
	if beforeSlot(local, hour, minute) {
		return false
	}
	return lastSuccess != local.Format("2006-01-02")
}

// Date is the calendar day of now in loc.
func Date(now time.Time, loc *time.Location) string {
	return now.In(loc).Format("2006-01-02")
}

// Slot is today's scheduled instant. It can be in the past when the run is overdue.
func Slot(now time.Time, loc *time.Location, hour, minute int) time.Time {
	local := now.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
}

// Next is the next scheduled instant that should still run.
// When today's slot is still ahead, it is today. When today's run already
// succeeded, it is tomorrow. When the slot has passed and has not succeeded,
// Next returns today's slot (the run is overdue).
func Next(now time.Time, loc *time.Location, hour, minute int, lastSuccess string) time.Time {
	local := now.In(loc)
	slot := Slot(now, loc, hour, minute)
	if lastSuccess == local.Format("2006-01-02") {
		return slot.AddDate(0, 0, 1)
	}
	return slot
}

func beforeSlot(local time.Time, hour, minute int) bool {
	if local.Hour() < hour {
		return true
	}
	if local.Hour() == hour && local.Minute() < minute {
		return true
	}
	return false
}
