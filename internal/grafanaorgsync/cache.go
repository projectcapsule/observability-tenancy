// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type cacheEntry struct {
	ID      int64
	Expires time.Time
}
type Resolver struct {
	mu      sync.Mutex
	entries map[string]cacheEntry
	builds  singleflight.Group
	api     API
	ttl     time.Duration
	maximum int
	now     func() time.Time
}

func NewResolver(api API, ttl time.Duration, maximum int) *Resolver {
	return &Resolver{entries: map[string]cacheEntry{}, api: api, ttl: ttl, maximum: maximum, now: time.Now}
}

func (r *Resolver) Resolve(ctx context.Context, name string) (int64, error) {
	if id, ok := r.cached(name); ok {
		return id, nil
	}
	// Reconciliation is serial. Shared misses are also coalesced for callers using
	// this resolver concurrently, without holding the map lock during API I/O.
	value, err, _ := r.builds.Do(name, func() (any, error) {
		if id, ok := r.cached(name); ok {
			return id, nil
		}

		org, lookupErr := r.api.Organization(ctx, name)
		if lookupErr != nil {
			return int64(0), lookupErr
		}

		r.mu.Lock()
		defer r.mu.Unlock()

		if len(r.entries) < r.maximum {
			r.entries[name] = cacheEntry{ID: org.ID, Expires: r.now().Add(r.ttl)}
		}

		return org.ID, nil
	})
	if err != nil {
		return 0, err
	}

	id, _ := value.(int64)

	return id, nil
}

func (r *Resolver) Prune(active map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	for name, entry := range r.entries {
		if !active[name] || !now.Before(entry.Expires) {
			delete(r.entries, name)
		}
	}
}

func (r *Resolver) cached(name string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.entries[name]
	if ok && !r.now().Before(entry.Expires) {
		delete(r.entries, name)

		ok = false
	}

	return entry.ID, ok
}
