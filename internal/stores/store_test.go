package stores_test

import (
	"sync"
	"testing"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
	"github.com/peak-scale/observability-tenancy/internal/stores"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	. "github.com/onsi/gomega"
)

func TestNamespaceStoreConcurrentUpdatesAndDeletes(t *testing.T) {
	store := stores.NewNamespaceStore()
	cfg := &config.TenantConfig{SetNamespaceAsDefault: true}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant"}}
	store.Update(ns, cfg)
	original := store.GetOrg(ns.Name)
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				store.Update(ns, cfg)
				if mapping := store.GetOrg(ns.Name); mapping != nil && mapping.Organisation != "tenant" {
					t.Error("invalid mapping")
				}
				store.Delete(ns)
			}
		}()
	}
	wg.Wait()
	if original.Organisation != "tenant" {
		t.Fatal("published mapping was mutated")
	}
	store.Update(ns, cfg)
	store.Update(ns, nil)
	if store.GetOrg(ns.Name) != nil {
		t.Fatal("removing tenant association retained a stale mapping")
	}
}

func TestInvalidNamespaceTargetsCannotUseFallbackOrStaleMapping(t *testing.T) {
	store := stores.NewNamespaceStore()
	cfg := &config.TenantConfig{Default: "infrastructure", SetNamespaceAsDefault: true}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "apps", Labels: map[string]string{meta.LabelOrg: "team-a"}}}
	store.Update(ns, cfg)
	for _, target := range []string{"team-a,team-b", "", "team-a|team-b"} {
		ns.Labels[meta.LabelOrg] = target
		store.Update(ns, cfg)
		mapping := store.GetOrg(ns.Name)
		if mapping == nil || mapping.Organisation != "" || mapping.Error == nil {
			t.Fatalf("invalid targets retained an org or enabled fallback: %+v", mapping)
		}
	}
	ns.Labels[meta.LabelOrg] = "team-b"
	store.Update(ns, cfg)
	if mapping := store.GetOrg(ns.Name); mapping == nil || mapping.Organisation != "team-b" || mapping.Error != nil {
		t.Fatalf("corrected targets did not recover: %+v", mapping)
	}
}

// TestTenantStore_Basic verifies that updating, retrieving, and deleting tenants works as expected.
func TestTenantStore_Basic(t *testing.T) {
	RegisterTestingT(t)

	store := stores.NewNamespaceStore()

	ns1 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tenant-1",
			Annotations: map[string]string{
				meta.AnnotationLabelName + "test": "value-2",
			},
		},
	}

	ns2 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tenant-2",
			Annotations: map[string]string{

				meta.AnnotationLabelName + "test": "value-1",
				meta.AnnotationLabelName + "org":  "org-1",
			}, Labels: map[string]string{meta.LabelOrg: "tenant-1"},
		},
	}

	// Update the store with tenant1 for ns1 and ns2.
	store.Update(ns1, nil)
	store.Update(ns2, nil)
	Expect(store.GetOrg(ns1.Name)).To(BeNil())
	Expect(store.GetOrg(ns2.Name)).To(Equal(&stores.NamespaceMapping{
		Organisation: "tenant-1",
		Labels: map[string]string{
			"test": "value-1",
			"org":  "org-1",
		},
	}))

	// Delete tenant; ns2 and ns3 should be removed.
	store.Delete(ns2)
	Expect(store.GetOrg(ns2.Name)).To(BeNil())
}

func TestTenantStore_Config(t *testing.T) {
	RegisterTestingT(t)

	store := stores.NewNamespaceStore()

	ns1 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tenant-1",
			Annotations: map[string]string{
				meta.AnnotationLabelName + "test": "value-1",
				meta.AnnotationLabelName + "org":  "org-1",
			},
		},
	}

	ns2 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tenant-2",
			Annotations: map[string]string{
				meta.AnnotationLabelName + "test": "value-2",
				meta.AnnotationLabelName + "org":  "org-2",
			},
		},
	}

	ns3 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tenant-3",
		},
	}

	cfg := &config.TenantConfig{
		Default:               "infra",
		SetNamespaceAsDefault: true,
	}

	// Update the store with tenant1 for ns1 and ns2.
	store.Update(ns1, cfg)
	store.Update(ns2, cfg)
	store.Update(ns3, cfg)
	Expect(store.GetOrg(ns1.Name)).To(Equal(&stores.NamespaceMapping{
		Organisation: ns1.Name,
		Labels: map[string]string{
			"test": "value-1",
			"org":  "org-1",
		},
	}))
	Expect(store.GetOrg(ns2.Name)).To(Equal(&stores.NamespaceMapping{
		Organisation: ns2.Name,
		Labels: map[string]string{
			"test": "value-2",
			"org":  "org-2",
		},
	}))
	Expect(store.GetOrg(ns3.Name)).To(Equal(&stores.NamespaceMapping{
		Organisation: ns3.Name,
		Labels:       map[string]string{},
	}))

}
