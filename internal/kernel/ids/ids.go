// Package ids issues time-ordered identifiers. The encoding is ULID-shaped
// (48-bit millisecond timestamp plus 80 bits of randomness) without pulling a
// dependency; swap it for a real ULID library when multi-process monotonicity
// matters.
package ids

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// Generator issues identifiers.
type Generator interface {
	New() string
}

// TimeOrdered sorts by creation time within one process and stays unique across
// processes through the random suffix.
type TimeOrdered struct {
	mu      sync.Mutex
	lastMS  int64
	entropy [10]byte
}

// New returns a generator.
func New() *TimeOrdered { return &TimeOrdered{} }

// New returns the next identifier: 12 hex characters of milliseconds followed
// by 20 hex characters of randomness.
func (g *TimeOrdered) New() string {
	millis := time.Now().UTC().UnixMilli()

	g.mu.Lock()
	if millis <= g.lastMS {
		millis = g.lastMS + 1
	}
	g.lastMS = millis
	g.mu.Unlock()

	if _, err := rand.Read(g.entropy[:]); err != nil {
		// panic-ok: without entropy identifiers would silently stop being unique.
		panic("ids: crypto/rand unavailable: " + err.Error())
	}
	return fmt.Sprintf("%012x%s", millis, hex.EncodeToString(g.entropy[:]))
}
