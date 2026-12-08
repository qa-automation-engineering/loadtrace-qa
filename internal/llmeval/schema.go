package llmeval

import (
	"errors"
	"slices"
)

var schemaTypes = []string{"object", "array", "string", "number", "integer", "boolean", "null"}

// validateSchema accepts the documented, local subset only. Unsupported
// keywords cause preflight failure, including references and remote resources.
func validateSchema(raw any) error {
	s, ok := raw.(map[string]any)
	if !ok || len(s) == 0 {
		return errors.New("schema must be a nonempty object")
	}
	kind, ok := s["type"].(string)
	if !ok || !slices.Contains(schemaTypes, kind) {
		return errors.New("schema needs a supported type")
	}
	for key, val := range s {
		switch key {
		case "type":
		case "enum":
			values, ok := val.([]any)
			if !ok || len(values) == 0 || len(values) > 256 {
				return errors.New("invalid schema enum")
			}
			for i, v := range values {
				if !schemaType(kind, v) || slices.ContainsFunc(values[:i], func(previous any) bool { return equal(previous, v) }) {
					return errors.New("schema enum contains an invalid or duplicate value")
				}
			}
		case "properties":
			properties, ok := val.(map[string]any)
			if !ok || kind != "object" {
				return errors.New("invalid schema properties")
			}
			for _, nested := range properties {
				if err := validateSchema(nested); err != nil {
					return err
				}
			}
		case "required":
			names, ok := val.([]any)
			properties, _ := s["properties"].(map[string]any)
			if !ok || kind != "object" {
				return errors.New("invalid schema required")
			}
			seen := map[string]bool{}
			for _, name := range names {
				field, ok := name.(string)
				if _, exists := properties[field]; !ok || !exists || seen[field] {
					return errors.New("required name must be unique and declared in properties")
				}
				seen[field] = true
			}
		case "additionalProperties":
			if _, ok := val.(bool); !ok || kind != "object" {
				return errors.New("invalid schema additionalProperties")
			}
		case "items":
			if kind != "array" {
				return errors.New("invalid schema items")
			}
			if err := validateSchema(val); err != nil {
				return err
			}
		default:
			return errors.New("unsupported schema keyword")
		}
	}
	return nil
}

func schemaType(kind string, value any) bool {
	switch kind {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	case "number", "integer":
		n, ok := exactNumber(value)
		return ok && (kind == "number" || n.IsInt())
	}
	return false
}

func matchesSchema(s map[string]any, value any) bool {
	if !schemaType(s["type"].(string), value) {
		return false
	}
	if values, ok := s["enum"].([]any); ok && !slices.ContainsFunc(values, func(v any) bool { return equal(value, v) }) {
		return false
	}
	switch x := value.(type) {
	case map[string]any:
		properties, _ := s["properties"].(map[string]any)
		if names, ok := s["required"].([]any); ok {
			for _, name := range names {
				if _, exists := x[name.(string)]; !exists {
					return false
				}
			}
		}
		allowExtra, explicit := s["additionalProperties"].(bool)
		for name, val := range x {
			prop, exists := properties[name]
			if (!exists && explicit && !allowExtra) || (exists && !matchesSchema(prop.(map[string]any), val)) {
				return false
			}
		}
	case []any:
		if items, ok := s["items"].(map[string]any); ok {
			for _, val := range x {
				if !matchesSchema(items, val) {
					return false
				}
			}
		}
	}
	return true
}
