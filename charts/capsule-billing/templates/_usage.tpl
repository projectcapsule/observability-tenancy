{{/* Measured quantities are independent of Capsule quota allocations. */}}
{{- define "billing.usageRules" -}}
{{- $out := list -}}
{{- if .Values.usage.enabled -}}
  {{- $out = append $out (dict "record" "capsule:billing:internal:usage_healthy:info" "expr" (printf "min by(cluster) (up{%s}) == 1" .Values.usage.healthSelector)) -}}
  {{- if .Values.usage.emptyNamespacesQuery -}}
    {{- $proof := .Values.usage.emptyNamespacesQuery -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:empty_namespace:info" "expr" (printf "(max by(cluster,namespace) ((%s) == 1) and on(cluster,namespace) (count by(cluster,namespace) (%s) == 1) and on(cluster) capsule:billing:internal:metadata_healthy:info) and on(cluster) capsule:billing:internal:usage_healthy:info" $proof $proof)) -}}
  {{- end -}}
  {{- range $key, $query := .Values.usage.queries -}}
    {{- $resource := printf "used.%s" $key -}}
    {{- $labels := dict "resource" $resource "scope" "namespace" -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:usage_raw" "expr" (printf "(%s)" $query) "labels" $labels) -}}
    {{- $raw := printf "capsule:billing:internal:usage_raw{resource=%q,namespace!=\"\"}" $resource -}}
    {{- $expr := printf "(max by(cluster,namespace) (%s >= 0 and %s < Inf) and on(cluster,namespace) (count by(cluster,namespace) (%s) == 1))" $raw $raw $raw -}}
    {{- $expr = printf "((%s) and on(cluster) capsule:billing:internal:usage_healthy:info) * on(cluster,namespace) group_left(tenant) capsule:billing:internal:namespace:info" $expr -}}
    {{- $out = append $out (dict "record" "capsule:billing:internal:usage_quantity" "expr" $expr "labels" $labels) -}}
  {{- end -}}
{{- end -}}
{{- range $rule := .Values.pricing.rules -}}
  {{- range $resource, $price := $rule.resources -}}
    {{- if hasPrefix "used." $resource -}}
      {{- $key := trimPrefix "used." $resource -}}
      {{- if not (hasKey $.Values.usage.queries $key) }}{{ fail (printf "pricing resource %s requires usage.queries.%s" $resource $key) }}{{ end -}}
      {{- if and (gt (float64 $price.price) 0.0) (not $.Values.usage.enabled) }}{{ fail "positive used.* prices require usage.enabled=true" }}{{ end -}}
      {{- $size := 1.0 -}}{{- if hasKey $price "unitSize" }}{{ $size = float64 $price.unitSize }}{{ end -}}
      {{- if or (le $size 0.0) (lt (float64 $price.price) 0.0) }}{{ fail "prices must be nonnegative and unitSize positive" }}{{ end -}}
      {{- $labels := dict "resource" $resource "scope" "namespace" "unit" (default "units" $price.unit) "period" $price.period "pricing_rule" $rule.name -}}
      {{- $base := printf "capsule:billing:internal:namespace_pricing:info{pricing_rule=%q}" $rule.name -}}
      {{- $out = append $out (dict "record" "capsule:billing:internal:usage_unit_price" "expr" (printf "%s * 0 + %v" $base $price.price) "labels" $labels) -}}
      {{- $out = append $out (dict "record" "capsule:billing:internal:usage_unit_size" "expr" (printf "%s * 0 + %v" $base $size) "labels" $labels) -}}
      {{- $out = append $out (dict "record" "capsule:billing:internal:usage_period_hours" "expr" (printf "%s * 0 + %s" $base (include "billing.periodHours" $price.period)) "labels" $labels) -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- toYaml (dict "rules" $out) -}}
{{- end -}}
