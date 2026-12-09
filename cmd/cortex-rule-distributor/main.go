// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/peak-scale/observability-tenancy/internal/ruledistributor"
)

func run() error {
	var (
		address, apiPath, namespace, lease, listen, namespaceSelector, standaloneOrgs string
		workers                                                                       int
	)

	flag.StringVar(&address, "ruler-url", "", "Fixed internal Cortex or Mimir ruler base URL.")
	flag.StringVar(&apiPath, "ruler-api-path", ruledistributor.DefaultRulerAPIPath, "Ruler configuration API path; use /prometheus/config/v1/rules for Mimir.")
	flag.StringVar(&namespace, "lease-namespace", "", "Namespace of the pre-created leader Lease (required).")
	flag.StringVar(&lease, "lease-name", "cortex-rule-distributor", "Pre-created leader Lease name.")
	flag.StringVar(&listen, "listen-address", ":8081", "Health listener.")
	flag.IntVar(&workers, "workers", 4, "Maximum concurrent tenant rule reconciliations.")
	flag.StringVar(&namespaceSelector, "namespace-selector", "", "Kubernetes label selector for source namespaces; empty selects all. Destination org discovery still uses the shared Namespace cache.")
	flag.StringVar(&standaloneOrgs, "standalone-orgs", "", "Additional registered organization IDs, comma separated.")
	flag.Parse()

	if workers < 1 || workers > 32 {
		return fmt.Errorf("workers must be between 1 and 32")
	}

	if namespace == "" {
		return fmt.Errorf("lease-namespace is required")
	}

	routing, err := ruledistributor.NewRoutingPolicy(ruledistributor.RoutingOptions{
		NamespaceSelector:       namespaceSelector,
		StandaloneOrganizations: csvFlag(standaloneOrgs),
	})
	if err != nil {
		return err
	}

	client, err := ruledistributor.NewClient(address, apiPath)
	if err != nil {
		return err
	}

	config, err := rest.InClusterConfig()
	if err != nil {
		return err
	}

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return err
	}

	kube, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}

	ctx := ctrl.SetupSignalHandler()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var ready atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, "rule caches are not ready", http.StatusServiceUnavailable)

			return
		}

		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/metrics", promhttp.Handler())

	server := &http.Server{Addr: listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("health listener failed", "error", err)
			cancel()
		}
	}()

	defer server.Close()

	identity, err := os.Hostname()
	if err != nil {
		return err
	}

	lock := &resourcelock.LeaseLock{LeaseMeta: metav1.ObjectMeta{Name: lease, Namespace: namespace}, Client: kube.CoordinationV1(), LockConfig: resourcelock.ResourceLockConfig{Identity: identity}}

	ready.Store(true) // A healthy standby is ready; only the lease holder writes.
	// Let the lease expire after cancellation, so a replacement cannot start
	// while this process is cancelling its outstanding ruler requests.
	leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{Lock: lock, LeaseDuration: 30 * time.Second, RenewDeadline: 20 * time.Second, RetryPeriod: 5 * time.Second, ReleaseOnCancel: false, Callbacks: leaderelection.LeaderCallbacks{OnStartedLeading: func(leader context.Context) {
		ready.Store(false)

		c := ruledistributor.NewController(dynamicClient, client, workers, routing, prometheus.DefaultRegisterer)
		c.Ready = ready.Store
		c.Run(leader)
	}, OnStoppedLeading: func() { ready.Store(false); cancel() }}})

	return nil
}

func csvFlag(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}

	return strings.Split(value, ",")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
