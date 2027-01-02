// Package storeinit lets a driver run its persistent initialization under the
// same write gate as the store's initial migration.
package storeinit

import "context"

type key struct{}

func WithPrelude(ctx context.Context, fn func(context.Context) error) context.Context {
	return context.WithValue(ctx, key{}, fn)
}

func Prelude(ctx context.Context) func(context.Context) error {
	fn, _ := ctx.Value(key{}).(func(context.Context) error)
	return fn
}
