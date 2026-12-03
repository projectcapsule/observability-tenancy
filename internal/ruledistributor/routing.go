// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package ruledistributor

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	"github.com/peak-scale/observability-tenancy/internal/meta"
)

const (
	ScopeLabel    = meta.LabelRuleScope
	OrgAnnotation = meta.AnnotationOrg
)

// RoutingOptions is supplied by command-line arguments. Admission policy owns
// who may set routing metadata; this controller has no tenant-system dependency.
type RoutingOptions struct {
	NamespaceSelector       string
	StandaloneOrganizations []string
}

type RoutingPolicy struct {
	namespaceSelector labels.Selector
	standaloneOrgs    map[string]bool
}

func NewRoutingPolicy(options RoutingOptions) (RoutingPolicy, error) {
	selector, err := labels.Parse(options.NamespaceSelector)
	if err != nil {
		return RoutingPolicy{}, fmt.Errorf("invalid namespace selector: %w", err)
	}

	p := RoutingPolicy{namespaceSelector: selector, standaloneOrgs: map[string]bool{}}

	for _, value := range options.StandaloneOrganizations {
		org := strings.TrimSpace(value)
		if !ValidTenant(org) {
			return RoutingPolicy{}, fmt.Errorf("invalid standalone organization %q", org)
		}

		p.standaloneOrgs[org] = true
	}

	return p, nil
}

func targetOrganizations(orgs []string, registered Plan) ([]string, error) {
	if len(orgs) == 0 {
		return nil, fmt.Errorf("annotation %s requires explicit organization IDs", OrgAnnotation)
	}

	for _, org := range orgs {
		if _, exists := registered[org]; !exists {
			return nil, fmt.Errorf("target references unregistered organization %q", org)
		}
	}

	return orgs, nil
}
