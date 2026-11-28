// Package clock makes time an injected dependency, so business rules never read
// the wall clock directly and tests never sleep.
package clock

import "time"

// Clock reports the current instant in UTC.
type Clock interface {
	Now() time.Time
}

// System reads the operating system clock.
type System struct{}

// Now returns the current instant in UTC.
func (System) Now() time.Time { return time.Now().UTC() }

// Fixed returns a constant instant. Use it in tests and in replays.
type Fixed struct {
	T time.Time
}

// Now returns the fixed instant.
func (f Fixed) Now() time.Time { return f.T }

// Advance returns a new Fixed clock shifted by d.
func (f Fixed) Advance(d time.Duration) Fixed { return Fixed{T: f.T.Add(d)} }
