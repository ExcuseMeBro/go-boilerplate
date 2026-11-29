package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestRenderTypedError(t *testing.T) {
	status, env := Render(fmt.Errorf("wrapped: %w", ErrNotFound), "rid-12345678")
	if status != http.StatusNotFound || env.Error.Code != "not_found" || env.Error.RequestID != "rid-12345678" || env.Error.Retryable {
		t.Fatalf("unexpected render: %d %+v", status, env)
	}
}

func TestRenderUnknownErrorIsOpaque(t *testing.T) {
	status, env := Render(errors.New("pq: password authentication failed for user admin"), "rid")
	if status != http.StatusInternalServerError || env.Error.Code != "internal" || env.Error.Message != "internal error" {
		t.Fatalf("unknown error leaked: %d %+v", status, env)
	}
}

func TestRetryableAndDetails(t *testing.T) {
	_, env := Render(ErrRateLimited, "")
	if !env.Error.Retryable {
		t.Fatal("429 must be retryable")
	}
	v := Validation(map[string]string{"email": "invalid"})
	if v.Status != http.StatusUnprocessableEntity || v.Details == nil || ErrNotFound.Details != nil {
		t.Fatalf("unexpected validation error %+v", v)
	}
}
