// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	jmespath "github.com/jmespath-community/go-jmespath"
	policy "github.com/peak-scale/observability-tenancy/internal/authorization"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/types"
)

func testConfig(t testing.TB) Config {
	t.Helper()
	var c Config
	c.RegisterFlags(flag.NewFlagSet("test", flag.ContinueOnError))
	c.ProviderConfigFile = filepath.Join(t.TempDir(), "provider.json")
	c.CredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
	writeProvider(t, c, "first-secret")
	if err := os.WriteFile(c.CredentialsFile, []byte(`{"username":"admin","password":"test-password"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return c
}
func writeProvider(t testing.TB, c Config, secret string) {
	t.Helper()
	data, _ := json.Marshal(Provider{Settings: map[string]any{"enabled": true, "clientId": "grafana", "clientSecret": secret, "authUrl": "https://idp.example/auth", "tokenUrl": "https://idp.example/token", "apiUrl": "https://idp.example/userinfo", "scopes": "openid profile email", "usePkce": true}})
	if err := os.WriteFile(c.ProviderConfigFile, data, 0600); err != nil {
		t.Fatal(err)
	}
}
func rules(c Config, names []string, verbs ...string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{{APIGroups: []string{c.AuthorizationGroup}, Resources: []string{c.AuthorizationResource}, ResourceNames: names, Verbs: verbs}}
}
func rb(ns, name, group string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{Namespace: ns, Name: name, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: group}}}
}
func seeded(c Config) *Store {
	s := NewStore(c)
	s.SetNamespace("a", true)
	s.SetRole("Role", "a", "reader", rules(c, []string{"Org A"}, "query", "grafana-editor"))
	s.SetBinding(rb("a", "grant", "oidc:team-a"))
	s.SetReady(true)
	return s
}

type fakeAPI struct {
	mu          sync.Mutex
	orgs        map[string]int64
	live        Provider
	updates     int
	calls       atomic.Int32
	lookupErr   error
	updateErr   error
	providerErr error
	block       <-chan struct{}
}

func (a *fakeAPI) Organization(ctx context.Context, name string) (Organization, error) {
	a.calls.Add(1)
	if a.block != nil {
		select {
		case <-a.block:
		case <-ctx.Done():
			return Organization{}, ctx.Err()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lookupErr != nil {
		return Organization{}, a.lookupErr
	}
	id, ok := a.orgs[name]
	if !ok {
		return Organization{}, ErrOrganizationNotFound
	}
	return Organization{ID: id, Name: name}, nil
}
func clone(p Provider) Provider {
	data, _ := json.Marshal(p)
	var result Provider
	_ = json.Unmarshal(data, &result)
	return result
}
func (a *fakeAPI) Provider(context.Context) (Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return clone(a.live), a.providerErr
}
func (a *fakeAPI) Update(_ context.Context, p Provider) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.updateErr != nil {
		return a.updateErr
	}
	a.updates++
	a.live = clone(p)
	a.live.Settings["clientSecret"] = "********"
	return nil
}
func apiFixture() *fakeAPI {
	return &fakeAPI{orgs: map[string]int64{"Org A": 17, "Org B": 29}, live: Provider{Settings: map[string]any{}}}
}

func TestPolicyVerbsCompositionIsolationAndRevocation(t *testing.T) {
	c := testConfig(t)
	s := seeded(c)
	s.SetNamespace("b", true)
	s.SetRole("Role", "b", "reader", rules(c, []string{"Org B"}, "grafana-admin"))
	s.SetBinding(rb("b", "grant", "oidc:team-b"))
	s.SetRole("Role", "excluded", "reader", rules(c, []string{"Excluded"}, "grafana-admin"))
	s.SetBinding(rb("excluded", "grant", "oidc:team-a"))
	grants := s.Snapshot()
	if len(grants) != 2 {
		t.Fatalf("grants=%v", grants)
	}
	for _, g := range grants {
		if g.Subject.Name == "oidc:team-a" && (g.Organization != "Org A" || g.Role != Editor) {
			t.Fatalf("tenant isolation failed: %+v", g)
		}
	}
	s.SetRole("ClusterRole", "", "viewer", rules(c, []string{"Org A"}, "grafana-viewer"))
	extra := rb("a", "extra", "oidc:team-a")
	extra.RoleRef.Kind = "ClusterRole"
	extra.RoleRef.Name = "viewer"
	s.SetBinding(extra)
	s.DeleteBinding(types.NamespacedName{Namespace: "a", Name: "grant"})
	for _, g := range s.Snapshot() {
		if g.Subject.Name == "oidc:team-a" && g.Role != Viewer {
			t.Fatal("deleted Editor grant retained")
		}
	}
	s.SetNamespace("a", false)
	if len(s.Snapshot()) != 1 {
		t.Fatal("namespace loss did not revoke grants")
	}
	s.SetNamespace("a", true)
	s.DeleteRole("ClusterRole", "", "viewer")
	if len(s.Snapshot()) != 1 {
		t.Fatal("deleted ClusterRole retained grants")
	}
}
func TestPolicyFiniteNamesAndInputImmutability(t *testing.T) {
	c := testConfig(t)
	for _, tc := range []struct {
		verbs, names []string
		want         Role
	}{{[]string{"query"}, []string{"Org A"}, Viewer}, {[]string{"grafana-viewer"}, []string{"Org A"}, Viewer}, {[]string{"grafana-editor"}, []string{"Org A"}, Editor}, {[]string{"grafana-admin"}, []string{"Org A"}, Admin}, {[]string{"*"}, []string{"Org A"}, Admin}, {[]string{"get"}, []string{"Org A"}, 0}, {[]string{"query"}, nil, 0}, {[]string{"query"}, []string{"*"}, 0}} {
		s := NewStore(c)
		s.SetNamespace("a", true)
		r := rules(c, tc.names, tc.verbs...)
		s.SetRole("Role", "a", "reader", r)
		b := rb("a", "grant", "oidc:team-a")
		s.SetBinding(b)
		b.Subjects[0].Name = "mutated"
		if len(r[0].ResourceNames) > 0 {
			r[0].ResourceNames[0] = "mutated"
		}
		got := s.Snapshot()
		if tc.want == 0 {
			if len(got) != 0 {
				t.Fatalf("unexpected grant=%v", got)
			}
		} else if len(got) != 1 || got[0].Role != tc.want || got[0].Organization != "Org A" || got[0].Subject.Name != "oidc:team-a" {
			t.Fatalf("wrong projection=%v", got)
		}
	}
	s := seeded(c)
	b := rb("a", "workload", "ignored")
	b.Subjects = []rbacv1.Subject{{Kind: "ServiceAccount", Name: "app", Namespace: "a"}}
	s.SetBinding(b)
	if len(s.Snapshot()) != 1 {
		t.Fatal("workload got interactive membership")
	}
}
func TestIdentityExpressionAndEscaping(t *testing.T) {
	c := testConfig(t)
	p, err := ProviderConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	expression := p.Settings["orgAttributePath"].(string)
	value, err := jmespath.Search(expression, map[string]any{"sub": "alice", "groups": []any{"team-a", `domain\team:x\`}})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{"user/alice/", "group/team-a/", `group/domain\team:x\/`}
	if !reflect.DeepEqual(value, want) {
		t.Fatalf("expression=%s output=%#v", expression, value)
	}
	_, err = jmespath.Search(expression, map[string]any{"sub": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	a := apiFixture()
	resolver := NewResolver(a, time.Minute, 10)
	grants := []Grant{{policy.Subject{Kind: "Group", Name: `oidc:domain\team:x\`}, "Org A", Viewer}, {policy.Subject{Kind: "User", Name: "oidc:alice"}, "Org A", Editor}, {policy.Subject{Kind: "Group", Name: "system:authenticated"}, "Org B", Admin}}
	got, missing, err := Mappings(t.Context(), c, grants, resolver)
	if err != nil || missing != 0 {
		t.Fatalf("mapping failed: %d %v", missing, err)
	}
	wantMappings := []string{`group/domain\team\:x\/:17:Viewer`, "user/alice/:17:Editor"}
	if !reflect.DeepEqual(got, wantMappings) {
		t.Fatalf("mappings=%q want %q", got, wantMappings)
	}
}
func TestResolverReuseExpiryMissingAndBounds(t *testing.T) {
	a := apiFixture()
	r := NewResolver(a, time.Minute, 1)
	now := time.Now()
	r.now = func() time.Time { return now }
	for range 2 {
		if id, err := r.Resolve(t.Context(), "Org A"); err != nil || id != 17 {
			t.Fatal(id, err)
		}
	}
	if a.calls.Load() != 1 {
		t.Fatal("warm resolver performed another read")
	}
	a.orgs["Org A"] = 31
	now = now.Add(2 * time.Minute)
	if id, err := r.Resolve(t.Context(), "Org A"); err != nil || id != 31 {
		t.Fatal("stale cache", id, err)
	}
	_, _ = r.Resolve(t.Context(), "Org B")
	if len(r.entries) > 1 {
		t.Fatal("unbounded cache")
	}
	for range 2 {
		if _, err := r.Resolve(t.Context(), "missing"); !errors.Is(err, ErrOrganizationNotFound) {
			t.Fatal(err)
		}
	}
	a.orgs["missing"] = 41
	r.Prune(map[string]bool{"missing": true})
	if id, err := r.Resolve(t.Context(), "missing"); err != nil || id != 41 {
		t.Fatal("negative lookup cached", id, err)
	}
	r.Prune(nil)
	if len(r.entries) != 0 {
		t.Fatal("inactive cache entry retained")
	}
}
func TestResolverConcurrentMisses(t *testing.T) {
	a := apiFixture()
	block := make(chan struct{})
	a.block = block
	r := NewResolver(a, time.Minute, 10)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if id, err := r.Resolve(t.Context(), "Org A"); err != nil || id != 17 {
				t.Error(id, err)
			}
		})
	}
	deadline := time.After(3 * time.Second)
	for a.calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("no lookup started")
		default:
		}
	}
	close(block)
	wg.Wait()
	if a.calls.Load() != 1 {
		t.Fatalf("concurrent misses made %d reads", a.calls.Load())
	}
}
func TestReconcileAuthorityDriftRotationRevocationAndErrors(t *testing.T) {
	c := testConfig(t)
	s := seeded(c)
	a := apiFixture()
	r, err := NewReconciler(c, s, a, logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.SetReady(false)
	if err = r.Reconcile(t.Context()); err == nil || a.updates != 0 {
		t.Fatal("published before initial synchronization")
	}
	s.SetReady(true)
	for range 2 {
		if err = r.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if a.updates != 1 {
		t.Fatal("unchanged configuration was rewritten")
	}
	a.live.Settings["orgMapping"] = []string{"*:1:Admin"}
	if err = r.Reconcile(t.Context()); err != nil || a.updates != 2 {
		t.Fatal("drift was not corrected", err)
	}
	writeProvider(t, c, "rotated-secret")
	if err = r.Reconcile(t.Context()); err != nil || a.updates != 3 {
		t.Fatal("secret rotation not applied", err)
	}
	r.lastApplied = time.Now().Add(-2 * c.RefreshInterval)
	if err = r.Reconcile(t.Context()); err != nil || a.updates != 4 {
		t.Fatal("hidden-secret drift refresh missing", err)
	}
	s.DeleteBinding(types.NamespacedName{Namespace: "a", Name: "grant"})
	if err = r.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	mappings := a.live.Settings["orgMapping"].([]any)
	if len(mappings) != 0 {
		t.Fatal("removed binding retained access")
	}
	a.lookupErr = errors.New("unavailable")
	s.SetBinding(rb("a", "grant", "oidc:team-a"))
	r.resolver.Prune(nil)
	before := a.updates
	if err = r.Reconcile(t.Context()); err == nil || a.updates != before {
		t.Fatal("lookup outage caused a destructive replacement")
	}
	a.lookupErr = nil
	delete(a.orgs, "Org A")
	if err = r.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	a.updateErr = errors.New("forbidden")
	writeProvider(t, c, "another-secret")
	if err = r.Reconcile(t.Context()); err == nil {
		t.Fatal("API error ignored")
	}
}
func TestConfigAndGeneratedFieldValidation(t *testing.T) {
	c := testConfig(t)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){func(c *Config) { c.GrafanaURL = "http://grafana.example" }, func(c *Config) { c.GrafanaURL = "https://user:secret@grafana.example" }, func(c *Config) { c.RoleBindingSelector = "" }, func(c *Config) { c.CacheTTL = 0 }, func(c *Config) { c.RefreshInterval = 0 }, func(c *Config) { c.UsernameClaim = "" }} {
		bad := c
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid config accepted")
		}
	}
	for _, settings := range []string{`{"orgMapping":[]}`, `{"org_mapping":[]}`, `{"clientSecret":"********"}`} {
		if err := os.WriteFile(c.ProviderConfigFile, []byte(`{"settings":`+settings+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ProviderConfig(c); err == nil {
			t.Fatal("invalid provider configuration accepted")
		}
	}
}
func BenchmarkGrantSnapshot(b *testing.B) {
	for _, count := range []int{10, 1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			c := testConfig(b)
			s := NewStore(c)
			s.SetNamespace("ns", true)
			s.SetRole("Role", "ns", "reader", rules(c, []string{"Org A"}, "grafana-editor"))
			for i := range count {
				s.SetBinding(rb("ns", fmt.Sprint(i), fmt.Sprintf("oidc:team-%d", i)))
			}
			b.ReportAllocs()
			for b.Loop() {
				s.Snapshot()
			}
		})
	}
}
func BenchmarkResolverWarmHit(b *testing.B) {
	a := apiFixture()
	r := NewResolver(a, time.Hour, 10)
	_, _ = r.Resolve(b.Context(), "Org A")
	b.ReportAllocs()
	for b.Loop() {
		_, _ = r.Resolve(b.Context(), "Org A")
	}
	if a.calls.Load() != 1 {
		b.Fatal("warm cache queried Grafana")
	}
}

func TestConcurrentPolicyUpdatesAndSnapshots(t *testing.T) {
	c := testConfig(t)
	s := seeded(c)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				grants := s.Snapshot()
				for i := range grants {
					grants[i].Organization = "caller mutation"
				}
			}
		})
	}
	for range 200 {
		s.SetRole("Role", "a", "reader", rules(c, []string{"Org A"}, "grafana-editor"))
		s.SetNamespace("a", false)
		s.SetNamespace("a", true)
	}
	wg.Wait()
	got := s.Snapshot()
	if len(got) != 1 || got[0].Organization != "Org A" {
		t.Fatal("snapshot leaked caller mutation")
	}
}

func BenchmarkResolverColdMiss(b *testing.B) {
	a := apiFixture()
	r := NewResolver(a, time.Hour, 10)
	b.ReportAllocs()
	for b.Loop() {
		r.Prune(nil)
		if _, err := r.Resolve(b.Context(), "Org A"); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkResolverConcurrentHit(b *testing.B) {
	a := apiFixture()
	r := NewResolver(a, time.Hour, 10)
	_, _ = r.Resolve(b.Context(), "Org A")
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := r.Resolve(b.Context(), "Org A"); err != nil {
				b.Error(err)
			}
		}
	})
	if a.calls.Load() != 1 {
		b.Fatal("concurrent warm cache queried Grafana")
	}
}
