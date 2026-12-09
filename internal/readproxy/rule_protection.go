// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package readproxy

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"sigs.k8s.io/yaml"
)

// ruleNamespaceManaged checks the authenticated org's current rule index before
// a UI write. Flat source names need ownership checks instead of a naming prefix.
func (h *Handler) ruleNamespaceManaged(in *http.Request, tenant, namespace string) (bool, error) {
	address := strings.TrimRight(h.config.UpstreamURL, "/") + "/prometheus/config/v1/rules"

	req, err := http.NewRequestWithContext(in.Context(), http.MethodGet, address, nil)
	if err != nil {
		return false, err
	}

	req.Header.Set(h.config.TenantHeader, tenant)
	req.Header.Set("Accept-Encoding", "identity")

	if h.config.ForwardAuthorization {
		req.Header.Set("Authorization", in.Header.Get("Authorization"))
	}

	response, err := h.ruleClient.Do(req)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))

		return false, nil
	}

	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))

		return false, fmt.Errorf("cannot read rule ownership")
	}

	const limit = 32 << 20

	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(raw) > limit {
		return false, fmt.Errorf("cannot read rule ownership")
	}

	converted, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return false, err
	}

	var index map[string][]struct {
		Rules []struct {
			Labels map[string]string `json:"labels"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(converted, &index); err != nil || index == nil {
		return false, fmt.Errorf("invalid rule ownership index")
	}

	for _, group := range index[namespace] {
		managed := len(group.Rules) > 0
		for _, rule := range group.Rules {
			labels := rule.Labels
			if labels[ownershipOrgLabel] != tenant || (labels[ownershipScopeLabel] != scopeWorkload && labels[ownershipScopeLabel] != scopeShared && labels[ownershipScopeLabel] != scopeTargeted) {
				managed = false

				break
			}
		}

		if managed {
			return true, nil
		}
	}

	return false, nil
}
