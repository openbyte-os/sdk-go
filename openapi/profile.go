package openapi

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/openbyte-os/sdk-go/semver"
)

var (
	camelCase   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)
	snakeCase   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	pascalCase  = regexp.MustCompile(`^[A-Z][a-zA-Z0-9]*$`)
	headerName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	placeholder = regexp.MustCompile(`\{([^/{}]+)\}`)
	// wholePlaceholder is a path segment that is a placeholder alone.
	wholePlaceholder = regexp.MustCompile(`^\{[^/{}]+\}$`)
	// errorLine is one error code of a 4xx response's description: `code`: text.
	errorLine = regexp.MustCompile("^`([^`]+)`: (.+)$")
)

// maxOperationID bounds an operation ID, which the platform names an
// operation by.
const maxOperationID = 128

// reservedHeaders are the platform's and HTTP's own headers, which no
// operation declares.
var reservedHeaders = []string{
	"authorization", "idempotency-key", "content-type", "content-length", "host", "cookie", "forwarded",
	"x-forwarded-for", "x-forwarded-host", "x-forwarded-proto", "x-real-ip",
	"connection", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade",
}

// reservedHeader reports whether a header is the platform's or HTTP's, which
// no operation declares.
func reservedHeader(name string) bool {
	name = strings.ToLower(name)
	return slices.Contains(reservedHeaders, name) || strings.HasPrefix(name, "ob-") || strings.HasPrefix(name, "rubix-") || strings.HasPrefix(name, "x-kx-")
}

// operationKeys are the keys of a path item that hold its operations.
var operationKeys = func() []string {
	keys := make([]string, len(Methods))
	for i, m := range Methods {
		keys[i] = strings.ToLower(m)
	}
	return keys
}()

// checkDocument checks a served document's values against the profile.
func checkDocument(doc map[string]any) (*Spec, error) {
	c := &checker{expanding: map[string]bool{}, variants: map[string]bool{}, costs: map[string]int{}, uses: map[string]map[string]string{},
		patterns: map[string]*pattern{}, sets: map[*any]map[any]bool{}, usedShared: map[string]bool{}, usedTags: map[string]bool{}}
	spec := c.document(doc)
	if err := c.errs.err(); err != nil {
		return nil, err
	}
	return spec, nil
}

func (c *checker) document(doc map[string]any) *Spec {
	c.allowKeys("#", doc, "openapi", "info", "servers", "paths", "components", "tags", "externalDocs")
	if version := c.text("#/openapi", doc["openapi"]); !strings.HasPrefix(version, "3.1.") {
		c.fail("#/openapi", "the document is OpenAPI 3.1, such as openapi: 3.1.0")
	}
	spec := c.info(c.object("#/info", doc["info"]))
	spec.BasePath = c.basePath(doc["servers"])
	if !c.spend("#", valueCost(doc)) {
		return spec
	}
	c.checkModels(doc["components"])
	c.externalDocs("#/externalDocs", doc["externalDocs"])
	tags := c.tags(doc["tags"])
	routes := map[string]string{}
	paths := c.object("#/paths", doc["paths"])
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		c.pathItem(spec, routes, p, c.object("#/paths/"+escapePointer(p), paths[p]))
	}
	c.keepServedModels()
	c.keepUsedResponses()
	c.keepUsedTags(tags)
	return spec
}

func (c *checker) info(info map[string]any) *Spec {
	c.allowKeys("#/info", info, "title", "version", BuiltKey, "summary", "description", "termsOfService", "contact", "license")
	c.infoDocs(info)
	spec := &Spec{
		Title: c.text("#/info/title", info["title"]), Version: c.text("#/info/version", info["version"]),
		Built: c.text("#/info/"+BuiltKey, info[BuiltKey]), Operations: map[string]Operation{},
	}
	if !semver.Valid(spec.Version) {
		c.fail("#/info/version", "is the app's version: %s", semver.Rule)
	}
	if _, err := time.Parse(time.DateOnly, spec.Built); spec.Built != "" && err != nil {
		c.fail("#/info/"+BuiltKey, "is the day the app was built, YYYY-MM-DD")
	}
	return spec
}

// basePath is servers[0].url: the one server, the app's mount prefix.
func (c *checker) basePath(v any) string {
	servers, ok := v.([]any)
	if !ok || len(servers) != 1 {
		c.fail("#/servers", "name one server, whose url is where the app mounts its endpoints: [{url: /api}]")
		return ""
	}
	server := c.object("#/servers/0", servers[0])
	c.allowKeys("#/servers/0", server, "url")
	url := c.text("#/servers/0/url", server["url"])
	if !validBasePath(url) {
		c.fail("#/servers/0/url", "is empty or an absolute path, without a trailing slash, that names no query or placeholder")
	}
	return url
}

// validBasePath reports whether path can prefix an operation's path: empty,
// or absolute with plain segments.
func validBasePath(path string) bool {
	if path == "" {
		return true
	}
	segments := strings.Split(path[1:], "/")
	return path[0] == '/' && !strings.HasSuffix(path, "/") && !strings.ContainsAny(path, "?#\\% \t\r\n{}") &&
		!slices.Contains(segments, "") && !slices.Contains(segments, ".") && !slices.Contains(segments, "..")
}

// validPath reports whether p is an operation's path: absolute, of plain
// segments and {name} placeholders, each a whole segment.
func validPath(p string) bool {
	segments := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for _, segment := range segments {
		if strings.ContainsAny(segment, "{}") && !wholePlaceholder.MatchString(segment) {
			return false
		}
	}
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "?#\\% \t\r\n") && !slices.Contains(segments, "..") && !slices.Contains(segments, "") &&
		!slices.Contains(segments, ".")
}

// pathItem checks a path's operations; routes are those already served, by
// method and path with its placeholders unnamed.
func (c *checker) pathItem(spec *Spec, routes map[string]string, p string, item map[string]any) {
	at := "#/paths/" + escapePointer(p)
	if !validPath(p) {
		c.fail(at, "a path is absolute, of plain segments and {name} placeholders")
	}
	c.allowKeys(at, item, operationKeys...)
	for i, key := range operationKeys {
		op, ok := item[key]
		if !ok {
			continue
		}
		opAt := at + "/" + key
		id := c.operation(opAt, Methods[i], p, c.object(opAt, op))
		route := Methods[i] + " " + placeholder.ReplaceAllString(p, "{}")
		switch {
		case id == "":
		case spec.Operations[id] != (Operation{}):
			c.fail(opAt, "operationId %s is used twice", shown(id))
		case routes[route] != "":
			c.fail(opAt, "%s %s is already served by %s", Methods[i], shown(p), shown(routes[route]))
		default:
			spec.Operations[id] = Operation{Method: Methods[i], Path: p}
			routes[route] = id
		}
	}
}

func (c *checker) operation(at, method, p string, op map[string]any) string {
	c.allowKeys(at, op, append([]string{"operationId", "summary", "description", "tags", "externalDocs", "deprecated", "parameters", "requestBody", "responses"}, Extensions...)...)
	c.text(at+"/summary", op["summary"])
	c.text(at+"/description", op["description"])
	c.externalDocs(at+"/externalDocs", op["externalDocs"])
	for _, tag := range c.names(at+"/tags", op["tags"]) {
		c.usedTags[tag] = true
	}
	c.flag(at+"/deprecated", op["deprecated"])
	c.names(at+"/x-ob-permissions", op["x-ob-permissions"])
	paginated := c.flag(at+"/x-ob-paginated", op["x-ob-paginated"])
	c.params(at, p, paginated, op["parameters"])
	if body, ok := op["requestBody"]; ok {
		if method == http.MethodGet {
			c.fail(at+"/requestBody", "a GET operation has no body")
		}
		c.body(at+"/requestBody", c.object(at+"/requestBody", body))
	}
	c.responses(at+"/responses", c.object(at+"/responses", op["responses"]), paginated)
	if paginated && method != http.MethodGet {
		c.fail(at+"/x-ob-paginated", "a paginated operation is a GET")
	}
	id := c.text(at+"/operationId", op["operationId"])
	switch {
	case id == "":
		c.fail(at, "needs an operationId")
	case len(id) > maxOperationID:
		c.fail(at+"/operationId", "an operation ID is at most %d bytes", maxOperationID)
	case !camelCase.MatchString(id):
		c.fail(at+"/operationId", "operation IDs are camelCase")
	}
	return id
}

// params checks an operation's parameters, and that its path's placeholders
// are its path parameters.
func (c *checker) params(at, p string, paginated bool, v any) {
	seen, inPath, inQuery := map[string]bool{}, map[string]bool{}, map[string]bool{}
	params := c.list(at+"/parameters", v)
	if !c.spendItems(at, len(params)) {
		return
	}
	for i, raw := range params {
		paramAt := fmt.Sprintf("%s/parameters/%d", at, i)
		name, in := c.param(paramAt, c.object(paramAt, raw))
		key := strings.ToLower(in + "." + name)
		if seen[key] {
			c.fail(paramAt, "%s.%s is declared twice", shown(in), shown(name))
		}
		seen[key] = true
		inPath[name] = inPath[name] || in == "path"
		inQuery[name] = inQuery[name] || in == "query"
	}
	for _, match := range placeholder.FindAllStringSubmatch(p, -1) {
		if !inPath[match[1]] {
			c.fail(at, "path placeholder {%s} needs a path parameter", shown(match[1]))
		}
		delete(inPath, match[1])
	}
	for _, name := range slices.Sorted(maps.Keys(inPath)) {
		if inPath[name] {
			c.fail(at+"/parameters", "path parameter %s is not a placeholder in %s", shown(name), shown(p))
		}
	}
	for _, name := range []string{ParamLimit, ParamCursor} {
		if paginated && !inQuery[name] {
			c.fail(at+"/parameters", "a paginated operation declares the query parameter %s, which the app reads", name)
		}
	}
}

// param checks a parameter, and is its name and where it is.
func (c *checker) param(at string, p map[string]any) (name, in string) {
	c.allowKeys(at, p, "name", "in", "required", "description", "deprecated", "schema")
	name, in = c.text(at+"/name", p["name"]), c.text(at+"/in", p["in"])
	required := c.flag(at+"/required", p["required"])
	switch in {
	case "query", "path":
		if !snakeCase.MatchString(name) {
			c.fail(at+"/name", "parameter names are snake_case")
		}
		if in == "path" && !required {
			c.fail(at+"/required", "a path parameter is required")
		}
	case "header":
		if !headerName.MatchString(name) || reservedHeader(name) {
			c.fail(at+"/name", "not a header an operation can declare")
		}
	default:
		c.fail(at+"/in", "is query, path or header")
	}
	c.schema(at+"/schema", p["schema"])
	c.describe(at, p)
	if schema, _ := p["schema"].(map[string]any); required && hasDefault(schema) {
		c.fail(at, "a required parameter has no default; make it optional or drop the default")
	}
	c.flag(at+"/deprecated", p["deprecated"])
	return name, in
}

func (c *checker) body(at string, b map[string]any) {
	c.allowKeys(at, b, "required", "description", "content")
	c.flag(at+"/required", b["required"])
	if !c.content(at+"/content", b["content"]) {
		c.fail(at, "needs content: {application/json: {schema: …}}")
	}
	c.describe(at, b)
}

// describe refuses a description set both beside a schema and on it.
func (c *checker) describe(at string, owner map[string]any) {
	schema, _ := owner["schema"].(map[string]any)
	if content, ok := owner["content"].(map[string]any); ok {
		media, _ := content["application/json"].(map[string]any)
		schema, _ = media["schema"].(map[string]any)
	}
	if c.text(at+"/description", owner["description"]) != "" && schema["description"] != nil {
		c.fail(at, "description is set here and on the schema; keep one")
	}
}

// content checks the application/json schema of a body, and reports whether
// it has one.
func (c *checker) content(at string, v any) bool {
	media := c.media(at, v)
	if media == nil {
		return false
	}
	c.schema(at+"/application~1json/schema", media["schema"])
	return true
}

// media is content's application/json, or nil when it has none.
func (c *checker) media(at string, v any) map[string]any {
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
	return media
}

// keepUsedResponses refuses a shared response no operation uses, as nothing
// would check it.
func (c *checker) keepUsedResponses() {
	for _, name := range slices.Sorted(maps.Keys(c.shared)) {
		if !c.usedShared[name] {
			c.fail(componentResponses+name, "shared response %s: no operation uses it; use it or remove it", shown(name))
		}
	}
}

// responses checks an operation's successes, its errors, and a page's 200:
// 2xx and 3xx are successes; 4xx, 5xx and default are errors, whose
// descriptions list a 4xx's codes and may list the others'.
func (c *checker) responses(at string, rs map[string]any, paginated bool) {
	success, codes := false, map[string]bool{}
	if !c.spendItems(at, len(rs)) {
		return
	}
	for _, status := range slices.Sorted(maps.Keys(rs)) {
		rAt, r := c.response(at+"/"+status, rs[status])
		if r == nil {
			continue
		}
		c.allowKeys(rAt, r, "description", "content")
		description := c.text(rAt+"/description", r["description"])
		code, _ := strconv.Atoi(status)
		if len(status) == 3 && code >= 200 && code < 400 {
			success = success || code < 300
			c.payload(rAt+"/content", r["content"], status == "200" && paginated)
			continue
		}
		if status != "default" && (len(status) != 3 || code < 400 || code > 599) {
			c.fail(at+"/"+status, "a response is keyed by its status: 2xx and 3xx for successes, 4xx, 5xx or default for errors")
			continue
		}
		c.errorContent(rAt+"/content", r["content"])
		clientError := status != "default" && code < 500
		c.errorCodes(rAt, description, codes, clientError)
	}
	if !success {
		c.fail(at, "at least one 2xx response is required")
	}
	if paginated && rs["200"] == nil {
		c.fail(at, "a paginated operation's 200 response is its page")
	}
}

// response is a response, or the shared response its $ref names, with
// where it is written; nil when the $ref names none.
func (c *checker) response(at string, v any) (string, map[string]any) {
	r := c.object(at, v)
	ref, isRef := r["$ref"]
	if !isRef {
		return at, r
	}
	c.allowKeys(at, r, "$ref")
	name, found := strings.CutPrefix(c.text(at+"/$ref", ref), componentResponses)
	if !found || c.shared[name] == nil {
		c.fail(at+"/$ref", "names no shared response")
		return at, nil
	}
	c.usedShared[name] = true
	if !c.spendOn(at, componentResponses+name, c.shared[name]) {
		return at, nil
	}
	return componentResponses + name, c.object(componentResponses+name, c.shared[name])
}

// errorContent checks an error response's content is the platform's
// ErrorEnvelope.
func (c *checker) errorContent(at string, v any) {
	content, _ := v.(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	schema, _ := media["schema"].(map[string]any)
	if ref := componentSchemas + ErrorEnvelopeName; len(content) != 1 || len(media) != 1 || len(schema) != 1 || schema["$ref"] != ref {
		c.fail(at, "an error response's content is the platform's error envelope: {application/json: {schema: {$ref: '%s'}}}", ref)
		return
	}
	c.platformUse(at, ErrorEnvelopeName)
}

// payload checks a success's content: the platform envelope, its data beside
// the platform's Meta, or for a page its items beside PageMeta.
func (c *checker) payload(at string, content any, page bool) {
	media := c.media(at, content)
	if media == nil {
		if page {
			c.fail(at, "a paginated operation returns a page")
		}
		return
	}
	at += "/application~1json/schema"
	if data, ok := c.envelope(at, c.object(at, media["schema"]), page); ok {
		c.pageData(at+"/properties/data", data, page)
	}
}

// envelope checks a success's content schema is the platform envelope, and
// is its data schema.
func (c *checker) envelope(at string, wrapper map[string]any, page bool) (data any, ok bool) {
	properties, _ := wrapper["properties"].(map[string]any)
	meta := MetaName
	if page {
		meta = PageMetaName
	}
	c.allowKeys(at, wrapper, "type", "description", "required", "properties")
	c.text(at+"/description", wrapper["description"])
	switch {
	case wrapper["type"] != "object" || len(properties) != 2 || properties["data"] == nil || properties["meta"] == nil ||
		!sameSet(c.texts(at+"/required", wrapper["required"]), []string{"data", "meta"}):
		c.fail(at, "a response's content is the platform envelope: an object of a required data and meta")
		return nil, false
	case !isRef(properties["meta"], componentSchemas+meta):
		c.fail(at+"/properties/meta", "this response's meta is {$ref: '%s'}", componentSchemas+meta)
	default:
		c.platformUse(at+"/properties/meta", meta)
	}
	return properties["data"], true
}

// pageData checks an envelope's data, which for a page is the array of its
// items.
func (c *checker) pageData(at string, data any, page bool) {
	if schema, _ := data.(map[string]any); page && typeName(schema) != "array" {
		c.fail(at, "a page's data is the array of its items")
	}
	c.schema(at, data)
}

// sameSet reports whether a and b hold the same values.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// isRef reports whether v is a schema of a $ref to ref alone.
func isRef(v any, ref string) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 1 && m["$ref"] == ref
}

// errorCodes checks the `code`: text lines of an error response's
// description, every line one when required; codes are those the operation
// has already declared.
func (c *checker) errorCodes(at, description string, codes map[string]bool, required bool) {
	lines := strings.Split(strings.TrimRight(description, "\n"), "\n")
	if !c.spend(at, len(lines)) || !c.spendItems(at, len(lines)) {
		return
	}
	for _, line := range lines {
		m := errorLine.FindStringSubmatch(line)
		switch {
		case m == nil && !required:
		case m == nil:
			c.fail(at+"/description", "list each error code on its own line, as `code`: when it is returned; %q is not one", shown(line))
		case !snakeCase.MatchString(m[1]) || codes[m[1]]:
			c.fail(at+"/description", "error code %s: codes are unique snake_case words", shown(m[1]))
		}
		if m != nil {
			codes[m[1]] = true
		}
	}
}
