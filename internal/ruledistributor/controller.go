// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
)

type desiredTenant struct {
	groups  map[string][]json.RawMessage
	invalid error
}

// Controller has two shared informers, regardless of the number of tenants.
// A rate-limited queue deduplicates tenant work and bounds concurrent ruler IO.
type Controller struct {
	factory                dynamicinformer.DynamicSharedInformerFactory
	namespaces, rules      cache.SharedIndexInformer
	client                 *Client
	queue                  workqueue.TypedRateLimitingInterface[string]
	changes                chan struct{}
	mu                     sync.RWMutex
	desired                map[string]desiredTenant
	workers                int
	routing                RoutingPolicy
	Ready                  func(bool)
	reconciliations        *prometheus.CounterVec
	tenants, invalidInputs prometheus.Gauge
}

func NewController(kube dynamic.Interface, client *Client, workers int, routing RoutingPolicy, registries ...prometheus.Registerer) *Controller {
	factory := dynamicinformer.NewDynamicSharedInformerFactory(kube, 0)
	c := &Controller{factory: factory, client: client, workers: workers, routing: routing, queue: workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]()), changes: make(chan struct{}, 1), desired: map[string]desiredTenant{}}
	c.reconciliations = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "cortex_rule_distributor_reconciliations_total", Help: "Tenant rule reconciliations by bounded result."}, []string{"result"})
	c.tenants = prometheus.NewGauge(prometheus.GaugeOpts{Name: "cortex_rule_distributor_tenants", Help: "Registered Cortex or Mimir organizations, including configured standalone organizations."})

	c.invalidInputs = prometheus.NewGauge(prometheus.GaugeOpts{Name: "cortex_rule_distributor_invalid_tenants", Help: "Tenants whose last valid remote configuration is retained because their input is invalid."})
	for _, registry := range registries {
		registry.MustRegister(c.reconciliations, c.tenants, c.invalidInputs)
	}

	c.namespaces = factory.ForResource(schema.GroupVersionResource{Version: kubernetesV1, Resource: "namespaces"}).Informer()
	c.rules = factory.ForResource(schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: kubernetesV1, Resource: "prometheusrules"}).Informer()
	handler := cache.ResourceEventHandlerFuncs{AddFunc: func(any) { c.notify() }, UpdateFunc: func(any, any) { c.notify() }, DeleteFunc: func(any) { c.notify() }}
	_, _ = c.namespaces.AddEventHandler(handler)
	_, _ = c.rules.AddEventHandler(handler)

	return c
}

func (c *Controller) Run(ctx context.Context) {
	c.factory.Start(ctx.Done())

	if !cache.WaitForCacheSync(ctx.Done(), c.namespaces.HasSynced, c.rules.HasSynced) {
		return
	}

	c.rebuild(true)

	if c.Ready != nil {
		c.Ready(true)
		defer c.Ready(false)
	}

	var workers sync.WaitGroup
	for range c.workers {
		workers.Go(func() { c.worker(ctx) })
	}

	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	defer func() { c.queue.ShutDown(); workers.Wait() }()

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.changes:
			c.rebuild(false)
		case <-ticker.C:
			c.rebuild(true)
		}
	}
}

func (c *Controller) notify() {
	select {
	case c.changes <- struct{}{}:
	default:
	}
}

func objects(store cache.Store) []*unstructured.Unstructured {
	values := store.List()

	result := make([]*unstructured.Unstructured, 0, len(values))
	for _, value := range values {
		object, ok := value.(*unstructured.Unstructured)
		if !ok {
			panic("dynamic informer returned an unexpected object type")
		}

		result = append(result, object)
	}

	return result
}

func (c *Controller) rebuild(force bool) {
	plan, invalid := Build(objects(c.namespaces.GetStore()), objects(c.rules.GetStore()), c.routing)
	c.tenants.Set(float64(len(plan)))
	c.invalidInputs.Set(float64(len(invalid)))
	c.mu.Lock()
	defer c.mu.Unlock()

	for tenant, groups := range plan {
		before, existed := c.desired[tenant]
		after := desiredTenant{groups: groups, invalid: invalid[tenant]}
		changed := !reflect.DeepEqual(before.groups, groups)

		c.desired[tenant] = after
		if force || !existed || changed || (before.invalid != nil) != (after.invalid != nil) {
			c.queue.Add(tenant)
		}
	}
	// Retired tenants retain their configuration. Lifecycle deletion is explicit;
	// the controller never discovers tenants from untrusted rule labels or from
	// an unrestricted backend-wide tenant/configuration enumeration endpoint.
	for tenant := range c.desired {
		if _, active := plan[tenant]; !active {
			delete(c.desired, tenant)
		}
	}
}

func (c *Controller) worker(ctx context.Context) {
	for {
		tenant, shutdown := c.queue.Get()
		if shutdown {
			return
		}

		func() {
			defer c.queue.Done(tenant)

			c.mu.RLock()
			desired, exists := c.desired[tenant]
			c.mu.RUnlock()

			if !exists || desired.invalid != nil {
				c.queue.Forget(tenant)

				if desired.invalid != nil {
					c.reconciliations.WithLabelValues("invalid").Inc()
					slog.Error("tenant rule input rejected; remote configuration retained", "tenant", tenant, "error", desired.invalid)
				}

				return
			}

			requestCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()

			if err := c.client.Reconcile(requestCtx, tenant, desired.groups); err != nil {
				c.reconciliations.WithLabelValues("error").Inc()
				slog.Error("tenant rule reconciliation failed", "tenant", tenant, "error", err)
				c.queue.AddRateLimited(tenant)

				return
			}

			c.reconciliations.WithLabelValues("success").Inc()
			c.queue.Forget(tenant)
		}()
	}
}
