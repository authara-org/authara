package httpctx

import (
	"context"

	"github.com/authara-org/authara/internal/domain"
)

type accountKindKey struct{}

func WithAccountKind(ctx context.Context, kind domain.AccountKind) context.Context {
	return context.WithValue(ctx, accountKindKey{}, kind)
}

func AccountKind(ctx context.Context) domain.AccountKind {
	kind, _ := ctx.Value(accountKindKey{}).(domain.AccountKind)
	return kind
}
