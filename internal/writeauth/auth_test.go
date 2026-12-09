package writeauth

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

func testConfig() config.Config {
	return config.Config{
		Selector:           config.LabelSelector{MatchLabels: map[string]string{"monitoring": "true"}},
		Tenant:             &config.TenantConfig{SetHeader: true, Header: "X-Scope-OrgID", Default: "infrastructure"},
		ServiceAccountAuth: config.ServiceAccountAuthConfig{Enabled: true, Audience: "observability-write", ServiceAccountSelector: config.DefaultServiceAccountSelector},
	}
}

func testUser() authenticationv1.UserInfo {
	return authenticationv1.UserInfo{
		Username: "system:serviceaccount:team-a:collector", UID: "serviceaccount-uid",
		Groups: []string{"system:serviceaccounts", "system:serviceaccounts:team-a", "system:authenticated"},
		Extra:  map[string]authenticationv1.ExtraValue{"pod-name": {"collector-0"}},
	}
}

func validStatus() authenticationv1.TokenReviewStatus {
	return authenticationv1.TokenReviewStatus{Authenticated: true, User: testUser(), Audiences: []string{"observability-write"}}
}

func TestAuthenticationRequiresVerifiedServiceAccountAndAudience(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []string
		change  func(*authenticationv1.TokenReviewStatus)
		apiErr  error
		want    error
		calls   int
	}{
		{name: "valid", headers: []string{"Bearer opaque-token"}, calls: 1},
		{name: "case_insensitive_scheme", headers: []string{"bearer opaque-token"}, calls: 1},
		{name: "missing", want: ErrUnauthenticated},
		{name: "duplicate", headers: []string{"Bearer opaque-token", "Bearer another"}, want: ErrUnauthenticated},
		{name: "basic", headers: []string{"Basic opaque-token"}, want: ErrUnauthenticated},
		{name: "empty", headers: []string{"Bearer"}, want: ErrUnauthenticated},
		{name: "extra_fields", headers: []string{"Bearer opaque-token extra"}, want: ErrUnauthenticated},
		{name: "comma", headers: []string{"Bearer opaque-token,another"}, want: ErrUnauthenticated},
		{name: "newline", headers: []string{"Bearer opaque-token\r\n"}, want: ErrUnauthenticated},
		{name: "oversized", headers: []string{"Bearer " + strings.Repeat("a", maxTokenBytes+1)}, want: ErrUnauthenticated},
		{name: "expired_or_revoked", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.Authenticated = false }, want: ErrUnauthenticated, calls: 1},
		{name: "wrong_audience", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.Audiences = []string{"kubernetes"} }, want: ErrUnauthenticated, calls: 1},
		{name: "missing_audience", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.Audiences = nil }, want: ErrUnauthenticated, calls: 1},
		{name: "human_token", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.User.Username = "alice" }, want: ErrUnauthenticated, calls: 1},
		{name: "missing_uid", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.User.UID = "" }, want: ErrUnauthenticated, calls: 1},
		{name: "invalid_namespace", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.User.Username = "system:serviceaccount:UPPER:collector" }, want: ErrUnauthenticated, calls: 1},
		{name: "empty_account", headers: []string{"Bearer opaque-token"}, change: func(s *authenticationv1.TokenReviewStatus) { s.User.Username = "system:serviceaccount:team-a:" }, want: ErrUnauthenticated, calls: 1},
		{name: "api_unavailable", headers: []string{"Bearer opaque-token"}, apiErr: errors.New("offline"), want: ErrUnavailable, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fake.NewClientset()
			status, calls := validStatus(), 0
			if tc.change != nil {
				tc.change(&status)
			}
			client.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
				calls++
				review := action.(kubetesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
				if review.Spec.Token != "opaque-token" || !reflect.DeepEqual(review.Spec.Audiences, []string{"observability-write"}) {
					t.Errorf("wrong TokenReview: token match=%v audiences=%v", review.Spec.Token == "opaque-token", review.Spec.Audiences)
				}
				return true, &authenticationv1.TokenReview{Status: status}, tc.apiErr
			})
			auth, err := New(testConfig(), client)
			if err != nil {
				t.Fatal(err)
			}
			identity, err := auth.Authenticate(t.Context(), tc.headers)
			if !errors.Is(err, tc.want) || calls != tc.calls {
				t.Fatalf("error=%v calls=%d, want error=%v calls=%d", err, calls, tc.want, tc.calls)
			}
			if tc.want == nil && !reflect.DeepEqual(identity, testUser()) {
				t.Fatal("verified identity was changed")
			}
		})
	}
}

func TestTokenRevocationIsRecheckedAndIdentityIsOwned(t *testing.T) {
	client := fake.NewClientset()
	status, calls := validStatus(), 0
	client.PrependReactor("create", "tokenreviews", func(kubetesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls > 1 {
			status.Authenticated = false
		}
		return true, &authenticationv1.TokenReview{Status: status}, nil
	})
	auth, err := New(testConfig(), client)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := auth.Authenticate(t.Context(), []string{"Bearer token"})
	if err != nil {
		t.Fatal(err)
	}
	identity.Groups[0] = "changed"
	identity.Extra["pod-name"][0] = "changed"
	if status.User.Groups[0] == "changed" || status.User.Extra["pod-name"][0] == "changed" {
		t.Fatal("returned identity aliases TokenReview data")
	}
	if _, err := auth.Authenticate(t.Context(), []string{"Bearer token"}); !errors.Is(err, ErrUnauthenticated) || calls != 2 {
		t.Fatal("a previously accepted token bypassed revalidation")
	}
}

func selectedObjects() (*corev1.Namespace, *corev1.ServiceAccount) {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: "team-a", Labels: map[string]string{"monitoring": "true",
				meta.LabelOrg: "team-a"},
		}}, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a", Name: "collector", UID: "serviceaccount-uid",
			Labels: map[string]string{"observability.addons.projectcapsule.dev/write": "true"},
		}}
}

func TestNamespaceAndServiceAccountSelectorsScopeEveryDestination(t *testing.T) {
	for _, tc := range []struct {
		name   string
		orgs   []string
		change func(*config.Config, *corev1.Namespace, *corev1.ServiceAccount)
		want   error
	}{
		{name: "own_org", orgs: []string{"team-a"}},
		{name: "same_org_multiple_batches", orgs: []string{"team-a", "team-a"}},
		{name: "cross_org", orgs: []string{"team-b"}, want: ErrForbidden},
		{name: "mixed_orgs", orgs: []string{"team-a", "team-b"}, want: ErrForbidden},
		{name: "missing_sa_label", orgs: []string{"team-a"}, change: func(_ *config.Config, _ *corev1.Namespace, s *corev1.ServiceAccount) { s.Labels = nil }, want: ErrForbidden},
		{name: "wrong_sa_label", orgs: []string{"team-a"}, change: func(_ *config.Config, _ *corev1.Namespace, s *corev1.ServiceAccount) {
			s.Labels["observability.addons.projectcapsule.dev/write"] = "false"
		}, want: ErrForbidden},
		{name: "unselected_namespace", orgs: []string{"team-a"}, change: func(_ *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) { n.Labels = nil }, want: ErrForbidden},
		{name: "all_namespaces_selector", orgs: []string{"team-a"}, change: func(c *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Selector = config.LabelSelector{}
			n.Labels = map[string]string{meta.LabelOrg: "team-a"}
		}},
		{name: "unmapped_namespace_never_uses_fallback", orgs: []string{"infrastructure"}, change: func(_ *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) { delete(n.Labels, meta.LabelOrg) }, want: ErrForbidden},
		{name: "namespace_as_org", orgs: []string{"team-a"}, change: func(c *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Tenant.SetNamespaceAsDefault = true
			delete(n.Labels, meta.LabelOrg)
		}},
		{name: "multiple_namespace_annotation_targets_never_fall_back", orgs: []string{"team-a"}, change: func(c *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Tenant.SetNamespaceAsDefault = true
			n.Annotations = map[string]string{meta.AnnotationOrg: "team-a,team-b"}
		}, want: ErrForbidden},
		{name: "multiple_namespace_targets_do_not_grant_write_scope", orgs: []string{"team-a"}, change: func(c *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Tenant.SetNamespaceAsDefault = true
			n.Labels[meta.LabelOrg] = "team-a,team-b"
		}, want: ErrForbidden},
		{name: "empty_explicit_targets_cannot_use_namespace_fallback", orgs: []string{"team-a"}, change: func(c *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Tenant.SetNamespaceAsDefault = true
			n.Labels[meta.LabelOrg] = ""
		}, want: ErrForbidden},
		{name: "static_prefix", orgs: []string{"cluster-team-a"}, change: func(c *config.Config, _ *corev1.Namespace, _ *corev1.ServiceAccount) { c.Tenant.Prefix = "cluster-" }},
		{name: "wrong_prefix", orgs: []string{"other-team-a"}, change: func(c *config.Config, _ *corev1.Namespace, _ *corev1.ServiceAccount) {
			c.Tenant.PrefixPreferSource = true
		}, want: ErrForbidden},
		{name: "sa_label_cannot_choose_org", orgs: []string{"team-b"}, change: func(_ *config.Config, _ *corev1.Namespace, s *corev1.ServiceAccount) {
			s.Labels[meta.LabelOrg] = "team-b"
			s.Annotations = map[string]string{meta.LabelOrg: "team-b"}
		}, want: ErrForbidden},
		{name: "recreated_account_uid", orgs: []string{"team-a"}, change: func(_ *config.Config, _ *corev1.Namespace, s *corev1.ServiceAccount) { s.UID = "new-account-uid" }, want: ErrUnauthenticated},
		{name: "deleting_account", orgs: []string{"team-a"}, change: func(_ *config.Config, _ *corev1.Namespace, s *corev1.ServiceAccount) {
			now := metav1.Now()
			s.DeletionTimestamp = &now
			s.Finalizers = []string{"test"}
		}, want: ErrUnauthenticated},
		{name: "deleting_namespace", orgs: []string{"team-a"}, change: func(_ *config.Config, n *corev1.Namespace, _ *corev1.ServiceAccount) {
			now := metav1.Now()
			n.DeletionTimestamp = &now
			n.Finalizers = []string{"test"}
		}, want: ErrForbidden},
		{name: "empty_batch", want: ErrForbidden},
		{name: "empty_org", orgs: []string{""}, want: ErrForbidden},
		{name: "wildcard_org", orgs: []string{"*"}, want: ErrForbidden},
		{name: "federation", orgs: []string{"team-a|team-b"}, want: ErrForbidden},
		{name: "comma", orgs: []string{"team-a,team-b"}, want: ErrForbidden},
		{name: "whitespace", orgs: []string{"team a"}, want: ErrForbidden},
		{name: "oversized_org", orgs: []string{strings.Repeat("a", 151)}, want: ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			ns, sa := selectedObjects()
			if tc.change != nil {
				tc.change(&cfg, ns, sa)
			}
			api := fake.NewClientset(ns, sa)
			auth, err := New(cfg, api)
			if err != nil {
				t.Fatal(err)
			}
			if err := auth.Authorize(t.Context(), testUser(), tc.orgs); !errors.Is(err, tc.want) {
				t.Fatalf("error=%v, want %v", err, tc.want)
			}
			for _, action := range api.Actions() {
				if action.GetVerb() != "get" {
					t.Fatalf("authorization used something other than live object lookup: %v", action)
				}
			}
		})
	}
}

func TestUsersCanCreateMultipleOptedInAccountsWithoutOrgRoleBindings(t *testing.T) {
	cfg := testConfig()
	ns, _ := selectedObjects()
	api := fake.NewClientset(ns)
	auth, err := New(cfg, api)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first-writer", "second-writer"} {
		_, sa := selectedObjects()
		sa.Name = name
		sa.UID = types.UID("uid-" + name)
		if _, err := api.CoreV1().ServiceAccounts("team-a").Create(t.Context(), sa, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		identity := testUser()
		identity.Username = "system:serviceaccount:team-a:" + name
		identity.UID = string(sa.UID)
		if err := auth.Authorize(t.Context(), identity, []string{"team-a"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectionAndNamespaceMappingChangesAreRechecked(t *testing.T) {
	cfg := testConfig()
	ns, sa := selectedObjects()
	api := fake.NewClientset(ns, sa)
	auth, err := New(cfg, api)
	if err != nil {
		t.Fatal(err)
	}
	check := func(org string, want error) {
		t.Helper()
		if err := auth.Authorize(t.Context(), testUser(), []string{org}); !errors.Is(err, want) {
			t.Fatalf("org=%s error=%v want=%v", org, err, want)
		}
	}
	check("team-a", nil)
	sa.Labels = nil
	if _, err := api.CoreV1().ServiceAccounts("team-a").Update(t.Context(), sa, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("team-a", ErrForbidden)
	sa.Labels = map[string]string{"observability.addons.projectcapsule.dev/write": "true"}
	if _, err := api.CoreV1().ServiceAccounts("team-a").Update(t.Context(), sa, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	ns.Labels = nil
	if _, err := api.CoreV1().Namespaces().Update(t.Context(), ns, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("team-a", ErrForbidden)
	ns.Labels = map[string]string{"monitoring": "true"}
	ns.Labels[meta.LabelOrg] = "team-b"
	if _, err := api.CoreV1().Namespaces().Update(t.Context(), ns, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("team-a", ErrForbidden)
	check("team-b", nil)
}

func TestMissingObjectsAndLookupFailuresFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, resource string
		missing        bool
		want           error
	}{
		{name: "missing_account", resource: "serviceaccounts", missing: true, want: ErrUnauthenticated},
		{name: "missing_namespace", resource: "namespaces", missing: true, want: ErrForbidden},
		{name: "account_api_unavailable", resource: "serviceaccounts", want: ErrUnavailable},
		{name: "namespace_api_unavailable", resource: "namespaces", want: ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ns, sa := selectedObjects()
			objects := []runtime.Object{ns, sa}
			if tc.missing {
				if tc.resource == "serviceaccounts" {
					objects = []runtime.Object{ns}
				} else {
					objects = []runtime.Object{sa}
				}
			}
			api := fake.NewClientset(objects...)
			if !tc.missing {
				api.PrependReactor("get", tc.resource, func(kubetesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("offline") })
			}
			auth, err := New(testConfig(), api)
			if err != nil {
				t.Fatal(err)
			}
			if err := auth.Authorize(t.Context(), testUser(), []string{"team-a"}); !errors.Is(err, tc.want) {
				t.Fatalf("error=%v want=%v", err, tc.want)
			}
		})
	}
}
