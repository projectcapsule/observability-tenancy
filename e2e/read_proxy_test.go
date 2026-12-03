// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package e2e_test

import (
	"bufio"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

var _ = Describe("Read proxy", Label("read-proxy"), func() {
	It("authorizes selected grants and namespaces, isolates tenants, and revokes changed policies", func(ctx SpecContext) {
		suffix := utilrand.String(8)
		release := "read-proxy-" + suffix
		controlNamespace := release
		selectionKey := "observability-e2e"
		bindingLabel := "read-proxy-e2e"
		privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		namespaces := []string{controlNamespace, "read-a-" + suffix, "read-b-" + suffix, "read-unselected-" + suffix}
		tenants := []*capsulev1beta2.Tenant{}
		for _, actor := range []string{"alice", "bob"} {
			tenant := &capsulev1beta2.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "read-" + actor + "-" + suffix, Labels: e2eLabels("read-proxy")}, Spec: capsulev1beta2.TenantSpec{Owners: capsulerbac.OwnerListSpec{{CoreOwnerSpec: capsulerbac.CoreOwnerSpec{Kind: capsulerbac.UserOwner, Name: actor}}}}}
			Expect(k8sClient.Create(ctx, tenant)).To(Succeed())
			tenants = append(tenants, tenant)
		}
		DeferCleanup(func() {
			for _, tenant := range tenants {
				_ = k8sClient.Delete(context.Background(), tenant, client.PropagationPolicy(metav1.DeletePropagationBackground))
			}
		})
		for i, name := range namespaces {
			labels := map[string]string{selectionKey: suffix}
			if i == 3 {
				labels[selectionKey] = "excluded"
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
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
			for _, name := range namespaces {
				_ = k8sClient.Delete(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, client.PropagationPolicy(metav1.DeletePropagationBackground))
			}
		})
		artifacts := os.Getenv("READ_PROXY_E2E_ARTIFACTS")
		if artifacts == "" {
			artifacts = GinkgoT().TempDir()
		}
		Expect(os.MkdirAll(artifacts, 0750)).To(Succeed())

		By("deploying a local OIDC issuer and header-echoing upstream")
		issuer := "http://identity." + controlNamespace + ".svc:8080"
		discovery, _ := json.Marshal(map[string]any{"issuer": issuer, "jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
		jwks, _ := json.Marshal(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes())}}})
		nginx := fmt.Sprintf(`events {}
http { access_log off; server { listen 8080;
 location = /.well-known/openid-configuration { default_type application/json; return 200 '%s'; }
 location = /keys { default_type application/json; return 200 '%s'; }
 location = /public { default_type application/json; return 200 '{"tenant":"$http_x_scope_orgid","authorization":"$http_authorization"}'; }
 location = /query { default_type application/json; return 200 '{"tenant":"$http_x_scope_orgid","authorization":"$http_authorization"}'; }
} }
`, discovery, jwks)
		Expect(k8sClient.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "identity", Namespace: controlNamespace}, Data: map[string]string{"nginx.conf": nginx}})).To(Succeed())
		fixture := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "identity", Namespace: controlNamespace}, Spec: appsv1.DeploymentSpec{Replicas: ptr.To(int32(1)), Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "identity"}}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "identity"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "identity", Image: "nginx:1.29-alpine", Ports: []corev1.ContainerPort{{ContainerPort: 8080}}, VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/nginx/nginx.conf", SubPath: "nginx.conf"}}}}, Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "identity"}}}}}}}}}
		Expect(k8sClient.Create(ctx, fixture)).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "identity", Namespace: controlNamespace}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "identity"}, Ports: []corev1.ServicePort{{Port: 8080}}}})).To(Succeed())
		Eventually(func() int32 {
			current := &appsv1.Deployment{}
			if k8sClient.Get(ctx, types.NamespacedName{Namespace: controlNamespace, Name: "identity"}, current) != nil {
				return 0
			}
			return current.Status.AvailableReplicas
		}, 2*time.Minute, time.Second).Should(Equal(int32(1)))

		By("installing the changed read-proxy image through its Helm chart")
		imageTag := os.Getenv("READ_PROXY_E2E_IMAGE_TAG")
		if imageTag == "" {
			imageTag = "e2e"
		}
		values := map[string]any{"fullnameOverride": release, "image": map[string]any{"tag": imageTag, "pullPolicy": "IfNotPresent"}, "proxy": map[string]any{"upstreamURL": issuer, "roleBindingSelector": bindingLabel + "=" + suffix, "namespaceSelector": selectionKey + "=" + suffix, "allowedPaths": []string{"/query"}, "publicPaths": []string{"/public"}}, "oidc": map[string]any{"issuerURL": issuer, "audience": "read-proxy-e2e", "allowInsecureIssuer": true}}
		encoded, err := yaml.Marshal(values)
		Expect(err).NotTo(HaveOccurred())
		valuesFile := filepath.Join(artifacts, "values-"+suffix+".yaml")
		Expect(os.WriteFile(valuesFile, encoded, 0600)).To(Succeed())
		chart, err := filepath.Abs("../charts/read-proxy")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			command := exec.Command("kubectl", "logs", "-n", controlNamespace, "deployment/"+release, "--all-containers=true")
			output, _ := command.CombinedOutput()
			_ = os.WriteFile(filepath.Join(artifacts, "read-proxy-"+suffix+".log"), output, 0600)
			output, _ = exec.Command("helm", "uninstall", release, "-n", controlNamespace).CombinedOutput()
			GinkgoWriter.Write(output)
		})
		command := exec.CommandContext(ctx, "helm", "upgrade", "--install", release, chart, "--namespace", controlNamespace, "--values", valuesFile, "--wait", "--timeout", "3m")
		output, err := command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))

		endpoint, stop := forwardReadProxy(ctx, controlNamespace, release)
		DeferCleanup(stop)
		alice := readProxyToken(privateKey, issuer, "alice", []string{"team-a"})
		bob := readProxyToken(privateKey, issuer, "bob", []string{"team-b"})
		clientHTTP := &http.Client{Timeout: 5 * time.Second}
		requestPath := func(path, token, scope string) (int, string) {
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
			Expect(err).NotTo(HaveOccurred())
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			if scope != "" {
				r.Header.Set("X-Scope-OrgID", scope)
			}
			response, err := clientHTTP.Do(r)
			if err != nil {
				return 0, err.Error()
			}
			defer response.Body.Close()
			body, _ := io.ReadAll(response.Body)
			return response.StatusCode, string(body)
		}
		request := func(token, scope string) (int, string) { return requestPath("/query", token, scope) }
		By("forwarding only explicitly public endpoints without credentials or tenant scope")
		for _, headers := range []struct{ token, scope string }{{"", ""}, {"not-a-jwt", "b|forbidden"}, {alice, "a"}} {
			code, body := requestPath("/public?probe=true", headers.token, headers.scope)
			Expect(code).To(Equal(200), body)
			var result map[string]string
			Expect(json.Unmarshal([]byte(body), &result)).To(Succeed())
			Expect(result["tenant"]).To(BeEmpty())
			Expect(result["authorization"]).To(BeEmpty())
		}
		for _, denied := range []struct {
			path   string
			status int
		}{{"/query", 401}, {"/public/extra", 404}, {"/public/../query", 400}, {"/public%2f../query", 400}} {
			code, body := requestPath(denied.path, "", "")
			Expect(code).To(Equal(denied.status), body)
		}
		expectScope := func(token, scope string, status int) {
			Eventually(func() int { code, _ := request(token, scope); return code }, 30*time.Second, 100*time.Millisecond).Should(Equal(status))
			code, body := request(token, scope)
			Expect(code).To(Equal(status))
			if status == 200 {
				var result map[string]string
				Expect(json.Unmarshal([]byte(body), &result)).To(Succeed())
				parts := strings.Split(scope, "|")
				if len(parts) > 1 && parts[0] > parts[1] {
					parts[0], parts[1] = parts[1], parts[0]
				}
				Expect(result["tenant"]).To(Equal(strings.Join(parts, "|")))
				Expect(result["authorization"]).To(BeEmpty())
			}
		}
		role := func(namespace, name string, orgs ...string) *rbacv1.Role {
			return &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{"observability.projectcapsule.dev"}, Resources: []string{"organizations"}, ResourceNames: orgs, Verbs: []string{"query"}}}}
		}
		binding := func(namespace, name, group string, selected bool) *rbacv1.RoleBinding {
			value := "excluded"
			if selected {
				value = suffix
			}
			return &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: map[string]string{bindingLabel: value}}, Subjects: []rbacv1.Subject{{Kind: "Group", APIGroup: rbacv1.GroupName, Name: "oidc:" + group}}, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "reader"}}
		}
		for _, object := range []client.Object{role(namespaces[1], "reader", "a"), role(namespaces[2], "reader", "b"), role(namespaces[3], "reader", "excluded"), binding(namespaces[1], "alice", "team-a", true), binding(namespaces[2], "bob", "team-b", true), binding(namespaces[2], "unselected-binding", "team-a", false), binding(namespaces[3], "unselected-namespace", "team-a", true)} {
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
		}
		By("preserving selected scope while rejecting unauthorized and unselected grants")
		expectScope(alice, "a", 200)
		expectScope(bob, "b", 200)

		for _, check := range []struct {
			token, scope string
			status       int
		}{
			{alice, "b", 403}, {bob, "a", 403}, {alice, "a|b", 403},
			{alice, "excluded", 403}, {"", "a", 401}, {alice, "", 400},
		} {
			code, body := request(check.token, check.scope)
			Expect(code).To(Equal(check.status), body)
		}
		By("composing multiple grants without widening a single-org request")
		Expect(k8sClient.Create(ctx, binding(namespaces[2], "alice-extra", "team-a", true))).To(Succeed())
		expectScope(alice, "b|a", 200)
		expectScope(alice, "a", 200)
		By("recording a small real-cluster request workload")
		directEndpoint, stopDirect := forwardReadProxy(ctx, controlNamespace, "identity")
		for _, target := range []struct{ name, endpoint, token, scope string }{
			{"upstream", directEndpoint, "", ""}, {"authorized proxy", endpoint, alice, "a"},
		} {
			samples := make([]time.Duration, 50)
			for i := range samples {
				r, err := http.NewRequestWithContext(ctx, "GET", target.endpoint+"/query", nil)
				Expect(err).NotTo(HaveOccurred())
				if target.token != "" {
					r.Header.Set("Authorization", "Bearer "+target.token)
				}
				if target.scope != "" {
					r.Header.Set("X-Scope-OrgID", target.scope)
				}
				start := time.Now()
				response, err := clientHTTP.Do(r)
				Expect(err).NotTo(HaveOccurred())
				_, err = io.Copy(io.Discard, response.Body)
				response.Body.Close()
				Expect(err).NotTo(HaveOccurred())
				Expect(response.StatusCode).To(Equal(200))
				samples[i] = time.Since(start)
			}
			slices.Sort(samples)
			GinkgoWriter.Printf("Workload %s: n=%d p50=%s p95=%s (includes kubectl port-forward)\n", target.name, len(samples), samples[25], samples[47])
		}
		stopDirect()
		By("revoking access when a namespace stops matching and restoring it when selected")
		mutateReadProxyObject(ctx, &corev1.Namespace{}, types.NamespacedName{Name: namespaces[2]}, func(object client.Object) {
			labels := object.GetLabels()
			labels[selectionKey] = "excluded"
			object.SetLabels(labels)
		})
		expectScope(alice, "b", 403)
		expectScope(alice, "a", 200)
		mutateReadProxyObject(ctx, &corev1.Namespace{}, types.NamespacedName{Name: namespaces[2]}, func(object client.Object) {
			labels := object.GetLabels()
			labels[selectionKey] = suffix
			object.SetLabels(labels)
		})
		expectScope(alice, "b", 200)
		By("updating grants when the referenced Role changes")
		mutateReadProxyObject(ctx, &rbacv1.Role{}, types.NamespacedName{Namespace: namespaces[2], Name: "reader"}, func(object client.Object) { object.(*rbacv1.Role).Rules[0].ResourceNames = []string{"b-new"} })
		expectScope(bob, "b", 403)
		expectScope(bob, "b-new", 200)
		By("revoking a binding whose selection label is removed")
		mutateReadProxyObject(ctx, &rbacv1.RoleBinding{}, types.NamespacedName{Namespace: namespaces[2], Name: "alice-extra"}, func(object client.Object) {
			labels := object.GetLabels()
			delete(labels, bindingLabel)
			object.SetLabels(labels)
		})
		expectScope(alice, "b-new", 403)
		expectScope(bob, "b-new", 200)
		By("selecting a different namespace profile within tenant A")
		mutateReadProxyObject(ctx, &corev1.Namespace{}, types.NamespacedName{Name: namespaces[3]}, func(object client.Object) {
			labels := object.GetLabels()
			labels[selectionKey] = suffix
			object.SetLabels(labels)
		})
		expectScope(alice, "excluded", 200)
		Expect(k8sClient.Delete(ctx, binding(namespaces[3], "unselected-namespace", "team-a", true))).To(Succeed())
		expectScope(alice, "excluded", 403)
		By("tracking ClusterRole references and their deletion")
		clusterRole := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: release + "-grant"}, Rules: role("", "", "cluster").Rules}
		Expect(k8sClient.Create(ctx, clusterRole)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(context.Background(), clusterRole) })
		Expect(k8sClient.Delete(ctx, binding(namespaces[1], "alice", "team-a", true))).To(Succeed())
		expectScope(alice, "a", 403)
		clusterBinding := binding(namespaces[1], "cluster", "team-a", true)
		clusterBinding.RoleRef.Kind = "ClusterRole"
		clusterBinding.RoleRef.Name = clusterRole.Name
		Expect(k8sClient.Create(ctx, clusterBinding)).To(Succeed())
		expectScope(alice, "cluster", 200)
		Expect(k8sClient.Delete(ctx, clusterRole)).To(Succeed())
		expectScope(alice, "cluster", 403)

		By("restricting watches and grants to one fixed namespace in addition to labels")
		Expect(k8sClient.Create(ctx, binding(namespaces[1], "alice-restored", "team-a", true))).To(Succeed())
		command = exec.CommandContext(ctx, "helm", "upgrade", release, chart, "--namespace", controlNamespace, "--values", valuesFile, "--set", "proxy.watchNamespace="+namespaces[1], "--wait", "--timeout", "3m")
		output, err = command.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		stop()
		endpoint, stop = forwardReadProxy(ctx, controlNamespace, release)
		DeferCleanup(stop)
		expectScope(alice, "a", 200)
		code, body := request(bob, "b-new")
		Expect(code).To(Equal(403), body)
	}, SpecTimeout(8*time.Minute))
})

func mutateReadProxyObject(ctx context.Context, object client.Object, key types.NamespacedName, mutate func(client.Object)) {
	Eventually(func() error {
		if err := k8sClient.Get(ctx, key, object); err != nil {
			return err
		}
		mutate(object)
		return k8sClient.Update(ctx, object)
	}, 30*time.Second, 100*time.Millisecond).Should(Succeed())
}

func readProxyToken(key *rsa.PrivateKey, issuer, subject string, groups []string) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "test"})
	claims, _ := json.Marshal(map[string]any{"iss": issuer, "aud": "read-proxy-e2e", "sub": subject, "groups": groups, "exp": time.Now().Add(time.Hour).Unix()})
	payload := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(payload))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	Expect(err).NotTo(HaveOccurred())
	return payload + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func forwardReadProxy(ctx context.Context, namespace, release string) (string, func()) {
	command := exec.CommandContext(ctx, "kubectl", "port-forward", "-n", namespace, "service/"+release, "0:8080", "--address=127.0.0.1")
	stdout, err := command.StdoutPipe()
	Expect(err).NotTo(HaveOccurred())
	command.Stderr = GinkgoWriter
	Expect(command.Start()).To(Succeed())
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		pattern := regexp.MustCompile(`127\.0\.0\.1:([0-9]+)`)
		sent := false
		for scanner.Scan() {
			match := pattern.FindStringSubmatch(scanner.Text())
			if len(match) > 1 && !sent {
				ready <- "http://127.0.0.1:" + match[1]
				sent = true
			}
		}
		if !sent {
			ready <- ""
		}
	}()
	select {
	case address := <-ready:
		Expect(address).NotTo(BeEmpty())
		return address, func() { _ = command.Process.Kill(); _ = command.Wait() }
	case <-ctx.Done():
		_ = command.Process.Kill()
		_ = command.Wait()
		Fail("port-forward did not start")
		return "", func() {}
	}
}
