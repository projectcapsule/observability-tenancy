// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	capsulev1beta2 "github.com/projectcapsule/capsule/api/v1beta2"
	capsulerbac "github.com/projectcapsule/capsule/pkg/api/rbac"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	kyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

var _ = Describe("Grafana organization synchronization", Label("grafana-org-sync"), func() {
	It("reconciles real Grafana mappings and OAuth memberships from isolated namespace policies", func(ctx SpecContext) {
		suffix := utilrand.String(8)
		release := "org-sync-" + suffix
		namespaces := []string{release, "grafana-a-" + suffix, "grafana-b-" + suffix, "grafana-excluded-" + suffix}
		selection := "grafana-e2e"
		bindingLabel := "grafana-grant-e2e"
		tenants := []*capsulev1beta2.Tenant{}
		for _, actor := range []string{"alice", "bob"} {
			tenant := &capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "grafana-" + actor + "-" + suffix, Labels: e2eLabels("grafana-org-sync")}, Spec: capsulev1beta2.TenantSpec{Owners: capsulerbac.OwnerListSpec{{CoreOwnerSpec: capsulerbac.CoreOwnerSpec{Kind: capsulerbac.UserOwner, Name: actor}}}}}
			Expect(k8sClient.Create(ctx, tenant)).To(Succeed())
			tenants = append(tenants, tenant)
		}
		DeferCleanup(func() {
			for _, t := range tenants {
				_ = k8sClient.Delete(context.Background(), t, client.PropagationPolicy(metav1.DeletePropagationBackground))
			}
		})
		for i, name := range namespaces {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{selection: suffix}}}
			if i == 3 {
				ns.Labels[selection] = "excluded"
			}
			if i > 0 {
				owner := tenants[0]
				if i == 2 {
					owner = tenants[1]
				}
				ns.OwnerReferences = []metav1.OwnerReference{{APIVersion: capsulev1beta2.GroupVersion.String(), Kind: "Tenant", Name: owner.Name, UID: owner.UID}}
			}
			Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		}
		DeferCleanup(func() {
			for _, ns := range namespaces {
				_ = k8sClient.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, client.PropagationPolicy(metav1.DeletePropagationBackground))
			}
		})
		artifacts := os.Getenv("GRAFANA_ORG_SYNC_E2E_ARTIFACTS")
		if artifacts == "" {
			artifacts = GinkgoT().TempDir()
		}
		Expect(os.MkdirAll(artifacts, 0750)).To(Succeed())
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		issuer := "http://127.0.0.1:8085"
		jwks, _ := json.Marshal(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		token, _ := json.Marshal(map[string]any{"access_token": "fixture-token", "token_type": "Bearer", "expires_in": 3600, "id_token": readProxyToken(key, issuer, "alice", []string{"team-a"})})
		nginx := fmt.Sprintf(`events {} http { access_log off; server { listen 8085;
 location = /keys { default_type application/json; return 200 '%s'; }
 location = /token { default_type application/json; return 200 '%s'; }
 location = /userinfo { default_type application/json; return 200 '{"sub":"alice","email":"alice@example.invalid","name":"Alice","groups":["team-a"]}'; }
 location = /auth { return 200 'fixture authorization endpoint'; }
 } }`, jwks, token)
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "oidc", Namespace: release}, Data: map[string]string{"nginx.conf": nginx}})).To(Succeed())
		base := map[string]any{"enabled": true, "name": "OIDC e2e", "clientId": "read-proxy-e2e", "clientSecret": "fixture-client-secret", "authUrl": issuer + "/auth", "tokenUrl": issuer + "/token", "apiUrl": issuer + "/userinfo", "jwkSetUrl": issuer + "/keys", "validateIdToken": true, "scopes": "openid profile email", "allowSignUp": true}
		providerBytes, _ := json.Marshal(map[string]any{"settings": base})
		providerSecret := release + "-provider"
		credentialsSecret := release + "-credentials"
		Expect(k8sClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: providerSecret, Namespace: release}, Data: map[string][]byte{"provider.yaml": providerBytes}})).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: credentialsSecret, Namespace: release}, Data: map[string][]byte{"credentials.json": []byte(`{"username":"admin","password":"fixture-admin-password"}`)}})).To(Succeed())
		imageTag := os.Getenv("GRAFANA_ORG_SYNC_E2E_IMAGE_TAG")
		if imageTag == "" {
			imageTag = "e2e"
		}
		values := map[string]any{"fullnameOverride": release, "image": map[string]any{"tag": imageTag}, "grafana": map[string]any{"credentialsSecret": credentialsSecret}, "providerConfig": map[string]any{"name": providerSecret}, "watch": map[string]any{"roleBindingSelector": bindingLabel + "=" + suffix, "namespaceSelector": selection + "=" + suffix}, "sync": map[string]any{"interval": "1s", "organizationCacheTTL": "1s"}}
		valuesData, err := yaml.Marshal(values)
		Expect(err).NotTo(HaveOccurred())
		valuesFile := filepath.Join(artifacts, "values-"+suffix+".yaml")
		Expect(os.WriteFile(valuesFile, valuesData, 0600)).To(Succeed())
		chart, err := filepath.Abs("../charts/grafana-org-sync")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			for _, container := range []string{"grafana-org-sync", "grafana", "oidc"} {
				output, _ := exec.Command("kubectl", "logs", "-n", release, "deployment/"+release, "-c", container).CombinedOutput()
				_ = os.WriteFile(filepath.Join(artifacts, container+"-"+suffix+".log"), output, 0600)
			}
			_, _ = exec.Command("helm", "uninstall", release, "-n", release).CombinedOutput()
		})
		output, err := exec.CommandContext(ctx, "helm", "upgrade", "--install", release, chart, "-n", release, "-f", valuesFile).CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		rendered, err := exec.CommandContext(ctx, "helm", "template", release, chart, "-n", release, "-f", valuesFile, "--set", "deployment.enabled=true").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(rendered))
		decoder := kyaml.NewYAMLOrJSONDecoder(bytes.NewReader(rendered), 4096)
		var deployment *appsv1.Deployment
		for {
			var object json.RawMessage
			err = decoder.Decode(&object)
			if err == io.EOF {
				break
			}
			Expect(err).NotTo(HaveOccurred())
			var kind struct {
				Kind string `json:"kind"`
			}
			Expect(json.Unmarshal(object, &kind)).To(Succeed())
			if kind.Kind == "Deployment" {
				deployment = &appsv1.Deployment{}
				Expect(json.Unmarshal(object, deployment)).To(Succeed())
			}
		}
		Expect(deployment).NotTo(BeNil())
		deployment.Namespace = release
		grafanaImage := os.Getenv("GRAFANA_E2E_IMAGE")
		if grafanaImage == "" {
			grafanaImage = "grafana/grafana:13.3.0"
		}
		deployment.Spec.Template.Spec.Containers = append(deployment.Spec.Template.Spec.Containers,
			corev1.Container{Name: "grafana", Image: grafanaImage, Ports: []corev1.ContainerPort{{ContainerPort: 3000}}, Env: []corev1.EnvVar{{Name: "GF_SECURITY_ADMIN_USER", Value: "admin"}, {Name: "GF_SECURITY_ADMIN_PASSWORD", Value: "fixture-admin-password"}, {Name: "GF_USERS_ALLOW_ORG_CREATE", Value: "true"}, {Name: "GF_PATHS_DATA", Value: "/tmp/grafana"}, {Name: "GF_ANALYTICS_REPORTING_ENABLED", Value: "false"}, {Name: "GF_ANALYTICS_CHECK_FOR_UPDATES", Value: "false"}}, ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/api/health", Port: intstr.FromInt32(3000)}}}, VolumeMounts: []corev1.VolumeMount{{Name: "grafana-data", MountPath: "/tmp/grafana"}}},
			corev1.Container{Name: "oidc", Image: "nginx:1.29-alpine", VolumeMounts: []corev1.VolumeMount{{Name: "oidc", MountPath: "/etc/nginx/nginx.conf", SubPath: "nginx.conf"}}})
		deployment.Spec.Template.Spec.Volumes = append(deployment.Spec.Template.Spec.Volumes, corev1.Volume{Name: "grafana-data", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}, corev1.Volume{Name: "oidc", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "oidc"}}}})
		Expect(k8sClient.Create(ctx, deployment)).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: release, Namespace: release}, Spec: corev1.ServiceSpec{Selector: deployment.Spec.Selector.MatchLabels, Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromInt32(3000)}}}})).To(Succeed())
		By("waiting for Grafana and the colocated sidecar to become ready")
		Eventually(func() int32 {
			current := &appsv1.Deployment{}
			if k8sClient.Get(ctx, types.NamespacedName{Name: release, Namespace: release}, current) != nil {
				return 0
			}
			return current.Status.AvailableReplicas
		}, 3*time.Minute, time.Second).Should(Equal(int32(1)))
		endpoint, stop := forwardReadProxy(ctx, release, release)
		DeferCleanup(stop)
		admin := &http.Client{Timeout: 10 * time.Second}
		call := func(method, path string, body, result any) error {
			return grafanaTestAPI(ctx, admin, endpoint, method, path, body, result, true)
		}
		orgA, orgB := "Grafana A "+suffix, "Grafana B "+suffix
		createOrg := func(name string) int64 {
			var result struct {
				ID int64 `json:"orgId"`
			}
			Expect(call("POST", "/api/orgs", map[string]string{"name": name}, &result)).To(Succeed())
			Expect(result.ID).To(BeNumerically(">", 0))
			return result.ID
		}
		idA, idB := createOrg(orgA), createOrg(orgB)
		role := func(ns, name, org string, verbs ...string) *rbacv1.Role {
			return &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"observability.projectcapsule.dev"}, Resources: []string{"organizations"}, ResourceNames: []string{org}, Verbs: verbs}}}
		}
		binding := func(ns, name, group string, selected bool) *rbacv1.RoleBinding {
			value := "excluded"
			if selected {
				value = suffix
			}
			return &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{bindingLabel: value}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "oidc:" + group}}}
		}
		for _, object := range []client.Object{role(namespaces[1], "reader", orgA, "query"), role(namespaces[2], "reader", orgB, "grafana-admin"), role(namespaces[3], "reader", orgB, "grafana-admin"), binding(namespaces[1], "grant", "team-a", true), binding(namespaces[2], "grant", "team-b", true), binding(namespaces[2], "unselected-binding", "team-a", false), binding(namespaces[3], "unselected-namespace", "team-a", true)} {
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
		}
		getSettings := func() map[string]any {
			var response struct {
				Settings map[string]any `json:"settings"`
			}
			Expect(call("GET", "/api/v1/sso-settings/generic_oauth", nil, &response)).To(Succeed())
			return response.Settings
		}
		mapping := func(group string, id int64, role string) string {
			return fmt.Sprintf("group/%s/:%d:%s", group, id, role)
		}
		expectMappings := func(want ...string) {
			slices.Sort(want)
			Eventually(func() []string {
				settings := getSettings()
				values, _ := settings["orgMapping"].([]any)
				got := []string{}
				for _, v := range values {
					if x, ok := v.(string); ok {
						got = append(got, x)
					}
				}
				slices.Sort(got)
				return got
			}, 30*time.Second, 200*time.Millisecond).Should(Equal(want))
		}
		By("mapping selected namespace grants without leaking excluded or cross-tenant bindings")
		expectMappings(mapping("team-a", idA, "Viewer"), mapping("team-b", idB, "Admin"))
		login := func() []grafanaTestOrg {
			jar, _ := cookiejar.New(nil)
			browser := &http.Client{Timeout: 10 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			response, err := browser.Get(endpoint + "/login/generic_oauth")
			Expect(err).NotTo(HaveOccurred())
			response.Body.Close()
			Expect(response.StatusCode).To(Equal(302))
			authURL, err := url.Parse(response.Header.Get("Location"))
			Expect(err).NotTo(HaveOccurred())
			state := authURL.Query().Get("state")
			Expect(state).NotTo(BeEmpty())
			response, err = browser.Get(endpoint + "/login/generic_oauth?code=fixture&state=" + url.QueryEscape(state))
			Expect(err).NotTo(HaveOccurred())
			response.Body.Close()
			Expect(response.StatusCode).To(Equal(302))
			var orgs []grafanaTestOrg
			Expect(grafanaTestAPI(ctx, browser, endpoint, "GET", "/api/user/orgs", nil, &orgs, false)).To(Succeed())
			return orgs
		}
		Expect(login()).To(ConsistOf(grafanaTestOrg{ID: idA, Name: orgA, Role: "Viewer"}))
		By("applying explicit Editor verbs on a subsequent real OAuth login")
		mutateReadProxyObject(ctx, &rbacv1.Role{}, types.NamespacedName{Namespace: namespaces[1], Name: "reader"}, func(object client.Object) { object.(*rbacv1.Role).Rules[0].Verbs = []string{"query", "grafana-editor"} })
		expectMappings(mapping("team-a", idA, "Editor"), mapping("team-b", idB, "Admin"))
		Expect(login()).To(ConsistOf(grafanaTestOrg{ID: idA, Name: orgA, Role: "Editor"}))
		By("composing an explicit grant to another tenant's organization")
		Expect(k8sClient.Create(ctx, role(namespaces[2], "extra", orgB, "grafana-viewer"))).To(Succeed())
		extra := binding(namespaces[2], "extra", "team-a", true)
		extra.RoleRef.Name = "extra"
		Expect(k8sClient.Create(ctx, extra)).To(Succeed())
		expectMappings(mapping("team-a", idA, "Editor"), mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		By("expiring cached IDs after an organization is deleted and recreated under the same name")
		oldID := idA
		Expect(call("DELETE", fmt.Sprintf("/api/orgs/%d", idA), nil, nil)).To(Succeed())
		idA = createOrg(orgA)
		Expect(idA).NotTo(Equal(oldID))
		expectMappings(mapping("team-a", idA, "Editor"), mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		By("removing organization membership on the next login when a namespace is no longer selected")
		mutateReadProxyObject(ctx, &corev1.Namespace{}, types.NamespacedName{Name: namespaces[1]}, func(object client.Object) {
			labels := object.GetLabels()
			labels[selection] = "excluded"
			object.SetLabels(labels)
		})
		expectMappings(mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		Expect(login()).To(ConsistOf(grafanaTestOrg{ID: idB, Name: orgB, Role: "Viewer"}))
		By("restoring selected policy and revoking a binding after its label is removed")
		mutateReadProxyObject(ctx, &corev1.Namespace{}, types.NamespacedName{Name: namespaces[1]}, func(object client.Object) {
			labels := object.GetLabels()
			labels[selection] = suffix
			object.SetLabels(labels)
		})
		expectMappings(mapping("team-a", idA, "Editor"), mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		mutateReadProxyObject(ctx, &rbacv1.RoleBinding{}, types.NamespacedName{Namespace: namespaces[1], Name: "grant"}, func(object client.Object) {
			labels := object.GetLabels()
			delete(labels, bindingLabel)
			object.SetLabels(labels)
		})
		expectMappings(mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		By("correcting out-of-band provider configuration drift")
		drift := map[string]any{}
		for key, value := range base {
			drift[key] = value
		}
		drift["name"] = "out-of-band"
		Expect(call("PUT", "/api/v1/sso-settings/generic_oauth", map[string]any{"settings": drift}, nil)).To(Succeed())
		Eventually(func() any { return getSettings()["name"] }, 30*time.Second, 200*time.Millisecond).Should(Equal("OIDC e2e"))
		expectMappings(mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		By("reloading authoritative non-generated settings from a rotated Secret volume")
		base["name"] = "OIDC reloaded"
		updated, _ := json.Marshal(map[string]any{"settings": base})
		mutateReadProxyObject(ctx, &corev1.Secret{}, types.NamespacedName{Namespace: release, Name: providerSecret}, func(object client.Object) { object.(*corev1.Secret).Data["provider.yaml"] = updated })
		// Kubelet projects watched Secret changes on its periodic volume refresh.
		Eventually(func() any { return getSettings()["name"] }, 90*time.Second, time.Second).Should(Equal("OIDC reloaded"))
		expectMappings(mapping("team-a", idB, "Viewer"), mapping("team-b", idB, "Admin"))
		By("removing a deleted role's generated mapping")
		Expect(k8sClient.Delete(ctx, role(namespaces[2], "extra", orgB, "grafana-viewer"))).To(Succeed())
		expectMappings(mapping("team-b", idB, "Admin"))
	}, SpecTimeout(8*time.Minute))
})

type grafanaTestOrg struct {
	ID   int64  `json:"orgId"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func grafanaTestAPI(ctx context.Context, httpClient *http.Client, endpoint, method, path string, body, result any, admin bool) error {
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	r, err := http.NewRequestWithContext(ctx, method, endpoint+path, input)
	if err != nil {
		return err
	}
	if admin {
		r.SetBasicAuth("admin", "fixture-admin-password")
	}
	r.Header.Set("Content-Type", "application/json")
	response, err := httpClient.Do(r)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("%s %s returned HTTP %d", method, path, response.StatusCode)
	}
	if result != nil {
		return json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(result)
	}
	return nil
}
