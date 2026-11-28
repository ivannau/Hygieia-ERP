// Package temporal separates civil dates from instants.
//
// A civil date is a calendar day with no timezone. An instant is a point on the
// UTC timeline. Converting a wall clock to an instant requires an explicit
// zone, and the conversion fails on a DST gap or an ambiguous overlap instead of
// guessing.
package temporal

import (
	"errors"
	"fmt"
	"time"
)

// package-var-ok: declared error sentinels, never reassigned.
var (
	// ErrNotACalendarDate marks an input that is not a YYYY-MM-DD calendar day.
	ErrNotACalendarDate = errors.New("temporal: not a calendar date")
	// ErrDSTGap marks a wall clock that does not exist in the zone.
	ErrDSTGap = errors.New("temporal: wall clock does not exist in zone")
	// ErrDSTAmbiguous marks a wall clock that occurs twice in the zone.
	ErrDSTAmbiguous = errors.New("temporal: wall clock occurs twice in zone")
)

const dateLayout = "2006-01-02"

// Date is a calendar day: no time, no zone.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// ParseDate reads a strict YYYY-MM-DD calendar day.
func ParseDate(value string) (Date, error) {
	parsed, err := time.Parse(dateLayout, value)
	if err != nil {
		return Date{}, fmt.Errorf("%w: %q", ErrNotACalendarDate, value)
	}
	return Date{Year: parsed.Year(), Month: parsed.Month(), Day: parsed.Day()}, nil
}

// String renders the canonical YYYY-MM-DD form.
func (d Date) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}

// IsZero reports whether the date is unset.
func (d Date) IsZero() bool { return d == Date{} }

// Compare returns -1, 0, or 1.
func (d Date) Compare(other Date) int {
	switch {
	case d.Year != other.Year:
		return compareInt(d.Year, other.Year)
	case d.Month != other.Month:
		return compareInt(int(d.Month), int(other.Month))
	default:
		return compareInt(d.Day, other.Day)
	}
}

// Before reports whether d is earlier than other.
func (d Date) Before(other Date) bool { return d.Compare(other) < 0 }

// After reports whether d is later than other.
func (d Date) After(other Date) bool { return d.Compare(other) > 0 }

// ParseInstant reads an RFC 3339 instant that carries an explicit offset or Z,
// and normalises it to UTC. A local date-time without an offset is rejected.
func ParseInstant(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("temporal: invalid instant %q: %w", value, err)
	}
	return parsed.UTC(), nil
}

// LocalToInstant resolves a facility wall clock to an instant.
//
// It returns ErrDSTGap when the wall clock does not exist (spring forward) and
// ErrDSTAmbiguous when it occurs twice (fall back). Callers must ask the user or
// the source system for an explicit offset in both cases; guessing would move a
// clinical or financial event to the wrong instant.
func LocalToInstant(location *time.Location, date Date, hour, minute, second int) (time.Time, error) {
	if location == nil {
		return time.Time{}, errors.New("temporal: nil location")
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 || second < 0 || second > 59 {
		return time.Time{}, fmt.Errorf("temporal: wall clock out of range %02d:%02d:%02d", hour, minute, second)
	}

	wallClock := fmt.Sprintf("%sT%02d:%02d:%02d", date, hour, minute, second)
	base := time.Date(date.Year, date.Month, date.Day, hour, minute, second, 0, time.UTC)

	// Every offset observed within two days of the requested day is a candidate.
	// An instant is a real answer only when its wall clock in the zone matches
	// the request exactly.
	seen := make(map[int]bool, 4)
	var matches []time.Time
	for delta := -48 * time.Hour; delta <= 48*time.Hour; delta += 15 * time.Minute {
		_, offset := base.Add(delta).In(location).Zone()
		if seen[offset] {
			continue
		}
		seen[offset] = true
		candidate := base.Add(-time.Duration(offset) * time.Second)
		if candidate.In(location).Format("2006-01-02T15:04:05") == wallClock {
			matches = append(matches, candidate)
		}
	}

	switch len(matches) {
	case 0:
		return time.Time{}, fmt.Errorf("%w: %s in %s", ErrDSTGap, wallClock, location)
	case 1:
		return matches[0].UTC(), nil
	default:
		return time.Time{}, fmt.Errorf("%w: %s in %s", ErrDSTAmbiguous, wallClock, location)
	}
}

func compareInt(left, right int) int {
	switch {
	case left < right:
		return -1
	case left > right:
		return 1
	default:
		return 0
	}
}
