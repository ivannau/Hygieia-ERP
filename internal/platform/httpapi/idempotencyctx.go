package httpapi

import (
	"context"

	"github.com/ivannau/hygieia-erp/contracts"
)

type idempotencyClassKey struct{}

// WithIdempotencyClass stores the route's class for the shell. It is router and
// test only: enforcement is the registry pair and the database constraint.
func WithIdempotencyClass(ctx context.Context, class contracts.IdempotencyClass) context.Context {
	return context.WithValue(ctx, idempotencyClassKey{}, class)
}

func idempotencyClass(ctx context.Context) contracts.IdempotencyClass {
	class, _ := ctx.Value(idempotencyClassKey{}).(contracts.IdempotencyClass)
	return class
}
