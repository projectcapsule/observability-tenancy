// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
)

type Reconciler struct {
	lastApplied               time.Time
	config                    Config
	store                     *Store
	api                       API
	resolver                  *Resolver
	desiredHash, observedHash [32]byte
	applied                   bool
	ready                     atomic.Bool
	log                       logr.Logger
	syncs                     *prometheus.CounterVec
}

func NewReconciler(c Config, store *Store, api API, log logr.Logger, registerer prometheus.Registerer) (*Reconciler, error) {
	r := &Reconciler{config: c, store: store, api: api, resolver: NewResolver(api, c.CacheTTL, c.MaxCachedOrganizations), log: log}

	r.syncs = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "grafana_org_sync_reconciliations_total", Help: "Grafana mapping reconciliation results."}, []string{"result"})
	if registerer != nil {
		if err := registerer.Register(r.syncs); err != nil {
			return nil, err
		}
	}

	return r, nil
}
func (r *Reconciler) NeedLeaderElection() bool { return true }
func (r *Reconciler) Start(ctx context.Context) error {
	defer r.ready.Store(false)

	ticker := time.NewTicker(r.config.SyncInterval)
	defer ticker.Stop()

	for {
		if r.store.Ready() {
			if err := r.Reconcile(ctx); err != nil {
				r.ready.Store(false)
				r.syncs.WithLabelValues("error").Inc()
				r.log.Error(err, "Grafana configuration synchronization failed")
			}
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-r.store.Changes():
			// Coalesce a burst of related informer events into one desired-state write.
			timer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()

				return nil
			case <-timer.C:
			}
		}
	}
}

func (r *Reconciler) Reconcile(ctx context.Context) error {
	if !r.store.Ready() {
		return errors.New("authorization policy has not synchronized")
	}

	provider, err := ProviderConfig(r.config)
	if err != nil {
		return err
	}

	mappings, missing, err := Mappings(ctx, r.config, r.store.Snapshot(), r.resolver)
	if err != nil {
		return err
	}

	provider.Settings["orgMapping"] = mappings

	desired, err := fingerprint(provider.Settings)
	if err != nil {
		return err
	}

	live, err := r.api.Provider(ctx)
	if err != nil {
		return err
	}

	observed, err := fingerprint(live.Settings)
	if err != nil {
		return err
	}

	desiredHash, observedHash := sha256.Sum256([]byte(desired)), sha256.Sum256([]byte(observed))
	if !r.applied || desiredHash != r.desiredHash || observedHash != r.observedHash || time.Since(r.lastApplied) >= r.config.RefreshInterval {
		if err = r.api.Update(ctx, provider); err != nil {
			return err
		}

		live, err = r.api.Provider(ctx)
		if err != nil {
			return err
		}

		observed, err = fingerprint(live.Settings)
		if err != nil {
			return err
		}

		r.desiredHash = desiredHash
		r.observedHash = sha256.Sum256([]byte(observed))
		r.applied = true
		r.lastApplied = time.Now()
		r.syncs.WithLabelValues("updated").Inc()
	} else {
		r.syncs.WithLabelValues("unchanged").Inc()
	}

	if missing > 0 {
		r.syncs.WithLabelValues("unresolved").Inc()
		r.log.Info("Mappings to missing organizations were omitted", "organizations", missing)
	}

	r.ready.Store(true)

	return nil
}

func (r *Reconciler) ReadyCheck(*http.Request) error {
	if !r.ready.Load() {
		return errors.New("grafana configuration has not synchronized successfully")
	}

	return nil
}
