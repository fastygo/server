// Package limits provides configuration limit helpers.
package limits

import (
	"fmt"

	"github.com/fastygo/server/pkg/domain"
)

// Limit returns the default for zero and leaves other values unchanged.
func Limit(n, def int64) int64 {
	if n == 0 {
		return def
	}
	return n
}

// Validate rejects a negative limit.
func Validate(name string, n int64) error {
	if n < 0 {
		return fmt.Errorf("%w: %s must not be negative", domain.ErrValidation, name)
	}
	return nil
}
