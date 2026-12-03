// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package meta

const (
	MetadataPrefix = "observability.addons.projectcapsule.dev/"

	// OrgKey intentionally retains the original annotation key for compatibility.
	OrgKey        = "observe.addons.projectcapsule.dev/org"
	AnnotationOrg = OrgKey
	LabelOrg      = OrgKey // Single-org discovery and compatibility fallback.

	LabelEnabled   = MetadataPrefix + "enabled"
	LabelWrite     = MetadataPrefix + "write"
	LabelAccess    = MetadataPrefix + "access"
	LabelRuleScope = MetadataPrefix + "rule-scope"

	// AnnotationLabelName prefixes annotations that enrich namespace traffic.
	AnnotationLabelName = MetadataPrefix + "label-"

	legacyAnnotationLabelName = "label.observe.addons.projectcapsule.dev/"
)
