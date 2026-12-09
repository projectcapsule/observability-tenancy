// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package authorization

import (
	"context"
	"errors"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	namespaceKind   = "Namespace"
	roleBindingKind = "RoleBinding"
	roleKind        = "Role"
	clusterRoleKind = "ClusterRole"
)

// Store receives projections from selected informer events.
type Store interface {
	SetNamespace(name string, selected bool)
	SetBinding(*rbacv1.RoleBinding)
	DeleteBinding(types.NamespacedName)
	SetRole(kind, namespace, name string, rules []rbacv1.PolicyRule)
	DeleteRole(kind, namespace, name string)
	Ready() bool
	SetReady(bool)
}

// Controller publishes selected informer events and waits for initial handlers before readiness.
type Controller struct {
	cache         cache.Cache
	store         Store
	registrations []toolscache.ResourceEventHandlerRegistration
}

func SetupWithManager(ctx context.Context, mgr ctrl.Manager, store Store) error {
	c := &Controller{cache: mgr.GetCache(), store: store}

	objects := []struct {
		object client.Object
		kind   string
	}{{&corev1.Namespace{}, namespaceKind}, {&rbacv1.Role{}, roleKind}, {&rbacv1.ClusterRole{}, clusterRoleKind}, {&rbacv1.RoleBinding{}, roleBindingKind}}
	for _, entry := range objects {
		informer, err := c.cache.GetInformer(ctx, entry.object, cache.BlockUntilSynced(false))
		if err != nil {
			return err
		}

		kind := entry.kind

		registration, err := informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{AddFunc: c.upsert, UpdateFunc: func(_, newObject any) { c.upsert(newObject) }, DeleteFunc: func(object any) { c.remove(kind, object) }})
		if err != nil {
			return err
		}

		c.registrations = append(c.registrations, registration)
	}

	return mgr.Add(c)
}

func (c *Controller) NeedLeaderElection() bool { return false }
func (c *Controller) Start(ctx context.Context) error {
	defer c.store.SetReady(false)

	if !c.cache.WaitForCacheSync(ctx) {
		return errors.New("authorization informer cache failed to synchronize")
	}

	checks := make([]toolscache.InformerSynced, 0, len(c.registrations))
	for _, registration := range c.registrations {
		checks = append(checks, registration.HasSynced)
	}

	if !toolscache.WaitForCacheSync(ctx.Done(), checks...) {
		return errors.New("authorization informer handlers failed to synchronize")
	}

	c.store.SetReady(true)
	<-ctx.Done()

	return nil
}

func (c *Controller) upsert(object any) {
	switch obj := object.(type) {
	case *corev1.Namespace:
		c.store.SetNamespace(obj.Name, obj.DeletionTimestamp.IsZero())
	case *rbacv1.RoleBinding:
		if obj.DeletionTimestamp.IsZero() {
			c.store.SetBinding(obj)
		} else {
			c.store.DeleteBinding(types.NamespacedName{Namespace: obj.Namespace, Name: obj.Name})
		}
	case *rbacv1.Role:
		if obj.DeletionTimestamp.IsZero() {
			c.store.SetRole(roleKind, obj.Namespace, obj.Name, obj.Rules)
		} else {
			c.store.DeleteRole(roleKind, obj.Namespace, obj.Name)
		}
	case *rbacv1.ClusterRole:
		if obj.DeletionTimestamp.IsZero() {
			c.store.SetRole(clusterRoleKind, "", obj.Name, obj.Rules)
		} else {
			c.store.DeleteRole(clusterRoleKind, "", obj.Name)
		}
	}
}

func (c *Controller) remove(kind string, object any) {
	if tombstone, ok := object.(toolscache.DeletedFinalStateUnknown); ok {
		object = tombstone.Obj
	}

	metadata, err := meta.Accessor(object)
	if err != nil {
		return
	}

	switch kind {
	case namespaceKind:
		c.store.SetNamespace(metadata.GetName(), false)
	case roleBindingKind:
		c.store.DeleteBinding(types.NamespacedName{Namespace: metadata.GetNamespace(), Name: metadata.GetName()})
	case roleKind, clusterRoleKind:
		c.store.DeleteRole(kind, metadata.GetNamespace(), metadata.GetName())
	}
}

// ReadyCheck fails closed until selected grants have been completely loaded.
func ReadyCheck(store Store) func(*http.Request) error {
	return func(_ *http.Request) error {
		if !store.Ready() {
			return errors.New("authorization cache is not ready")
		}

		return nil
	}
}
