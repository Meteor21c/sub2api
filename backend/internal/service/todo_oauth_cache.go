package service

import (
	"context"
	"time"
)

// TodoOAuthCache stores opaque, expiring records addressed by a digest.
// A missing or expired record returns (nil, nil). Storage failures return an
// error so a temporary outage never invalidates an otherwise active grant.
type TodoOAuthCache interface {
	Save(ctx context.Context, key string, data []byte, ttl time.Duration) error
	Consume(ctx context.Context, key string) ([]byte, error)
	Read(ctx context.Context, key string) ([]byte, error)
	Revoke(ctx context.Context, key string) error
}
