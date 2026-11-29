package idempotency

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"time"

	"github.com/ivannau/hygieia-erp/contracts"
)

const (
	scopeVersion       = "idem.scope.v1"
	fingerprintVersion = "idem.v1"
	minimumKeyBytes    = 32
	// ReplayTTL is how long a stored response may be replayed.
	ReplayTTL = 24 * time.Hour
)

// DevelopmentKey is the fixed development fingerprint key. It is accepted only
// when the process runs with APP_ENV=development.
const DevelopmentKey = "aHlnZWlhLWRldi1pZGVtcG90ZW5jeS1rZXktMzJieXRlcw=="

// Sentinel errors by the shell.
var (
	ErrClaimBusy          error = errors.New("another request holds the idempotency key")
	ErrRecordInconsistent error = errors.New("idempotency record is not the row this transaction inserted")
	ErrKeyIDMismatch      error = errors.New("stored fingerprint uses a different key")
)

// Scope is the identity of one idempotent operation.
type Scope struct {
	Company  string
	Facility string
	Issuer   string
	Subject  string
	Method   string
	Path     string
}

// Digest is the frozen, version-tagged scope digest.
func Digest(scope Scope) []byte {
	h := sha256.New()
	writeField(h, scopeVersion)
	writeField(h, scope.Company)
	writeField(h, scope.Facility)
	writeField(h, scope.Issuer)
	writeField(h, scope.Subject)
	writeField(h, scope.Method)
	writeField(h, scope.Path)
	return h.Sum(nil)
}

// Fingerprinter keys the request fingerprint so a stolen row cannot be used as
// an oracle over a low-entropy body.
type Fingerprinter struct {
	key   []byte
	keyID string
}

// NewFingerprinter decodes the base64 key and rejects weak or development keys
// outside development.
func NewFingerprinter(encoded string, development bool) (*Fingerprinter, error) {
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("idempotency: fingerprint key is not valid base64")
	}
	if len(decoded) < minimumKeyBytes {
		return nil, errors.New("idempotency: fingerprint key must be at least 32 bytes")
	}
	if !development && encoded == DevelopmentKey {
		return nil, errors.New("idempotency: the development fingerprint key is not allowed outside development")
	}
	sum := sha256.Sum256(decoded)
	return &Fingerprinter{key: decoded, keyID: hex.EncodeToString(sum[:])[:16]}, nil
}

// KeyID is the derived identifier stored beside each fingerprint.
func (f *Fingerprinter) KeyID() string { return f.keyID }

// Fingerprint covers method, path, tenant, and the raw body.
func (f *Fingerprinter) Fingerprint(scope Scope, body []byte) []byte {
	mac := hmac.New(sha256.New, f.key)
	writeField(mac, fingerprintVersion)
	writeField(mac, scope.Method)
	writeField(mac, scope.Path)
	writeField(mac, scope.Company)
	writeField(mac, scope.Facility)
	writeField(mac, string(body))
	return mac.Sum(nil)
}

func writeField(w hash.Hash, value string) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(value)))
	w.Write(length[:])
	w.Write([]byte(value))
}

// HorizonDays is the tombstone horizon for a class.
func HorizonDays(class contracts.IdempotencyClass) int {
	if class == contracts.IdempotencyMoney {
		return 365
	}
	return 30
}

// StoredResponse is the exact response a replay returns.
type StoredResponse struct {
	Status      int
	Location    string
	ETag        string
	ContentType string
	Body        []byte
}

// Record is a claimed operation.
type Record struct {
	ID          string
	Class       contracts.IdempotencyClass
	Scope       Scope
	Key         string
	Fingerprint []byte
	KeyID       string
	HorizonDays int
}

// Found is a conflicting record read back from the table.
type Found struct {
	Fingerprint []byte
	KeyID       string
	Replayable  bool
	Response    StoredResponse
}
