package writeauth_test

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/peak-scale/observability-tenancy/internal/otlpproxy"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/writeauth"
)

// This opt-in test never falls back to a user's default or production kubeconfig.
func TestKubernetesServiceAccountAuthenticationAndNamespaceScope(t *testing.T) {
	path := os.Getenv("WRITE_PROXY_AUTH_TEST_KUBECONFIG")
	if path == "" {
		t.Skip("set WRITE_PROXY_AUTH_TEST_KUBECONFIG for an isolated observability-write-auth Kind cluster")
	}
	raw, err := clientcmd.LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw.CurrentContext, "kind-observability-write-auth-") {
		t.Fatal("integration test requires its own observability-write-auth Kind cluster")
	}
	kubeConfig, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(kubeConfig.Host, "https://127.0.0.1:") {
		t.Fatal("integration test requires a local loopback API")
	}
	api, err := kubernetes.NewForConfig(kubeConfig)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	policyNS, err := api.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "write-auth-policy-", Labels: map[string]string{meta.LabelOrg: "platform"}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	clientNS, err := api.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "write-auth-client-", Labels: map[string]string{"monitoring": "true", meta.LabelOrg: "team-a"}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = api.RbacV1().ClusterRoleBindings().Delete(cleanup, policyNS.Name+"-reviewer", metav1.DeleteOptions{})
		_ = api.RbacV1().ClusterRoles().Delete(cleanup, policyNS.Name+"-reviewer", metav1.DeleteOptions{})
		_ = api.CoreV1().Namespaces().Delete(cleanup, policyNS.Name, metav1.DeleteOptions{})
		_ = api.CoreV1().Namespaces().Delete(cleanup, clientNS.Name, metav1.DeleteOptions{})
	})
	for _, item := range []struct{ namespace, name string }{{policyNS.Name, "proxy"}, {policyNS.Name, "outside-writer"}, {clientNS.Name, "tenant-user"}} {
		if _, err := api.CoreV1().ServiceAccounts(item.namespace).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: item.name, Labels: map[string]string{"observability.addons.projectcapsule.dev/write": "true"}}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := api.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: policyNS.Name + "-reviewer"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"authentication.k8s.io"}, Resources: []string{"tokenreviews"}, Verbs: []string{"create"}},
		{APIGroups: []string{""}, Resources: []string{"namespaces", "serviceaccounts"}, Verbs: []string{"get"}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: policyNS.Name + "-reviewer"}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: policyNS.Name, Name: "proxy"}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: policyNS.Name + "-reviewer"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// The tenant user has normal ServiceAccount management rights in its own
	// namespace. There are no organization resources or org write RoleBindings.
	if _, err := api.RbacV1().Roles(clientNS.Name).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "account-owner"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"create", "get", "update"}},
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts/token"}, Verbs: []string{"create"}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.RbacV1().RoleBindings(clientNS.Name).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "account-owner"}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: clientNS.Name, Name: "tenant-user"}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "account-owner"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	token := func(client kubernetes.Interface, namespace, account string, audiences []string) string {
		t.Helper()
		expiration := int64(600)
		result, err := client.CoreV1().ServiceAccounts(namespace).CreateToken(ctx, account, &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{Audiences: audiences, ExpirationSeconds: &expiration}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return result.Status.Token
	}
	clientFor := func(bearer string) kubernetes.Interface {
		t.Helper()
		c := rest.AnonymousClientConfig(kubeConfig)
		c.BearerToken = bearer
		c.QPS, c.Burst = 20, 40
		client, err := kubernetes.NewForConfig(c)
		if err != nil {
			t.Fatal(err)
		}
		return client
	}
	tenantAPI := clientFor(token(api, clientNS.Name, "tenant-user", nil))
	reviewerAPI := clientFor(token(api, policyNS.Name, "proxy", nil))
	cfg := config.Config{Selector: config.LabelSelector{MatchLabels: map[string]string{"monitoring": "true"}}, Tenant: &config.TenantConfig{SetHeader: true, Header: "X-Scope-OrgID", Default: "infrastructure"}, ServiceAccountAuth: config.ServiceAccountAuthConfig{Enabled: true, Audience: "observability-write", ServiceAccountSelector: config.DefaultServiceAccountSelector}}
	auth, err := writeauth.New(cfg, reviewerAPI)
	if err != nil {
		t.Fatal(err)
	}
	var writer *corev1.ServiceAccount
	eventually(t, ctx, func() bool {
		var err error
		writer, err = tenantAPI.CoreV1().ServiceAccounts(clientNS.Name).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "self-service-writer", Labels: map[string]string{"observability.addons.projectcapsule.dev/write": "true", meta.LabelOrg: "team-b"}}}, metav1.CreateOptions{})
		return err == nil
	})
	if _, err := tenantAPI.CoreV1().ServiceAccounts(policyNS.Name).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "not-my-namespace"}}, metav1.CreateOptions{}); !apierrors.IsForbidden(err) {
		t.Fatal("tenant user could create an account outside its own namespace")
	}
	writerToken := token(tenantAPI, clientNS.Name, writer.Name, []string{"observability-write"})
	var identity authenticationv1.UserInfo
	eventually(t, ctx, func() bool {
		var err error
		identity, err = auth.Authenticate(ctx, []string{"Bearer " + writerToken})
		return err == nil && auth.Authorize(ctx, identity, []string{"team-a"}) == nil
	})
	t.Log("tenant user created a labelled ServiceAccount and token; its namespace org was inherited without org RoleBindings")
	otlpStatus := realOTLPRequest(t, reviewerAPI)
	if status := otlpStatus(writerToken); status != http.StatusOK {
		t.Fatalf("real TokenReview OTLP request: %d", status)
	}
	if status := otlpStatus(token(tenantAPI, clientNS.Name, writer.Name, []string{"wrong-audience"})); status != http.StatusUnauthorized {
		t.Fatalf("wrong-audience OTLP request: %d", status)
	}
	clientNS, err = api.CoreV1().Namespaces().Get(ctx, clientNS.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	clientNS.Annotations = map[string]string{meta.LabelOrg: "team-a"}
	delete(clientNS.Labels, meta.LabelOrg)
	if clientNS, err = api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if status := otlpStatus(writerToken); status != http.StatusOK {
		t.Fatalf("original annotation-only OTLP mapping: %d", status)
	}
	clientNS.Labels[meta.LabelOrg] = "team-b"
	if clientNS, err = api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if status := otlpStatus(writerToken); status != http.StatusForbidden {
		t.Fatalf("conflicting label and annotation: %d", status)
	}
	clientNS.Labels[meta.LabelOrg] = "team-a"
	if clientNS, err = api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Log("original annotation-only org mapping works; conflicting label/annotation mapping is rejected")
	clientNS.Annotations[meta.AnnotationOrg] = "team-a,team-b"
	if clientNS, err = api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if status := otlpStatus(writerToken); status != http.StatusForbidden {
		t.Fatalf("multi-org annotation used a single-org fallback label: %d", status)
	}
	clientNS.Annotations[meta.AnnotationOrg] = "team-a"
	if clientNS, err = api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Log("Kubernetes accepts multi-org annotations; ingestion rejects them without label fallback")

	for _, orgs := range [][]string{{"team-b"}, {"team-a", "team-b"}} {
		if err := auth.Authorize(ctx, identity, orgs); !errors.Is(err, writeauth.ErrForbidden) {
			t.Fatalf("cross-org authorization error=%v", err)
		}
	}
	outside, err := auth.Authenticate(ctx, []string{"Bearer " + token(api, policyNS.Name, "outside-writer", []string{"observability-write"})})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Authorize(ctx, outside, []string{"platform"}); !errors.Is(err, writeauth.ErrForbidden) {
		t.Fatalf("unselected namespace error=%v", err)
	}
	for _, bad := range []string{token(tenantAPI, clientNS.Name, writer.Name, []string{"different-audience"}), writerToken + "tampered"} {
		if _, err := auth.Authenticate(ctx, []string{"Bearer " + bad}); !errors.Is(err, writeauth.ErrUnauthenticated) {
			t.Fatalf("invalid token error=%v", err)
		}
	}
	writer.Labels = nil
	if _, err := tenantAPI.CoreV1().ServiceAccounts(clientNS.Name).Update(ctx, writer, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, func() bool {
		return errors.Is(auth.Authorize(ctx, identity, []string{"team-a"}), writeauth.ErrForbidden)
	})
	t.Log("removing the ServiceAccount label revoked access")
	if status := otlpStatus(writerToken); status != http.StatusForbidden {
		t.Fatalf("OTLP account opt-out: %d", status)
	}
	writer, err = tenantAPI.CoreV1().ServiceAccounts(clientNS.Name).Get(ctx, writer.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writer.Labels = map[string]string{"observability.addons.projectcapsule.dev/write": "true"}
	if _, err := tenantAPI.CoreV1().ServiceAccounts(clientNS.Name).Update(ctx, writer, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	clientNS, err = api.CoreV1().Namespaces().Get(ctx, clientNS.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	clientNS.Labels = nil
	if _, err := api.CoreV1().Namespaces().Update(ctx, clientNS, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, func() bool {
		return errors.Is(auth.Authorize(ctx, identity, []string{"team-a"}), writeauth.ErrForbidden)
	})
	t.Log("removing the namespace label revoked access")
	if status := otlpStatus(writerToken); status != http.StatusForbidden {
		t.Fatalf("OTLP namespace opt-out: %d", status)
	}
	if err := api.CoreV1().ServiceAccounts(clientNS.Name).Delete(ctx, writer.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, func() bool {
		_, err := auth.Authenticate(ctx, []string{"Bearer " + writerToken})
		return errors.Is(err, writeauth.ErrUnauthenticated)
	})
	t.Log("deleting the ServiceAccount revoked its token")
	if status := otlpStatus(writerToken); status != http.StatusUnauthorized {
		t.Fatalf("OTLP deleted account: %d", status)
	}
}

func eventually(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("Kubernetes did not observe the expected state")
		case <-ctx.Done():
			t.Fatal("Kubernetes integration test context expired")
		}
	}
}

func realOTLPRequest(t *testing.T, api kubernetes.Interface) func(string) int {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Scope-OrgID") != "team-a" || r.Header.Get("Authorization") != "" {
			t.Error("real authenticated org was not enforced")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(backend.Close)
	var c otlpproxy.Config
	c.RegisterFlags(flag.NewFlagSet("integration", flag.ContinueOnError))
	c.Traces.HTTP = backend.URL
	c.NamespaceSelector = "monitoring=true"
	resolver, err := writeauth.NewForSelectors(c.ServiceAccountAuth(), c.NamespaceSelector, api)
	if err != nil {
		t.Fatal(err)
	}
	h, err := otlpproxy.NewHandler(c, resolver, logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.CloseIdleConnections)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return func(token string) int {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/traces", strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-Scope-OrgID", "team-b")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, response.Body)
		return response.StatusCode
	}
}
