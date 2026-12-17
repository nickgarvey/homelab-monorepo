package reader

import (
	"errors"
	"fmt"
)

// ErrInvalid and ErrNotFound classify errors caused by the caller's
// arguments: errors.Is matches them, while the message stays the error's own.
// internal/httpapi answers them with 400 and 404; any other error is the
// store's.
var (
	ErrInvalid  = errors.New("invalid argument")
	ErrNotFound = errors.New("not found")
)

type classified struct {
	class error
	msg   string
}

func (e *classified) Error() string        { return e.msg }
func (e *classified) Is(target error) bool { return target == e.class }

// Invalid is an ErrInvalid with a formatted message.
func Invalid(format string, a ...any) error {
	return &classified{class: ErrInvalid, msg: fmt.Sprintf(format, a...)}
}

// NotFound is an ErrNotFound with a formatted message.
func NotFound(format string, a ...any) error {
	return &classified{class: ErrNotFound, msg: fmt.Sprintf(format, a...)}
}
