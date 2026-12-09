package apidef

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// formatTypes are the string formats that are platform types of their own.
var formatTypes = map[string]string{
	"id": TypeID, "date-time": TypeTimestamp, "date": TypeDate,
	"currency": TypeCurrency, "country": TypeCountry, "language": TypeLanguage,
}

// unusedModel refuses a model no operation uses, given its name.
const unusedModel = "model %s: no operation uses it; use it or remove it"

// errorLine is one error code of a 4xx response's description: `code`: text.
var errorLine = regexp.MustCompile("^`([^`]+)`: (.+)$")

const (
	componentSchemasAt   = "#/components/schemas"
	componentSchemas     = componentSchemasAt + "/"
	componentResponsesAt = "#/components/responses"
	componentResponses   = componentResponsesAt + "/"
	// platformErrorName is platform.yaml's Error model.
	platformErrorName = "Error"
	platformErrorRef  = componentSchemas + platformErrorName
)

// operationKeys are the keys of a path item that hold its operations.
var operationKeys = func() []string {
	keys := make([]string, len(methods))
	for i, m := range methods {
		keys[i] = strings.ToLower(m)
	}
	return keys
}()

// converter turns a served OpenAPI document, as JSON values, into the API,
// refusing what has no place in it.
type converter struct {
	models, responses map[string]any
	// converted are the models converted, by name.
	converted map[string]*Schema
	since     string
	errs      problems
	// expanding are the variants whose fields are being copied in, which a
	// variant within them may not name again.
	expanding map[string]bool
	// pages are the models used as a page, which the definition writes in
	// place.
	pages map[string]bool
	// variants are the models used as a oneOf's variant, which the
	// definition writes in place.
	variants map[string]bool
	// values counts the values the definition holds once its variants and
	// shared responses are written out, each use in full, up to maxValues.
	values int
	// costs are each model's and shared response's valueCost, by $ref.
	costs map[string]int
	// depth is how deep the schema being converted nests.
	depth int
}

// maxConvertDepth bounds how deep a schema nests, variants included, far
// past any an API declares.
const maxConvertDepth = 64

// overBudget reports whether the budget is spent, so no more of the
// definition is written out or counted.
func (c *converter) overBudget() bool { return c.values > maxValues }

// costOf is the valueCost of the model or shared response ref names.
func (c *converter) costOf(ref string, v any) int {
	cost, ok := c.costs[ref]
	if !ok {
		cost = valueCost(v)
		c.costs[ref] = cost
	}
	return cost
}

// spend counts n more values, and reports whether the definition is still
// within maxValues; past it, it fails once.
func (c *converter) spend(at string, n int) bool {
	over := c.overBudget()
	c.values += n
	if c.overBudget() && !over {
		c.fail(at, "the definition is too large: more than %d values once its variants and shared responses are written out", maxValues)
	}
	return !c.overBudget()
}

// spendOn spends what one more use of the model or shared response ref
// names costs. Once the budget is spent it counts nothing more, so a model
// used many times is walked at most once.
func (c *converter) spendOn(at, ref string, v any) bool {
	return !c.overBudget() && c.spend(at, c.costOf(ref, v))
}

// valueCost is what v costs the budget: one for each value it holds, and one
// for each stringBytes of each string, keys included, as a long string is
// copied or scanned on each use. It stops counting once past maxValues.
func valueCost(v any) int {
	cost := 0
	var walk func(v any)
	walk = func(v any) {
		if cost > maxValues {
			return
		}
		cost++
		switch t := v.(type) {
		case string:
			cost += len(t) / stringBytes
		case map[string]any:
			for k, item := range t {
				cost += len(k) / stringBytes
				walk(item)
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(v)
	return cost
}

// stringBytes is the length of string that costs as much as a value.
const stringBytes = 64

// maxValues bounds the values a document is written out to, as valueCost
// counts them. A document costs its own values once; only a variant or
// shared response used again costs more, so a document built to multiply
// its work is refused.
const maxValues = 250000

func (c *converter) fail(at, format string, args ...any) {
	c.errs.add(fmt.Errorf("%s: %s", shownAt(at), fmt.Sprintf(format, args...)))
}

// docsExtension reports whether k is an x- key for the docs alone, which the
// definition leaves out.
func docsExtension(k string) bool {
	return strings.HasPrefix(k, "x-") && !strings.HasPrefix(k, "x-ob-")
}

// allowKeys refuses each key of m that allowed doesn't name, apart from x-
// keys for the docs.
func (c *converter) allowKeys(at string, m map[string]any, allowed ...string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !docsExtension(k) && !slices.Contains(allowed, k) {
			c.fail(at, "%s is not supported here", k)
		}
	}
}

func (c *converter) object(at string, v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		c.fail(at, "must be an object")
	}
	return m
}

func (c *converter) list(at string, v any) []any {
	if v == nil {
		return nil
	}
	l, ok := v.([]any)
	if !ok {
		c.fail(at, "must be a list")
	}
	return l
}

func (c *converter) text(at string, v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		c.fail(at, "must be a string")
	}
	return s
}

func (c *converter) flag(at string, v any) bool {
	if v == nil {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		c.fail(at, "must be true or false")
	}
	return b
}

func (c *converter) number(at string, v any) *float64 {
	if v == nil {
		return nil
	}
	if n, ok := v.(json.Number); ok {
		if f, err := n.Float64(); err == nil {
			return &f
		}
	}
	c.fail(at, "must be a number")
	return nil
}

func (c *converter) texts(at string, v any) []string {
	items := c.list(at, v)
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = c.text(fmt.Sprintf("%s/%d", at, i), item)
	}
	return out
}

func (c *converter) raw(at string, v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		c.fail(at, "%v", err)
	}
	return raw
}

// convertOpenAPI converts a served document. Each field and param is given
// info.version as its since.
func convertOpenAPI(doc map[string]any) (*API, error) {
	c := &converter{expanding: map[string]bool{}, pages: map[string]bool{}, variants: map[string]bool{}, costs: map[string]int{}}
	c.allowKeys("#", doc, "openapi", "info", "servers", "paths", "components")
	info := c.object("#/info", doc["info"])
	c.allowKeys("#/info", info, "title", "version", BuiltKey)
	api := &API{
		Format: FormatAPI, Title: c.text("#/info/title", info["title"]),
		AppVersion: c.text("#/info/version", info["version"]), BasePath: c.basePath(doc["servers"]),
		Built:      Date(c.text("#/info/"+BuiltKey, info[BuiltKey])),
		Operations: map[string]*Endpoint{},
	}
	if api.Built != "" && !api.Built.Valid() {
		c.fail("#/info/"+BuiltKey, "is the day the app was built, YYYY-MM-DD")
	}
	c.since = api.AppVersion
	if !c.spend("#", valueCost(doc)) {
		return nil, c.errs.err()
	}
	api.Models = c.convertModels(doc["components"])
	paths := c.object("#/paths", doc["paths"])
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		c.pathItem(api, p, c.object("#/paths/"+escapePointer(p), paths[p]))
	}
	c.keepServedModels(api)
	if err := c.errs.err(); err != nil {
		return nil, err
	}
	return api, nil
}

// keepServedModels keeps the models the operations use, which the platform
// validates. Of the rest, the page wrappers are served as their items, the
// variants inside the oneOfs that hold them, and the platform's Error is a
// 4xx response's content alone; any other model no operation uses is
// refused, as nothing would check it.
func (c *converter) keepServedModels(api *API) {
	used := servedModelUse(api)
	if where, ok := used[platformErrorName]; ok {
		c.fail(where, "uses the platform's Error, which is only the content of a 4xx response")
	}
	for _, name := range slices.Sorted(maps.Keys(api.Models)) {
		if _, ok := used[name]; !ok && name != platformErrorName && !c.pages[name] && !c.variants[name] {
			c.fail(componentSchemas+name, unusedModel, name)
		}
	}
	maps.DeleteFunc(api.Models, func(name string, _ *Schema) bool {
		_, ok := used[name]
		return !ok
	})
}

// servedModelUse are the models the operations use, directly or through other
// models, each with where it is first used.
func servedModelUse(api *API) map[string]string {
	used := map[string]string{}
	var visit func(where string, s *Schema)
	visit = func(where string, s *Schema) {
		if s == nil {
			return
		}
		if _, seen := used[s.Ref]; s.Type == TypeRef && !seen {
			used[s.Ref] = where
			visit("model "+s.Ref, api.Models[s.Ref])
		}
		for _, f := range s.Fields {
			visit(where, &f.Schema)
		}
		visit(where, s.Items)
		for _, v := range s.Variants {
			visit(where, v)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(api.Operations)) {
		e := api.Operations[id]
		for _, p := range e.Params {
			visit(id+" params."+p.Name, &p.Schema)
		}
		if e.Body != nil {
			visit(id+" body", &e.Body.Schema)
		}
		for _, status := range slices.Sorted(maps.Keys(e.Responses)) {
			visit(id+" response."+status, e.Responses[status].Schema)
		}
	}
	return used
}

func orEmpty(v any) any {
	if v == nil {
		return map[string]any{}
	}
	return v
}

// convertModels converts components.schemas, the models by name.
func (c *converter) convertModels(v any) map[string]*Schema {
	components := c.object("#/components", orEmpty(v))
	c.allowKeys("#/components", components, "schemas", "responses")
	c.models = c.object(componentSchemasAt, orEmpty(components["schemas"]))
	c.responses = c.object(componentResponsesAt, orEmpty(components["responses"]))
	for _, name := range slices.Sorted(maps.Keys(c.responses)) {
		if !modelName.MatchString(name) {
			c.fail(componentResponses+name, "shared response names are PascalCase")
		}
	}
	models := map[string]*Schema{}
	for _, name := range slices.Sorted(maps.Keys(c.models)) {
		if !modelName.MatchString(name) {
			c.fail(componentSchemas+name, "model names are PascalCase")
		}
		s := c.schema(componentSchemas+name, c.models[name])
		models[name] = &s
	}
	c.converted = models
	return models
}

// basePath is servers[0].url: the one server, the app's mount prefix.
func (c *converter) basePath(v any) string {
	servers, ok := v.([]any)
	if !ok || len(servers) != 1 {
		c.fail("#/servers", "name one server, whose url is where the app mounts its endpoints: [{url: /api}]")
		return ""
	}
	server := c.object("#/servers/0", servers[0])
	c.allowKeys("#/servers/0", server, "url")
	return c.text("#/servers/0/url", server["url"])
}

func (c *converter) pathItem(api *API, p string, item map[string]any) {
	at := "#/paths/" + escapePointer(p)
	c.allowKeys(at, item, operationKeys...)
	for i, key := range operationKeys {
		op, ok := item[key]
		if !ok {
			continue
		}
		opAt := at + "/" + key
		id, e := c.operation(opAt, methods[i], p, c.object(opAt, op))
		if api.Operations[id] != nil {
			c.fail(opAt, "operationId %s is used twice", id)
			continue
		}
		api.Operations[id] = e
	}
}

func (c *converter) operation(at, method, p string, op map[string]any) (string, *Endpoint) {
	c.allowKeys(at, op, append([]string{"operationId", "summary", "description", "tags", "deprecated", "parameters", "requestBody", "responses"}, OpenAPIExtensions...)...)
	e := &Endpoint{
		Contract: Contract{
			Method: method, Path: p,
			Summary: c.text(at+"/summary", op["summary"]), Description: c.text(at+"/description", op["description"]),
			Paginated: c.flag(at+"/x-ob-paginated", op["x-ob-paginated"]),
		},
		Permissions: c.texts(at+"/x-ob-permissions", op["x-ob-permissions"]),
	}
	if tags := c.texts(at+"/tags", op["tags"]); len(tags) > 0 {
		e.Resource = tags[0]
	}
	if c.flag(at+"/deprecated", op["deprecated"]) {
		e.Deprecated = &Deprecation{}
	}
	for i, raw := range c.list(at+"/parameters", op["parameters"]) {
		paramAt := fmt.Sprintf("%s/parameters/%d", at, i)
		e.Params = append(e.Params, c.param(paramAt, c.object(paramAt, raw)))
	}
	if body, ok := op["requestBody"]; ok {
		e.Body = c.body(at+"/requestBody", c.object(at+"/requestBody", body))
	}
	e.Responses, e.Errors = c.convertResponses(at+"/responses", c.object(at+"/responses", op["responses"]), e.Paginated)
	id := c.text(at+"/operationId", op["operationId"])
	if id == "" {
		c.fail(at, "needs an operationId")
	}
	return id, e
}

func (c *converter) param(at string, p map[string]any) *Param {
	c.allowKeys(at, p, "name", "in", "required", "description", "deprecated", "schema")
	param := &Param{
		Name: c.text(at+"/name", p["name"]), In: c.text(at+"/in", p["in"]),
		Required: c.flag(at+"/required", p["required"]), Since: c.since,
		Schema: c.schema(at+"/schema", p["schema"]),
	}
	c.describe(at, &param.Schema, p)
	if param.Required && len(param.Default) > 0 {
		c.fail(at, "a required param has no default; make it optional or drop the default")
	}
	return param
}

func (c *converter) body(at string, b map[string]any) *Body {
	c.allowKeys(at, b, "required", "description", "content")
	body := &Body{Required: c.flag(at+"/required", b["required"])}
	if s := c.content(at+"/content", b["content"]); s != nil {
		body.Schema = *s
	} else {
		c.fail(at, "needs content: {application/json: {schema: …}}")
	}
	c.describe(at, &body.Schema, b)
	return body
}

// describe sets the description and deprecation a param or body carries
// beside its schema; the schema may carry them instead, not as well.
func (c *converter) describe(at string, s *Schema, owner map[string]any) {
	if d := c.text(at+"/description", owner["description"]); d != "" {
		if s.Description != "" {
			c.fail(at, "description is set here and on the schema; keep one")
		}
		s.Description = d
	}
	if c.flag(at+"/deprecated", owner["deprecated"]) {
		s.Deprecated = &Deprecation{}
	}
}

// content is the application/json schema of a body or response, or nil when
// it has none.
func (c *converter) content(at string, v any) *Schema {
	if v == nil {
		return nil
	}
	content := c.object(at, v)
	c.allowKeys(at, content, "application/json")
	if content["application/json"] == nil {
		return nil
	}
	media := c.object(at+"/application~1json", content["application/json"])
	c.allowKeys(at+"/application~1json", media, "schema")
	s := c.schema(at+"/application~1json/schema", media["schema"])
	return &s
}

// convertResponses splits an operation's responses into its successes and
// its errors. A paginated operation's 200 is its page, written as the array
// of items.
func (c *converter) convertResponses(at string, rs map[string]any, paginated bool) (map[string]*Response, []*ErrorCode) {
	out := map[string]*Response{}
	var errs []*ErrorCode
	for _, status := range slices.Sorted(maps.Keys(rs)) {
		rAt, r := c.response(at+"/"+status, rs[status])
		if r == nil {
			continue
		}
		c.allowKeys(rAt, r, "description", "content")
		description := c.text(rAt+"/description", r["description"])
		switch {
		case strings.HasPrefix(status, "4"):
			c.errorContent(rAt+"/content", r["content"])
			errs = append(errs, c.errorCodes(rAt, status, description)...)
		case status == "200" && paginated:
			out[status] = &Response{Description: description, Schema: c.pageItems(rAt+"/content", r["content"])}
		default:
			out[status] = &Response{Description: description, Schema: c.content(rAt+"/content", r["content"])}
		}
	}
	return out, errs
}

// response is a response, or the shared response its $ref names, with
// where it is written; nil when the $ref names none.
func (c *converter) response(at string, v any) (string, map[string]any) {
	r := c.object(at, v)
	ref, isRef := r["$ref"]
	if !isRef {
		return at, r
	}
	c.allowKeys(at, r, "$ref")
	name, found := strings.CutPrefix(c.text(at+"/$ref", ref), componentResponses)
	if !found || c.responses[name] == nil {
		c.fail(at+"/$ref", "names no shared response")
		return at, nil
	}
	if !c.spendOn(at, componentResponses+name, c.responses[name]) {
		return at, nil
	}
	return componentResponses + name, c.object(componentResponses+name, c.responses[name])
}

// errorContent checks a 4xx response's content: none, or the platform's
// Error, which is the body every failure has.
func (c *converter) errorContent(at string, v any) {
	if v == nil {
		return
	}
	content := c.object(at, v)
	media, _ := content["application/json"].(map[string]any)
	schema, _ := media["schema"].(map[string]any)
	if len(content) != 1 || len(media) != 1 || len(schema) != 1 || schema["$ref"] != platformErrorRef {
		c.fail(at, "a 4xx response's content is the platform's Error: {application/json: {schema: {$ref: '%s'}}}", platformErrorRef)
	}
}

// pageItems reads a paginated operation's page, an object of items and
// next_cursor, as the array of items the definition declares.
func (c *converter) pageItems(at string, content any) *Schema {
	page := c.content(at, content)
	if page == nil {
		c.fail(at, "a paginated operation returns a page")
		return nil
	}
	if page.Type == TypeRef {
		c.pages[page.Ref] = true
		at = componentSchemas + page.Ref
		// ref has refused a page that names no model.
		if page = c.converted[page.Ref]; page == nil {
			return nil
		}
	}
	items, cursor := page.Field("items"), page.Field("next_cursor")
	switch {
	case page.Type != TypeObject || len(page.Fields) != 2 || items == nil || cursor == nil:
		c.fail(at, "a page is an object of exactly items and next_cursor")
	case items.Type != TypeArray || !items.Required:
		c.fail(at+"/properties/items", "a page's items are a required array")
	case cursor.Type != TypeString || cursor.Required:
		c.fail(at+"/properties/next_cursor", "a page's next_cursor is an optional string")
	default:
		return &items.Schema
	}
	return nil
}

// errorCodes are the `code`: text lines of a 4xx response's description.
func (c *converter) errorCodes(at, status, description string) []*ErrorCode {
	code, err := strconv.Atoi(status)
	if err != nil || len(status) != 3 {
		c.fail(at, "a 4xx response is keyed by its status")
	}
	lines := strings.Split(strings.TrimRight(description, "\n"), "\n")
	if !c.spend(at, len(lines)) {
		return nil
	}
	var out []*ErrorCode
	for _, line := range lines {
		m := errorLine.FindStringSubmatch(line)
		if m == nil {
			c.fail(at+"/description", "list each error code on its own line, as `code`: when it is returned; %q is not one", shown(line))
			continue
		}
		out = append(out, &ErrorCode{Code: m[1], Status: code, Description: m[2]})
	}
	return out
}

// schema converts a schema; fields are given the converter's since.
func (c *converter) schema(at string, v any) Schema {
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxConvertDepth {
		if c.depth == maxConvertDepth+1 {
			c.fail(at, "a schema nests more than %d deep", maxConvertDepth)
		}
		return Schema{}
	}
	// A schema's location is copied into each of its keywords' locations,
	// so a long one costs as a long string does.
	if !c.spend(at, len(at)/stringBytes) {
		return Schema{}
	}
	m := c.object(at, v)
	if _, ok := m["$ref"]; ok {
		return c.ref(at, m)
	}
	if _, ok := m["oneOf"]; ok {
		return c.oneOf(at, m)
	}
	s := Schema{Description: c.text(at+"/description", m["description"])}
	annotations := []string{"type", "description", "deprecated", "default", "examples"}
	switch typ := c.typeOf(at, m["type"], &s); typ {
	case "string":
		c.allowKeys(at, m, append(annotations, "format", "enum", "x-enum-descriptions", "minLength", "maxLength", "pattern")...)
		c.stringSchema(at, m, &s)
	case "integer", "number":
		c.allowKeys(at, m, append(annotations, "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf")...)
		c.numberSchema(at, typ, m, &s)
	case "boolean":
		c.allowKeys(at, m, annotations...)
		s.Type = typ
	case "array":
		c.allowKeys(at, m, append(annotations, "items", "minItems", "maxItems", "uniqueItems")...)
		c.arraySchema(at, m, &s)
	case "object":
		c.allowKeys(at, m, append(annotations, "properties", "required", "additionalProperties")...)
		c.objectSchema(at, m, &s)
	}
	c.annotate(at, m, &s)
	return s
}

func (c *converter) ref(at string, m map[string]any) Schema {
	c.allowKeys(at, m, "$ref", "description")
	name, found := strings.CutPrefix(c.text(at+"/$ref", m["$ref"]), componentSchemas)
	if !found || c.models[name] == nil {
		c.fail(at+"/$ref", "names no model")
	}
	return Schema{Type: TypeRef, Ref: name, Description: c.text(at+"/description", m["description"])}
}

// annotate sets what any typed schema may carry: deprecation, a default and
// one example.
func (c *converter) annotate(at string, m map[string]any, s *Schema) {
	if c.flag(at+"/deprecated", m["deprecated"]) {
		s.Deprecated = &Deprecation{}
	}
	if d, ok := m["default"]; ok {
		s.Default = c.raw(at+"/default", d)
	}
	if examples := c.list(at+"/examples", m["examples"]); examples != nil {
		if len(examples) != 1 {
			c.fail(at+"/examples", "give one example")
		} else {
			s.Example = c.raw(at+"/examples/0", examples[0])
		}
	}
}

// typeOf reads type: one type, or [type, "null"] for a nullable one.
func (c *converter) typeOf(at string, v any, s *Schema) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var types []string
		for _, item := range t {
			if name := c.text(at+"/type", item); name == "null" {
				s.Nullable = true
			} else {
				types = append(types, name)
			}
		}
		if len(types) == 1 && s.Nullable {
			return types[0]
		}
	}
	c.fail(at+"/type", "name one type, or one type and \"null\"")
	return ""
}

func (c *converter) numberSchema(at, typ string, m map[string]any, s *Schema) {
	s.Type = typ
	s.Min, s.Max = c.number(at+"/minimum", m["minimum"]), c.number(at+"/maximum", m["maximum"])
	s.ExclusiveMin, s.ExclusiveMax = c.number(at+"/exclusiveMinimum", m["exclusiveMinimum"]), c.number(at+"/exclusiveMaximum", m["exclusiveMaximum"])
	s.MultipleOf = c.number(at+"/multipleOf", m["multipleOf"])
}

func (c *converter) arraySchema(at string, m map[string]any, s *Schema) {
	s.Type = TypeArray
	items := c.schema(at+"/items", m["items"])
	s.Items = &items
	s.Min, s.Max = c.number(at+"/minItems", m["minItems"]), c.number(at+"/maxItems", m["maxItems"])
	s.Unique = c.flag(at+"/uniqueItems", m["uniqueItems"])
}

func (c *converter) stringSchema(at string, m map[string]any, s *Schema) {
	s.Type = TypeString
	s.Pattern = c.text(at+"/pattern", m["pattern"])
	s.Min, s.Max = c.number(at+"/minLength", m["minLength"]), c.number(at+"/maxLength", m["maxLength"])
	format := c.text(at+"/format", m["format"])
	switch {
	case formatTypes[format] != "":
		s.Type = formatTypes[format]
	case format != "":
		s.Format = format
	}
	values, isEnum := m["enum"]
	if !isEnum {
		if _, ok := m["x-enum-descriptions"]; ok {
			c.fail(at+"/x-enum-descriptions", "describes the values of an enum, which this is not")
		}
		return
	}
	if format != "" {
		c.fail(at+"/format", "an enum's values are its format")
	}
	c.enumSchema(at, values, m["x-enum-descriptions"], s)
}

// enumSchema reads an enum's values and their x-enum-descriptions.
func (c *converter) enumSchema(at string, values, described any, s *Schema) {
	s.Type = TypeEnum
	descriptions := c.object(at+"/x-enum-descriptions", orEmpty(described))
	listed := c.texts(at+"/enum", values)
	isListed := map[string]bool{}
	for _, value := range listed {
		isListed[value] = true
		s.Enum = append(s.Enum, &EnumValue{Value: value, Description: c.text(at+"/x-enum-descriptions/"+escapePointer(value), descriptions[value])})
	}
	for _, value := range slices.Sorted(maps.Keys(descriptions)) {
		if !isListed[value] {
			c.fail(at+"/x-enum-descriptions/"+escapePointer(value), "describes no value of the enum")
		}
	}
}

// objectSchema reads an object's fields, in name order, or a map's values.
func (c *converter) objectSchema(at string, m map[string]any, s *Schema) {
	s.Type = TypeObject
	properties := c.object(at+"/properties", orEmpty(m["properties"]))
	switch extra := m["additionalProperties"].(type) {
	case nil:
	case bool:
		if extra {
			c.fail(at+"/additionalProperties", "an object is closed; give a map its value schema")
		}
	default:
		if len(properties) > 0 {
			c.fail(at+"/additionalProperties", "a map has no properties")
		}
		s.Type = TypeMap
		items := c.schema(at+"/additionalProperties", extra)
		s.Items = &items
		return
	}
	required := map[string]bool{}
	for _, name := range c.texts(at+"/required", m["required"]) {
		required[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(required)) {
		if _, ok := properties[name]; !ok {
			c.fail(at+"/required", "%s is not a property", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		if c.overBudget() {
			break
		}
		fieldAt := at + "/properties/" + escapePointer(name)
		f := &Field{Name: name, Required: required[name], Since: c.since}
		f.Schema = c.schema(fieldAt, properties[name])
		if f.Required && len(f.Default) > 0 {
			c.fail(fieldAt, "a required field has no default; make it optional or drop the default")
		}
		s.Fields = append(s.Fields, f)
	}
}

// oneOf reads variants chosen by a discriminator. Each variant is an object
// model whose fields are copied in.
func (c *converter) oneOf(at string, m map[string]any) Schema {
	c.allowKeys(at, m, "oneOf", "discriminator", "description")
	s := Schema{Type: TypeOneOf, Description: c.text(at+"/description", m["description"]), Variants: map[string]*Schema{}}
	d, ok := m["discriminator"].(map[string]any)
	if !ok {
		c.fail(at, "oneOf needs a discriminator, with propertyName and mapping")
		return s
	}
	c.allowKeys(at+"/discriminator", d, "propertyName", "mapping")
	s.Discriminator = c.text(at+"/discriminator/propertyName", d["propertyName"])
	mapping := c.object(at+"/discriminator/mapping", orEmpty(d["mapping"]))
	refs, listed := c.oneOfRefs(at, m["oneOf"])
	var mapped []string
	for _, value := range slices.Sorted(maps.Keys(mapping)) {
		mapped = append(mapped, c.text(at+"/discriminator/mapping/"+escapePointer(value), mapping[value]))
		if variant := c.variant(at+"/discriminator/mapping/"+escapePointer(value), mapping[value], listed); variant != nil {
			s.Variants[value] = variant
		}
	}
	slices.Sort(mapped)
	if !slices.Equal(mapped, slices.Sorted(slices.Values(refs))) {
		c.fail(at+"/discriminator/mapping", "maps each discriminator value to one of the oneOf's models, $refs alike")
	}
	return s
}

// oneOfRefs are the $refs a oneOf lists, each once.
func (c *converter) oneOfRefs(at string, v any) ([]string, map[string]bool) {
	var refs []string
	listed := map[string]bool{}
	for i, item := range c.list(at+"/oneOf", v) {
		itemAt := fmt.Sprintf("%s/oneOf/%d", at, i)
		ref, _ := c.object(itemAt, item)["$ref"].(string)
		if ref != "" && listed[ref] {
			c.fail(itemAt, "lists %q twice", shown(ref))
		}
		refs, listed[ref] = append(refs, ref), true
	}
	return refs, listed
}

// variant is the object model a discriminator value maps to, among refs.
func (c *converter) variant(at string, v any, listed map[string]bool) *Schema {
	ref := c.text(at, v)
	name, found := strings.CutPrefix(ref, componentSchemas)
	model, isModel := c.models[name].(map[string]any)
	switch {
	case !found || !listed[ref] || !isModel:
		c.fail(at, "names %q, which is not one of the oneOf's models", shown(ref))
		return nil
	case model["oneOf"] != nil:
		c.fail(at, "names %s, a oneOf; a variant is an object model", name)
		return nil
	case c.expanding[name]:
		c.fail(at, "names %s, which contains itself through a oneOf; a variant cannot nest itself", name)
		return nil
	}
	c.expanding[name] = true
	defer delete(c.expanding, name)
	c.variants[name] = true
	if !c.spendOn(at, componentSchemas+name, model) {
		return nil
	}
	variant := c.schema(componentSchemas+name, model)
	return &variant
}
