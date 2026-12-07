package protocol

import (
	"errors"
	"fmt"
	"net/http"
)

// Stable error codes. Clients may switch on these values.
const (
	CodeInternal              = "INTERNAL"
	CodeInvalidRequest        = "INVALID_REQUEST"
	CodeInvalidInput          = "INVALID_INPUT"
	CodeNotFound              = "NOT_FOUND"
	CodeActionNotFound        = "ACTION_NOT_FOUND"
	CodeCapabilityUnavailable = "CAPABILITY_UNAVAILABLE"
	CodePermissionDenied      = "PERMISSION_DENIED"
	CodeUnauthenticated       = "UNAUTHENTICATED"
	CodeApprovalRequired      = "APPROVAL_REQUIRED"
	CodeApprovalInvalid       = "APPROVAL_INVALID"
	CodeApprovalRejected      = "APPROVAL_REJECTED"
	CodeDryRunUnsupported     = "DRY_RUN_UNSUPPORTED"
	CodeTimeout               = "TIMEOUT"
	CodeCancelled             = "CANCELLED"
	CodeConflict              = "CONFLICT"
	CodeAmbiguous             = "AMBIGUOUS_TARGET"
	CodePrivilegeRequired     = "PRIVILEGE_REQUIRED"
	CodeProtocolMismatch      = "PROTOCOL_MISMATCH"
	CodeTooLarge              = "REQUEST_TOO_LARGE"
	CodeBusy                  = "BUSY"
	CodeExternalFailure       = "EXTERNAL_COMMAND_FAILED"
)

// Error is the structured error returned by every API endpoint and action.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// ErrorBody wraps an error in API responses.
type ErrorBody struct {
	Error     *Error `json:"error"`
	RequestID string `json:"request_id,omitempty"`
}

// Errorf builds a structured error.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WithDetail returns a copy of e with an extra detail.
func (e *Error) WithDetail(k string, v any) *Error {
	c := *e
	c.Details = make(map[string]any, len(e.Details)+1)
	for kk, vv := range e.Details {
		c.Details[kk] = vv
	}
	c.Details[k] = v
	return &c
}

// ErrUnavailable is a convenience constructor for CAPABILITY_UNAVAILABLE.
func ErrUnavailable(message, reason string) *Error {
	e := Errorf(CodeCapabilityUnavailable, "%s", message)
	if reason != "" {
		e = e.WithDetail("reason", reason)
	}
	return e
}

// AsError converts any error into a structured *Error.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var pe *Error
	if errors.As(err, &pe) {
		return pe
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

// HTTPStatus maps an error code to an HTTP status.
func HTTPStatus(code string) int {
	switch code {
	case CodeInvalidRequest, CodeInvalidInput, CodeDryRunUnsupported, CodeAmbiguous:
		return http.StatusBadRequest
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodePermissionDenied, CodeApprovalInvalid, CodeApprovalRejected, CodePrivilegeRequired:
		return http.StatusForbidden
	case CodeNotFound, CodeActionNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeProtocolMismatch:
		return http.StatusUpgradeRequired
	case CodeCapabilityUnavailable:
		return http.StatusServiceUnavailable
	case CodeBusy:
		return http.StatusTooManyRequests
	case CodeTimeout:
		return http.StatusGatewayTimeout
	case CodeExternalFailure:
		return http.StatusBadGateway
	case CodeCancelled:
		return 499
	default:
		return http.StatusInternalServerError
	}
}
