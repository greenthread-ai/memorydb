package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
)

// Kind classifies errors; it is the single source of truth for HTTP and
// gRPC status mapping.
type Kind int

const (
	KindInternal Kind = iota
	KindInvalid
	KindConflict
	KindNotFound
	KindResource
	KindUnavailable
	KindDeadline
	KindCanceled
	KindUnauthenticated
	KindPermissionDenied
)

var kindTable = map[Kind]struct {
	name string
	http int
	grpc codes.Code
}{
	KindInternal:         {"INTERNAL", http.StatusInternalServerError, codes.Internal},
	KindInvalid:          {"INVALID_ARGUMENT", http.StatusBadRequest, codes.InvalidArgument},
	KindConflict:         {"ALREADY_EXISTS", http.StatusConflict, codes.AlreadyExists},
	KindNotFound:         {"NOT_FOUND", http.StatusNotFound, codes.NotFound},
	KindResource:         {"RESOURCE_EXHAUSTED", http.StatusTooManyRequests, codes.ResourceExhausted},
	KindUnavailable:      {"UNAVAILABLE", http.StatusServiceUnavailable, codes.Unavailable},
	KindDeadline:         {"DEADLINE_EXCEEDED", http.StatusGatewayTimeout, codes.DeadlineExceeded},
	KindCanceled:         {"CANCELLED", 499, codes.Canceled},
	KindUnauthenticated:  {"UNAUTHENTICATED", http.StatusUnauthorized, codes.Unauthenticated},
	KindPermissionDenied: {"PERMISSION_DENIED", http.StatusForbidden, codes.PermissionDenied},
}

func (k Kind) String() string       { return kindTable[k].name }
func (k Kind) HTTPStatus() int      { return kindTable[k].http }
func (k Kind) GRPCCode() codes.Code { return kindTable[k].grpc }

// Error is a classified service error. Messages never include request text
// or vectors.
type Error struct {
	Kind Kind
	Msg  string
}

func (e *Error) Error() string { return e.Kind.String() + ": " + e.Msg }

// GRPCStatus lets grpc-go convert the error directly.
func (e *Error) GRPCStatus() *status.Status { return status.New(e.Kind.GRPCCode(), e.Msg) }

func errf(k Kind, format string, args ...any) error {
	return &Error{Kind: k, Msg: fmt.Sprintf(format, args...)}
}

// KindOf classifies any error.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return KindDeadline
	case errors.Is(err, context.Canceled):
		return KindCanceled
	}
	return KindInternal
}

// Classify converts native and context errors to *Error.
func Classify(err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var ne *memory.Error
	if errors.As(err, &ne) {
		k := KindInternal
		switch ne.Status {
		case memory.StatusInvalid:
			k = KindInvalid
		case memory.StatusConflict:
			k = KindConflict
		case memory.StatusNotFound:
			k = KindNotFound
		case memory.StatusResource:
			k = KindResource
		case memory.StatusUnavailable:
			k = KindUnavailable
		}
		return &Error{Kind: k, Msg: ne.Message}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Kind: KindDeadline, Msg: "deadline exceeded"}
	case errors.Is(err, context.Canceled):
		return &Error{Kind: KindCanceled, Msg: "request canceled"}
	}
	return &Error{Kind: KindInternal, Msg: "internal error"}
}
