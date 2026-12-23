package handler_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/golang/snappy"
	"github.com/grafana/loki/pkg/push"
	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/prometheus/prompb"
	fh "github.com/valyala/fasthttp"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/handlers/processors/cortex"
	"github.com/peak-scale/observability-tenancy/internal/handlers/processors/loki"
	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/metrics"
	"github.com/peak-scale/observability-tenancy/internal/stores"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

var writeAuthRecorderID atomic.Uint64

func TestServiceAccountWriteBoundaryForMetricsAndLogs(t *testing.T) {
	for _, codec := range []string{"metrics", "logs"} {
		t.Run(codec, func(t *testing.T) {
			for _, tc := range []struct {
				name                string
				namespaces          []string
				headers             []string
				accountOrg          string
				metricTenant        string
				directOrg           bool
				metricCopy          bool
				invalidMapping      bool
				unselectedNamespace bool
				unselectedAccount   bool
				unmappedIdentity    bool
				orgHeader           string
				sourcePrefix        bool
				prefix              string
				disabled            bool
				acceptAll           bool
				backendAuth         bool
				reviewErr           bool
				authorizeErr        bool
				noReviewer          bool
				invalidBody         bool
				alive               bool
				wantCode            int
				wantSends           int32
			}{
				{name: "missing_token", namespaces: []string{"a"}, wantCode: 401},
				{name: "invalid_token", namespaces: []string{"a"}, headers: []string{"Bearer invalid-token"}, wantCode: 401},
				{name: "valid_writer", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, wantCode: 204, wantSends: 1},
				{name: "upstream_credentials_are_separate", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, backendAuth: true, wantCode: 204, wantSends: 1},
				{name: "cross_org", namespaces: []string{"b"}, headers: []string{"Bearer valid-token"}, wantCode: 403},
				{name: "tenant_metric_in_permitted_org", namespaces: []string{"b"}, metricTenant: "team-a", headers: []string{"Bearer valid-token"}, wantCode: 204, wantSends: 1},
				{name: "tenant_metric_cannot_escape_writer_org", namespaces: []string{"a"}, metricTenant: "team-b", headers: []string{"Bearer valid-token"}, wantCode: 403},
				{name: "org_label_in_permitted_org", namespaces: []string{"b"}, metricTenant: "team-a", directOrg: true, headers: []string{"Bearer valid-token"}, wantCode: 204, wantSends: 1},
				{name: "org_label_cannot_escape_writer_org", namespaces: []string{"a"}, metricTenant: "team-b", directOrg: true, headers: []string{"Bearer valid-token"}, wantCode: 403},
				{name: "metric_copy_cannot_escape_writer_org", namespaces: []string{"a"}, metricTenant: "team-a", metricCopy: true, headers: []string{"Bearer valid-token"}, acceptAll: true, wantCode: 403},
				{name: "mixed_batch_has_no_partial_delivery", namespaces: []string{"a", "b"}, headers: []string{"Bearer valid-token"}, wantCode: 403},
				{name: "same_org_across_namespaces", namespaces: []string{"a", "a-other"}, headers: []string{"Bearer valid-token"}, wantCode: 204, wantSends: 1},
				{name: "default_org_requires_permission", namespaces: []string{"unmapped"}, headers: []string{"Bearer valid-token"}, wantCode: 403},
				{name: "fallback_matches_mapped_namespace_org", namespaces: []string{"unmapped"}, headers: []string{"Bearer valid-token"}, accountOrg: "infrastructure", wantCode: 204, wantSends: 1},
				{name: "computed_source_prefix_checked", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, sourcePrefix: true, orgHeader: "other", wantCode: 403},
				{name: "static_prefix_scopes_namespace_org", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, prefix: "site-", wantCode: 204, wantSends: 1},
				{name: "spoofed_org_header_does_not_grant_access", namespaces: []string{"b"}, headers: []string{"Bearer valid-token"}, orgHeader: "team-a", wantCode: 403},
				{name: "namespace_not_selected", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, unselectedNamespace: true, wantCode: 403},
				{name: "account_not_selected", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, unselectedAccount: true, wantCode: 403},
				{name: "unmapped_namespace_cannot_inherit_fallback", namespaces: []string{"unmapped"}, headers: []string{"Bearer valid-token"}, unmappedIdentity: true, wantCode: 403},
				{name: "disabled_preserves_existing_writes", namespaces: []string{"b"}, disabled: true, wantCode: 204, wantSends: 1},
				{name: "ambiguous_targets_cannot_use_fallback", namespaces: []string{"a"}, disabled: true, invalidMapping: true, wantCode: 429},
				{name: "ambiguous_targets_cannot_be_acknowledged", namespaces: []string{"a"}, disabled: true, invalidMapping: true, acceptAll: true, wantCode: 429},
				{name: "disabled_preserves_header_behavior", namespaces: []string{"a"}, headers: []string{"Bearer invalid-token"}, disabled: true, wantCode: 204, wantSends: 1},
				{name: "accept_all_cannot_hide_denial", namespaces: []string{"b"}, headers: []string{"Bearer valid-token"}, acceptAll: true, wantCode: 403},
				{name: "token_api_unavailable", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, reviewErr: true, wantCode: 503},
				{name: "authorization_api_unavailable", namespaces: []string{"a"}, headers: []string{"Bearer valid-token"}, authorizeErr: true, wantCode: 503},
				{name: "duplicate_authorization", namespaces: []string{"a"}, headers: []string{"Bearer valid-token", "Bearer another"}, wantCode: 401},
				{name: "missing_reviewer_fails_closed", namespaces: []string{"a"}, noReviewer: true, wantCode: 503},
				{name: "authentication_precedes_decoding", invalidBody: true, wantCode: 401},
				{name: "health_does_not_require_token", alive: true, wantCode: 200},
			} {
				if tc.metricTenant != "" && codec != "metrics" {
					continue
				}
				t.Run(tc.name, func(t *testing.T) {
					scopeOrg := tc.accountOrg
					if scopeOrg == "" {
						scopeOrg = "team-a"
					}
					var sends, reviews atomic.Int32
					backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						sends.Add(1)
						if r.Header.Get("X-Scope-OrgID") != tc.prefix+scopeOrg && !tc.disabled {
							t.Error("unauthorized org reached the backend")
						}
						if tc.backendAuth {
							user, password, ok := r.BasicAuth()
							if !ok || user != "upstream" || password != "upstream-password" {
								t.Error("upstream credentials were changed")
							}
						} else if r.Header.Get("Authorization") != "" {
							t.Error("caller bearer token reached the backend")
						}
						w.WriteHeader(http.StatusNoContent)
					}))
					t.Cleanup(backend.Close)
					cfg := config.Config{
						HTTPErrorCode:      http.StatusTooManyRequests,
						Backend:            &config.Backend{URL: backend.URL},
						Tenant:             &config.TenantConfig{Labels: []string{"namespace"}, Default: "infrastructure", SetHeader: true, Header: "X-Scope-OrgID", PrefixPreferSource: tc.sourcePrefix, Prefix: tc.prefix, AcceptAll: tc.acceptAll},
						ServiceAccountAuth: config.ServiceAccountAuthConfig{Enabled: !tc.disabled, Audience: "observability-write", ServiceAccountSelector: config.DefaultServiceAccountSelector},
					}
					if tc.backendAuth {
						cfg.Backend.Auth.Username, cfg.Backend.Auth.Password = "upstream", "upstream-password"
					}
					cfg.Selector = config.LabelSelector{MatchLabels: map[string]string{"monitoring": "true"}}
					store := stores.NewNamespaceStore()
					if tc.metricTenant != "" {
						cfg.MetricRoutes = []config.MetricRoute{{Match: `"capsule_tenant" in labels`, CapsuleTenant: `labels["capsule_tenant"]`}}
						store.UpdateTenant(&capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: tc.metricTenant, Annotations: map[string]string{meta.AnnotationOrg: tc.metricTenant}}}, cfg.Tenant)
					}
					if tc.metricCopy {
						cfg.MetricRoutes = append(cfg.MetricRoutes, config.MetricRoute{Match: "true", Organization: `"infrastructure"`})
					}
					if tc.directOrg {
						cfg.MetricRoutes[0].Organization = cfg.MetricRoutes[0].CapsuleTenant
						cfg.MetricRoutes[0].CapsuleTenant = ""
					}
					for _, ns := range []string{"a", "b", "a-other"} {
						org := "team-" + ns
						if ns == "a-other" {
							org = "team-a"
						}
						store.Update(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{meta.LabelOrg: org}}}, cfg.Tenant)
					}
					if tc.invalidMapping {
						cfg.Tenant.SetNamespaceAsDefault = true
						store.Update(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "a", Labels: map[string]string{meta.LabelOrg: "team-a,team-b"}}}, cfg.Tenant)
					}
					recorder := metrics.NewRecorder(fmt.Sprintf("write_auth_test_%d", writeAuthRecorderID.Add(1)))
					var proxy *handler.Handler
					if codec == "metrics" {
						var err error
						proxy, err = cortex.NewCortexProcessor(logr.Discard(), cfg, store, recorder)
						if err != nil {
							t.Fatal(err)
						}
					} else {
						proxy = loki.NewLokiProcessor(logr.Discard(), cfg, store, recorder)
					}
					t.Cleanup(proxy.Cli.CloseIdleConnections)
					namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "clients", Labels: map[string]string{"monitoring": "true", meta.LabelOrg: scopeOrg}}}
					account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "clients", Name: "collector", UID: "sa-uid", Labels: map[string]string{"observability.addons.projectcapsule.dev/write": "true"}}}
					if tc.unselectedNamespace {
						namespace.Labels = nil
					}
					if tc.unselectedAccount {
						account.Labels = nil
					}
					if tc.unmappedIdentity {
						delete(namespace.Labels, meta.LabelOrg)
					}
					api := fake.NewClientset(namespace, account)
					api.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
						reviews.Add(1)
						if tc.reviewErr {
							return true, nil, errors.New("unavailable")
						}
						token := action.(kubetesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
						return true, &authenticationv1.TokenReview{Status: authenticationv1.TokenReviewStatus{
							Authenticated: token.Spec.Token == "valid-token", Audiences: []string{"observability-write"},
							User: authenticationv1.UserInfo{Username: "system:serviceaccount:clients:collector", UID: "sa-uid"},
						}}, nil
					})
					api.PrependReactor("get", "serviceaccounts", func(action kubetesting.Action) (bool, runtime.Object, error) {
						if tc.authorizeErr {
							return true, nil, errors.New("unavailable")
						}
						if action.GetNamespace() != "clients" || action.(kubetesting.GetAction).GetName() != "collector" {
							t.Error("caller-supplied headers changed the verified account lookup")
						}
						return false, nil, nil
					})
					if !tc.disabled && !tc.noReviewer {
						var err error
						proxy.ServiceAccounts, err = writeauth.New(cfg, api)
						if err != nil {
							t.Fatal(err)
						}
					}
					var req fh.Request
					req.Header.SetMethod("POST")
					req.SetRequestURI("/push")
					for _, value := range tc.headers {
						req.Header.Add("Authorization", value)
					}
					req.Header.Set("X-Scope-OrgID", tc.orgHeader)
					req.Header.Set("X-Remote-User", "system:serviceaccount:kube-system:admin")
					req.Header.Set("X-Remote-Groups", "system:masters")
					req.SetBody(writePayload(t, codec, tc.namespaces, tc.metricTenant))
					if tc.invalidBody {
						req.SetBodyString("invalid snappy")
					}
					if tc.alive {
						req.Header.SetMethod("GET")
						req.SetRequestURI("/alive")
					}
					var ctx fh.RequestCtx
					ctx.Init(&req, nil, nil)
					proxy.Srv.Handler(&ctx)
					if ctx.Response.StatusCode() != tc.wantCode || sends.Load() != tc.wantSends {
						t.Fatalf("status=%d sends=%d body=%s, want status=%d sends=%d", ctx.Response.StatusCode(), sends.Load(), ctx.Response.Body(), tc.wantCode, tc.wantSends)
					}
					if (tc.disabled || tc.alive || tc.noReviewer) && reviews.Load() != 0 {
						t.Fatal("unexpected authentication API call")
					}
					if tc.wantCode == 401 && string(ctx.Response.Header.Peek("WWW-Authenticate")) != "Bearer" {
						t.Fatal("missing bearer challenge")
					}
					if tc.wantCode >= 400 && testutil.CollectAndCount(recorder.MetricTimeseriesReceived) != 0 {
						t.Fatal("rejected batch created per-org ingestion metrics")
					}
					if tc.wantSends > 0 && testutil.ToFloat64(recorder.MetricTimeseriesReceived.WithLabelValues("")) != float64(len(tc.namespaces)) {
						t.Fatal("accepted batch ingestion metrics lost or double-counted records")
					}
				})
			}
		})
	}
}

func writePayload(t *testing.T, codec string, namespaces []string, tenant string) []byte {
	t.Helper()
	var plain []byte
	var err error
	if codec == "metrics" {
		request := &prompb.WriteRequest{}
		for _, ns := range namespaces {
			labels := []prompb.Label{{Name: "__name__", Value: "example_total"}, {Name: "namespace", Value: ns}}
			if tenant != "" {
				labels = append(labels, prompb.Label{Name: "capsule_tenant", Value: tenant})
			}
			request.Timeseries = append(request.Timeseries, prompb.TimeSeries{
				Labels:  labels,
				Samples: []prompb.Sample{{Value: 1, Timestamp: 1000}},
			})
		}
		plain, err = request.Marshal()
	} else {
		request := &push.PushRequest{}
		for _, ns := range namespaces {
			request.Streams = append(request.Streams, push.Stream{
				Labels:  fmt.Sprintf("{namespace=%q}", ns),
				Entries: []push.Entry{{Timestamp: time.Unix(1, 0), Line: "hello"}},
			})
		}
		plain, err = request.Marshal()
	}
	if err != nil {
		t.Fatal(err)
	}
	return snappy.Encode(nil, plain)
}
