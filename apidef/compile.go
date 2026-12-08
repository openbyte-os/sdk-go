package apidef

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// CompileOptions describe the document Compile renders.
type CompileOptions struct {
	Title string
	// Version is the release name, or Latest.
	Version string
	// Server is the base URL callers reach the app's API at, such as
	// https://api.example/chargehive/catalog.
	Server string
	// Releases are the releases cut, which name the first release that holds
	// each field.
	Releases []*Release
}

// The platform components of a compiled document.
const (
	metaComponent          = "Meta"
	pageMetaComponent      = "PageMeta"
	errorResponseComponent = "ErrorResponse"
	securityScheme         = "workspaceKey"
)

// Compile renders a FormatAPI API, one revision per operation ID, as an
// OpenAPI 3.1 document: each response body as the data of the platform
// envelope, with the platform's servers, security, headers and errors.
func Compile(operations map[string]*Revision, opts CompileOptions) ([]byte, error) {
	b := &builder{schemas: object{}, typeArrays: true, releaseOf: firstReleases(opts.Releases), owners: map[string]string{
		metaComponent: platformOwner, pageMetaComponent: platformOwner, errorComponent: platformOwner, errorResponseComponent: platformOwner,
	}}
	paths, err := b.paths(operations, b.compiled)
	if err != nil {
		return nil, err
	}
	maps.Copy(b.schemas, envelopeSchemas(b.paged))
	return json.Marshal(object{
		"openapi":  "3.1.0",
		"info":     object{"title": opts.Title, "version": opts.Version},
		"servers":  []any{object{"url": opts.Server}},
		"security": []any{object{securityScheme: []string{}}},
		"paths":    paths,
		"components": object{
			"schemas":    b.schemas,
			"parameters": platformParameters,
			"securitySchemes": object{securityScheme: object{
				"type": "http", "scheme": "bearer", "description": "The workspace API key.",
			}},
		},
	})
}

// Compile renders the release as an OpenAPI 3.1 document, named after the
// release unless opts names a version.
func (r *Release) Compile(opts CompileOptions) ([]byte, error) {
	if opts.Version == "" {
		opts.Version = r.Version
	}
	return Compile(r.Operations, opts)
}

// Compile renders the newest revision of every operation as an OpenAPI 3.1
// document, versioned Latest unless opts names a version.
func (d *Document) Compile(opts CompileOptions) ([]byte, error) {
	if opts.Version == "" {
		opts.Version = Latest
	}
	return Compile(d.LatestRevisions(), opts)
}

// firstReleases maps each field and parameter, by eachSince's key, to the
// first release that holds it.
func firstReleases(releases []*Release) map[string]string {
	out := map[string]string{}
	for _, r := range slices.SortedFunc(slices.Values(releases), func(a, b *Release) int { return strings.Compare(a.Version, b.Version) }) {
		for id, rev := range r.Operations {
			if rev == nil {
				continue
			}
			rev.eachSince(id, func(key string, _ *string) {
				if _, found := out[key]; !found {
					out[key] = r.Version
				}
			})
		}
	}
	return out
}

// introduced notes on a compiled property or parameter the app version that
// introduced it, and the first release that holds it, null until one is cut.
func (b *builder) introduced(out object, since *string) object {
	key, versioned := b.sinceKeys[since]
	if *since == "" || b.releaseOf == nil || !versioned {
		return out
	}
	var release any
	if name, ok := b.releaseOf[key]; ok {
		release = name
	}
	out["x-ob-since"] = object{"version": *since, "release": release}
	description, _ := out["description"].(string)
	out["description"] = strings.TrimSpace(description + " Added in " + *since + ".")
	return out
}

// compiled renders one revision as OpenAPI 3.1. The app declares its own
// limit and cursor, so a paginated operation gains no parameters.
func (b *builder) compiled(id string, rev *Revision) object {
	b.sinceKeys = map[*string]string{}
	rev.eachSince(id, func(key string, since *string) { b.sinceKeys[since] = key })
	op := b.describe(id, rev)
	op["parameters"] = b.params(rev)
	responses := object{}
	for status, r := range rev.Responses {
		response := object{"description": responseDescription(r)}
		if r.Schema != nil {
			response["content"] = object{contentType(r.ContentType): object{"schema": b.enveloped(rev, status, r)}}
		}
		responses[status] = response
	}
	b.failures(responses, rev, errorResponseComponent)
	op["responses"] = responses
	return op
}

// enveloped is a response body as the gateway returns it: a JSON body is the
// data beside the platform's meta, and any other body is sent as the app
// wrote it.
func (b *builder) enveloped(rev *Revision, status string, r *Response) object {
	data := b.schema(r.Schema)
	if !isJSON(r.ContentType) {
		return data
	}
	meta := metaComponent
	if rev.Paginated && status == "200" {
		meta = pageMetaComponent
		b.paged = true
	}
	return object{"type": "object", "required": []string{"data", "meta"}, "properties": object{
		"data": data,
		"meta": object{"$ref": "#/components/schemas/" + meta},
	}}
}

// envelopeSchemas are the platform's envelope components, with PageMeta only
// when an operation is paginated.
func envelopeSchemas(paged bool) object {
	traceID := object{"type": "string", "description": "Quote it when asking the API's owner about this call."}
	schemas := object{
		metaComponent: object{"type": "object", "required": []string{"trace_id"}, "properties": object{"trace_id": traceID}},
		errorComponent: object{
			"type": "object", "required": []string{"type", "code", "message"},
			"properties": object{
				"type": errorTypeSchema, "code": object{"type": "string"}, "message": object{"type": "string"},
				"param": errorParamSchema, "errors": fieldErrorsSchema, "doc_url": errorDocSchema,
			},
		},
		errorResponseComponent: object{"type": "object", "required": []string{"error", "meta"}, "properties": object{
			"error": object{"$ref": "#/components/schemas/" + errorComponent},
			"meta":  object{"$ref": "#/components/schemas/" + metaComponent},
		}},
	}
	if paged {
		schemas[pageMetaComponent] = object{
			"type": "object", "required": []string{"trace_id", "has_more", "next_cursor"},
			"properties": object{
				"trace_id": traceID,
				"has_more": object{"type": "boolean", "description": "Whether a further page follows."},
				"next_cursor": object{"type": []string{"string", "null"},
					"description": "Pass as the cursor query parameter to fetch the next page. Null on the last page."},
			},
		}
	}
	return schemas
}

// annotations describe a schema without constraining its values, so they stay
// beside an anyOf that adds null.
var annotations = []string{"description", "deprecated", "default", "example"}

// orNull is out allowing null as well, in OpenAPI 3.1's form: a type array
// where out has one type, and otherwise an anyOf with the null type.
func orNull(out object) object {
	if t, ok := out["type"].(string); ok {
		out["type"] = []string{t, "null"}
		if values, closed := out["enum"].([]string); closed {
			out["enum"] = append(toAny(values), nil)
		}
		return out
	}
	core, outer := object{}, object{}
	for key, value := range out {
		if slices.Contains(annotations, key) {
			outer[key] = value
		} else {
			core[key] = value
		}
	}
	// A ref wrapped in allOf only to carry annotations needs no wrapper here.
	if all, ok := core["allOf"].([]any); ok && len(core) == 1 && len(all) == 1 {
		core, _ = all[0].(object)
	}
	outer["anyOf"] = []any{core, object{"type": "null"}}
	return outer
}

func toAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
