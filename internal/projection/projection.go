// Package projection reduces the answers of GET /v1 and GET /v2/info to the
// capabilities block of a descriptor and compares two such blocks.
package projection

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/OmniTrustILM/connector-standard/internal/descriptor"
)

// FromV1 projects the body of GET /v1: the functionGroupCode and kinds of each
// element; endpoints and every other field are dropped.
func FromV1(body []byte) (*descriptor.V1, error) {
	var elements []struct {
		Code  string   `json:"functionGroupCode"`
		Kinds []string `json:"kinds"`
	}
	if err := json.Unmarshal(body, &elements); err != nil {
		return nil, fmt.Errorf("v1 body: %w", err)
	}
	if elements == nil {
		return nil, errors.New("v1 body: not an array")
	}
	groups := make([]descriptor.FunctionGroup, 0, len(elements))
	for i, e := range elements {
		if e.Code == "" {
			return nil, fmt.Errorf("v1 body: element %d has no functionGroupCode", i)
		}
		groups = append(groups, descriptor.FunctionGroup{Code: e.Code, Kinds: e.Kinds})
	}
	return Normalize(descriptor.Capabilities{V1: &descriptor.V1{FunctionGroups: groups}}).V1, nil
}

// FromV2 projects the body of GET /v2/info and returns connector.id separately;
// a body without connector.id, without the interfaces array, or with an
// interface that has no code or no version is an error.
func FromV2(body []byte) (*descriptor.V2, string, error) {
	var info *struct {
		Connector struct {
			ID string `json:"id"`
		} `json:"connector"`
		Interfaces []struct {
			Code     string   `json:"code"`
			Version  *string  `json:"version"`
			Features []string `json:"features"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, "", fmt.Errorf("v2 info body: %w", err)
	}
	if info == nil {
		return nil, "", errors.New("v2 info body: not an object")
	}
	if info.Connector.ID == "" {
		return nil, "", errors.New("v2 info body: connector.id is missing")
	}
	if info.Interfaces == nil {
		return nil, "", errors.New("v2 info body: interfaces is missing")
	}
	interfaces := make([]descriptor.Interface, 0, len(info.Interfaces))
	for i, in := range info.Interfaces {
		if in.Code == "" {
			return nil, "", fmt.Errorf("v2 info body: interface %d has no code", i)
		}
		if in.Version == nil {
			return nil, "", fmt.Errorf("v2 info body: interface %d (%s) has no version", i, in.Code)
		}
		interfaces = append(interfaces, descriptor.Interface{Code: in.Code, Version: *in.Version, Features: in.Features})
	}
	v2 := Normalize(descriptor.Capabilities{V2: &descriptor.V2{Interfaces: interfaces}}).V2
	return v2, info.Connector.ID, nil
}

// Normalize sorts, de-duplicates and merges; it does not modify its argument.
// A generation without groups or interfaces becomes nil.
func Normalize(c descriptor.Capabilities) descriptor.Capabilities {
	return descriptor.Capabilities{V1: normalizeV1(c.V1), V2: normalizeV2(c.V2)}
}

func normalizeV1(v *descriptor.V1) *descriptor.V1 {
	if v == nil || len(v.FunctionGroups) == 0 {
		return nil
	}
	kinds := map[string][]string{}
	for _, g := range v.FunctionGroups {
		kinds[g.Code] = append(kinds[g.Code], g.Kinds...)
	}
	groups := make([]descriptor.FunctionGroup, 0, len(kinds))
	for code, k := range kinds {
		groups = append(groups, descriptor.FunctionGroup{Code: code, Kinds: sortedUnique(k)})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Code < groups[j].Code })
	return &descriptor.V1{FunctionGroups: groups}
}

type interfaceKey struct{ code, version string }

func normalizeV2(v *descriptor.V2) *descriptor.V2 {
	if v == nil || len(v.Interfaces) == 0 {
		return nil
	}
	features := map[interfaceKey][]string{}
	for _, i := range v.Interfaces {
		k := interfaceKey{i.Code, i.Version}
		features[k] = append(features[k], i.Features...)
	}
	interfaces := make([]descriptor.Interface, 0, len(features))
	for k, f := range features {
		interfaces = append(interfaces, descriptor.Interface{Code: k.code, Version: k.version, Features: sortedUnique(f)})
	}
	sort.Slice(interfaces, func(i, j int) bool {
		if interfaces[i].Code != interfaces[j].Code {
			return interfaces[i].Code < interfaces[j].Code
		}
		return interfaces[i].Version < interfaces[j].Version
	})
	return &descriptor.V2{Interfaces: interfaces}
}

// sortedUnique returns a new sorted slice without duplicates; never nil.
func sortedUnique(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// Diff returns one human-readable line per difference between the declared and
// the observed capabilities, after normalization. It is empty when they are equal.
func Diff(declared, observed descriptor.Capabilities) []string {
	d, o := Normalize(declared), Normalize(observed)
	var lines []string
	lines = append(lines, diffV1(d.V1, o.V1)...)
	lines = append(lines, diffV2(d.V2, o.V2)...)
	return lines
}

func diffV1(declared, observed *descriptor.V1) []string {
	d, o := map[string][]string{}, map[string][]string{}
	if declared != nil {
		for _, g := range declared.FunctionGroups {
			d[g.Code] = g.Kinds
		}
	}
	if observed != nil {
		for _, g := range observed.FunctionGroups {
			o[g.Code] = g.Kinds
		}
	}
	var lines []string
	for _, code := range union(d, o) {
		dk, inD := d[code]
		ok, inO := o[code]
		switch {
		case !inO:
			lines = append(lines, fmt.Sprintf("v1 %s: function group declared but not observed", code))
		case !inD:
			lines = append(lines, fmt.Sprintf("v1 %s: function group observed but not declared", code))
		default:
			lines = append(lines, diffSets(fmt.Sprintf("v1 %s: kind", code), dk, ok)...)
		}
	}
	return lines
}

func diffV2(declared, observed *descriptor.V2) []string {
	d, o := map[interfaceKey][]string{}, map[interfaceKey][]string{}
	if declared != nil {
		for _, i := range declared.Interfaces {
			d[interfaceKey{i.Code, i.Version}] = i.Features
		}
	}
	if observed != nil {
		for _, i := range observed.Interfaces {
			o[interfaceKey{i.Code, i.Version}] = i.Features
		}
	}
	keys := make([]interfaceKey, 0, len(d)+len(o))
	for k := range d {
		keys = append(keys, k)
	}
	for k := range o {
		if _, ok := d[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].code != keys[j].code {
			return keys[i].code < keys[j].code
		}
		return keys[i].version < keys[j].version
	})
	var lines []string
	for _, k := range keys {
		name := k.code + " " + k.version
		df, inD := d[k]
		of, inO := o[k]
		switch {
		case !inO:
			lines = append(lines, fmt.Sprintf("v2 %s: interface declared but not observed", name))
		case !inD:
			lines = append(lines, fmt.Sprintf("v2 %s: interface observed but not declared", name))
		default:
			lines = append(lines, diffSets(fmt.Sprintf("v2 %s: feature", name), df, of)...)
		}
	}
	return lines
}

func diffSets(prefix string, declared, observed []string) []string {
	var lines []string
	for _, s := range missing(declared, observed) {
		lines = append(lines, fmt.Sprintf("%s %s declared but not observed", prefix, s))
	}
	for _, s := range missing(observed, declared) {
		lines = append(lines, fmt.Sprintf("%s %s observed but not declared", prefix, s))
	}
	return lines
}

// missing returns the elements of a that are not in b, in the order of a.
func missing(a, b []string) []string {
	in := map[string]bool{}
	for _, s := range b {
		in[s] = true
	}
	var out []string
	for _, s := range a {
		if !in[s] {
			out = append(out, s)
		}
	}
	return out
}

func union(a, b map[string][]string) []string {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}
