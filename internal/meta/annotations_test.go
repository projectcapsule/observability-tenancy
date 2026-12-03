// Copyright 2024 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package meta

import (
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestOrganizationNameReadsOneCanonicalLabel(t *testing.T) {
	for _, value := range []string{"team-a", "Team_A.prod", strings.Repeat("a", 63)} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "apps", Labels: map[string]string{LabelOrg: value}}}
		if org, err := OrganizationName(ns); err != nil || org != value {
			t.Fatalf("org=%q err=%v", org, err)
		}
	}
	if org, err := OrganizationName(&corev1.Namespace{}); err != nil || org != "" {
		t.Fatalf("missing label: %q %v", org, err)
	}
}

func TestOrganizationLabelRejectsInvalidAndMultipleIDs(t *testing.T) {
	for _, value := range []string{"", " ", " team-a ", "team-a,team-b", "team-a|team-b", "*", ".", "..", "a/b", "a\\b", "a:b", "a b", "a\nb", "tëam", strings.Repeat("a", 64)} {
		t.Run(value, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "apps", Labels: map[string]string{LabelOrg: value}}}
			if org, err := OrganizationName(ns); err == nil || org != "" {
				t.Fatalf("invalid org accepted: %q %v", org, err)
			}
		})
	}
}

func TestOriginalOrgAnnotationRemainsCompatible(t *testing.T) {
	for _, value := range []string{"team-a", " team-a ", strings.Repeat("a", 150)} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{LabelOrg: value}}}
		if org, err := OrganizationName(ns); err != nil || org != strings.TrimSpace(value) {
			t.Fatalf("legacy annotation rejected: %q %v", org, err)
		}
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{LabelOrg: "team-a"}, Annotations: map[string]string{LabelOrg: " team-a "}}}
	if org, err := OrganizationName(ns); err != nil || org != "team-a" {
		t.Fatalf("matching metadata rejected: %q %v", org, err)
	}
	for _, value := range []string{"team-b", "", "team-a,team-b", "*", "a|b"} {
		ns.Annotations[LabelOrg] = value
		if org, err := OrganizationName(ns); err == nil || org != "" {
			t.Fatalf("conflicting or invalid metadata accepted: %q %v", org, err)
		}
	}
}

func TestPrototypeOrgKeysCannotSelectOrSilentlyBroadenAnOrg(t *testing.T) {
	for _, key := range []string{"observability.addons.projectcapsule.dev/org", "observability.addons.projectcapsule.dev/target-orgs"} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{key: "other"}}}
		if org, err := OrganizationName(ns); err == nil || org != "" {
			t.Fatalf("unsupported annotation accepted: %q %v", org, err)
		}
		ns.Annotations = nil
		ns.Labels = map[string]string{key: "other"}
		if org, err := OrganizationName(ns); err == nil || org != "" {
			t.Fatalf("unsupported label accepted: %q %v", org, err)
		}
		ns.Labels[LabelOrg] = "team-a"
		if org, err := OrganizationName(ns); err != nil || org != "team-a" {
			t.Fatalf("canonical label overridden: %q %v", org, err)
		}
	}
}

func TestAdditionalAnnotationPrefixCompatibilityAndPrecedence(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
		"label.observe.addons.projectcapsule.dev/env":  "old",
		"label.observe.addons.projectcapsule.dev/team": "platform",
		AnnotationLabelName + "env":                    "new",
		AnnotationLabelName + "":                       "ignored",
		AnnotationLabelName + "bad-name":               "ignored",
	}}}
	labels := GetAdditionalAnnotations(ns)
	if len(labels) != 2 || labels["env"] != "new" || labels["team"] != "platform" {
		t.Fatalf("annotation precedence: %v", labels)
	}
}

func TestGetAdditionalLabels(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{
				"observability.addons.projectcapsule.dev/label-env":  "prod",
				"observability.addons.projectcapsule.dev/label-team": "platform",
				"some.other/label": "value",
				"observability.addons.projectcapsule.dev/label-": "ignored", // edge case
			},
		},
	}

	got := GetAdditionalAnnotations(ns)
	want := map[string]string{
		"env":  "prod",
		"team": "platform",
	}

	if len(got) != len(want) {
		t.Fatalf("GetAdditionalLabels() = %v, want %v", got, want)
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("GetAdditionalLabels()[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestGetAdditionalLabels_Empty(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Labels: map[string]string{
				"some-label": "some-value",
			},
		},
	}

	got := GetAdditionalAnnotations(ns)
	if len(got) != 0 {
		t.Errorf("GetAdditionalLabels() = %v, want empty map", got)
	}
}

func TestRulerOrganizationTargetsRetainMultipleDestinations(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{AnnotationOrg: " team-b,team-a,team-a "}}}
	targets, err := OrganizationTargets(ns)
	if err != nil || !reflect.DeepEqual(targets, []string{"team-a", "team-b"}) {
		t.Fatalf("multi-org routing: %v %v", targets, err)
	}
	ns.Labels = map[string]string{LabelOrg: "team-a"}
	if org, err := OrganizationName(ns); err == nil || org != "" {
		t.Fatalf("multi-org ingestion fell back to the label: %q %v", org, err)
	}
	targets, err = OrganizationTargets(ns)
	if err != nil || len(targets) != 2 {
		t.Fatalf("ruler lost annotation targets: %v %v", targets, err)
	}
}
