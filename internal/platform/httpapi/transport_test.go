package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIfMatchVersion(t *testing.T) {
	request := httptest.NewRequest(http.MethodPut, "/", nil)
	request.Header.Set("If-Match", `"v7"`)
	version, err := IfMatchVersion(request)
	if err != nil || version != 7 {
		t.Fatalf("version = %d, err = %v", version, err)
	}

	missing := httptest.NewRequest(http.MethodPut, "/", nil)
	if _, err := IfMatchVersion(missing); err == nil {
		t.Fatal("want an error when If-Match is missing")
	}

	bad := httptest.NewRequest(http.MethodPut, "/", nil)
	bad.Header.Set("If-Match", `"seven"`)
	if _, err := IfMatchVersion(bad); err == nil {
		t.Fatal("want an error for a non-numeric version")
	}
}

func TestSetETag(t *testing.T) {
	recorder := httptest.NewRecorder()
	SetETag(recorder, 12)
	if got := recorder.Header().Get("ETag"); got != `"v12"` {
		t.Fatalf("etag = %q", got)
	}
}

func TestDecodeJSONRejectsInvalidBody(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	var target struct{}
	if DecodeJSON(recorder, request, &target) {
		t.Fatal("want false for invalid JSON")
	}
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", recorder.Code)
	}
}
