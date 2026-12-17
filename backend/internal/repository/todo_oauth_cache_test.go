//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestTodoOAuthCache(t *testing.T) {
	require.Nil(t, NewTodoOAuthCache(nil))
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	defer func() { _ = client.Close() }()
	cache := NewTodoOAuthCache(client)
	ctx := context.Background()
	const key = "todo:sample"
	require.NoError(t, cache.Save(ctx, key, []byte("example"), time.Minute))
	type result struct {
		value []byte
		err   error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { v, err := cache.Consume(ctx, key); results <- result{v, err} }()
	}
	values := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		r := <-results
		require.NoError(t, r.err)
		values = append(values, string(r.value))
	}
	require.ElementsMatch(t, []string{"example", ""}, values)
	require.NoError(t, cache.Save(ctx, key, []byte("example"), time.Minute))
	mr.FastForward(2 * time.Minute)
	value, err := cache.Read(ctx, key)
	require.NoError(t, err)
	require.Nil(t, value)
	require.NoError(t, cache.Revoke(ctx, key))
	require.NoError(t, cache.Revoke(ctx, key))
	mr.SetError("ERR simulated outage")
	_, err = cache.Read(ctx, key)
	require.Error(t, err)
}
