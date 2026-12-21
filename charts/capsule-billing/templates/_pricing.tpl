{{/* Selectors are exact Kubernetes matchLabels over explicitly exported metadata. */}}
{{- define "billing.matchers" -}}
{{- $out := list -}}
{{- range $key, $value := .matchLabels -}}
{{- if empty $value }}{{ fail "pricing selectors require nonempty label values" }}{{ end -}}
{{- $label := printf "label_%s" (regexReplaceAll "[^a-zA-Z0-9_]" $key "_") -}}
{{- $out = append $out (printf "%s=%q" $label $value) -}}
{{- end -}}
{{- join "," $out -}}
{{- end -}}

{{- define "billing.periodHours" -}}
{{- if eq . "month" -}}scalar(capsule:billing:internal:month_hours)
{{- else if eq . "day" -}}24
{{- else if eq . "hour" -}}1
{{- else -}}{{ fail "pricing period must be hour, day or month" }}
{{- end -}}
{{- end -}}

{{- define "billing.selectionRules" -}}
{{- $out := list -}}
{{- $keys := dict "namespace" dict "tenant" dict -}}
{{- $names := dict -}}
{{- $promLabels := dict -}}
{{- range $index, $rule := .Values.pricing.rules -}}
  {{- if hasKey $names $rule.name }}{{ fail "pricing rule names must be unique" }}{{ end -}}
  {{- $_ := set $names $rule.name true -}}
  {{- if and (empty $rule.match) (ne $index (sub (len $.Values.pricing.rules) 1)) }}{{ fail "the catch-all pricing rule must be last" }}{{ end -}}
  {{- if and (hasKey $rule.match "namespaceSelector") (hasKey $rule "tenant") }}{{ fail "a namespace pricing rule cannot set a Tenant fee" }}{{ end -}}
  {{- range $scope := list "namespace" "tenant" -}}
    {{- $selector := default dict (get $rule.match (printf "%sSelector" $scope)) -}}
    {{- range $key, $_ := $selector.matchLabels -}}
      {{- $label := printf "label_%s" (regexReplaceAll "[^a-zA-Z0-9_]" $key "_") -}}
      {{- if and (hasKey $promLabels $label) (ne (get $promLabels $label) $key) }}{{ fail "pricing selector label names collide after Prometheus sanitization" }}{{ end -}}
      {{- $_ := set $promLabels $label $key -}}
      {{- $_ := set (get $keys $scope) $label true -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- if not (empty (last .Values.pricing.rules).match) }}{{ fail "pricing.rules requires a final catch-all rule with match: {}" }}{{ end -}}
{{- range $scope := list "namespace" "tenant" -}}
  {{- if get $keys $scope -}}
    {{- $metric := index $.Values.metrics (printf "%sLabels" $scope) -}}
    {{- if not (regexMatch "^[a-zA-Z_:][a-zA-Z0-9_:]*$" $metric) }}{{ fail "metadata source must be a metric name" }}{{ end -}}
    {{- $dimensions := printf "cluster,%s" $scope -}}
    {{- $all := printf "%s,%s" $dimensions (join "," (keys (get $keys $scope) | sortAlpha)) -}}
    {{- $raw := printf "capsule:billing:internal:%s_metadata_raw:info" $scope -}}
    {{- $out = append $out (dict "record" $raw "expr" (printf "max by(%s) (%s{%s!=\"\"} == 1)" $all $metric $scope)) -}}
    {{- $out = append $out (dict "record" (printf "capsule:billing:internal:%s_metadata:info" $scope) "expr" (printf "%s and on(%s) (count by(%s) (%s) == 1) and on(cluster) capsule:billing:internal:metadata_healthy:info" $raw $dimensions $dimensions $raw)) -}}
  {{- end -}}
{{- end -}}
{{- range $index, $rule := .Values.pricing.rules -}}
  {{- $labels := dict "pricing_rule" $rule.name -}}
  {{- $tenantSelector := default dict $rule.match.tenantSelector -}}
  {{- $namespaceSelector := default dict $rule.match.namespaceSelector -}}
  {{- range $scope := list "tenant" "namespace" -}}
    {{- if or (eq $scope "namespace") (empty $namespaceSelector) -}}
      {{- $expr := "capsule:billing:internal:tenant:info" -}}
      {{- if eq $scope "namespace" }}{{ $expr = "capsule:billing:internal:namespace:info" }}{{ end -}}
      {{- if get $keys "tenant" }}{{ $expr = printf "%s and on(cluster,tenant) capsule:billing:internal:tenant_metadata:info" $expr }}{{ end -}}
      {{- if $tenantSelector }}{{ $expr = printf "%s and on(cluster,tenant) capsule:billing:internal:tenant_metadata:info{%s}" $expr (include "billing.matchers" $tenantSelector) }}{{ end -}}
      {{- if eq $scope "namespace" -}}
        {{- if get $keys "namespace" }}{{ $expr = printf "%s and on(cluster,namespace) capsule:billing:internal:namespace_metadata:info" $expr }}{{ end -}}
        {{- if $namespaceSelector }}{{ $expr = printf "%s and on(cluster,namespace) capsule:billing:internal:namespace_metadata:info{%s}" $expr (include "billing.matchers" $namespaceSelector) }}{{ end -}}
      {{- end -}}
      {{- $out = append $out (dict "record" (printf "capsule:billing:internal:%s_candidate_rank" $scope) "expr" (printf "(%s) * %d" $expr (add $index 1 | int)) "labels" $labels) -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- range $scope := list "tenant" "namespace" -}}
  {{- $rank := printf "capsule:billing:internal:%s_candidate_rank" $scope -}}
  {{- $dimensions := printf "cluster,%s" $scope -}}
  {{- $out = append $out (dict "record" (printf "capsule:billing:internal:%s_pricing:info" $scope) "expr" (printf "(%s == on(%s) group_left min by(%s) (%s)) * 0 + 1" $rank $dimensions $dimensions $rank)) -}}
{{- end -}}
{{- toYaml (dict "rules" $out) -}}
{{- end -}}

{{- define "billing.priceRules" -}}
{{- $out := list -}}
{{- range $rule := .Values.pricing.rules -}}
  {{- $systems := default "a^" (join "|" $rule.quotaSystems) -}}
  {{- range $resource, $price := $rule.resources -}}
    {{- if hasPrefix "used." $resource }}{{ continue }}{{ end -}}
    {{- $size := 1.0 -}}{{- if hasKey $price "unitSize" }}{{ $size = float64 $price.unitSize }}{{ end -}}
    {{- if or (le $size 0.0) (lt (float64 $price.price) 0.0) }}{{ fail "prices must be nonnegative and unitSize positive" }}{{ end -}}
    {{- $base := printf "capsule:billing:internal:quota_pricing:info{pricing_rule=%q,resource=%q,system=~%q} * 0" $rule.name $resource $systems -}}
    {{- $labels := dict "unit" (default "units" $price.unit) "period" $price.period "pricing_rule" $rule.name "resource" $resource -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:quota_configured_unit_price" "expr" (printf "%s + %v" $base $price.price) "labels" $labels) -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:quota_configured_unit_size" "expr" (printf "%s + %v" $base $size) "labels" $labels) -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:quota_configured_period_hours" "expr" (printf "%s + %s" $base (include "billing.periodHours" $price.period)) "labels" $labels) -}}
    {{- if gt (float64 $price.price) 0.0 -}}
      {{- if has "TenantResourceQuota" $rule.quotaSystems -}}
        {{- $expr := printf "capsule:billing:internal:namespace_pricing:info{pricing_rule=%q} and on(cluster,tenant) (count by(cluster,tenant) (capsule:billing:internal:legacy_namespace_incomplete:info{resource=%q}) > 0)" $rule.name $resource -}}
        {{- $out = append $out (dict "record" "capsule:billing:internal:legacy_priced_incomplete:info" "expr" $expr "labels" (dict "resource" $resource "pricing_rule" $rule.name)) -}}
      {{- end -}}
      {{- range $scope := list "tenant" "namespace" -}}
        {{- if or (eq $scope "namespace") (not (hasKey $rule.match "namespaceSelector")) -}}
          {{- $expr := printf "capsule:billing:internal:%s_pricing:info{pricing_rule=%q} and on(cluster) (count by(cluster) (capsule:billing:internal:unattributed_allocated{resource=%q,system=~%q} != 0) > 0)" $scope $rule.name $resource $systems -}}
          {{- $out = append $out (dict "record" "capsule:billing:internal:unattributed_priced:info" "expr" $expr "labels" (dict "resource" $resource "pricing_rule" $rule.name "billing_scope" $scope)) -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
  {{- range $scope := list "tenant" "namespace" -}}
    {{- if or (eq $scope "namespace") (not (hasKey $rule.match "namespaceSelector")) -}}
      {{- $price := default (dict "price" 0 "period" "month") (get $rule $scope) -}}
      {{- $size := 1.0 -}}{{- if hasKey $price "unitSize" }}{{ $size = float64 $price.unitSize }}{{ end -}}
      {{- if or (le $size 0.0) (lt (float64 $price.price) 0.0) }}{{ fail "prices must be nonnegative and unitSize positive" }}{{ end -}}
      {{- $entity := printf "capsule:billing:internal:%s_pricing:info{pricing_rule=%q}" $scope $rule.name -}}
      {{- $out = append $out (dict "record" (printf "capsule:billing:internal:%s_fee_hourly:rate" $scope) "expr" (printf "%s * %v / %v / %s" $entity $price.price $size (include "billing.periodHours" $price.period)) "labels" (dict "pricing_rule" $rule.name "period" $price.period "unit" (default (printf "%ss" $scope) $price.unit))) -}}
      {{- $component := $scope -}}{{- if eq $scope "tenant" }}{{ $component = "base" }}{{ end -}}
      {{- $out = append $out (dict "record" "capsule:billing:price" "expr" (printf "%s * %v" $entity $price.price) "labels" (dict "pricing_rule" $rule.name "component" $component "period" $price.period "unit" (default (printf "%ss" $scope) $price.unit))) -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- toYaml (dict "rules" $out) -}}
{{- end -}}
