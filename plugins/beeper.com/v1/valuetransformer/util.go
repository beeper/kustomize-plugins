package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func getString(r map[string]interface{}, key string) string {
	i, ok := r[key]
	if !ok {
		return ""
	}

	switch v := i.(type) {
	case string:
		return v
	default:
		fmt.Fprintf(os.Stderr, "Failed to getString resource key '%s', type was %v\n", key, i)
		return ""
	}
}

func getMap(r map[string]interface{}, key string) map[string]interface{} {
	i := r[key]
	switch c := i.(type) {
	case map[interface{}]interface{}:
		nr := make(map[string]interface{})
		for k, v := range c {
			switch kc := k.(type) {
			case string:
				nr[kc] = v
			}
		}
		r[key] = nr
		return nr
	case map[string]interface{}:
		return c
	default:
		fmt.Fprintf(os.Stderr, "Failed to getMap resource key '%s', type was %v\n", key, i)
		return make(map[string]interface{})
	}
}

func flattenToMap(i interface{}, path string, out map[string]string) {
	flattenToMapWithJsonify(i, path, out, true)
}

func flattenToMapWithJsonify(i interface{}, path string, out map[string]string, jsonify bool) {
	switch v := i.(type) {
	case nil:
		out[path] = ""
	case string:
		out[path] = v
	case bool, int, int64, float32, float64:
		out[path] = fmt.Sprintf("%v", v)
	case []interface{}:
		for i, v := range v {
			k := strconv.Itoa(i)
			kpath := k
			if len(path) > 0 {
				kpath = path + "." + k
			}
			flattenToMapWithJsonify(v, kpath, out, jsonify)
		}

		if path != "" && jsonify {
			if data, err := json.Marshal(v); err == nil {
				out[path] = string(data)
			}
		}
	case map[interface{}]interface{}:
		for k, v := range v {
			switch kt := k.(type) {
			case string:
				kpath := kt
				if len(path) > 0 {
					kpath = path + "." + kt
				}
				flattenToMapWithJsonify(v, kpath, out, jsonify)
			default:
				fmt.Fprintf(os.Stderr, "Unhandled map key during flattening: %T, value ignored\n", v)
			}
		}

		if path != "" && jsonify {
			if data, err := json.Marshal(v); err == nil {
				out[path] = string(data)
			}
		}
	case map[string]interface{}:
		for k, v := range v {
			kpath := k
			if len(path) > 0 {
				kpath = path + "." + k
			}
			flattenToMapWithJsonify(v, kpath, out, jsonify)
		}

		if path != "" && jsonify {
			if data, err := json.Marshal(v); err == nil {
				out[path] = string(data)
			}
		}
	default:
		fmt.Fprintf(os.Stderr, "Unhandled type during flattening: %T, defaulting to %%v\n", v)
		out[path] = fmt.Sprintf("%v", v)
	}
}

func filterMap(in map[string]string, filter map[string]string) map[string]string {
	if len(filter) > 0 {
		out := make(map[string]string)
		for k, v := range filter {
			if ov, ok := in[k]; ok {
				out[v] = ov
			}
		}
		return out
	}

	return in
}

func expandEnvInterface(i interface{}) interface{} {
	switch t := i.(type) {
	case map[interface{}]interface{}:
		out := make(map[interface{}]interface{})
		for k, v := range t {
			out[k] = expandEnvInterface(v)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for k, v := range t {
			out[k] = expandEnvInterface(v)
		}
		return out
	case string:
		return os.ExpandEnv(t)
	default:
		fmt.Fprintf(os.Stderr, "Unhandled type during expanding environment: %T, ignored\n", t)
	}
	return i
}

func transformInterface(i interface{}, transforms []Transform, path string) interface{} {
	switch t := i.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{})
		for k, v := range t {
			out[k] = transformInterface(v, transforms, path+"/"+k)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for k, v := range t {
			out[k] = transformInterface(v, transforms, "")
		}
		return out
	case map[interface{}]interface{}:
		out := make(map[interface{}]interface{})
		for k, v := range t {
			switch kt := k.(type) {
			case string:
				out[k] = transformInterface(v, transforms, path+"/"+kt)
			default:
				out[k] = transformInterface(v, transforms, "")
			}
		}
		return out
	case string:
		var out string
		b64encode := false

		// FIXME: ugly way to handle encoded secrets
		if strings.HasPrefix(path, "Secret/data/") {
			if decoded, err := base64.StdEncoding.DecodeString(t); err == nil {
				out = string(decoded)
				b64encode = true
			} else {
				panic(err)
			}
		} else {
			out = t
		}

		for i := range transforms {
			transform := &transforms[i]

			out = transform.regex.ReplaceAllStringFunc(out, func(sk string) string {
				matches := transform.regex.FindStringSubmatch(sk)
				if len(matches) < 2 {
					return sk
				}

				repl, foundRepl := transform.source[matches[1]]

				if !foundRepl && len(matches) > 2 && len(matches[2]) > 0 {
					repl = matches[3]
					foundRepl = true
				}

				// update matched state for string if it doesn't exist or we found
				matched, havePrevMatch := transform.match[matches[0]]
				if !havePrevMatch || (foundRepl && !matched) {
					transform.match[matches[0]] = foundRepl
				}

				if !foundRepl {
					return sk
				}

				return repl
			})
		}

		if b64encode {
			out = base64.StdEncoding.EncodeToString([]byte(out))
		}

		return out
	default:
		if DebugEnabled {
			fmt.Fprintf(os.Stderr, "Unhandled type during transforming: %T, ignored\n", t)
		}
	}
	return i
}

type Miss struct {
	Match     string
	Kind      string
	Name      string
	Namespace string
}

func applyTransforms(resource map[string]interface{}, config *TransformerConfig, sources map[string]map[string]string) (map[string]interface{}, []Miss) {
	kind := getString(resource, "kind")
	metadata := getMap(resource, "metadata")
	name := getString(metadata, "name")
	namespace := getString(metadata, "namespace")

	for _, e := range config.Excludes {
		if e.Kind != "" && e.Kind != kind {
			continue
		}
		if e.Name != "" && e.Name != name {
			continue
		}
		if e.Namespace != "" && e.Namespace != namespace {
			continue
		}

		if DebugEnabled {
			fmt.Fprintf(os.Stderr, "Filtered out %s/%s in %s from transformations\n", kind, name, namespace)
		}

		return resource, nil
	}

	transforms := []Transform{}

	for _, t := range config.Transforms {
		if t.Target.Kind != "" && t.Target.Kind != kind {
			continue
		}
		if t.Target.Name != "" && t.Target.Name != name {
			continue
		}
		if t.Target.Namespace != "" && t.Target.Namespace != namespace {
			continue
		}

		source := sources[t.Source]
		if source == nil {
			panic(errors.New("Unknown source " + t.Source))
		}

		var regex *regexp.Regexp
		if t.Regex == "" {
			// Groups are: (sourceKey) (defaultEnabledFlag :) (defaultValue)
			regex = regexp.MustCompile(`\${([^}:]*)(:?)([^}:]*)}`)
		} else {
			regex = regexp.MustCompile(t.Regex)
		}

		transforms = append(transforms, Transform{regex, source, make(map[string]bool)})

		if DebugEnabled {
			fmt.Fprintf(os.Stderr, "Enabled transform regex '%s' with source '%s' to %s/%s (target was %s/%s in %s)\n", regex.String(), t.Source, kind, name, t.Target.Kind, t.Target.Name, t.Target.Namespace)
		}
	}

	ret := transformInterface(resource, transforms, kind).(map[string]interface{})

	// a match only counts as missing if no transform replaced it
	found := make(map[string]bool)
	for i := range transforms {
		for match, ok := range transforms[i].match {
			found[match] = found[match] || ok
		}
	}

	matches := make([]string, 0, len(found))
	for match, ok := range found {
		if !ok {
			matches = append(matches, match)
		}
	}
	sort.Strings(matches)

	misses := make([]Miss, len(matches))
	for i, match := range matches {
		misses[i] = Miss{match, kind, name, namespace}
	}

	return ret, misses
}

func mergeConfig(dst *TransformerConfig, src *TransformerConfig) error {
	dst.Includes = append(dst.Includes, src.Includes...)

	if src.Sources != nil {
		if dst.Sources == nil {
			dst.Sources = map[string]SourceConfig{}
		}

		for k, v := range src.Sources {
			if _, found := dst.Sources[k]; found {
				return fmt.Errorf("included file has duplicate source: %s", k)
			}

			dst.Sources[k] = v
		}
	}

	if src.Merges != nil {
		if dst.Merges == nil {
			dst.Merges = map[string]interface{}{}
		}

		for k, v := range src.Merges {
			if _, found := dst.Merges[k]; found {
				return fmt.Errorf("included file has duplicate merge: %s", k)
			}

			dst.Merges[k] = v
		}
	}

	dst.Transforms = append(dst.Transforms, src.Transforms...)
	dst.Excludes = append(dst.Excludes, src.Excludes...)

	return nil
}
