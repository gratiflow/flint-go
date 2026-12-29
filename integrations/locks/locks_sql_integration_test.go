package locks_test

import (
	"context"
	"crypto/rand"
	"os"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	laravelredis "go.laravel.com/redis"

	"github.com/gratiflow/flint-go/integrations/locks"
)

func TestLaravelRedisCoordinatesApplications(t *testing.T) {
	if testing.Short() {
		t.Skip("full suite")
	}
	redisURL := os.Getenv("FLINT_TEST_LOCKS_REDIS_URL")
	if redisURL == "" {
		t.Skip("set FLINT_TEST_LOCKS_REDIS_URL to a disposable Redis server")
	}
	const connection = "flint-locks-test"
	newApp := func(namespace string) context.Context {
		t.Helper()
		return laraveltest.New(t, laravel.Options{
			Packages: []laravel.Package{locks.Package{Namespace: namespace}},
			Configure: func(cfg *config.Config, _ *config.Env) {
				cfg.Redis.Connections[connection] = config.RedisConnection{URL: redisURL}
			},
		}, laraveltest.Env(map[string]string{"FLINT_LOCKS_REDIS_CONNECTION": connection})).Context()
	}
	namespace := "flint-locks-test:" + rand.Text()
	first, second, unrelated := newApp(namespace), newApp(namespace), newApp(namespace+":unrelated")
	const key = "imports:catalog"
	noop := func(context.Context) error { return nil }
	connections := laravelredis.Manager(first)
	connections.Add(connection, config.RedisConnection{URL: "invalid"})
	mutex := locks.From(first)
	if acquired, err := mutex.WithTryLock(t.Context(), key, noop); acquired || err == nil {
		t.Fatalf("expected an invalid connection error, got acquired=%v err=%v", acquired, err)
	}
	connections.Add(connection, config.RedisConnection{URL: redisURL})
	if err := mutex.WithLock(t.Context(), key, func(ctx context.Context) error {
		if acquired, err := locks.From(second).WithTryLock(ctx, key, func(context.Context) error {
			t.Error("another application acquired the same live lease")
			return nil
		}); err != nil || acquired {
			t.Errorf("expected normal contention, got acquired=%v err=%v", acquired, err)
		}
		if acquired, err := locks.From(unrelated).WithTryLock(ctx, key, noop); err != nil || !acquired {
			t.Errorf("a different namespace should remain independent, got acquired=%v err=%v", acquired, err)
		}
		// A reconfigured Laravel connection cannot move an existing lease.
		connections.Add(connection, config.RedisConnection{URL: "invalid"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if acquired, err := locks.From(second).WithTryLock(t.Context(), key, noop); err != nil || !acquired {
		t.Fatalf("the lease was not reusable after release, acquired=%v err=%v", acquired, err)
	}
}
