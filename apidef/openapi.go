package apidef

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type object = map[string]any

// Platform error codes, returned in the shared envelope by every operation.
const (
	CodeValidationFailed  = "validation_failed"
	CodeUnauthenticated   = "unauthenticated"
	CodePermissionDenied  = "permission_denied"
	CodeKeyReused         = "idempotency_key_reused"
	CodeRequestInProgress = "request_in_progress"
	CodeRateLimited       = "rate_limited"
	CodeBlocked           = "blocked"
	CodeUpstreamError     = "upstream_error"
	CodeUnavailable       = "service_unavailable"
	CodeVersionRetired    = "version_retired"
)

// Error types group error codes by what the caller should do about them.
const (
	// ErrorInvalidRequest is a request the caller can correct.
	ErrorInvalidRequest = "invalid_request"
	ErrorAuthentication = "authentication"
	ErrorPermission     = "permission"
	// ErrorConflict is a request that clashes with another using the same
	// idempotency key.
	ErrorConflict  = "conflict"
	ErrorRateLimit = "rate_limit"
	// ErrorOperation is an error code the operation declares, such as
	// offer_expired: the request was valid and the operation refused it.
	ErrorOperation = "operation"
	// ErrorPlatform is a failure of the platform or the app behind it.
	ErrorPlatform = "platform"
)

// errorTypes are the types of the platform's own error codes.
var errorTypes = map[string]string{
	CodeValidationFailed: ErrorInvalidRequest, CodeNotFound: ErrorInvalidRequest, CodeMethodNotAllowed: ErrorInvalidRequest, CodeVersionRetired: ErrorInvalidRequest,
	CodeUnauthenticated:  ErrorAuthentication,
	CodePermissionDenied: ErrorPermission, CodeBlocked: ErrorPermission,
	CodeKeyReused: ErrorConflict, CodeRequestInProgress: ErrorConflict,
	CodeRateLimited:   ErrorRateLimit,
	CodeUpstreamError: ErrorPlatform, CodeUnavailable: ErrorPlatform,
}

// Headers the platform owns on every app's API.
const (
	HeaderVersion        = "ob-api-version"
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderAppVersion tells an app which of its versions a gateway call was
	// made for: BackendCall.AppVersion.
	HeaderAppVersion = "ob-app-version"
)

// OpenAPI renders a set of revisions, one per operation ID, as an OpenAPI
// 3.0.3 document. version is the release name, or Latest.
func OpenAPI(title, version string, operations map[string]*Revision) ([]byte, error) {
	b := &builder{schemas: object{}, owners: map[string]string{pageComponent: platformOwner, errorComponent: platformOwner}}
	paths, err := b.paths(operations, b.operation)
	if err != nil {
		return nil, err
	}
	b.schemas[errorComponent] = object{
		"type": "object", "required": []string{"error"},
		"properties": object{"error": object{
			"type": "object", "required": []string{"type", "code", "message", "traceId"},
			"properties": object{
				"type":    errorTypeSchema,
				"code":    object{"type": "string"},
				"message": object{"type": "string"},
				"param":   errorParamSchema,
				"errors":  fieldErrorsSchema,
				"docUrl":  errorDocSchema,
				"traceId": object{"type": "string", "description": "Quote it when asking the API's owner about this call."},
			},
		}},
	}
	if b.paged {
		b.schemas[pageComponent] = pageSchema
	}
	return json.Marshal(object{
		"openapi":    "3.0.3",
		"info":       object{"title": title, "version": version},
		"paths":      paths,
		"components": object{"schemas": b.schemas, "parameters": platformParameters},
	})
}

// OpenAPI renders the release as an OpenAPI 3.0.3 document.
func (r *Release) OpenAPI(title string) ([]byte, error) {
	return OpenAPI(title, r.Version, r.Operations)
}

// Schemas of the error envelope's members that every format shares.
var (
	errorTypeSchema = object{"type": "string", "enum": []string{ErrorInvalidRequest, ErrorAuthentication, ErrorPermission, ErrorConflict, ErrorRateLimit, ErrorOperation, ErrorPlatform},
		"description": "What the caller should do: correct the request, authenticate, ask for access, wait for the other request, slow down, handle the operation's refusal, or retry later."}
	errorParamSchema  = object{"type": "string", "description": "The first request value at fault, such as body.email."}
	fieldErrorsSchema = object{"type": "array", "description": "Every request value at fault, for validation_failed.", "items": object{
		"type": "object", "required": []string{"param", "code", "message"},
		"properties": object{"param": object{"type": "string"}, "code": object{"type": "string", "enum": []string{FieldRequired, FieldUnknown, FieldInvalid}}, "message": object{"type": "string"}},
	}}
	errorDocSchema = object{"type": "string", "description": "Documentation of the code."}
)

var platformParameters = object{
	"ApiVersion": object{"name": HeaderVersion, "in": "header", "schema": object{"type": "string"},
		"description": "A release such as 2026-12. Defaults to the version the service account is pinned to."},
	"IdempotencyKey": object{"name": HeaderIdempotencyKey, "in": "header", "schema": object{"type": "string", "maxLength": 255},
		"description": "A retry carrying the same key within 24 hours receives the original response."},
}

type builder struct {
	schemas object
	owners  map[string]string // component name → digest of the model it holds, or platformOwner
	names   map[string]string // model name → component name, for the revision being rendered
	models  map[string]*Schema
	paged   bool // whether any operation returns a Page
	// typeArrays writes nullable as a type array, as OpenAPI 3.1 does.
	typeArrays bool
	// releaseOf names the first release holding each field, by eachSince's
	// key. Only OpenAPI 3.1 shows field versions, so only Compile sets it.
	releaseOf map[string]string
	// sinceKeys is eachSince's key for each since, by its address in the
	// revision being rendered.
	sinceKeys map[*string]string
}

// The platform's own components. platformOwner is never a model digest, so an
// app model named like one is published as Name.operationId.
const (
	pageComponent  = "Page"
	errorComponent = "Error"
	platformOwner  = "platform"
)

// pageSchema is the pagination envelope every list response extends.
var pageSchema = object{"type": "object", "required": []string{"hasMore", "nextCursor"}, "properties": object{
	"hasMore":    object{"type": "boolean", "description": "Whether a further page follows."},
	"nextCursor": object{"type": "string", "nullable": true, "description": "Pass as cursor to fetch the next page. Null on the last page."},
}}

// paths renders every operation still in the API, keyed by path and method.
func (b *builder) paths(operations map[string]*Revision, render func(string, *Revision) object) (object, error) {
	paths := object{}
	for _, id := range slices.Sorted(maps.Keys(operations)) {
		rev := operations[id]
		if rev == nil || rev.Removed {
			continue
		}
		item, _ := paths[rev.Path].(object)
		if item == nil {
			item = object{}
			paths[rev.Path] = item
		}
		method := strings.ToLower(rev.Method)
		if item[method] != nil {
			return nil, fmt.Errorf("%s: %s %s is declared twice", id, rev.Method, rev.Path)
		}
		item[method] = render(id, rev)
	}
	return paths, nil
}

// page wraps a list response's items in the Page envelope.
func (b *builder) page(items object) object {
	b.paged = true
	return object{"allOf": []any{
		object{"$ref": "#/components/schemas/" + pageComponent},
		object{"type": "object", "required": []string{"items"}, "properties": object{"items": items}},
	}}
}

// operation renders one revision as OpenAPI 3.0.3.
func (b *builder) operation(id string, rev *Revision) object {
	op := b.describe(id, rev)
	params := b.params(rev)
	if rev.Paginated {
		params = append(params,
			object{"name": ParamLimit, "in": InQuery, "schema": object{"type": "integer", "minimum": 1, "maximum": 1000, "default": 100}, "description": "Page size."},
			object{"name": ParamCursor, "in": InQuery, "schema": object{"type": "string"}, "description": "The nextCursor value from the previous page."})
	}
	op["parameters"] = params
	responses := object{}
	for status, r := range rev.Responses {
		response := object{"description": responseDescription(r)}
		if r.Schema != nil {
			schema := b.schema(r.Schema)
			if rev.Paginated && status == "200" {
				schema = b.page(schema)
			}
			response["content"] = object{contentType(r.ContentType): object{"schema": schema}}
		}
		responses[status] = response
	}
	b.failures(responses, rev, errorComponent)
	op["responses"] = responses
	return op
}

// describe publishes the revision's models and renders what every format
// says of an operation: its documentation, settings and request body.
func (b *builder) describe(id string, rev *Revision) object {
	b.publishModels(id, rev)
	op := object{"operationId": id}
	set := func(key string, value any, when bool) {
		if when {
			op[key] = value
		}
	}
	set("summary", rev.Summary, rev.Summary != "")
	set("description", rev.Description, rev.Description != "")
	set("tags", rev.Tags, len(rev.Tags) > 0)
	set("x-ob-permissions", rev.Permissions, len(rev.Permissions) > 0)
	if rev.RateLimit != nil {
		set("x-ob-rate-limit", rev.RateLimit.String(), true)
	}
	if rev.Deprecated != nil {
		op["deprecated"] = true
		set("x-deprecated-note", rev.Deprecated.Note, rev.Deprecated.Note != "")
	}
	if rev.Body != nil {
		op["requestBody"] = object{"required": rev.Body.Required, "content": object{contentType(rev.Body.ContentType): object{"schema": b.schema(&rev.Body.Schema)}}}
	}
	return op
}

// publishModels keeps each model's name as its component name; a model that
// differs from one already published under that name is published as
// Name.operationId.
func (b *builder) publishModels(id string, rev *Revision) {
	b.models, b.names = rev.Models, map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(rev.Models)) {
		digest := closureDigest(name, rev.Models)
		component := name
		if owner, taken := b.owners[name]; taken && owner != digest {
			component = name + "." + id
		}
		b.owners[component] = digest
		b.names[name] = component
	}
	for name, component := range b.names {
		b.schemas[component] = b.schema(rev.Models[name])
	}
}

// dedupes reports whether the platform applies Idempotency-Key to rev.
func dedupes(rev *Revision) bool { return IsWrite(rev.Method) && !rev.NoDedupe }

// params are the platform's headers followed by the declared parameters.
func (b *builder) params(rev *Revision) []any {
	params := []any{object{"$ref": "#/components/parameters/ApiVersion"}}
	if dedupes(rev) {
		params = append(params, object{"$ref": "#/components/parameters/IdempotencyKey"})
	}
	for _, p := range rev.Params {
		param := object{"name": p.Name, "in": p.In, "schema": b.schema(&p.Schema)}
		if p.Required {
			param["required"] = true
		}
		if p.Description != "" {
			param["description"] = p.Description
		}
		if p.Deprecated != nil {
			param["deprecated"] = true
		}
		params = append(params, b.introduced(param, &p.Since))
	}
	return params
}

func responseDescription(r *Response) string {
	if r.Description == "" {
		return "Success"
	}
	return r.Description
}

// failures adds the platform's error responses and the declared errors, each
// the component named envelope.
func (b *builder) failures(responses object, rev *Revision, envelope string) {
	failures := map[int][]string{
		400: {CodeValidationFailed}, 401: {CodeUnauthenticated}, 403: {CodePermissionDenied, CodeBlocked},
		429: {CodeRateLimited}, 502: {CodeUpstreamError}, 503: {CodeUnavailable},
	}
	if dedupes(rev) {
		failures[409] = []string{CodeKeyReused, CodeRequestInProgress}
	}
	for _, e := range rev.Errors {
		failures[e.Status] = append(failures[e.Status], e.Code)
	}
	for status, codes := range failures {
		slices.Sort(codes)
		responses[strconv.Itoa(status)] = object{
			"description":   "Error: " + strings.Join(codes, ", "),
			"x-error-codes": codes,
			"content":       object{"application/json": object{"schema": object{"$ref": "#/components/schemas/" + envelope}}},
		}
	}
}

func (b *builder) schema(s *Schema) object {
	out := object{}
	// note is what the type promises a caller, after the description.
	var note string
	bounds := func(low, high string) {
		if s.Min != nil {
			out[low] = *s.Min
		}
		if s.Max != nil {
			out[high] = *s.Max
		}
	}
	text := func(format, pattern string) {
		out["type"] = "string"
		if format != "" {
			out["format"] = format
		}
		if pattern != "" {
			out["pattern"] = pattern
		}
	}
	switch s.Type {
	case TypeRef:
		ref := object{"$ref": "#/components/schemas/" + b.names[s.Ref]}
		if s.Description == "" && !s.Nullable && s.Deprecated == nil {
			return ref
		}
		// OpenAPI 3.0 ignores keywords beside $ref.
		out["allOf"] = []any{ref}
	case TypeString:
		text("", s.Pattern)
		bounds("minLength", "maxLength")
	case TypeInteger, TypeNumber:
		out["type"] = s.Type
		bounds("minimum", "maximum")
		b.exclusiveBounds(out, s)
		if s.MultipleOf != nil {
			out["multipleOf"] = *s.MultipleOf
		}
	case TypeBoolean:
		out["type"] = "boolean"
	case TypeBinary:
		text("binary", "")
	case TypeEnum:
		out["type"] = "string"
		values := make([]string, len(s.Enum))
		var notes []object
		for i, v := range s.Enum {
			values[i] = v.Value
			if v.Description != "" || v.Deprecated != nil {
				note := object{"value": v.Value}
				if v.Description != "" {
					note["description"] = v.Description
				}
				if v.Deprecated != nil {
					note["deprecated"] = true
				}
				notes = append(notes, note)
			}
		}
		if s.Open {
			// Clients generate closed types from enum, so an open enum lists
			// its values as known, not as the only ones.
			out["x-extensible-enum"] = values
			note = "New values may be added: accept a value not listed here."
		} else {
			out["enum"] = values
		}
		if notes != nil {
			out["x-enum-values"] = notes
		}
	case TypeObject:
		out["type"] = "object"
		properties := object{}
		var required []string
		for _, f := range s.Fields {
			properties[f.Name] = b.introduced(b.schema(&f.Schema), &f.Since)
			if f.Required {
				required = append(required, f.Name)
			}
		}
		if len(properties) > 0 {
			out["properties"] = properties
		}
		if required != nil {
			out["required"] = required
		}
		if s.Keyed != "" {
			out["x-keyed-by"] = s.Keyed
		}
	case TypeArray:
		out["type"] = "array"
		out["items"] = b.items(s)
		bounds("minItems", "maxItems")
		if s.Unique {
			out["uniqueItems"] = true
		}
	case TypeMap:
		out["type"] = "object"
		out["additionalProperties"] = b.items(s)
		bounds("minProperties", "maxProperties")
	case TypeMetadata:
		out["type"] = "object"
		out["maxProperties"] = MetadataKeys
		out["propertyNames"] = object{"minLength": 1, "maxLength": MetadataKeyLength, "pattern": `^[^\[\]]+$`}
		out["additionalProperties"] = object{"type": "string", "maxLength": MetadataValueLength}
		note = "Your own key-value pairs. Send a key with an empty value to remove it."
	case TypeOneOf:
		var variants []any
		for _, name := range slices.Sorted(maps.Keys(s.Variants)) {
			variants = append(variants, b.schema(s.Variants[name]))
		}
		out["oneOf"] = variants
		out["discriminator"] = object{"propertyName": s.Discriminator}
	case TypeID:
		text("", "")
	case TypeTimestamp:
		text("date-time", "")
	case TypeDate:
		text("date", "")
	case TypeDuration:
		text("duration", "")
	case TypeCurrency:
		text("", "^[A-Z]{3}$")
	case TypeCountry:
		text("", "^[A-Z]{2}$")
	case TypeLanguage:
		text("", "")
	case TypeMoney:
		out["type"] = "object"
		out["required"] = []string{"amount", "currency"}
		out["properties"] = object{
			"amount":   object{"type": "integer", "description": "Amount in the currency's minor units."},
			"currency": object{"type": "string", "pattern": "^[A-Z]{3}$"},
		}
	}
	if !slices.Contains([]string{TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeEnum, TypeObject, TypeArray, TypeMap, TypeRef, TypeOneOf, TypeBinary}, s.Type) {
		out["x-openbyte-type"] = s.Type
	}
	if description := strings.TrimSpace(s.Description + " " + note); description != "" {
		out["description"] = description
	}
	if s.Deprecated != nil {
		out["deprecated"] = true
	}
	if len(s.Default) > 0 {
		out["default"] = s.Default
	}
	if len(s.Example) > 0 {
		out["example"] = s.Example
	}
	switch {
	case !s.Nullable:
	case b.typeArrays:
		out = orNull(out)
	default:
		out["nullable"] = true
	}
	return out
}

// exclusiveBounds writes a number's exclusive bounds: as numbers in OpenAPI
// 3.1, and in 3.0 as the bound with exclusiveMinimum or exclusiveMaximum
// true. Validation keeps an exclusive bound from sharing a side with an
// inclusive one.
func (b *builder) exclusiveBounds(out object, s *Schema) {
	for _, bound := range []struct {
		value      *float64
		key, plain string
	}{{s.ExclusiveMin, "exclusiveMinimum", "minimum"}, {s.ExclusiveMax, "exclusiveMaximum", "maximum"}} {
		switch {
		case bound.value == nil:
		case b.typeArrays:
			out[bound.key] = *bound.value
		default:
			out[bound.plain], out[bound.key] = *bound.value, true
		}
	}
}

func (b *builder) items(s *Schema) object {
	if s.Items == nil {
		return object{}
	}
	return b.schema(s.Items)
}

// closureDigest fingerprints a model together with every model it refers to.
// Two revisions can share a component name only when this matches.
func closureDigest(name string, models map[string]*Schema) string {
	closure := map[string]*Schema{}
	var collect func(string)
	collect = func(name string) {
		model := models[name]
		if model == nil || closure[name] != nil {
			return
		}
		closure[name] = model
		walk(model, func(s *Schema) {
			if s.Type == TypeRef {
				collect(s.Ref)
			}
		})
	}
	collect(name)
	raw, _ := json.Marshal(closure)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Digest fingerprints the contract, including its documentation.
func (c *Contract) Digest() string {
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
