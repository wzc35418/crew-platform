package compat

import (
	"errors"
	"fmt"
)

// Stable error codes. The CLI prints them in the `error` field of
// {"ok":false,"error":"...","message":"..."}.
const (
	CodeAlreadyInstalled        = "already_installed"
	CodeNotInstalled            = "not_installed"
	CodeStateInvalid            = "state_invalid"
	CodeCompatDirConflict       = "compat_dir_conflict"
	CodeGameDirInvalid          = "game_dir_invalid"
	CodeManifestInvalid         = "manifest_invalid"
	CodeManifestRequired        = "manifest_required"
	CodeLaunchExecutableMissing = "launch_executable_missing"
	CodeAppIDInvalid            = "appid_invalid"
	CodeOptionInvalid           = "option_invalid"
	CodeGBEDirNotFound          = "gbe_dir_not_found"
	CodeGBEPayloadInvalid       = "gbe_payload_invalid"
	CodeTargetConflict          = "target_conflict"
	CodeTargetIsExecutable      = "target_is_executable"
	CodeBackupConflict          = "backup_conflict"
	CodeBackupMissing           = "backup_missing"
	CodeInvalidAccountName      = "invalid_account_name"
	CodeIO                      = "io_error"
	CodeInvalidArgument         = "invalid_argument"
)

// Error is a coded compat error.
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Unwrap exposes the wrapped error for errors.Is/As.
func (e *Error) Unwrap() error { return e.Err }

// CodeOf returns the stable code of err, or "" when unknown/nil.
func CodeOf(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func newErr(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func wrapErr(code string, err error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Err: err}
}

// AsError converts any error to a *Error (io_error for unknown errors).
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
