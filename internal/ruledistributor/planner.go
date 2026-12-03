// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/peak-scale/observability-tenancy/internal/meta"
)

// Plan contains only namespaces owned by this distributor. User-created rule
// namespaces and namespaces belonging to other synchronizers are excluded.
type Plan map[string]map[string][]json.RawMessage

func ValidTenant(tenant string) bool {
	return meta.ValidOrganizationID(tenant)
}

// ManagedNamespace uses the PrometheusRule object name as a flat Mimir namespace.
// Build rejects same-named sources targeting the same org instead of renaming
// them or silently replacing one source with another.
func ManagedNamespace(name string) string {
	return name
}

func isSourceNamespace(namespace string) bool {
	if len(validation.IsDNS1123Subdomain(namespace)) == 0 {
		return true
	}
	// Keep previous namespace/name destinations for ownership-aware migration.
	ns, name, found := strings.Cut(namespace, "/")

	return found && len(validation.IsDNS1123Label(ns)) == 0 && len(validation.IsDNS1123Subdomain(name)) == 0
}

func isLegacyNamespace(namespace string) bool {
	return len(namespace) <= 150 && !strings.ContainsAny(namespace, "/\\%") && (strings.HasPrefix(namespace, "git-workload-") || strings.HasPrefix(namespace, "git-shared-"))
}

// IsManagedNamespace validates a destination. Readable names alone do not prove
// ownership: reconciliation also verifies each group's controller-set labels.
func IsManagedNamespace(namespace string) bool {
	return isSourceNamespace(namespace) || isLegacyNamespace(namespace)
}

// Build takes the same two shared caches regardless of org count.
// The namespace selector filters sources, not the registry of destination orgs.
//
//nolint:cyclop,gocognit,gocyclo // Routing precedence and per-org validation stay together to prevent cross-org fallthrough.
func Build(namespaces, rules []*unstructured.Unstructured, policy RoutingPolicy) (Plan, map[string]error) {
	defaults := map[string][]string{}
	selectedNamespaces := map[string]bool{}

	var namespaceErrors []error

	plan := Plan{}
	sources := map[string]map[string]string{}
	invalid := map[string]error{}

	for org := range policy.standaloneOrgs {
		plan[org] = map[string][]json.RawMessage{}
	}

	for _, ns := range namespaces {
		selectedNamespaces[ns.GetName()] = policy.namespaceSelector == nil || policy.namespaceSelector.Matches(labels.Set(ns.GetLabels()))

		targets, err := meta.OrganizationTargets(ns)
		if err != nil {
			namespaceErrors = append(namespaceErrors, err)

			continue
		}

		defaults[ns.GetName()] = targets
		for _, org := range targets {
			if plan[org] == nil {
				plan[org] = map[string][]json.RawMessage{}
			}
		}
	}

	if len(namespaceErrors) != 0 {
		for org := range plan {
			invalid[org] = namespaceErrors[0]
		}
	}

	sort.Slice(rules, func(i, j int) bool {
		return rules[i].GetNamespace()+"/"+rules[i].GetName() < rules[j].GetNamespace()+"/"+rules[j].GetName()
	})

	for _, resource := range rules {
		if !selectedNamespaces[resource.GetNamespace()] {
			continue
		}

		scope := resource.GetLabels()[ScopeLabel]
		if scope == "disabled" {
			continue
		}

		targets, orgError := meta.OrganizationTargets(resource)

		var destinations []string

		kind := scopeWorkload

		var routingError error

		switch {
		case orgError != nil:
			routingError = orgError
		case len(targets) != 0 || scope == scopeTargeted:
			destinations, routingError = targetOrganizations(targets, plan)

			kind = scopeTargeted
			if scope != scopeTargeted && slices.Equal(destinations, defaults[resource.GetNamespace()]) {
				kind = scopeWorkload
			}
		case scope == scopeShared:
			kind = scopeShared

			for org := range plan {
				destinations = append(destinations, org)
			}
		case scope == "" || scope == scopeWorkload:
			destinations = defaults[resource.GetNamespace()]
		default:
			routingError = fmt.Errorf("unknown rule scope %q", scope)
		}

		if routingError != nil {
			// Recipient changes cannot be inferred from malformed metadata.
			// Retain last-applied configuration until the input is corrected.
			for org := range plan {
				invalid[org] = fmt.Errorf("invalid routing in %s/%s: %w", resource.GetNamespace(), resource.GetName(), routingError)
			}

			continue
		}

		if len(destinations) == 0 {
			continue
		}

		for _, tenant := range destinations {
			destination := ManagedNamespace(resource.GetName())
			source := resource.GetNamespace() + "/" + resource.GetName()

			if sources[tenant] == nil {
				sources[tenant] = map[string]string{}
			}

			if previous, exists := sources[tenant][destination]; exists && previous != source {
				invalid[tenant] = fmt.Errorf("PrometheusRule name %q collides in org %q: %s and %s; use distinct object names", destination, tenant, previous, source)

				continue
			}

			sources[tenant][destination] = source

			groups, found, err := unstructured.NestedSlice(resource.Object, "spec", "groups")
			if err != nil || !found {
				invalid[tenant] = fmt.Errorf("invalid groups in %s/%s", resource.GetNamespace(), resource.GetName())

				continue
			}

			output, err := renderGroups(groups, tenant, kind)
			if err != nil {
				invalid[tenant] = fmt.Errorf("invalid groups in %s/%s: %w", resource.GetNamespace(), resource.GetName(), err)

				continue
			}

			plan[tenant][destination] = output
		}
	}

	return plan, invalid
}

func renderGroups(groups []any, tenant, kind string) ([]json.RawMessage, error) {
	seen := map[string]bool{}

	var output []json.RawMessage

	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid rule group")
		}

		name, _ := group["name"].(string)
		if name == "" || seen[name] {
			return nil, fmt.Errorf("missing or duplicate rule group")
		}

		if name == "." || name == parentSegment || strings.ContainsAny(name, "/\\%\r\n\x00") {
			return nil, fmt.Errorf("rule group name contains path control characters")
		}

		seen[name] = true

		if source, exists := group["source_tenants"]; exists && source != nil {
			return nil, fmt.Errorf("federated rule groups are not permitted")
		}

		encoded, err := json.Marshal(group)
		if err != nil {
			return nil, err
		}

		var rendered map[string]any
		if err = json.Unmarshal(encoded, &rendered); err != nil {
			return nil, err
		}

		items, ok := rendered["rules"].([]any)
		if !ok || len(items) == 0 {
			return nil, fmt.Errorf("empty or invalid rule group %s", name)
		}

		for _, item := range items {
			rule, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid rule in group %s", name)
			}

			labels, _ := rule["labels"].(map[string]any)
			if labels == nil {
				labels = map[string]any{}
			}
			// Retain the established ownership label across controller renames and backends.
			labels[ownershipOrgLabel] = tenant
			labels[ownershipScopeLabel] = kind
			rule["labels"] = labels
		}

		encoded, err = json.Marshal(rendered)
		if err != nil {
			return nil, err
		}

		output = append(output, encoded)
	}

	return output, nil
}
