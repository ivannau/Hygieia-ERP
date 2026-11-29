package idempotency

import (
	"encoding/hex"
	"testing"
)

const testKey = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc="

func testScope() Scope {
	return Scope{
		Company:  "company-1",
		Facility: "facility-1",
		Issuer:   "urn:hygieia:test",
		Subject:  "user-1",
		Method:   "POST",
		Path:     "/api/v1/org/companies",
	}
}

func TestParseKey(t *testing.T) {
	for _, raw := range []string{"abc12345", `"abc12345"`, "A.b_c~d-1234"} {
		if _, err := ParseKey(raw); err != nil {
			t.Fatalf("ParseKey(%q): %v", raw, err)
		}
	}
	for _, raw := range []string{"", "short", "bad key with spaces", "abc/defg"} {
		if _, err := ParseKey(raw); err == nil {
			t.Fatalf("ParseKey(%q) accepted an invalid key", raw)
		}
	}
}

func TestScopeDigestGolden(t *testing.T) {
	const want = "b9a1bc7f417c8779a3f43e498808791949d5a80babbc3897cf80d5f7d7efae29"
	if got := hex.EncodeToString(Digest(testScope())); got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
}

func TestDigestSeparatesEveryField(t *testing.T) {
	base := hex.EncodeToString(Digest(testScope()))
	changes := []Scope{
		{Company: "company-2", Facility: "facility-1", Issuer: "urn:hygieia:test", Subject: "user-1", Method: "POST", Path: "/api/v1/org/companies"},
		{Company: "company-1", Facility: "facility-2", Issuer: "urn:hygieia:test", Subject: "user-1", Method: "POST", Path: "/api/v1/org/companies"},
		{Company: "company-1", Facility: "facility-1", Issuer: "urn:hygieia:test2", Subject: "user-1", Method: "POST", Path: "/api/v1/org/companies"},
		{Company: "company-1", Facility: "facility-1", Issuer: "urn:hygieia:test", Subject: "user-2", Method: "POST", Path: "/api/v1/org/companies"},
		{Company: "company-1", Facility: "facility-1", Issuer: "urn:hygieia:test", Subject: "user-1", Method: "PUT", Path: "/api/v1/org/companies"},
		{Company: "company-1", Facility: "facility-1", Issuer: "urn:hygieia:test", Subject: "user-1", Method: "POST", Path: "/api/v1/party/parties"},
	}
	for index, scope := range changes {
		if got := hex.EncodeToString(Digest(scope)); got == base {
			t.Fatalf("change %d did not alter the digest", index)
		}
	}
}

func TestFingerprintGolden(t *testing.T) {
	fingerprinter, err := NewFingerprinter(testKey, false)
	if err != nil {
		t.Fatalf("NewFingerprinter: %v", err)
	}
	if fingerprinter.KeyID() != "4bb06f8e4e3a7715" {
		t.Fatalf("key id = %s", fingerprinter.KeyID())
	}
	const want = "1efddc909c5e3c9398aaa93c6f93b6db3417d1a7e01e250b028f54398ee92903"
	body := []byte(`{"code":"RS-1","name":"Rumah Sakit"}`)
	if got := hex.EncodeToString(fingerprinter.Fingerprint(testScope(), body)); got != want {
		t.Fatalf("fingerprint = %s, want %s", got, want)
	}
}

func TestFingerprinterRejectsWeakAndDevKeys(t *testing.T) {
	if _, err := NewFingerprinter("c2hvcnQ=", false); err == nil {
		t.Fatal("accepted a short key")
	}
	if _, err := NewFingerprinter(DevelopmentKey, false); err == nil {
		t.Fatal("accepted the development key outside development")
	}
	if _, err := NewFingerprinter(DevelopmentKey, true); err != nil {
		t.Fatalf("development key rejected in development: %v", err)
	}
}
