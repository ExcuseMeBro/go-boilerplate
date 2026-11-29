// Package apierr defines the single error body every service returns:
//
//	{"error": {"code": "not_found", "message": "note not found",
//	           "request_id": "…", "retryable": false}}
//
// `code` is the stable machine value clients switch on, `message` is for
// humans, `request_id` correlates with logs and `retryable` tells the client
// whether repeating the identical request can succeed.
package apierr

import (
	"errors"
	"net/http"
)

// Body is the wire error object. Field order is the wire order.
type Body struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Retryable bool   `json:"retryable"`
	Details   any    `json:"details,omitempty"`
}

// Envelope wraps Body under the "error" key.
type Envelope struct {
	Error Body `json:"error"`
}

// Error is a typed HTTP error a handler returns; the server's error handler
// renders it. Anything that is not an *Error becomes an opaque 500.
type Error struct {
	Status  int
	Code    string
	Message string
	Details any
}

func (e *Error) Error() string { return e.Code }

// New builds an error. An empty message falls back to the code.
func New(status int, code, message string) *Error {
	if message == "" {
		message = code
	}
	return &Error{Status: status, Code: code, Message: message}
}

// WithDetails attaches machine-readable details (for example field errors).
func (e *Error) WithDetails(d any) *Error {
	c := *e
	c.Details = d
	return &c
}

// Retryable reports whether an identical retry can succeed.
func Retryable(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

// Common errors.
var (
	ErrNotFound     = New(http.StatusNotFound, "not_found", "resource not found")
	ErrUnauthorized = New(http.StatusUnauthorized, "unauthorized", "missing or invalid credentials")
	ErrForbidden    = New(http.StatusForbidden, "forbidden", "not allowed")
	ErrRateLimited  = New(http.StatusTooManyRequests, "rate_limited", "too many requests")
	ErrInternal     = New(http.StatusInternalServerError, "internal", "internal error")
	ErrUnavailable  = New(http.StatusServiceUnavailable, "unavailable", "service unavailable")
)

// Validation returns a 422 with per-field messages.
func Validation(fields map[string]string) *Error {
	return New(http.StatusUnprocessableEntity, "validation_failed", "request validation failed").
		WithDetails(map[string]any{"fields": fields})
}

// BadRequest returns a 400 with a specific code.
func BadRequest(code, message string) *Error { return New(http.StatusBadRequest, code, message) }

// Render converts any error into a status and envelope. Unknown errors never
// leak their text: they become the generic internal error.
func Render(err error, requestID string) (int, Envelope) {
	var e *Error
	if !errors.As(err, &e) {
		e = ErrInternal
	}
	return e.Status, Envelope{Error: Body{
		Code:      e.Code,
		Message:   e.Message,
		RequestID: requestID,
		Retryable: Retryable(e.Status),
		Details:   e.Details,
	}}
}
