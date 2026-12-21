package cortex

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/interpreter"
	"github.com/prometheus/prometheus/prompb"

	"github.com/peak-scale/observability-tenancy/internal/config"
	"github.com/peak-scale/observability-tenancy/internal/handlers/handler"
	"github.com/peak-scale/observability-tenancy/internal/meta"
)

const metricNameLabel = "__name__"

type metricRoute struct {
	metrics      *regexp.Regexp
	match        cel.Program
	destination  cel.Program
	capsule      bool
	removeLabels []string
}

// Programs are compiled at startup. Matching rules are authoritative; namespace
// routing is used only when none matches. Each org receives one copy per series.
type metricRoutes []metricRoute

type metricDestination struct {
	target       handler.ResolvedTenant
	removeLabels []string
}

func compileMetricRoutes(rules []config.MetricRoute) (metricRoutes, error) {
	if len(rules) == 0 {
		return nil, nil
	}

	if len(rules) > 32 {
		return nil, fmt.Errorf("metricRoutes supports at most 32 predicates")
	}

	env, err := cel.NewEnv(cel.Variable("metric", cel.StringType), cel.Variable("labels", cel.MapType(cel.StringType, cel.StringType)), cel.ParserExpressionSizeLimit(4096))
	if err != nil {
		return nil, err
	}

	compiled := make(metricRoutes, 0, len(rules))
	for i, rule := range rules {
		metrics, err := compileMetricFilter(rule.Metrics)
		if err != nil {
			return nil, fmt.Errorf("metricRoutes[%d].metrics: %w", i, err)
		}

		if (rule.Organization == "") == (rule.CapsuleTenant == "") {
			return nil, fmt.Errorf("metricRoutes[%d] requires exactly one organization or capsuleTenant expression", i)
		}

		for _, label := range rule.RemoveLabels {
			if label == "" || label == metricNameLabel {
				return nil, fmt.Errorf("metricRoutes[%d] cannot remove an empty label name or __name__", i)
			}
		}

		match, err := compileRoutingExpression(env, rule.Match, cel.BoolType)
		if err != nil {
			return nil, fmt.Errorf("metricRoutes[%d].match: %w", i, err)
		}

		expression := rule.Organization
		if rule.CapsuleTenant != "" {
			expression = rule.CapsuleTenant
		}

		destination, err := compileRoutingExpression(env, expression, cel.StringType)
		if err != nil {
			return nil, fmt.Errorf("metricRoutes[%d] destination: %w", i, err)
		}

		compiled = append(compiled, metricRoute{
			metrics: metrics,
			match:   match, destination: destination, capsule: rule.CapsuleTenant != "",
			removeLabels: slices.Clone(rule.RemoveLabels),
		})
	}

	return compiled, nil
}

// An omitted/empty list accepts all names. Only '*' has wildcard meaning.
func compileMetricFilter(patterns []string) (*regexp.Regexp, error) {
	if len(patterns) == 0 {
		return nil, nil
	}

	if len(patterns) > 64 {
		return nil, fmt.Errorf("supports at most 64 metric names or globs")
	}

	parts := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		if pattern == "" || len(pattern) > 4096 {
			return nil, fmt.Errorf("metric name or glob must contain 1 to 4096 bytes")
		}

		parts = append(parts, strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*"))
	}

	return regexp.Compile("^(?:" + strings.Join(parts, "|") + ")$")
}

func compileRoutingExpression(env *cel.Env, expression string, expected *cel.Type) (cel.Program, error) {
	ast, issues := env.Compile(expression)
	if issues.Err() != nil {
		return nil, issues.Err()
	}

	if !ast.OutputType().IsExactType(expected) {
		return nil, fmt.Errorf("expression must return %s", expected.TypeName())
	}

	return env.Program(ast, cel.EvalOptions(cel.OptOptimize), cel.CostLimit(1000))
}

func (rules metricRoutes) evaluate(labels []prompb.Label, resolver *handler.TenantResolver) ([]metricDestination, error) {
	if len(rules) == 0 {
		return nil, nil
	}

	input := &metricActivation{labels: labels}

	var destinations []metricDestination

	for i, rule := range rules {
		if rule.metrics != nil {
			name, _ := input.ResolveName("metric")

			metric, ok := name.(string)
			if !ok {
				return nil, fmt.Errorf("metricRoutes[%d]: invalid metric name", i)
			}

			if !rule.metrics.MatchString(metric) {
				continue
			}
		}

		result, _, err := rule.match.Eval(input)
		if err != nil {
			return nil, fmt.Errorf("metricRoutes[%d].match evaluation: %w", i, err)
		}

		if result != types.True && result != types.False {
			return nil, fmt.Errorf("metricRoutes[%d] returned an unknown predicate result", i)
		}

		if result != types.True {
			continue
		}

		value, _, err := rule.destination.Eval(input)
		if err != nil {
			return nil, fmt.Errorf("metricRoutes[%d] destination evaluation: %w", i, err)
		}

		name, ok := value.(types.String)
		if !ok {
			return nil, fmt.Errorf("metricRoutes[%d] returned an unknown destination", i)
		}

		target := handler.ResolvedTenant{ID: string(name)}
		if rule.capsule {
			if resolver == nil {
				return nil, fmt.Errorf("metricRoutes[%d] requires a Capsule Tenant resolver", i)
			}

			target, err = resolver.ResolveCapsule(string(name))
			if err != nil {
				return nil, fmt.Errorf("metricRoutes[%d]: %w", i, err)
			}
		} else if !meta.ValidOrganizationID(target.ID) {
			return nil, fmt.Errorf("metricRoutes[%d] returned an invalid organization ID", i)
		}

		if slices.ContainsFunc(destinations, func(existing metricDestination) bool { return existing.target.ID == target.ID }) {
			continue
		}

		if len(destinations) == 16 {
			return nil, fmt.Errorf("metricRoutes exceeds 16 destinations for a series")
		}

		destinations = append(destinations, metricDestination{target: target, removeLabels: rule.removeLabels})
	}

	return destinations, nil
}

// CEL asks for variables lazily. Name-only predicates never allocate a label
// map; predicates using labels construct one map for all rules on the series.
type metricActivation struct {
	labels []prompb.Label
	values any
}

func (a *metricActivation) ResolveName(name string) (any, bool) {
	switch name {
	case "metric":
		var metric string

		found := false

		for _, label := range a.labels {
			if label.Name == metricNameLabel {
				if found && metric != label.Value {
					return types.NewErr("conflicting metric names"), true
				}

				metric, found = label.Value, true
			}
		}

		return metric, true
	case "labels":
		if a.values == nil {
			values := make(map[string]string, len(a.labels))
			for _, label := range a.labels {
				if previous, exists := values[label.Name]; exists && previous != label.Value {
					a.values = types.NewErr("conflicting values for metric label %q", label.Name)

					return a.values, true
				}

				values[label.Name] = label.Value
			}

			a.values = values
		}

		return a.values, true
	default:
		return nil, false
	}
}

func (*metricActivation) Parent() interpreter.Activation { return nil }
