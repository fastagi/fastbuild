// Package domain holds framework-free entities, errors, and seams. It imports
// the standard library only.
package domain

import "errors"

// Error is a failure the interface can act on. Code is stable and dotted;
// clients branch on it and never on Message.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// CodeInternal marks a failure whose details stay in the log.
const CodeInternal = "COMMON.INTERNAL"

// PublicError returns what may cross into the interface. Anything that is not a
// domain error is reported as internal, so paths and SQL never leak.
func PublicError(err error) *Error {
	var known *Error
	if errors.As(err, &known) {
		return known
	}
	return &Error{Code: CodeInternal, Message: "Something went wrong. See the log file for details."}
}
