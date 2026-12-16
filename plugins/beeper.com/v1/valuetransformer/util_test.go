package main

import (
	"testing"
)

func testConfig() *TransformerConfig {
	return &TransformerConfig{
		Transforms: []TransformConfig{
			{Source: "first"},
			{Source: "second"},
		},
		Excludes: []Selector{{Kind: "ConfigMap", Name: "excluded"}},
	}
}

var testSources = map[string]map[string]string{
	"first":  {"a": "A", "empty": ""},
	"second": {"b": "B"},
}

func configMap(name string, data map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"kind":     "ConfigMap",
		"metadata": map[string]interface{}{"name": name, "namespace": "ns"},
		"data":     data,
	}
}

func TestApplyTransformsAllFound(t *testing.T) {
	res, misses := applyTransforms(configMap("cm", map[string]interface{}{
		"a":       "${a}",
		"b":       "x-${b}-y",
		"empty":   "${empty}",
		"default": "${nope:fallback}",
		"blank":   "${nope2:}",
	}), testConfig(), testSources)

	if len(misses) != 0 {
		t.Fatalf("unexpected misses: %v", misses)
	}

	data := res["data"].(map[string]interface{})
	want := map[string]string{"a": "A", "b": "x-B-y", "empty": "", "default": "fallback", "blank": ""}
	for k, v := range want {
		if data[k] != v {
			t.Errorf("data[%s] = %q, want %q", k, data[k], v)
		}
	}
}

func TestApplyTransformsMissing(t *testing.T) {
	res, misses := applyTransforms(configMap("cm", map[string]interface{}{
		"a":       "${a}",
		"missing": "${missing}",
		"list":    []interface{}{"${also_missing}", "${b}"},
	}), testConfig(), testSources)

	if len(misses) != 2 {
		t.Fatalf("expected 2 misses, got %v", misses)
	}
	if misses[0].Match != "${also_missing}" || misses[1].Match != "${missing}" {
		t.Errorf("unexpected misses: %v", misses)
	}
	if misses[0].Kind != "ConfigMap" || misses[0].Name != "cm" || misses[0].Namespace != "ns" {
		t.Errorf("unexpected miss resource: %v", misses[0])
	}

	data := res["data"].(map[string]interface{})
	if data["missing"] != "${missing}" {
		t.Errorf("missing value should be left untouched, got %q", data["missing"])
	}
}

func TestApplyTransformsExcluded(t *testing.T) {
	_, misses := applyTransforms(configMap("excluded", map[string]interface{}{
		"js": "${a ? 'x' : 'y'}",
	}), testConfig(), testSources)

	if len(misses) != 0 {
		t.Fatalf("excluded resource reported misses: %v", misses)
	}
}
