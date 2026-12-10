package gh

import (
	"fmt"
	"strings"
)

type Kind string

const (
	KindAuth       Kind = "auth"
	KindNotFound   Kind = "not_found"
	KindPermission Kind = "permission"
	KindRateLimit  Kind = "rate_limit"
	KindConflict   Kind = "conflict"
	KindValidation Kind = "validation"
	KindServer     Kind = "server"
	KindNetwork    Kind = "network"
	KindLocal      Kind = "local"
)

// Error is the only error shape this program raises. Every one carries a hint:
// a bare GitHub message is never shown to the user as the whole story.
type Error struct {
	Kind    Kind   `json:"kind"`
	Status  int    `json:"status,omitempty"`
	Op      string `json:"op,omitempty"`
	Message string `json:"message,omitempty"`
	Hint    string `json:"hint,omitempty"`
	Err     error  `json:"-"`
}

func (e *Error) Error() string {
	var b strings.Builder
	if e.Op != "" {
		b.WriteString(e.Op)
		b.WriteString(": ")
	}
	if e.Message != "" {
		b.WriteString(e.Message)
	} else if e.Err != nil {
		b.WriteString(e.Err.Error())
	} else {
		b.WriteString(string(e.Kind))
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// LocalError builds an error the user can act on without any HTTP involved.
func LocalError(hint string, format string, a ...any) *Error {
	return &Error{Kind: KindLocal, Message: fmt.Sprintf(format, a...), Hint: hint}
}
