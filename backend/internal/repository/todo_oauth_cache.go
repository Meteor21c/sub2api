package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

type todoOAuthCache struct{ client *redis.Client }

func NewTodoOAuthCache(client *redis.Client) service.TodoOAuthCache {
	if client == nil {
		return nil
	}
	return &todoOAuthCache{client: client}
}

func (c *todoOAuthCache) Save(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	return c.client.Set(ctx, key, data, ttl).Err()
}

func readTodoRecord(cmd *redis.StringCmd) ([]byte, error) {
	value, err := cmd.Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	return value, err
}

// Consume must not be split into GET and DEL. Two concurrent exchanges of the
// same authorization code may reach different instances.
func (c *todoOAuthCache) Consume(ctx context.Context, key string) ([]byte, error) {
	return readTodoRecord(c.client.GetDel(ctx, key))
}

func (c *todoOAuthCache) Read(ctx context.Context, key string) ([]byte, error) {
	return readTodoRecord(c.client.Get(ctx, key))
}

func (c *todoOAuthCache) Revoke(ctx context.Context, key string) error {
	return c.client.Del(ctx, key).Err()
}
