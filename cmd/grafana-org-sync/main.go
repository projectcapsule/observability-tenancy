// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	_ "github.com/KimMachineGun/automemlimit"
	_ "go.uber.org/automaxprocs"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	controllermetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	policywatch "github.com/peak-scale/observability-tenancy/internal/controllers/authorization"
	"github.com/peak-scale/observability-tenancy/internal/grafanaorgsync"
)

var Version string

func run() error {
	var (
		c                                                       grafanaorgsync.Config
		metricsAddress, probeAddress, leaderNamespace, leaderID string
		leaderElection                                          bool
	)

	c.RegisterFlags(flag.CommandLine)
	flag.StringVar(&metricsAddress, "metrics-bind-address", ":8082", "Metrics listener address.")
	flag.StringVar(&probeAddress, "health-probe-bind-address", ":10081", "Health and readiness listener address.")
	flag.BoolVar(&leaderElection, "leader-elect", true, "Elect one writer across sidecars sharing a Grafana database.")
	flag.StringVar(&leaderNamespace, "leader-election-namespace", "", "Namespace for the leader lease; required when leader election is enabled.")
	flag.StringVar(&leaderID, "leader-election-id", "grafana-org-sync.observability.projectcapsule.dev", "Shared lease name for one Grafana provider/database.")

	options := zap.Options{}
	options.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&options)))

	if err := c.Validate(); err != nil {
		return err
	}

	if leaderElection && leaderNamespace == "" {
		return fmt.Errorf("leader-election-namespace is required with leader-elect")
	}

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}

	cacheOptions, err := policywatch.CacheOptions(c.RoleBindingSelector, c.NamespaceSelector, c.WatchNamespace)
	if err != nil {
		return err
	}

	manager, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{Scheme: scheme, Cache: cacheOptions, LeaderElection: leaderElection, LeaderElectionNamespace: leaderNamespace, LeaderElectionID: leaderID, LeaderElectionReleaseOnCancel: true, Metrics: metricsserver.Options{BindAddress: metricsAddress}, HealthProbeBindAddress: probeAddress})
	if err != nil {
		return err
	}

	ctx := ctrl.SetupSignalHandler()

	store := grafanaorgsync.NewStore(c)
	if err = policywatch.SetupWithManager(ctx, manager, store); err != nil {
		return err
	}

	reconciler, err := grafanaorgsync.NewReconciler(c, store, grafanaorgsync.NewClient(c), ctrl.Log.WithName("grafana-org-sync"), controllermetrics.Registry)
	if err != nil {
		return err
	}

	if err = manager.Add(reconciler); err != nil {
		return err
	}

	if err = manager.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	// Standby replicas remain ready without becoming additional configuration writers.
	if err = manager.AddReadyzCheck("synchronization", func(request *http.Request) error {
		if err := policywatch.ReadyCheck(store)(request); err != nil {
			return err
		}

		select {
		case <-manager.Elected():
			return reconciler.ReadyCheck(request)
		default:
			return nil
		}
	}); err != nil {
		return err
	}

	return manager.Start(ctx)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
