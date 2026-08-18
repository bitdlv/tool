package openapi

import (
	"fmt"
	"strings"
	"testing"
)

func TestParse_SwaggerAPIsAndBodyFields(t *testing.T) {
	data := []byte(`{
  "swagger":"2.0",
  "tags":[{"name":"Users","description":"User service"}],
  "paths":{
    "/users/{id}":{
      "get":{
        "summary":"Get user",
        "operationId":"UserService_GetUser",
        "tags":["Users"],
        "responses":{"200":{"schema":{"$ref":"#/definitions/UserResponse"}}}
      }
    }
  },
  "definitions":{
    "UserResponse":{"type":"object","properties":{
      "id":{"type":"integer","description":"identifier"},
      "roles":{"type":"array","items":{"type":"string"}}
    }}
  }
}`)
	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.APIs) != 1 {
		t.Fatalf("expected one API, got %d", len(manifest.APIs))
	}
	api := manifest.APIs[0]
	if api.Method != "GET" || api.Service != "UserService" || api.ServiceName != "User service" {
		t.Fatalf("unexpected API: %#v", api)
	}
	if len(manifest.BodyFields) != 3 {
		t.Fatalf("expected id, roles and roles item fields, got %#v", manifest.BodyFields)
	}
	if manifest.BodyFields[0].Key != "data.id" || manifest.BodyFields[0].Type != "int" {
		t.Fatalf("unexpected first field: %#v", manifest.BodyFields[0])
	}
}

func TestParse_RejectsOpenAPIV3(t *testing.T) {
	if _, err := Parse([]byte(`{"openapi":"3.0.0","paths":{}}`), "data"); err == nil {
		t.Fatal("expected unsupported version error")
	}
}

func TestParse_RejectsInvalidReferencesClearly(t *testing.T) {
	tests := []struct {
		name       string
		ref        string
		definition string
		want       string
	}{
		{name: "remote URL", ref: "https://example.com/schema.json#/definitions/User", want: "external reference"},
		{name: "external file", ref: "other.json#/definitions/User", want: "external reference"},
		{name: "arbitrary nested path", ref: "#/definitions/User/properties/id", definition: `"User":{"type":"object"}`, want: "malformed local reference"},
		{name: "missing definition name", ref: "#/definitions/", want: "malformed local reference"},
		{name: "unsupported local location", ref: "#/paths/~1users", want: "malformed local reference"},
		{name: "unresolved definition", ref: "#/definitions/Missing", want: "unresolved local reference"},
		{name: "bad JSON pointer escape", ref: "#/definitions/User~2Response", want: "malformed local reference"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := []byte(`{"swagger":"2.0","paths":{"/users":{"get":{"responses":{"200":{"schema":{"$ref":"` + test.ref + `"}}}}}},"definitions":{` + test.definition + `}}`)
			_, err := Parse(data, "data")
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), test.ref) {
				t.Fatalf("expected %q error naming %q, got %v", test.want, test.ref, err)
			}
		})
	}
}

func TestParse_PreservesLocalDefinitionRefWithEscapedName(t *testing.T) {
	data := []byte(`{
  "swagger":"2.0",
  "paths":{"/users":{"get":{"responses":{"200":{"schema":{"$ref":"#/definitions/User~1Response"}}}}}},
  "definitions":{"User/Response":{"type":"object","properties":{"id":{"type":"integer"}}}}
}`)
	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BodyFields) != 1 || manifest.BodyFields[0].Key != "data.id" {
		t.Fatalf("valid local definition ref was not preserved: %#v", manifest.BodyFields)
	}
}

func TestParse_AllOfKeepsSiblingProperties(t *testing.T) {
	data := []byte(`{
  "swagger":"2.0",
  "paths":{"/users":{"get":{"responses":{"200":{"schema":{"$ref":"#/definitions/Combined"}}}}}},
  "definitions":{
    "Base":{"type":"object","properties":{"base":{"type":"string"}}},
    "Combined":{
      "allOf":[{"$ref":"#/definitions/Base"}],
      "type":"object",
      "properties":{"extra":{"type":"boolean"}}
    }
  }
}`)
	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BodyFields) != 2 || manifest.BodyFields[0].Key != "data.base" || manifest.BodyFields[1].Key != "data.extra" {
		t.Fatalf("allOf or sibling properties were lost: %#v", manifest.BodyFields)
	}
}

func TestParse_SelectsLowestSuccessfulResponseDeterministically(t *testing.T) {
	data := []byte(`{
  "swagger":"2.0",
  "paths":{"/users":{"post":{"responses":{
    "204":{"schema":{"type":"object","properties":{"wrong":{"type":"string"}}}},
    "201":{"schema":{"type":"object","properties":{"created":{"type":"boolean"}}}},
    "default":{"schema":{"type":"object","properties":{"fallback":{"type":"string"}}}}
  }}}}
}`)
	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BodyFields) != 1 || manifest.BodyFields[0].Key != "data.created" {
		t.Fatalf("expected deterministic lowest 2xx response, got %#v", manifest.BodyFields)
	}
}

func TestParse_RecursiveDefinitionEmitsFiniteBoundaryField(t *testing.T) {
	data := []byte(`{
  "swagger":"2.0",
  "paths":{"/tree":{"get":{"responses":{"200":{"schema":{"$ref":"#/definitions/Node"}}}}}},
  "definitions":{
    "Node":{"type":"object","properties":{
      "children":{"type":"array","items":{"$ref":"#/definitions/Node"}},
      "name":{"type":"string"}
    }}
  }
}`)
	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BodyFields) != 3 {
		t.Fatalf("expected array, recursive boundary and name fields, got %#v", manifest.BodyFields)
	}
	boundary := manifest.BodyFields[1]
	if boundary.Key != "data.children.#" || boundary.Type != "recursive" || !strings.Contains(boundary.Remark, "Node") {
		t.Fatalf("recursive boundary was not represented clearly: %#v", boundary)
	}
}

func TestParse_RejectsSchemaBeyondMaximumFlattenDepth(t *testing.T) {
	const nesting = maxFlattenDepth + 2
	nested := strings.Repeat(`{"type":"object","properties":{"next":`, nesting) +
		`{"type":"string"}` + strings.Repeat(`}}`, nesting)
	data := []byte(`{"swagger":"2.0","paths":{"/deep":{"get":{"responses":{"200":{"schema":` + nested + `}}}}}}`)

	_, err := Parse(data, "data")
	if err == nil || !strings.Contains(err.Error(), "maximum flatten depth") || !strings.Contains(err.Error(), "data.next") {
		t.Fatalf("expected a clear maximum-depth error, got %v", err)
	}
}

func TestParse_DeepCycleStillEmitsRecursiveBoundary(t *testing.T) {
	const lastDefinition = maxFlattenDepth - 1
	definitions := make([]string, 0, lastDefinition+1)
	for index := 0; index < lastDefinition; index++ {
		definitions = append(definitions, fmt.Sprintf(
			`"Node%d":{"$ref":"#/definitions/Node%d"}`,
			index,
			index+1,
		))
	}
	definitions = append(definitions, fmt.Sprintf(
		`"Node%d":{"type":"object","properties":{"again":{"$ref":"#/definitions/Node0"}}}`,
		lastDefinition,
	))
	data := []byte(`{"swagger":"2.0","paths":{"/deep-cycle":{"get":{"responses":{"200":{"schema":{"$ref":"#/definitions/Node0"}}}}}},"definitions":{` +
		strings.Join(definitions, ",") + `}}`)

	manifest, err := Parse(data, "data")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BodyFields) != 1 || manifest.BodyFields[0].Key != "data.again" || manifest.BodyFields[0].Type != "recursive" {
		t.Fatalf("expected a finite recursive boundary after a deep reference chain, got %#v", manifest.BodyFields)
	}
}
