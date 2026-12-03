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

	_ "github.com/KimMachineGun/automemlimit"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	_ "go.uber.org/automaxprocs"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/peak-scale/observability-tenancy/internal/otlpproxy"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

var Version string

func run() error {
	var c otlpproxy.Config
	c.RegisterFlags(flag.CommandLine)

	options := zap.Options{}
	options.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&options)))

	if err := c.Validate(); err != nil {
		return err
	}

	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return err
	}

	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}

	resolver, err := writeauth.NewForSelectors(c.ServiceAccountAuth(), c.NamespaceSelector, client)
	if err != nil {
		return err
	}

	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	handler, err := otlpproxy.NewHandler(c, resolver, ctrl.Log.WithName("otlp-proxy"), registry)
	if err != nil {
		return err
	}
	defer handler.CloseIdleConnections()

	health := http.NewServeMux()
	health.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	health.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	servers := []*http.Server{otlpproxy.NewServer(c, handler)}
	probe := otlpproxy.NewServer(c, health)
	probe.Addr = c.HealthAddress
	servers = append(servers, probe)

	if c.MetricsAddress != "0" && c.MetricsAddress != "" {
		metrics := http.NewServeMux()
		metrics.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
		server := otlpproxy.NewServer(c, metrics)
		server.Addr = c.MetricsAddress
		servers = append(servers, server)
	}

	ctx, cancel := context.WithCancel(ctrl.SetupSignalHandler())
	defer cancel()

	group, groupCtx := errgroup.WithContext(ctx)
	for index, server := range servers {
		group.Go(func() error {
			var err error
			if index == 0 && c.TLSCertFile != "" {
				err = server.ListenAndServeTLS(c.TLSCertFile, c.TLSKeyFile)
			} else {
				err = server.ListenAndServe()
			}

			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}

			return err
		})
	}

	group.Go(func() error {
		<-groupCtx.Done()

		shutdownCtx, stop := context.WithTimeout(context.WithoutCancel(groupCtx), c.ShutdownTimeout)
		defer stop()

		var shutdown errgroup.Group
		for _, server := range servers {
			shutdown.Go(func() error {
				if err := server.Shutdown(shutdownCtx); err != nil {
					_ = server.Close()

					return err
				}

				return nil
			})
		}

		return shutdown.Wait()
	})
	ctrl.Log.Info("starting authenticated OTLP ingress", "version", Version, "address", c.ListenAddress)

	return group.Wait()
}

func main() {
	if err := run(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		os.Exit(1)
	}
}
