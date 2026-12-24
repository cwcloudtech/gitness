package scion

import "fmt"

// The codes of the protocol.
const (
	NotFound           = "NOT_FOUND"
	PermissionDenied   = "PERMISSION_DENIED"
	Unauthenticated    = "UNAUTHENTICATED"
	InvalidArgument    = "INVALID_ARGUMENT"
	TooLarge           = "TOO_LARGE"
	Integrity          = "INTEGRITY"
	MergeConflict      = "MERGE_CONFLICT"
	AmbiguousMergeBase = "AMBIGUOUS_MERGE_BASE"
	NotFastForward     = "NOT_FAST_FORWARD"
	EmptyChange        = "EMPTY_CHANGE"
	RefVersionMismatch = "REF_VERSION_MISMATCH"
	AlreadyLanded      = "ALREADY_LANDED"
	Unavailable        = "UNAVAILABLE"
)

// Error is a refusal, with what the client needs to act on it.
type Error struct {
	Code, Message string
	// Payload is a Subcode, a Limit, a Report, a RefState, a Landed or a list of candidates ([]ID).
	Payload any
}

func (e *Error) Error() string { return e.Message }

// Subcode names the rule which was broken.
type Subcode string

// Limit is a size over its maximum.
type Limit struct {
	Name          string
	Limit, Actual uint64
}

// RefState is where a ref is, when it isn't where the client believed.
type RefState struct {
	Version uint64
	Target  ID
}

// Landed says that a change is already on a ref.
type Landed struct {
	Change         ChangeID
	Source, Result ID
	Version        uint64
}

// Errorf builds an error without a payload.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Invalid builds an INVALID_ARGUMENT error.
func Invalid(subcode, format string, args ...any) *Error {
	return &Error{Code: InvalidArgument, Message: fmt.Sprintf(format, args...), Payload: Subcode(subcode)}
}

// TooBig builds a TOO_LARGE error.
func TooBig(name string, limit, actual int) *Error {
	return &Error{Code: TooLarge, Message: fmt.Sprintf("%s is %d, got %d", name, limit, actual), Payload: Limit{name, uint64(max(limit, 0)), uint64(max(actual, 0))}}
}

// The limits of a repository, which GetServerInfo publishes.
const (
	MaxBlob    = 100 << 20
	MaxDelta   = 100_000
	MaxParents = 16
	MaxMessage = 1 << 20
	MaxText    = 10 << 20
)
