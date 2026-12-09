// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	_ "github.com/KimMachineGun/automemlimit"
	_ "go.uber.org/automaxprocs"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	controllermetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	authorization "github.com/peak-scale/observability-tenancy/internal/controllers/authorization"
	"github.com/peak-scale/observability-tenancy/internal/readproxy"
)

var Version string

type server struct{ httpServer *http.Server }

func (s *server) NeedLeaderElection() bool { return false }
func (s *server) Start(ctx context.Context) error {
	go func() {
		<-ctx.Done()

		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		_ = s.httpServer.Shutdown(shutdownCtx)
	}()

	err := s.httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}

	return err
}

func run() error {
	var (
		c                            readproxy.Config
		metricsAddress, probeAddress string
	)

	c.RegisterFlags(flag.CommandLine)
	flag.StringVar(&metricsAddress, "metrics-bind-address", ":8081", "Metrics listener address.")
	flag.StringVar(&probeAddress, "health-probe-bind-address", ":10080", "Health and readiness listener address.")

	logOptions := zap.Options{}
	logOptions.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&logOptions)))

	if err := c.Validate(); err != nil {
		return err
	}

	ctx := ctrl.SetupSignalHandler()

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}

	cacheOptions, err := authorization.CacheOptions(c.RoleBindingSelector, c.NamespaceSelector, c.WatchNamespace)
	if err != nil {
		return err
	}

	manager, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{Scheme: scheme, LeaderElection: false, Metrics: metricsserver.Options{BindAddress: metricsAddress}, HealthProbeBindAddress: probeAddress, Cache: cacheOptions})
	if err != nil {
		return err
	}

	store := readproxy.NewStore(c)
	if err = authorization.SetupWithManager(ctx, manager, store); err != nil {
		return err
	}

	authenticator, err := readproxy.NewOIDCAuthenticator(ctx, c, nil)
	if err != nil {
		return err
	}

	handler, err := readproxy.NewHandler(c, store, authenticator, ctrl.Log.WithName("read-proxy"), controllermetrics.Registry)
	if err != nil {
		return err
	}

	if err = manager.Add(&server{httpServer: &http.Server{Addr: c.ListenAddress, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: c.MaxHeaderBytes}}); err != nil {
		return err
	}

	if err = manager.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}

	if err = manager.AddReadyzCheck("authorization", authorization.ReadyCheck(store)); err != nil {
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
