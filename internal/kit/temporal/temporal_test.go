package temporal

import (
	"errors"
	"testing"
	"time"
	_ "time/tzdata"
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	location, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return location
}

func TestParseDate(t *testing.T) {
	date, err := ParseDate("2026-11-28")
	if err != nil {
		t.Fatalf("ParseDate: %v", err)
	}
	if got := date.String(); got != "2026-11-28" {
		t.Fatalf("String = %q", got)
	}
	if _, err := ParseDate("2026-02-30"); err == nil {
		t.Fatal("want an error for a non-existent calendar day")
	}
	if _, err := ParseDate("28-11-2026"); err == nil {
		t.Fatal("want an error for a non-ISO date")
	}
}

func TestLocalToInstantNoDST(t *testing.T) {
	jakarta := mustLocation(t, "Asia/Jakarta")
	date, err := ParseDate("2026-01-15")
	if err != nil {
		t.Fatalf("ParseDate: %v", err)
	}
	instant, err := LocalToInstant(jakarta, date, 8, 30, 0)
	if err != nil {
		t.Fatalf("LocalToInstant: %v", err)
	}
	want := time.Date(2026, time.January, 15, 1, 30, 0, 0, time.UTC)
	if !instant.Equal(want) {
		t.Fatalf("instant = %s, want %s", instant, want)
	}
}

func TestLocalToInstantRejectsDSTGap(t *testing.T) {
	newYork := mustLocation(t, "America/New_York")
	date, err := ParseDate("2026-03-08")
	if err != nil {
		t.Fatalf("ParseDate: %v", err)
	}
	if _, err := LocalToInstant(newYork, date, 2, 30, 0); !errors.Is(err, ErrDSTGap) {
		t.Fatalf("err = %v, want ErrDSTGap", err)
	}
}

func TestLocalToInstantRejectsDSTOverlap(t *testing.T) {
	newYork := mustLocation(t, "America/New_York")
	date, err := ParseDate("2026-11-01")
	if err != nil {
		t.Fatalf("ParseDate: %v", err)
	}
	if _, err := LocalToInstant(newYork, date, 1, 30, 0); !errors.Is(err, ErrDSTAmbiguous) {
		t.Fatalf("err = %v, want ErrDSTAmbiguous", err)
	}
}

func TestParseInstantRequiresOffset(t *testing.T) {
	if _, err := ParseInstant("2026-01-02T03:04:05"); err == nil {
		t.Fatal("want an error for a local date-time without an offset")
	}
	instant, err := ParseInstant("2026-01-02T03:04:05+07:00")
	if err != nil {
		t.Fatalf("ParseInstant: %v", err)
	}
	want := time.Date(2026, time.January, 1, 20, 4, 5, 0, time.UTC)
	if !instant.Equal(want) || instant.Location() != time.UTC {
		t.Fatalf("instant = %s, want %s in UTC", instant, want)
	}
}
