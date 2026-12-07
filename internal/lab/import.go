package lab

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type object = map[string]any

func obj(input any) object { result, _ := input.(map[string]any); return result }
func seq(input any) []any  { result, _ := input.([]any); return result }
func str(input any) string { result, _ := input.(string); return result }
func scalar(input any) string {
	if input == nil {
		return ""
	}
	if value, ok := input.(string); ok {
		return value
	}
	value, _ := json.Marshal(input)
	return string(value)
}

func Import(data []byte) (Scenario, error) {
	var root object
	if err := yaml.Unmarshal(data, &root); err != nil {
		return Scenario{}, errors.New("invalid JSON or YAML document")
	}
	var steps []Step
	var err error
	switch {
	case root["openapi"] != nil || root["swagger"] != nil:
		steps, err = importOpenAPI(root)
	case root["log"] != nil:
		steps, err = importHAR(obj(root["log"]))
	case root["info"] != nil && root["item"] != nil:
		if !strings.HasSuffix(str(obj(root["info"])["schema"]), "/v2.1.0/collection.json") {
			return Scenario{}, errors.New("expected Postman Collection 2.1")
		}
		steps, err = importPostman(seq(root["item"]), 0)
	default:
		err = errors.New("expected OpenAPI, Swagger, HAR or Postman")
	}
	if err != nil {
		return Scenario{}, err
	}
	scenario := Scenario{Steps: steps}
	return scenario, validateScenario(&scenario)
}

func resolve(root object, node object) (object, error) {
	seen := map[string]bool{}
	for node["$ref"] != nil {
		ref := str(node["$ref"])
		if !strings.HasPrefix(ref, "#/") || seen[ref] || len(seen) >= 32 {
			return nil, errors.New("external, cyclic or deeply nested reference")
		}
		seen[ref] = true
		value := any(root)
		pointer, err := url.PathUnescape(ref[2:])
		if err != nil {
			return nil, errors.New("invalid reference")
		}
		for _, part := range strings.Split(pointer, "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			value = obj(value)[part]
		}
		node = obj(value)
		if node == nil {
			return nil, errors.New("unresolved reference")
		}
	}
	return node, nil
}

func example(root, schema object, depth int) (any, error) {
	if depth > 12 {
		return nil, errors.New("cyclic or deeply nested schema")
	}
	schema, err := resolve(root, schema)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"example", "default", "const"} {
		if value, ok := schema[name]; ok {
			return value, nil
		}
	}
	for _, name := range []string{"examples", "enum"} {
		if values := seq(schema[name]); len(values) > 0 {
			return values[0], nil
		}
	}
	for _, name := range []string{"allOf", "anyOf", "oneOf", "not", "pattern"} {
		if schema[name] != nil {
			return nil, fmt.Errorf("provide an explicit example for %s", name)
		}
	}
	switch str(schema["type"]) {
	case "object", "":
		if schema["properties"] == nil && str(schema["type"]) == "" {
			return nil, errors.New("provide an explicit example")
		}
		result := object{}
		for _, key := range seq(schema["required"]) {
			name := str(key)
			child, err := example(root, obj(obj(schema["properties"])[name]), depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			result[name] = child
		}
		return result, nil
	case "array":
		n, _ := strconv.Atoi(scalar(schema["minItems"]))
		if n < 0 || n > 20 || (n > 1 && schema["uniqueItems"] == true) {
			return nil, errors.New("provide an explicit array example")
		}
		result := make([]any, n)
		for i := range result {
			result[i], err = example(root, obj(schema["items"]), depth+1)
			if err != nil {
				return nil, err
			}
		}
		return result, nil
	case "integer", "number":
		minimum, maximum := schema["minimum"], schema["maximum"]
		if schema["multipleOf"] != nil || schema["exclusiveMinimum"] != nil || schema["exclusiveMaximum"] != nil {
			return nil, errors.New("provide an explicit numeric example")
		}
		if minimum != nil {
			return minimum, nil
		}
		if maximum != nil {
			return maximum, nil
		}
		return 1, nil
	case "boolean":
		return true, nil
	case "string":
		switch str(schema["format"]) {
		case "uuid":
			return "00000000-0000-4000-8000-000000000001", nil
		case "date":
			return "2025-01-01", nil
		case "date-time":
			return "2025-01-01T00:00:00Z", nil
		case "email":
			return "sample@example.invalid", nil
		case "":
			minimum, _ := strconv.Atoi(scalar(schema["minLength"]))
			maximum, hasMax := schema["maxLength"]
			if minimum < 0 || minimum > 256 {
				return nil, errors.New("provide an explicit string example")
			}
			if minimum == 0 && (maximum == nil || scalar(maximum) != "0") {
				minimum = 1
			}
			if hasMax {
				n, _ := strconv.Atoi(scalar(maximum))
				if minimum > n {
					return nil, errors.New("invalid string length bounds")
				}
			}
			return strings.Repeat("x", minimum), nil
		default:
			return nil, errors.New("provide an explicit example for this string format")
		}
	default:
		return nil, errors.New("unsupported schema type")
	}
}

func importOpenAPI(root object) ([]Step, error) {
	version := str(root["openapi"])
	if str(root["swagger"]) != "2.0" && !strings.HasPrefix(version, "3.0.") && !strings.HasPrefix(version, "3.1.") {
		return nil, errors.New("unsupported OpenAPI version")
	}
	var result []Step
	paths := obj(root["paths"])
	keys := make([]string, 0, len(paths))
	for key := range paths {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, path := range keys {
		item, err := resolve(root, obj(paths[path]))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for _, method := range []string{"get", "head", "post", "put", "patch", "delete", "options"} {
			operation := obj(item[method])
			if operation == nil {
				continue
			}
			step, err := openAPIStep(root, path, method, item, operation)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", strings.ToUpper(method), path, err)
			}
			result = append(result, step)
		}
	}
	return result, nil
}

func openAPIStep(root object, path, method string, item, operation object) (Step, error) {
	step := Step{Method: strings.ToUpper(method), Path: str(root["basePath"]) + path, Headers: map[string]string{}, Query: map[string]string{}}
	parameters := map[string]object{}
	var parameterKeys []string
	for _, raw := range append(seq(item["parameters"]), seq(operation["parameters"])...) {
		p, err := resolve(root, obj(raw))
		if err != nil {
			return step, err
		}
		key := str(p["in"]) + ":" + str(p["name"])
		if _, ok := parameters[key]; !ok {
			parameterKeys = append(parameterKeys, key)
		}
		parameters[key] = p
	}
	for _, key := range parameterKeys {
		p := parameters[key]
		loc, name := str(p["in"]), str(p["name"])
		if loc == "header" && !allowedHeader(name) {
			if p["required"] == true {
				return step, fmt.Errorf("configure required header %s separately", name)
			}
			continue
		}
		schema := obj(p["schema"])
		if schema == nil {
			schema = p
		}
		value := p["example"]
		if value == nil {
			var err error
			value, err = example(root, schema, 0)
			if err != nil {
				if p["required"] == true || loc == "path" {
					return step, fmt.Errorf("parameter %s: %w", name, err)
				}
				continue
			}
		}
		switch loc {
		case "path":
			step.Path = strings.ReplaceAll(step.Path, "{"+name+"}", url.PathEscape(scalar(value)))
		case "query":
			step.Query[name] = scalar(value)
		case "header":
			step.Headers[name] = scalar(value)
		case "body":
			data, err := json.Marshal(value)
			if err != nil {
				return step, err
			}
			step.Body = string(data)
			step.Headers["Content-Type"] = "application/json"
		default:
			if p["required"] == true {
				return step, fmt.Errorf("unsupported parameter location %s", loc)
			}
		}
	}
	if strings.ContainsAny(step.Path, "{}") {
		return step, errors.New("unresolved path parameter")
	}
	if body := obj(operation["requestBody"]); body != nil {
		body, err := resolve(root, body)
		if err != nil {
			return step, err
		}
		content := obj(obj(body["content"])["application/json"])
		if content == nil {
			return step, errors.New("request body media type is unsupported")
		}
		value := content["example"]
		if examples := obj(content["examples"]); value == nil && len(examples) > 0 {
			keys := make([]string, 0, len(examples))
			for key := range examples {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			value = obj(examples[keys[0]])["value"]
		}
		if value == nil {
			value, err = example(root, obj(content["schema"]), 0)
		}
		if err != nil {
			return step, err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return step, err
		}
		step.Body = string(data)
		step.Headers["Content-Type"] = "application/json"
	}
	return step, nil
}

func importedURL(raw string) (string, map[string]string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || (u.IsAbs() && u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, errors.New("invalid or unsupported request URL")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", nil, errors.New("invalid query")
	}
	values := map[string]string{}
	for key, value := range query {
		if len(value) != 1 {
			return "", nil, fmt.Errorf("repeated query key %q needs manual editing", key)
		}
		if sensitiveParameter(key) {
			return "", nil, fmt.Errorf("remove credential-like query key %q before importing", key)
		}
		values[key] = value[0]
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return path, values, nil
}

func sensitiveParameter(key string) bool {
	key = strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(key))
	for _, word := range []string{"token", "password", "secret", "apikey", "signature", "credential", "sessionid"} {
		if strings.Contains(key, word) {
			return true
		}
	}
	return false
}

func importHAR(log object) ([]Step, error) {
	if str(log["version"]) != "1.2" {
		return nil, errors.New("expected HAR 1.2")
	}
	var result []Step
	for i, entry := range seq(log["entries"]) {
		req := obj(obj(entry)["request"])
		path, query, err := importedURL(str(req["url"]))
		if err != nil {
			return nil, fmt.Errorf("HAR request %d: %w", i+1, err)
		}
		headers := importHeaders(seq(req["headers"]), "name")
		post := obj(req["postData"])
		if len(seq(post["params"])) > 0 && post["text"] == nil {
			return nil, fmt.Errorf("HAR request %d: form body requires a raw example", i+1)
		}
		if media := str(post["mimeType"]); media != "" {
			headers["content-type"] = media
		}
		result = append(result, Step{Method: str(req["method"]), Path: path, Query: query, Headers: headers, Body: str(post["text"])})
	}
	return result, nil
}

func importHeaders(raw []any, key string) map[string]string {
	headers := map[string]string{}
	for _, item := range raw {
		h := obj(item)
		name := strings.ToLower(str(h[key]))
		if allowedHeader(name) && h["disabled"] != true {
			headers[name] = str(h["value"])
		}
	}
	return headers
}

func importPostman(items []any, depth int) ([]Step, error) {
	if depth > 12 {
		return nil, errors.New("Postman folder nesting is too deep")
	}
	var result []Step
	for _, raw := range items {
		item := obj(raw)
		if item["item"] != nil {
			children, err := importPostman(seq(item["item"]), depth+1)
			if err != nil {
				return nil, err
			}
			result = append(result, children...)
			continue
		}
		req := obj(item["request"])
		rawURL := str(req["url"])
		if rawURL == "" {
			rawURL = str(obj(req["url"])["raw"])
		}
		if strings.HasPrefix(rawURL, "{{") {
			if i := strings.Index(rawURL, "}}/"); i >= 0 {
				rawURL = rawURL[i+2:]
			}
		}
		path, query, err := importedURL(rawURL)
		if err != nil {
			return nil, fmt.Errorf("Postman item %q: %w", str(item["name"]), err)
		}
		body := obj(req["body"])
		if body != nil && str(body["mode"]) != "raw" {
			return nil, fmt.Errorf("Postman item %q: only raw body mode is supported", str(item["name"]))
		}
		headers := importHeaders(seq(req["header"]), "key")
		if str(obj(obj(body["options"])["raw"])["language"]) == "json" {
			headers["content-type"] = "application/json"
		}
		result = append(result, Step{Method: str(req["method"]), Path: path, Query: query, Headers: headers, Body: str(body["raw"])})
	}
	return result, nil
}
