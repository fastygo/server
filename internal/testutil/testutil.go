// Package testutil provides helpers for tests.
package testutil

// Must returns v or panics if err is not nil.
func Must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
