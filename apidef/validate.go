package apidef

import (
	"errors"
	"fmt"
	"github.com/openbyte-os/sdk-go/semver"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	camelCase   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)
	snakeCase   = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	modelName   = regexp.MustCompile(`^[A-Z][a-zA-Z0-9]*$`)
	headerName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	errorCode   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	placeholder = regexp.MustCompile(`\{([^/{}]+)\}`)
	sha256Hex   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

var methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// Query parameters the platform adds to a paginated operation.
const (
	ParamLimit  = "limit"
	ParamCursor = "cursor"
)

var types = []string{
	TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeBinary, TypeEnum, TypeObject, TypeArray, TypeMap, TypeRef, TypeOneOf,
	TypeID, TypeTimestamp, TypeDate, TypeMoney, TypeCurrency, TypeCountry, TypeLanguage, TypeDuration, TypeMetadata,
}

// reservedHeader reports whether the platform owns a request header.
func reservedHeader(name string) bool {
	name = strings.ToLower(name)
	return name == "authorization" || name == "idempotency-key" || name == "content-type" || name == "host" ||
		strings.HasPrefix(name, "ob-") || strings.HasPrefix(name, "rubix-") || strings.HasPrefix(name, "x-kx-")
}

// IsWrite reports whether a method changes state, which is what gives an
// operation Idempotency-Key handling.
func IsWrite(method string) bool { return method != http.MethodGet }

// Validate reports everything wrong with the Document, joined into one error.
func (d *Document) Validate() error { return d.validate(false) }

// ValidateLatest reports everything wrong with the Document as an app serves
// it: one undated revision per operation, which the platform dates on pull.
func (d *Document) ValidateLatest() error { return d.validate(true) }

func (d *Document) validate(latest bool) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if d.Format != Format && d.Format != FormatAPI {
		fail("format must be %q or %q", Format, FormatAPI)
	}
	if d.Format == FormatAPI && !validBasePath(d.BasePath) {
		fail("basePath %q must be empty or an absolute path, without a trailing slash, that names no query or placeholder", d.BasePath)
	}
	if d.Format == FormatAPI && (len(d.App) > 0 || len(d.Enums) > 0) {
		fail("an %s document is the app's own API: it has no app section or enum translations", FormatAPI)
	}
	if problem := d.appVersionProblem(latest); problem != "" {
		fail("%s", problem)
	}
	for _, name := range keys(d.App, nil) {
		for _, problem := range d.App[name].appProblems() {
			fail("app %s: %s", name, problem)
		}
	}
	routes, reported := map[string]string{}, map[string]bool{}
	for _, id := range d.OperationIDs() {
		if !camelCase.MatchString(id) {
			fail("%s: operation IDs are camelCase", id)
		}
		op := d.Operations[id]
		if op == nil || len(op.Revisions) == 0 && op.Draft == nil {
			fail("%s: needs at least one revision", id)
			continue
		}
		// A draft is checked when it is made live, so unfinished work can be saved.
		if len(op.Revisions) == 0 {
			continue
		}
		if latest {
			for _, problem := range latestProblems(op) {
				fail("%s: %s", id, problem)
			}
		} else if len(op.Migrations) > 0 {
			fail("%s: migrations are served with the latest form; the platform attaches them to revisions", id)
		}
		for _, from := range slices.Sorted(maps.Keys(op.Migrations)) {
			if !ValidReleaseMonth(from) {
				fail("%s: migration from %q: name the release it migrates from, YYYY-MM", id, from)
			}
			if op.Migrations[from] == nil {
				fail("%s: migration from %s is empty", id, from)
				continue
			}
			for _, problem := range op.Migrations[from].Problems() {
				fail("%s: migration from %s: %s", id, from, problem)
			}
		}
		var previous Date
		for _, rev := range op.Revisions {
			at := id
			if !latest {
				at = fmt.Sprintf("%s@%s", id, rev.Since)
				switch {
				case !rev.Since.Valid():
					fail("%s: since must be a YYYY-MM-DD date", at)
				case rev.Since <= previous:
					fail("%s: revisions must be in date order, one per day", at)
				}
			}
			previous = rev.Since
			if rev.AppVersion != "" && !semver.Valid(rev.AppVersion) {
				fail("%s: appVersion %q is not a semver version", at, rev.AppVersion)
			}
			if rev.Removed {
				continue
			}
			for _, problem := range rev.problemsIn(d.Format) {
				fail("%s: %s", at, problem)
			}
			for _, problem := range d.sinceProblems(id, rev, latest) {
				// Every operation carries the models it uses, so a model's
				// problem is listed once.
				if strings.HasPrefix(problem, "model ") {
					if reported[problem] {
						continue
					}
					reported[problem] = true
				}
				fail("%s: %s", at, problem)
			}
			if convert := rev.Mapping; convert != nil && convert.ConvertTo != "" {
				if !slices.ContainsFunc(op.Revisions, func(later *Revision) bool {
					return later.Since == convert.ConvertTo && later.Since > rev.Since && !later.Removed
				}) {
					fail("%s: mapping converts to %s, which is not a later revision", at, convert.ConvertTo)
				}
			}
		}
		if last := op.Latest(); !last.Removed {
			route := last.Method + " " + placeholder.ReplaceAllString(last.Path, "{}")
			if other, taken := routes[route]; taken {
				fail("%s: %s %s is already served by %s", id, last.Method, last.Path, other)
			}
			routes[route] = id
		}
	}
	return errors.Join(errs...)
}

// appVersionProblem describes what is wrong with the document's app version.
// The latest form of a public API needs one, so the platform can roll it out.
func (d *Document) appVersionProblem(latest bool) string {
	switch {
	case d.AppVersion != "" && !semver.Valid(d.AppVersion):
		return fmt.Sprintf("appVersion %q is not a semver version: %s", d.AppVersion, semver.Rule)
	case latest && d.AppVersion == "" && len(d.Operations) > 0:
		return "the latest form of a public API names the app's version, appVersion: " + semver.Rule
	}
	return ""
}

// sinceProblems lists each since of rev that is not a semver version, and in
// the latest form each that is later than the document's app version. The
// latest form of an app's own API names a since on every field and param.
func (d *Document) sinceProblems(id string, rev *Revision, latest bool) []string {
	var out []string
	rev.eachSince(id, func(key string, since *string) {
		switch {
		case *since == "" && latest && d.Format == FormatAPI:
			out = append(out, fmt.Sprintf("%s: needs since, the app version that introduced it", key))
		case *since == "":
		case !semver.Valid(*since):
			out = append(out, fmt.Sprintf("%s: since %q is not a semver version: %s", key, shownSince(*since), semver.Rule))
		case !latest:
		case d.AppVersion == "":
			out = append(out, fmt.Sprintf("%s: since %s is an app version, so the document needs its appVersion to compare it with", key, *since))
		case compareVersions(*since, d.AppVersion) > 0:
			out = append(out, fmt.Sprintf("%s: since %s is later than the app's version, %s", key, *since, d.AppVersion))
		}
	})
	return out
}

// latestProblems lists how an operation differs from the latest form: a single
// live revision with no since and no deprecation dated anywhere.
func latestProblems(op *Operation) []string {
	if len(op.Revisions) != 1 {
		return []string{"the latest form has exactly one revision"}
	}
	var out []string
	rev := op.Revisions[0]
	if rev.Since != "" {
		out = append(out, "the latest form has no since; the platform dates it")
	}
	if rev.AppVersion != "" {
		out = append(out, "the latest form names its app version once, on the document; the platform sets each revision's")
	}
	for _, where := range datedDeprecations(rev) {
		out = append(out, "the latest form has no deprecated.since ("+where+"); the platform dates it")
	}
	if rev.Removed {
		out = append(out, "the latest form leaves a removed operation out")
	}
	return out
}

// datedDeprecations names each place in the revision whose deprecation has a
// since: the route, a param, the body, a response, a model or an enum value.
func datedDeprecations(rev *Revision) []string {
	var out []string
	add := func(where string, d *Deprecation) {
		if d != nil && d.Since != "" {
			out = append(out, where)
		}
	}
	add("route", rev.Deprecated)
	check := func(where string, s *Schema) {
		walk(s, func(n *Schema) {
			add(where, n.Deprecated)
			for _, v := range n.Enum {
				if v != nil {
					add(where+" enum "+v.Value, v.Deprecated)
				}
			}
		})
	}
	rev.schemas(check)
	for name, model := range rev.Models {
		check("model "+name, model)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Validate reports everything wrong with one revision.
func (r *Revision) Validate() error {
	var errs []error
	for _, problem := range r.problems() {
		errs = append(errs, errors.New(problem))
	}
	return errors.Join(errs...)
}

func (r *Revision) problems() []string { return r.problemsIn(Format) }

// validBasePath reports whether path can prefix an endpoint's path: empty, or
// absolute with plain segments.
func validBasePath(path string) bool {
	if path == "" {
		return true
	}
	segments := strings.Split(path[min(1, len(path)):], "/")
	return path[0] == '/' && !strings.HasSuffix(path, "/") && !strings.ContainsAny(path, "?#\\% \t\r\n{}") &&
		!slices.Contains(segments, "") && !slices.Contains(segments, ".") && !slices.Contains(segments, "..")
}

// naming is how a document format spells field and parameter names.
type naming struct {
	pattern *regexp.Regexp
	style   string
}

func namingOf(format string) naming {
	if format == FormatAPI {
		return naming{snakeCase, "snake_case"}
	}
	return naming{camelCase, "camelCase"}
}

// problemsIn lists what is wrong with the revision in a document of format.
func (r *Revision) problemsIn(format string) []string {
	names := namingOf(format)
	var out []string
	fail := func(message string, args ...any) { out = append(out, fmt.Sprintf(message, args...)) }
	c := &r.Contract

	if !slices.Contains(methods, c.Method) {
		fail("method must be one of %s", strings.Join(methods, ", "))
	}
	if l := r.RateLimit; l != nil && (l.Requests < 1 || l.Period() == 0) {
		fail("rateLimit needs at least 1 request per second, minute or hour")
	}
	segments := strings.Split(c.Path, "/")
	if !strings.HasPrefix(c.Path, "/") || strings.ContainsAny(c.Path, "?#\\% \t\r\n") || slices.Contains(segments, "..") || slices.Contains(segments, ".") ||
		strings.ContainsAny(placeholder.ReplaceAllString(c.Path, "x"), "{}") {
		fail("path %q must be an absolute path with {name} placeholders", c.Path)
	}

	for name := range c.Models {
		if !modelName.MatchString(name) {
			fail("model %s: model names are PascalCase", name)
		}
	}
	for name, model := range c.Models {
		c.checkSchema(names, "model "+name, model, fail)
	}

	inPath := map[string]bool{}
	seen := map[string]bool{}
	for _, p := range c.Params {
		key := p.In + "." + p.Name
		if seen[strings.ToLower(key)] {
			fail("%s: declared twice", key)
		}
		seen[strings.ToLower(key)] = true
		switch p.In {
		case InQuery:
			if !names.pattern.MatchString(p.Name) {
				fail("%s: names are %s", key, names.style)
			}
			if format == Format && c.Paginated && (p.Name == ParamLimit || p.Name == ParamCursor) {
				fail("%s: provided by the platform on a paginated operation", key)
			}
		case InPath:
			if !names.pattern.MatchString(p.Name) {
				fail("%s: names are %s", key, names.style)
			}
			if !p.Required {
				fail("%s: path parameters are required", key)
			}
			inPath[p.Name] = true
		case InHeader:
			if !headerName.MatchString(p.Name) || reservedHeader(p.Name) {
				fail("%s: not a header an operation can declare", key)
			}
		default:
			fail("%s: in must be query, path or header", key)
		}
		c.checkSchema(names, key, &p.Schema, fail)
	}
	for _, match := range placeholder.FindAllStringSubmatch(c.Path, -1) {
		if !inPath[match[1]] {
			fail("path placeholder {%s} needs a path parameter", match[1])
		}
		delete(inPath, match[1])
	}
	for name := range inPath {
		fail("path.%s: not a placeholder in %s", name, c.Path)
	}

	if c.Body != nil {
		if c.Method == http.MethodGet {
			fail("body: a GET operation has no body")
		}
		c.checkSchema(names, "body", &c.Body.Schema, fail)
	}

	success := false
	for status, response := range c.Responses {
		code, err := strconv.Atoi(status)
		if err != nil || code < 200 || code > 399 || response == nil {
			fail("response.%s: declare 2xx and 3xx responses here, and failures under errors", status)
			continue
		}
		success = success || code < 300
		if response.Schema != nil {
			c.checkSchema(names, "response."+status, response.Schema, fail)
		}
	}
	if !success {
		fail("responses: at least one 2xx response is required")
	}
	if format == FormatAPI && c.Paginated {
		for _, name := range []string{ParamLimit, ParamCursor} {
			if !slices.ContainsFunc(c.Params, func(p *Param) bool { return p.In == InQuery && p.Name == name }) {
				fail("paginated: declares the query parameter %s, which the app reads", name)
			}
		}
	}
	if c.Paginated {
		list := c.Responses["200"]
		if c.Method != http.MethodGet || list == nil || list.Schema == nil || list.Schema.Type != TypeArray {
			fail("paginated: needs a GET whose 200 response is the array of items")
		}
	}

	codes := map[string]bool{}
	for _, e := range c.Errors {
		if !errorCode.MatchString(e.Code) || format == FormatAPI && !snakeCase.MatchString(e.Code) || codes[e.Code] {
			fail("error.%s: codes are unique snake_case words", e.Code)
		}
		codes[e.Code] = true
		if e.Status < 400 || e.Status > 499 {
			fail("error.%s: status must be 4xx", e.Code)
		}
	}

	if m := r.Mapping; m != nil && format == FormatAPI && (m.Calls != nil || m.Errors != nil || m.Wasm != "" || m.Hooks != "" || m.ConvertTo == "" && (m.Request != nil || m.Response != nil)) {
		fail("mapping: an %s operation is the app's own endpoint, so it calls nothing; only conversions to a later revision serve its older ones", FormatAPI)
	}
	if m := r.Mapping; m != nil {
		calls := map[string]bool{}
		for _, call := range m.Calls {
			if !camelCase.MatchString(call.Name) || calls[call.Name] || call.Name == "context" {
				fail("mapping call %q: names are unique and camelCase", call.Name)
			}
			calls[call.Name] = true
			if !slices.Contains(append(methods, http.MethodHead), call.Method) || !strings.HasPrefix(call.Path, "/") {
				fail("mapping call %q: needs a method and an app-relative path", call.Name)
			}
			checkRules("mapping call "+call.Name, call.Send, fail)
		}
		checkRules("mapping request", m.Request, fail)
		for status, rules := range m.Response {
			if c.Responses[status] == nil {
				fail("mapping response %s: not a declared response", status)
			}
			checkRules("mapping response "+status, rules, fail)
		}
		for _, rule := range m.Errors {
			if !codes[rule.Code] {
				fail("mapping error %d: %q is not a declared error code", rule.Status, rule.Code)
			}
			if rule.Call != "" && !calls[rule.Call] {
				fail("mapping error %d: unknown call %q", rule.Status, rule.Call)
			}
		}
		if m.ConvertTo != "" && len(m.Calls) > 0 {
			fail("mapping: a revision either converts to a later one or makes its own calls")
		}
		if step := m.Migrate; step != nil {
			if m.ConvertTo == "" || len(m.Request)+len(m.Response) > 0 {
				fail("mapping migrate: a migration step converts to a later revision, in place of request and response rules")
			}
			for _, problem := range step.Problems() {
				fail("mapping migrate: %s", problem)
			}
			for _, next := range slices.Sorted(maps.Keys(step.Errors)) {
				if !codes[step.Errors[next]] {
					fail("mapping migrate: errors renames %s to %q, which is not a declared error code", next, step.Errors[next])
				}
			}
		}
		if m.Hooks != "" && (!sha256Hex.MatchString(m.Hooks) || m.Wasm != "") {
			fail("mapping hooks: name one file by its SHA-256, on a mapping that is not a WASM transformer itself")
		}
		if m.Wasm != "" {
			if !sha256Hex.MatchString(m.Wasm) {
				fail("mapping wasm: name the file by its SHA-256 in lowercase hex")
			}
			if m.ConvertTo != "" || len(m.Calls)+len(m.Request)+len(m.Response)+len(m.Errors) > 0 {
				fail("mapping: a revision served by a WASM file has no rules of its own")
			}
		}
	}
	slices.Sort(out)
	return out
}

func checkRules(where string, rules []*Rule, fail func(string, ...any)) {
	seen := map[string]bool{}
	for _, rule := range rules {
		switch {
		case rule.To == "":
			fail("%s: a rule needs a destination", where)
		case seen[rule.To]:
			fail("%s: %s is written twice", where, rule.To)
		case (rule.From == "") == (len(rule.Value) == 0):
			fail("%s: %s needs either a source or a constant value", where, rule.To)
		}
		seen[rule.To] = true
	}
}

func (c *Contract) checkSchema(names naming, path string, s *Schema, fail func(string, ...any)) {
	if !slices.Contains(types, s.Type) {
		fail("%s: unknown type %q", path, s.Type)
		return
	}
	for _, problem := range c.keywordProblems(s) {
		fail("%s: %s", path, problem)
	}
	if s.Format != "" && (Formats[s.Format] == "" || s.Type != TypeString) {
		fail("%s: format %q is not one of the formats of a string", path, s.Format)
	}
	switch s.Type {
	case TypeRef:
		if c.Models[s.Ref] == nil {
			fail("%s: unknown model %q", path, s.Ref)
		}
	case TypeEnum:
		values := map[string]bool{}
		for _, v := range s.Enum {
			if v.Value == "" || values[v.Value] {
				fail("%s: enum values are unique and not empty", path)
			}
			values[v.Value] = true
		}
		if len(values) == 0 {
			fail("%s: an enum needs at least one value", path)
		}
	case TypeObject:
		seen := map[string]bool{}
		for _, f := range s.Fields {
			if !names.pattern.MatchString(f.Name) {
				fail("%s.%s: names are %s", path, f.Name, names.style)
			}
			if seen[f.Name] {
				fail("%s.%s: declared twice", path, f.Name)
			}
			seen[f.Name] = true
			c.checkSchema(names, path+"."+f.Name, &f.Schema, fail)
		}
		if s.Keyed != "" {
			key := s.Field(s.Keyed)
			if key == nil || key.Type != TypeEnum || !key.Required {
				fail("%s: keyed field %q must be a required enum", path, s.Keyed)
				break
			}
			for _, v := range key.Enum {
				if variant := s.Field(v.Value); variant == nil || variant.Required {
					fail("%s: needs an optional field %q for that %s", path, v.Value, s.Keyed)
				}
			}
		}
	case TypeArray, TypeMap:
		if s.Items == nil {
			fail("%s: needs items", path)
			break
		}
		suffix := "[]"
		if s.Type == TypeMap {
			suffix = "{}"
		}
		c.checkSchema(names, path+suffix, s.Items, fail)
	case TypeOneOf:
		if s.Discriminator == "" || len(s.Variants) == 0 {
			fail("%s: oneOf needs a discriminator and variants", path)
		}
		for name, variant := range s.Variants {
			sub := path + "<" + name + ">"
			if object := resolve(variant, c.Models); object == nil || object.Type != TypeObject || object.Field(s.Discriminator) == nil {
				fail("%s: each variant is an object with the %q field", sub, s.Discriminator)
			}
			c.checkSchema(names, sub, variant, fail)
		}
	}
}

// MissingSources lists the required fields of each mapped response that no
// rule writes. A revision is ready to serve when the list is empty.
func (r *Revision) MissingSources() []string {
	var out []string
	if r.Mapping != nil && (r.Mapping.Wasm != "" || r.Mapping.Migrate != nil) {
		return nil
	}
	for _, status := range keys(r.Responses, nil) {
		response := r.Responses[status]
		if response.Schema == nil {
			continue
		}
		var rules []*Rule
		if r.Mapping != nil {
			rules = r.Mapping.Response[status]
		}
		written := func(path string) bool {
			return slices.ContainsFunc(rules, func(rule *Rule) bool {
				return rule.To == path || strings.HasPrefix(path, rule.To+".") || strings.HasPrefix(path, rule.To+"[]") || strings.HasPrefix(path, rule.To+"{}")
			})
		}
		var visit func(path string, s *Schema, depth int)
		visit = func(path string, s *Schema, depth int) {
			if written(path) {
				return
			}
			s = resolve(s, r.Models)
			if s == nil || depth > 16 {
				return
			}
			switch {
			case s.Type == TypeObject && len(s.Fields) > 0:
				for _, f := range s.Fields {
					if f.Required {
						visit(path+"."+f.Name, &f.Schema, depth+1)
					}
				}
			case s.Type == TypeArray && s.Items != nil && resolve(s.Items, r.Models) != nil && resolve(s.Items, r.Models).Type == TypeObject:
				visit(path+"[]", s.Items, depth+1)
			default:
				out = append(out, "response."+status+" "+path)
			}
		}
		visit("body", response.Schema, 0)
	}
	return out
}

// appProblems lists what is wrong with an endpoint of the app's own API. The
// app names its fields as it likes; the public API is held to the platform's
// conventions instead.
func (c *Contract) appProblems() []string {
	var out []string
	if !slices.Contains(append(methods, http.MethodHead), c.Method) {
		out = append(out, "method must be one of "+strings.Join(methods, ", "))
	}
	if !strings.HasPrefix(c.Path, "/") || strings.ContainsAny(c.Path, "?#\\ ") {
		out = append(out, "path must be an absolute path")
	}
	for _, p := range c.Params {
		if p.In != InQuery && p.In != InPath && p.In != InHeader {
			out = append(out, p.Name+": in must be query, path or header")
		}
	}
	return out
}
