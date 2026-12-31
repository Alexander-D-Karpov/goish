package domain

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

type Error struct {
	Code      string
	Status    int
	Message   string
	Args      []any
	Details   map[string]any
	Fields    map[string]string
	Retryable bool
}

func (e *Error) Error() string { return fmt.Sprintf(e.Message, e.Args...) }

func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

func (e *Error) With(details map[string]any) *Error {
	c := *e
	c.Details = details
	return &c
}

func (e *Error) WithMessage(message string, args ...any) *Error {
	c := *e
	c.Message, c.Args = message, args
	return &c
}

var (
	ErrUnauthorized = &Error{Code: "unauthorized", Status: 401, Message: "Sign in to continue"}
	ErrForbidden    = &Error{Code: "forbidden", Status: 403, Message: "You do not have permission to do this"}
	ErrStaleAuth    = &Error{Code: "fresh_login_required", Status: 403, Message: "Sign in again to confirm this action"}
	ErrNotFound     = &Error{Code: "not_found", Status: 404, Message: "Not found or not available"}
	ErrConflict     = &Error{Code: "conflict", Status: 409, Message: "Something changed in the meantime", Retryable: true}
	ErrArchived     = &Error{Code: "archived", Status: 409, Message: "The project is archived and read-only"}
	ErrConfirm      = &Error{Code: "confirm_required", Status: 409, Message: "Confirm this change"}
	ErrMismatch     = &Error{Code: "idempotency_mismatch", Status: 409, Message: "This request key was already used for a different request"}
	ErrStale        = &Error{Code: "stale_version", Status: 412, Message: "Someone changed this after you opened it", Retryable: true}
	ErrTooLarge     = &Error{Code: "too_large", Status: 413, Message: "The file or request is too large"}
	ErrFileType     = &Error{Code: "file_type", Status: 415, Message: "This file type is not supported"}
	ErrInvalid      = &Error{Code: "invalid", Status: 422, Message: "Check the highlighted fields"}
	ErrPrecondition = &Error{Code: "version_required", Status: 428, Message: "Send the version you are changing"}
	ErrRateLimited  = &Error{Code: "rate_limited", Status: 429, Message: "Too many requests, try again later", Retryable: true}
	ErrUnavailable  = &Error{Code: "unavailable", Status: 503, Message: "The service is temporarily unavailable", Retryable: true}
	ErrWIP          = &Error{Code: "wip_limit", Status: 409, Message: "The column already has %d issues out of %d"}
)

func Invalid(field, message string, args ...any) *Error {
	return &Error{Code: "invalid", Status: 422, Message: message, Args: args, Fields: map[string]string{field: fmt.Sprintf(message, args...)}}
}

func Conflict(code, message string, args ...any) *Error {
	return &Error{Code: code, Status: 409, Message: message, Args: args}
}

func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if offline(err) {
		return ErrUnavailable
	}
	return &Error{Code: "internal", Status: 500, Message: "Something went wrong on the server"}
}

// offline recognises a lost network or a database that stops, starts or refuses connections.
func offline(err error) bool {
	var network net.Error
	if errors.As(err, &network) {
		return true
	}
	var sql interface{ SQLState() string }
	if !errors.As(err, &sql) {
		return false
	}
	state := sql.SQLState()
	return strings.HasPrefix(state, "08") || strings.HasPrefix(state, "57P") || strings.HasPrefix(state, "53")
}
