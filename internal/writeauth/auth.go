// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

// Package writeauth authenticates ServiceAccounts through Kubernetes and scopes
// selected accounts to the org mapped to their selected namespace.
package writeauth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

var (
	ErrUnauthenticated = errors.New("a valid service account bearer token is required")
	ErrForbidden       = errors.New("service account is not allowed to write to every destination org")
	ErrUnavailable     = errors.New("service account verification is unavailable")
)

const maxTokenBytes = 16 * 1024

// Reviewer receives only verified Kubernetes identities for authorization.
type Reviewer interface {
	Authenticate(ctx context.Context, headers []string) (authenticationv1.UserInfo, error)
	Authorize(ctx context.Context, identity authenticationv1.UserInfo, orgs []string) error
}

type Authorizer struct {
	client                 kubernetes.Interface
	config                 config.ServiceAccountAuthConfig
	namespaceSelector      labels.Selector
	serviceAccountSelector labels.Selector
	prefix                 string
	namespaceAsOrg         bool
}

func New(c config.Config, api kubernetes.Interface) (*Authorizer, error) {
	if err := c.ValidateServiceAccountAuth(); err != nil {
		return nil, err
	}

	if !c.ServiceAccountAuth.Enabled || api == nil {
		return nil, errors.New("enabled service account authentication requires a Kubernetes client")
	}

	namespaceSelector, err := metav1.LabelSelectorAsSelector(c.Selector.Selector())
	if err != nil {
		return nil, err
	}

	serviceAccountSelector, err := labels.Parse(c.ServiceAccountAuth.ServiceAccountSelector)
	if err != nil {
		return nil, err
	}

	return &Authorizer{
		client: api, config: c.ServiceAccountAuth,
		namespaceSelector: namespaceSelector, serviceAccountSelector: serviceAccountSelector,
		prefix: c.Tenant.Prefix, namespaceAsOrg: c.Tenant.SetNamespaceAsDefault,
	}, nil
}

// NewForSelectors configures strict namespace-org routing for an opaque ingest
// gateway. It has no default org, namespace-name fallback or caller-controlled prefix.
func NewForSelectors(c config.ServiceAccountAuthConfig, namespaceSelector string, api kubernetes.Interface) (*Authorizer, error) {
	if !c.Enabled || api == nil {
		return nil, errors.New("service account authentication and a Kubernetes client are required")
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	namespaces, err := labels.Parse(namespaceSelector)
	if err != nil {
		return nil, fmt.Errorf("invalid namespace selector: %w", err)
	}

	accounts, err := labels.Parse(c.ServiceAccountSelector)
	if err != nil {
		return nil, err
	}

	return &Authorizer{client: api, config: c, namespaceSelector: namespaces, serviceAccountSelector: accounts}, nil
}

// Resolve authenticates one request and derives its org from live namespace metadata.
func (a *Authorizer) Resolve(ctx context.Context, headers []string) (string, error) {
	identity, err := a.Authenticate(ctx, headers)
	if err != nil {
		return "", err
	}

	return a.organization(ctx, identity)
}

// Authenticate checks each push online; no token or authorization decisions are
// cached by the proxy. An API failure cannot downgrade to anonymous ingestion.
func (a *Authorizer) Authenticate(ctx context.Context, headers []string) (authenticationv1.UserInfo, error) {
	if len(headers) != 1 || strings.ContainsAny(headers[0], "\r\n") {
		return authenticationv1.UserInfo{}, ErrUnauthenticated
	}

	fields := strings.Fields(headers[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || len(fields[1]) > maxTokenBytes || strings.ContainsAny(fields[1], ",\r\n") {
		return authenticationv1.UserInfo{}, ErrUnauthenticated
	}

	review, err := a.client.AuthenticationV1().TokenReviews().Create(ctx, &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: fields[1], Audiences: []string{a.config.Audience}},
	}, metav1.CreateOptions{})
	if err != nil || review == nil {
		return authenticationv1.UserInfo{}, ErrUnavailable
	}

	if !review.Status.Authenticated || !slices.Contains(review.Status.Audiences, a.config.Audience) || !validServiceAccount(review.Status.User) {
		return authenticationv1.UserInfo{}, ErrUnauthenticated
	}

	return *review.Status.User.DeepCopy(), nil
}

// Authorize checks live account/namespace metadata on each push. ServiceAccount
// labels opt into access; only namespace metadata determines the permitted org.
// No fallback org or caller-supplied org value can expand that scope.
func (a *Authorizer) Authorize(ctx context.Context, identity authenticationv1.UserInfo, orgs []string) error {
	if !validServiceAccount(identity) || len(orgs) == 0 {
		return ErrForbidden
	}

	for _, org := range orgs {
		if !validOrganization(org) {
			return ErrForbidden
		}
	}

	org, err := a.organization(ctx, identity)
	if err != nil {
		return err
	}

	for _, destination := range orgs {
		if destination != org {
			return ErrForbidden
		}
	}

	return nil
}

func (a *Authorizer) organization(ctx context.Context, identity authenticationv1.UserInfo) (string, error) {
	if !validServiceAccount(identity) {
		return "", ErrUnauthenticated
	}

	parts := strings.Split(identity.Username, ":")

	account, err := a.client.CoreV1().ServiceAccounts(parts[2]).Get(ctx, parts[3], metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrUnauthenticated
	}

	if err != nil || account == nil {
		return "", ErrUnavailable
	}

	if !account.DeletionTimestamp.IsZero() || string(account.UID) != identity.UID {
		return "", ErrUnauthenticated
	}

	if !a.serviceAccountSelector.Matches(labels.Set(account.Labels)) {
		return "", ErrForbidden
	}

	namespace, err := a.client.CoreV1().Namespaces().Get(ctx, parts[2], metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", ErrForbidden
	}

	if err != nil || namespace == nil {
		return "", ErrUnavailable
	}

	if !namespace.DeletionTimestamp.IsZero() || !a.namespaceSelector.Matches(labels.Set(namespace.Labels)) {
		return "", ErrForbidden
	}

	org, err := meta.OrganizationName(namespace)
	if err != nil {
		return "", ErrForbidden
	}

	if org == "" && a.namespaceAsOrg {
		org = namespace.Name
	}

	if org == "" || !validOrganization(a.prefix+org) {
		return "", ErrForbidden
	}

	return a.prefix + org, nil
}

func validServiceAccount(user authenticationv1.UserInfo) bool {
	parts := strings.Split(user.Username, ":")

	return user.UID != "" && len(parts) == 4 && parts[0] == "system" && parts[1] == "serviceaccount" &&
		len(validation.IsDNS1123Label(parts[2])) == 0 && len(validation.IsDNS1123Subdomain(parts[3])) == 0
}

func validOrganization(org string) bool {
	return meta.ValidOrganizationID(org)
}
