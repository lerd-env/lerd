package config

import (
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// keepUnknownKeys copies into fresh every key of old that schema has no field
// for, so a binary that predates a setting cannot drop it by saving. Keys the
// schema knows keep fresh's value, absent included, since that is a choice.
func keepUnknownKeys(fresh, old []byte, schema any) ([]byte, error) {
	var oldDoc, newDoc yaml.Node
	if yaml.Unmarshal(old, &oldDoc) != nil || yaml.Unmarshal(fresh, &newDoc) != nil ||
		len(oldDoc.Content) == 0 || len(newDoc.Content) == 0 {
		return fresh, nil
	}
	if !mergeUnknown(newDoc.Content[0], oldDoc.Content[0], reflect.TypeOf(schema)) {
		return fresh, nil
	}
	return yaml.Marshal(&newDoc)
}

// mergeUnknown reports whether it added anything to dst.
func mergeUnknown(dst, src *yaml.Node, t reflect.Type) bool {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || dst.Kind != yaml.MappingNode || src.Kind != yaml.MappingNode {
		return false
	}
	added := false
	for i := 0; i+1 < len(src.Content); i += 2 {
		key, val := src.Content[i], src.Content[i+1]
		child, known := childType(t, key.Value)
		if !known {
			if mappingValue(dst, key.Value) == nil {
				dst.Content = append(dst.Content, key, val)
				added = true
			}
			continue
		}
		d := mappingValue(dst, key.Value)
		if d == nil {
			// A map entry missing from the save was deleted; only a struct
			// field is left out for being empty.
			if t.Kind() == reflect.Map {
				continue
			}
			if kept := unknownOnly(val, child); kept != nil {
				dst.Content = append(dst.Content, key, kept)
				added = true
			}
			continue
		}
		if mergeUnknown(d, val, child) {
			added = true
		}
	}
	return added
}

// childType is the type under key: a struct field by its yaml name, or a map's
// element. known is false only for a struct with no field of that name.
func childType(t reflect.Type, key string) (reflect.Type, bool) {
	switch t.Kind() {
	case reflect.Map:
		return t.Elem(), true
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if name == "-" {
				continue
			}
			if strings.Contains(opts, "inline") {
				if ct, ok := childType(f.Type, key); ok {
					return ct, true
				}
				continue
			}
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			if name == key {
				return f.Type, true
			}
		}
		return nil, false
	}
	return nil, true
}

// unknownOnly is src cut down to the keys t has no field for, for a section the
// fresh save left out as empty: its known values stay cleared. A map is data,
// not schema, so an omitted one stays omitted.
func unknownOnly(src *yaml.Node, t reflect.Type) *yaml.Node {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || src.Kind != yaml.MappingNode {
		return nil
	}
	kept := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if mergeUnknown(kept, src, t) {
		return kept
	}
	return nil
}
