package openapi

import "fmt"

func Load(inputs []string, bodyPrefix string) (Manifest, []string, error) {
	files, err := Scan(inputs)
	if err != nil {
		return Manifest{}, nil, err
	}
	var combined Manifest
	seenAPI := make(map[string]string)
	seenBody := make(map[string]struct{})
	for _, file := range files {
		manifest, parseErr := ParseFile(file, bodyPrefix)
		if parseErr != nil {
			return Manifest{}, nil, parseErr
		}
		for _, api := range manifest.APIs {
			key := api.Method + ":" + api.Path
			if previous, exists := seenAPI[key]; exists {
				return Manifest{}, nil, fmt.Errorf("duplicate operation %s in %s and %s", key, previous, file)
			}
			seenAPI[key] = file
			combined.APIs = append(combined.APIs, api)
		}
		for _, field := range manifest.BodyFields {
			key := field.OperationKey + ":" + field.Key
			if _, exists := seenBody[key]; exists {
				continue
			}
			seenBody[key] = struct{}{}
			combined.BodyFields = append(combined.BodyFields, field)
		}
	}
	return combined, files, nil
}
