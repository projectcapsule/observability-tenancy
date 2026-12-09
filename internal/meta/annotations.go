// Copyright 2024 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package meta

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

var validLabelName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// OrganizationTargets reads canonical org annotations, including comma-separated
// rule destinations. The same-key label is a single-org compatibility fallback.
func OrganizationTargets(object metav1.Object) ([]string, error) {
	if raw, present := object.GetAnnotations()[AnnotationOrg]; present {
		selected := map[string]bool{}

		for value := range strings.SplitSeq(raw, ",") {
			org := strings.TrimSpace(value)
			if !ValidOrganizationID(org) {
				return nil, fmt.Errorf("%s: annotation %s must contain explicit organization IDs", object.GetName(), AnnotationOrg)
			}

			selected[org] = true
		}

		orgs := make([]string, 0, len(selected))
		for org := range selected {
			orgs = append(orgs, org)
		}

		sort.Strings(orgs)

		return orgs, nil
	}

	if org, present := object.GetLabels()[LabelOrg]; present {
		if !ValidOrganizationLabel(org) {
			return nil, fmt.Errorf("%s: label %s must contain one nonempty Kubernetes label value", object.GetName(), LabelOrg)
		}

		return []string{org}, nil
	}

	for _, key := range []string{"observability.addons.projectcapsule.dev/org", "observability.addons.projectcapsule.dev/target-orgs"} {
		_, annotation := object.GetAnnotations()[key]

		_, label := object.GetLabels()[key]
		if annotation || label {
			return nil, fmt.Errorf("%s: set annotation %s; unsupported org metadata cannot select a destination", object.GetName(), AnnotationOrg)
		}
	}

	return nil, nil
}

// OrganizationName resolves the one permitted ingestion destination. Multiple
// annotation targets never fall back to a label, default org or namespace name.
func OrganizationName(object metav1.Object) (string, error) {
	orgs, err := OrganizationTargets(object)
	if err != nil {
		return "", err
	}

	if len(orgs) == 0 {
		return "", nil
	}

	if len(orgs) != 1 {
		return "", fmt.Errorf("%s: ingestion requires exactly one organization in %s", object.GetName(), AnnotationOrg)
	}

	if label, present := object.GetLabels()[LabelOrg]; present && label != orgs[0] {
		return "", fmt.Errorf("%s: label and annotation %s disagree", object.GetName(), AnnotationOrg)
	}

	return orgs[0], nil
}

// ValidOrganizationLabel additionally enforces Kubernetes' 63-character value syntax.
func ValidOrganizationLabel(org string) bool {
	return ValidOrganizationID(org) && len(validation.IsValidLabelValue(org)) == 0
}

// ValidOrganizationID rejects ambiguous or federated backend tenant IDs.
func ValidOrganizationID(org string) bool {
	if org == "" || org == "." || org == ".." || len(org) > 150 || strings.ContainsAny(org, "*|,:/\\") {
		return false
	}

	for _, character := range org {
		if character < 33 || character > 126 {
			return false
		}
	}

	return true
}

// GetAdditionalAnnotations extracts additional labels from namespace annotations.
func GetAdditionalAnnotations(namespace *corev1.Namespace) map[string]string {
	result := make(map[string]string)

	// Apply the canonical prefix last for deterministic precedence during migration.
	for _, prefix := range []string{legacyAnnotationLabelName, AnnotationLabelName} {
		for label, value := range namespace.GetAnnotations() {
			if !strings.HasPrefix(label, prefix) {
				continue
			}

			// Strip the prefix
			stripped := strings.TrimPrefix(label, prefix)
			if stripped == "" || !validLabelName.MatchString(stripped) {
				continue
			}

			result[stripped] = value
		}
	}

	return result
}
