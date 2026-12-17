package noburisend

import (
	"errors"
	"fmt"
	"time"
)

// sentinel is the value behind the ErrXxx variables. APIError.Is matches it by HTTP status, so
// errors.Is(err, noburisend.ErrNotFound) works on any error the client returns.
type sentinel struct {
	name   string
	status int
}

func (s *sentinel) Error() string { return "noburisend: " + s.name }

// One sentinel per API error type, for errors.Is.
var (
	ErrAuthentication      error = &sentinel{"authentication error", 401}
	ErrInsufficientCredits error = &sentinel{"insufficient credits", 402}
	ErrPermission          error = &sentinel{"permission error", 403}
	ErrNotFound            error = &sentinel{"not found", 404}
	ErrIdempotency         error = &sentinel{"idempotency error", 409}
	ErrValidation          error = &sentinel{"validation error", 422}
	ErrRateLimit           error = &sentinel{"rate limit", 429}
)

// ErrInvalidSignature is returned by ConstructEvent when a webhook signature does not match, is
// malformed, or is too old.
var ErrInvalidSignature = errors.New("noburisend: invalid webhook signature")

// APIError is an error answered by the API.
type APIError struct {
	// Status is the HTTP status code.
	Status int
	// Type is the error type from the API ("validation_error"...).
	Type    string
	Code    string
	Message string
	// Param is the request field at fault, for a validation error.
	Param string
	// DocURL points to the documentation of the error.
	DocURL string
	// RequestID is the X-Request-Id header, to quote when asking for help.
	RequestID string
	// RetryAfter is how long to wait before retrying, for a 429 (zero when not given).
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("noburisend: %s (%s, HTTP %d)", e.Message, e.Code, e.Status)
	if e.RequestID != "" {
		msg += " request_id=" + e.RequestID
	}
	return msg
}

// Is lets errors.Is(err, ErrNotFound) and the like match on the HTTP status.
func (e *APIError) Is(target error) bool {
	s, ok := target.(*sentinel)
	return ok && s.status == e.Status
}

// ConnectionError means the API could not be reached: network failure, timeout or a cancelled
// context. Unwrap gives the underlying error, so errors.Is(err, context.Canceled) works.
type ConnectionError struct {
	Err error
}

func (e *ConnectionError) Error() string { return "noburisend: " + e.Err.Error() }
func (e *ConnectionError) Unwrap() error { return e.Err }
