package cache

import (
	"context"
	"errors"
	"sync"

	"github.com/assurrussa/gocache/arc"
	"github.com/assurrussa/gocache/rcu"
)

// Strategy selects one publication's local store.
type Strategy string

const (
	ARC    Strategy = "arc"
	RCU    Strategy = "rcu"
	Custom Strategy = "custom"
)

// Store holds opaque entries in process. Implementations must be concurrency
// safe and bound their own memory. Return found=false for a miss.
type Store interface {
	Get(ctx context.Context, key Key) (entry Entry, found bool, err error)
	Set(ctx context.Context, key Key, entry Entry) error
}

func (c *Cache) start(ctx context.Context) error {
	cfg := c.cfg
	if cfg.Strategy == Custom && cfg.Store != nil {
		return nil
	}
	if cfg.Capacity <= 0 || cfg.Store != nil {
		return errors.New("api cache: supply a positive capacity for ARC or RCU")
	}
	switch cfg.Strategy {
	case ARC:
		entries, err := arc.New[Key, Entry](ctx, cfg.Publication, cfg.Capacity, arc.WithoutExpiration(), arc.WithoutPeriodicCleanup())
		if err != nil {
			return err
		}
		c.cfg.Store, c.done = arcStore{entries}, entries.Done()
	case RCU:
		store := &rcuStore{capacity: cfg.Capacity}
		entries, err := rcu.New(ctx, store.load, rcu.WithoutPeriodicRefresh())
		if err != nil {
			return err
		}
		store.entries = entries
		c.cfg.Store, c.done = store, entries.Done()
		return entries.WaitInitial(ctx)
	default:
		return errors.New("api cache: choose ARC, RCU or supply a custom store")
	}
	return nil
}

type arcStore struct{ entries *arc.Cache[Key, Entry] }

func (a arcStore) Get(_ context.Context, key Key) (Entry, bool, error) {
	value, ok := a.entries.Get(key)
	return value, ok, nil
}

func (a arcStore) Set(_ context.Context, key Key, value Entry) error {
	a.entries.Set(key, value)
	return nil
}

// RCU's first (empty) load finishes before New returns. All later loads
// run synchronously under mu. Reads use the last immutable snapshot.
type rcuStore struct {
	mu       sync.Mutex
	capacity int
	next     map[Key]Entry
	entries  *rcu.Cache[Key, Entry]
}

func (s *rcuStore) load(context.Context) (map[Key]Entry, error) {
	return s.next, nil
}

func (s *rcuStore) Get(_ context.Context, key Key) (Entry, bool, error) {
	value, ok := s.entries.Get(key)
	return value, ok, nil
}

func (s *rcuStore) Set(ctx context.Context, key Key, entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = s.entries.Snapshot()
	if _, found := s.next[key]; !found && len(s.next) >= s.capacity {
		var oldest Key
		for k, v := range s.next {
			if oldest.generation == nil || v.until.Before(s.next[oldest].until) {
				oldest = k
			}
		}
		delete(s.next, oldest)
	}
	s.next[key] = entry
	err := s.entries.Refresh(ctx)
	s.next = nil
	return err
}
