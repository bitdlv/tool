package openapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
)

const maxFlattenDepth = 32

func ParseFile(path, bodyPrefix string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("read %s: %w", path, err)
	}
	manifest, err := Parse(data, bodyPrefix)
	if err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return manifest, nil
}

func Parse(data []byte, bodyPrefix string) (Manifest, error) {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return Manifest{}, fmt.Errorf("decode Swagger JSON: %w", err)
	}
	if doc.Swagger != "2.0" {
		return Manifest{}, fmt.Errorf("only Swagger 2.0 JSON is supported, got %q", doc.Swagger)
	}
	if err := validateDocumentRefs(doc); err != nil {
		return Manifest{}, err
	}
	if strings.TrimSpace(bodyPrefix) == "" {
		bodyPrefix = "data"
	}

	tagDescriptions := make(map[string]string, len(doc.Tags))
	for _, item := range doc.Tags {
		if item.Description == "" {
			tagDescriptions[item.Name] = item.Name
		} else {
			tagDescriptions[item.Name] = item.Description
		}
	}

	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	methods := operationMethods()

	var result Manifest
	for _, path := range paths {
		item := doc.Paths[path]
		for _, method := range methods {
			op := method.get(item)
			if op == nil {
				continue
			}
			serviceName := ""
			if len(op.Tags) > 0 {
				serviceName = tagDescriptions[op.Tags[0]]
				if serviceName == "" {
					serviceName = op.Tags[0]
				}
			}
			result.APIs = append(result.APIs, API{
				Method: method.name, Path: path, Name: op.Summary, OperationID: op.OperationID,
				Service: parseService(op.OperationID), ServiceName: serviceName,
			})
			response := successfulResponse(op.Responses)
			if response == nil || response.Schema == nil {
				continue
			}
			operationKey := method.name + ":" + path
			if err := flatten(response.Schema, bodyPrefix, operationKey, doc.Definitions, map[string]bool{}, 0, &result.BodyFields); err != nil {
				return Manifest{}, fmt.Errorf("flatten response for %s: %w", operationKey, err)
			}
		}
	}
	return result, nil
}

type operationMethod struct {
	name string
	get  func(pathItem) *operation
}

func operationMethods() []operationMethod {
	return []operationMethod{
		{"GET", func(p pathItem) *operation { return p.Get }},
		{"POST", func(p pathItem) *operation { return p.Post }},
		{"PUT", func(p pathItem) *operation { return p.Put }},
		{"DELETE", func(p pathItem) *operation { return p.Delete }},
		{"PATCH", func(p pathItem) *operation { return p.Patch }},
		{"HEAD", func(p pathItem) *operation { return p.Head }},
		{"OPTIONS", func(p pathItem) *operation { return p.Options }},
	}
}

func successfulResponse(responses map[string]*response) *response {
	codes := make([]int, 0, len(responses))
	byCode := make(map[int]*response, len(responses))
	for value, candidate := range responses {
		code, err := strconv.Atoi(value)
		if err != nil || code < 200 || code > 299 || candidate == nil || candidate.Schema == nil {
			continue
		}
		codes = append(codes, code)
		byCode[code] = candidate
	}
	if len(codes) > 0 {
		sort.Ints(codes)
		return byCode[codes[0]]
	}
	return responses["default"]
}

func validateDocumentRefs(doc document) error {
	states := make(map[*schema]uint8)
	definitionNames := make([]string, 0, len(doc.Definitions))
	for name := range doc.Definitions {
		definitionNames = append(definitionNames, name)
	}
	sort.Strings(definitionNames)
	for _, name := range definitionNames {
		if err := validateSchemaRefs(doc.Definitions[name], doc.Definitions, states); err != nil {
			return fmt.Errorf("definition %q: %w", name, err)
		}
	}

	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		item := doc.Paths[path]
		for _, method := range operationMethods() {
			op := method.get(item)
			if op == nil {
				continue
			}
			codes := make([]string, 0, len(op.Responses))
			for code := range op.Responses {
				codes = append(codes, code)
			}
			sort.Strings(codes)
			for _, code := range codes {
				candidate := op.Responses[code]
				if candidate == nil {
					continue
				}
				if err := validateSchemaRefs(candidate.Schema, doc.Definitions, states); err != nil {
					return fmt.Errorf("response %s for %s:%s: %w", code, method.name, path, err)
				}
			}
		}
	}
	return nil
}

func validateSchemaRefs(value *schema, definitions map[string]*schema, states map[*schema]uint8) error {
	if value == nil || states[value] == 2 {
		return nil
	}
	if states[value] == 1 {
		return nil
	}
	states[value] = 1
	defer func() { states[value] = 2 }()

	if value.Ref != "" {
		name, err := definitionName(value.Ref)
		if err != nil {
			return err
		}
		definition, found := definitions[name]
		if !found || definition == nil {
			return fmt.Errorf("unresolved local reference %q", value.Ref)
		}
		if err := validateSchemaRefs(definition, definitions, states); err != nil {
			return err
		}
	}
	if err := validateSchemaRefs(value.Items, definitions, states); err != nil {
		return err
	}
	propertyNames := make([]string, 0, len(value.Properties))
	for name := range value.Properties {
		propertyNames = append(propertyNames, name)
	}
	sort.Strings(propertyNames)
	for _, name := range propertyNames {
		if err := validateSchemaRefs(value.Properties[name], definitions, states); err != nil {
			return err
		}
	}
	for _, part := range value.AllOf {
		if err := validateSchemaRefs(part, definitions, states); err != nil {
			return err
		}
	}
	return nil
}

func definitionName(ref string) (string, error) {
	const prefix = "#/definitions/"
	if !strings.HasPrefix(ref, "#") {
		return "", fmt.Errorf("external reference %q is not supported", ref)
	}
	if !strings.HasPrefix(ref, prefix) {
		return "", fmt.Errorf("malformed local reference %q: expected #/definitions/<name>", ref)
	}
	token := strings.TrimPrefix(ref, prefix)
	if token == "" || strings.Contains(token, "/") {
		return "", fmt.Errorf("malformed local reference %q: expected one definition name", ref)
	}
	unescaped, err := url.PathUnescape(token)
	if err != nil {
		return "", fmt.Errorf("malformed local reference %q: invalid fragment escape", ref)
	}
	name, err := decodeJSONPointerToken(unescaped)
	if err != nil || name == "" {
		return "", fmt.Errorf("malformed local reference %q: invalid JSON pointer token", ref)
	}
	return name, nil
}

func decodeJSONPointerToken(token string) (string, error) {
	var result strings.Builder
	result.Grow(len(token))
	for index := 0; index < len(token); index++ {
		if token[index] != '~' {
			result.WriteByte(token[index])
			continue
		}
		if index+1 >= len(token) {
			return "", fmt.Errorf("trailing '~'")
		}
		index++
		switch token[index] {
		case '0':
			result.WriteByte('~')
		case '1':
			result.WriteByte('/')
		default:
			return "", fmt.Errorf("invalid '~%c' escape", token[index])
		}
	}
	return result.String(), nil
}

func parseService(operationID string) string {
	parts := strings.SplitN(operationID, "_", 2)
	return parts[0]
}

func flatten(value *schema, prefix, operationKey string, definitions map[string]*schema, visited map[string]bool, depth int, result *[]BodyField) error {
	if value == nil {
		return nil
	}
	if value.Ref != "" {
		name, err := definitionName(value.Ref)
		if err != nil {
			return err
		}
		if visited[name] {
			*result = append(*result, BodyField{
				OperationKey: operationKey,
				Key:          prefix,
				Type:         "recursive",
				Remark:       fmt.Sprintf("recursive reference to %s; flattening stopped", name),
			})
			return nil
		}
		if depth > maxFlattenDepth {
			return fmt.Errorf("schema exceeds maximum flatten depth %d at %q", maxFlattenDepth, prefix)
		}
		definition, found := definitions[name]
		if !found || definition == nil {
			return fmt.Errorf("unresolved local reference %q", value.Ref)
		}
		branch := cloneVisited(visited)
		branch[name] = true
		return flatten(definition, prefix, operationKey, definitions, branch, depth+1, result)
	}
	if depth > maxFlattenDepth {
		return fmt.Errorf("schema exceeds maximum flatten depth %d at %q", maxFlattenDepth, prefix)
	}

	hadAllOf := len(value.AllOf) > 0
	for _, part := range value.AllOf {
		if err := flatten(part, prefix, operationKey, definitions, cloneVisited(visited), depth+1, result); err != nil {
			return err
		}
	}

	valueType := value.Type
	if valueType == "" && len(value.Properties) > 0 {
		valueType = "object"
	}
	if hadAllOf && valueType == "" && value.Items == nil {
		return nil
	}
	switch valueType {
	case "object":
		names := make([]string, 0, len(value.Properties))
		for name := range value.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := flatten(value.Properties[name], prefix+"."+name, operationKey, definitions, cloneVisited(visited), depth+1, result); err != nil {
				return err
			}
		}
	case "array":
		*result = append(*result, BodyField{OperationKey: operationKey, Key: prefix, Type: "array", Remark: value.Description})
		if err := flatten(value.Items, prefix+".#", operationKey, definitions, cloneVisited(visited), depth+1, result); err != nil {
			return err
		}
	default:
		*result = append(*result, BodyField{OperationKey: operationKey, Key: prefix, Type: mapType(valueType), Remark: value.Description})
	}
	return nil
}

func cloneVisited(source map[string]bool) map[string]bool {
	result := make(map[string]bool, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func mapType(value string) string {
	switch value {
	case "integer":
		return "int"
	case "number":
		return "float"
	case "boolean":
		return "bool"
	default:
		return value
	}
}
