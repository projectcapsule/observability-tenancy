// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package grafanaorgsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"

	policy "github.com/peak-scale/observability-tenancy/internal/authorization"
)

var generatedKeys = []string{"orgMapping", "orgAttributePath", "skipOrgRoleSync", "roleAttributeStrict", "roleAttributePath", "allowAssignGrafanaAdmin"}

func ProviderConfig(c Config) (Provider, error) {
	data, err := readFile(c.ProviderConfigFile, 4<<20)
	if err != nil {
		return Provider{}, fmt.Errorf("read provider config: %w", err)
	}

	var provider Provider
	if err = yaml.UnmarshalStrict(data, &provider); err != nil {
		return Provider{}, errors.New("provider-config-file must be a JSON/YAML SSO API body with a settings object")
	}

	if provider.Settings == nil {
		return Provider{}, errors.New("provider configuration requires a settings object")
	}

	for key, value := range provider.Settings {
		normalized := strings.ReplaceAll(key, "_", "")
		for _, generated := range generatedKeys {
			if strings.EqualFold(normalized, generated) {
				return Provider{}, fmt.Errorf("provider field %q is generated and must not be supplied", key)
			}
		}

		if strings.Contains(strings.ToLower(key), "secret") {
			if secret, ok := value.(string); ok && len(secret) >= 4 && strings.Trim(secret, "*") == "" {
				return Provider{}, errors.New("provider configuration contains a masked secret; supply the real value")
			}
		}
	}

	provider.Settings["orgAttributePath"] = fmt.Sprintf("[join('', ['user/', %s || '', '/']), map(&join('', ['group/', @, '/']), %s || `[]`)][]", strconv.Quote(c.UsernameClaim), strconv.Quote(c.GroupsClaim))
	provider.Settings["orgMapping"] = []string{}
	provider.Settings["skipOrgRoleSync"] = false
	provider.Settings["roleAttributeStrict"] = true
	provider.Settings["roleAttributePath"] = ""
	provider.Settings["allowAssignGrafanaAdmin"] = false

	return provider, nil
}

func externalKey(c Config, subject policy.Subject) (string, bool) {
	var prefix, kind string

	switch subject.Kind {
	case rbacv1.UserKind:
		prefix = c.UsernamePrefix
		kind = "user/"
	case rbacv1.GroupKind:
		prefix = c.GroupsPrefix
		kind = "group/"
	default:
		return "", false
	}

	if !strings.HasPrefix(subject.Name, prefix) {
		return "", false
	}

	name := strings.TrimPrefix(subject.Name, prefix)
	if !validName(name) {
		return "", false
	}
	// The suffix keeps a literal trailing backslash away from Grafana's colon delimiter.
	return kind + name + "/", true
}

func Mappings(ctx context.Context, c Config, grants []Grant, resolver *Resolver) ([]string, int, error) {
	type mappingKey struct {
		External string
		ID       int64
	}

	roles := map[mappingKey]Role{}
	names := map[string]bool{}

	for _, grant := range grants {
		if _, ok := externalKey(c, grant.Subject); ok {
			names[grant.Organization] = true
		}
	}

	resolver.Prune(names)
	ids := make(map[string]int64, len(names))
	missing := 0

	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}

	slices.Sort(sorted)

	for _, name := range sorted {
		id, err := resolver.Resolve(ctx, name)
		if errors.Is(err, ErrOrganizationNotFound) {
			missing++

			continue
		}

		if err != nil {
			return nil, 0, err
		}

		ids[name] = id
	}

	for _, grant := range grants {
		external, ok := externalKey(c, grant.Subject)
		if !ok || ids[grant.Organization] == 0 {
			continue
		}

		key := mappingKey{External: external, ID: ids[grant.Organization]}
		roles[key] = max(roles[key], grant.Role)
	}

	result := make([]string, 0, len(roles))
	for key, role := range roles {
		result = append(result, strings.ReplaceAll(key.External, ":", `\:`)+":"+strconv.FormatInt(key.ID, 10)+":"+role.String())
	}

	slices.Sort(result)

	return result, missing, nil
}

func fingerprint(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}

	return string(data), nil
}
