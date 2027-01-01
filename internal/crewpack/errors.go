// Package crewpack implements the CrewPass v1 archive format: manifest
// validation, deterministic archive building, full structural/safety
// verification and safe extraction.
package crewpack

import (
	"errors"
	"fmt"
)

// Stable error codes returned by crewpack operations. The CLI prints them in
// the `error` field of its JSON failure output.
const (
	CodeInvalidArgument   = "invalid_argument"
	CodeInvalidManifest   = "invalid_manifest"
	CodeUnsafePath        = "unsafe_path"
	CodeUnsupportedEntry  = "unsupported_entry"
	CodeEncryptedEntry    = "encrypted_entry"
	CodeDuplicateEntry    = "duplicate_entry"
	CodePathConflict      = "path_conflict"
	CodeUnexpectedEntry   = "unexpected_entry"
	CodeLimitExceeded     = "limit_exceeded"
	CodeInvalidArchive    = "invalid_archive"
	CodeChecksumMismatch  = "checksum_mismatch"
	CodeMissingFile       = "missing_file"
	CodeUnexpectedFile    = "unexpected_file"
	CodeSizeMismatch      = "size_mismatch"
	CodeExecutableMissing = "executable_missing"
	CodeDestExists        = "dest_exists"
	CodeIO                = "io_error"
	CodeFileChanged       = "file_changed"
)

// Error is a coded crewpack error. Code is one of the Code* constants, Message
// is a human readable explanation (it always names the offending path/field).
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil && e.Message == "" {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

// Unwrap allows errors.Is/errors.As through the wrapped os/zip error.
func (e *Error) Unwrap() error { return e.Err }

// CodeOf returns the stable code of err, or "" when err is nil or not a
// crewpack coded error.
func CodeOf(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func newError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func wrapError(code string, err error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Err: err}
}

// AsError converts any error into a *Error (code io_error when unknown).
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) {
		return ce
	}
	return &Error{Code: CodeIO, Message: err.Error(), Err: err}
}
