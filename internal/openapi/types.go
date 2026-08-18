package openapi

import "encoding/json"

type API struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	OperationID string `json:"operation_id"`
	Service     string `json:"service"`
	ServiceName string `json:"service_name"`
}

type BodyField struct {
	OperationKey string `json:"operation_key"`
	Key          string `json:"key"`
	Type         string `json:"type"`
	Remark       string `json:"remark"`
}

type Manifest struct {
	APIs       []API       `json:"apis"`
	BodyFields []BodyField `json:"body_fields"`
}

type document struct {
	Swagger     string              `json:"swagger"`
	Tags        []tag               `json:"tags"`
	Paths       map[string]pathItem `json:"paths"`
	Definitions map[string]*schema  `json:"definitions"`
}

type tag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type pathItem struct {
	Get     *operation `json:"get"`
	Post    *operation `json:"post"`
	Put     *operation `json:"put"`
	Delete  *operation `json:"delete"`
	Patch   *operation `json:"patch"`
	Head    *operation `json:"head"`
	Options *operation `json:"options"`
}

type operation struct {
	Summary     string               `json:"summary"`
	OperationID string               `json:"operationId"`
	Tags        []string             `json:"tags"`
	Responses   map[string]*response `json:"responses"`
}

type response struct {
	Schema *schema `json:"schema"`
}

type schema struct {
	Ref         string             `json:"$ref"`
	Type        string             `json:"type"`
	Description string             `json:"description"`
	Properties  map[string]*schema `json:"properties"`
	Items       *schema            `json:"items"`
	AllOf       []*schema          `json:"allOf"`
	Raw         json.RawMessage    `json:"-"`
}
