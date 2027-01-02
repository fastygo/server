package domain

import "errors"

var (
	ErrUnauthorized        = errors.New("server: unauthorized")
	ErrForbidden           = errors.New("server: forbidden capability")
	ErrNotFound            = errors.New("server: not found")
	ErrVersionConflict     = errors.New("server: optimistic version conflict")
	ErrFingerprintMismatch = errors.New("server: entity fingerprint mismatch")
	ErrValidation          = errors.New("server: validation failed")
	ErrDuplicate           = errors.New("server: duplicate resource")
	ErrTransactionRequired = errors.New("server: store does not support transactions")
	ErrTenantUnconfigured  = errors.New("server: collection has no tenant configuration")
	ErrBlobTooLarge        = errors.New("server: blob exceeds the maximum size")
	ErrWritePaused         = errors.New("server: writes are temporarily paused")
)

var (
	// ErrUnauthenticated means the request presented no credentials (HTTP 401).
	ErrUnauthenticated error = authError("server: unauthenticated")
	// ErrInvalidCredentials means the presented credentials are invalid (HTTP 401).
	ErrInvalidCredentials error = authError("server: invalid credentials")
)

type authError string

func (e authError) Error() string { return string(e) }

// Unwrap keeps compatibility with checks for ErrUnauthorized.
func (e authError) Unwrap() error { return ErrUnauthorized }
