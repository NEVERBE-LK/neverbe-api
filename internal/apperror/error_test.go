package apperror

import (
	"errors"
	"net/http"
	"testing"
)

func TestAppErrorConstructorsAndUnwrap(t *testing.T) {
	rootErr := errors.New("db connection reset")
	internal := Internal("storage failed", rootErr)
	if internal.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", internal.Code)
	}
	if !errors.Is(internal, rootErr) {
		t.Fatalf("expected errors.Is to match wrapped error")
	}
	if internal.Error() != "storage failed: db connection reset" {
		t.Fatalf("unexpected Error() string: %q", internal.Error())
	}

	wrapped := errors.New("outer: " + internal.Error())
	_ = wrapped
	if got, ok := As(internal); !ok || got != internal {
		t.Fatalf("expected apperror.As to extract *AppError")
	}

	cases := []struct {
		name string
		err  *AppError
		code int
	}{
		{"BadRequest", BadRequest("bad input"), http.StatusBadRequest},
		{"Unauthorized", Unauthorized("no token"), http.StatusUnauthorized},
		{"Forbidden", Forbidden("denied"), http.StatusForbidden},
		{"NotFound", NotFound("missing"), http.StatusNotFound},
		{"Conflict", Conflict("duplicate"), http.StatusConflict},
		{"ServiceUnavailable", ServiceUnavailable("down"), http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		if tc.err.Code != tc.code {
			t.Fatalf("%s: expected code %d, got %d", tc.name, tc.code, tc.err.Code)
		}
		if tc.err.Error() == "" {
			t.Fatalf("%s: expected non-empty message", tc.name)
		}
	}

	empty := New(http.StatusTeapot, "", nil)
	if empty.Error() != http.StatusText(http.StatusTeapot) {
		t.Fatalf("expected status text fallback, got %q", empty.Error())
	}
}
