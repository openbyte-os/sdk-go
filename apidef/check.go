package apidef

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Bounds of the limit parameter the platform gives a paginated operation.
const (
	LimitDefault = 100
	LimitMax     = 1000
)

var (
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
	countryCode  = regexp.MustCompile(`^[A-Z]{2}$`)
	languageTag  = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$`)
	duration     = regexp.MustCompile(`^P(\d+W|(\d+Y)?(\d+M)?(\d+D)?(T(\d+H)?(\d+M)?(\d+(\.\d+)?S)?)?)$`)

	formats = map[string]*regexp.Regexp{
		"email":        regexp.MustCompile(`^[^@\s<>()\[\],;:"]{1,64}@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`),
		"uuid":         regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`),
		"hostname":     regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`),
		"phone":        regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`),
		"slug":         regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`),
		"alphanumeric": regexp.MustCompile(`^[A-Za-z0-9]*$`),
		"numeric":      regexp.MustCompile(`^[0-9]*$`),
	}
)

// Formatted reports whether text has the named format, one of Formats.
func Formatted(format, text string) bool {
	switch format {
	case "uri":
		u, err := url.Parse(text)
		return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
	case "ip":
		_, err := netip.ParseAddr(text)
		return err == nil
	case "plain":
		return !strings.ContainsAny(text, "<>") && !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' })
	}
	pattern := formats[format]
	return pattern != nil && pattern.MatchString(text)
}

// IsID reports whether text is an ID: 1 to 255 bytes.
func IsID(text string) bool { return text != "" && len(text) <= 255 }

// IsCurrencyCode reports whether text has an ISO 4217 code's form: three
// capital letters.
func IsCurrencyCode(text string) bool { return currencyCode.MatchString(text) }

// IsCountryCode reports whether text has an ISO 3166-1 alpha-2 code's form:
// two capital letters.
func IsCountryCode(text string) bool { return countryCode.MatchString(text) }

// IsLanguageTag reports whether text has a BCP 47 tag's form: a language of
// 2 to 8 letters, then subtags of 1 to 8 letters or digits, each after a hyphen.
func IsLanguageTag(text string) bool { return languageTag.MatchString(text) }

// IsTimestamp reports whether text is an RFC 3339 timestamp.
func IsTimestamp(text string) bool {
	_, err := time.Parse(time.RFC3339Nano, text)
	return err == nil
}

// rawBody is a request or response body carried as bytes, for content types
// other than JSON.
type rawBody []byte

// checker validates values against a contract's schemas.
type checker struct {
	models map[string]*Schema
	// strip is how a value the platform built or received from the app is
	// checked: fields the schema does not declare are dropped. Otherwise the
	// value came from a caller, and such a field is a problem.
	strip    bool
	problems []FieldError
}

func (k *checker) fail(path, format string, args ...any) {
	code := FieldInvalid
	switch format {
	case "is required":
		code = FieldRequired
	case "is not a field of this object", "is not a parameter of this operation", "this operation takes no body":
		code = FieldUnknown
	}
	k.problems = append(k.problems, FieldError{Param: path, Code: code, Message: fmt.Sprintf(format, args...)})
}

// sorted puts the problems found in order of where they are.
func (k *checker) sorted() []FieldError {
	slices.SortFunc(k.problems, func(a, b FieldError) int { return strings.Compare(a.Param+a.Message, b.Param+b.Message) })
	return k.problems
}

// summary lists the problems found, in order, for the API's owner.
func (k *checker) summary() string {
	k.sorted()
	lines := make([]string, len(k.problems))
	for i, problem := range k.problems {
		lines[i] = problem.Param + ": " + problem.Message
	}
	return strings.Join(lines, "; ")
}

// value checks v against s and returns it with defaults filled in.
func (k *checker) value(path string, s *Schema, v any) any {
	nullable := s.Nullable
	s = resolve(s, k.models)
	if s == nil {
		k.fail(path, "refers to an unknown model")
		return v
	}
	if v == nil {
		if !nullable && !s.Nullable {
			k.fail(path, "must not be null")
		}
		return nil
	}
	length := func(n int, unit string) {
		if s.Min != nil && float64(n) < *s.Min {
			k.fail(path, "needs at least %v %s", *s.Min, unit)
		}
		if s.Max != nil && float64(n) > *s.Max {
			k.fail(path, "allows at most %v %s", *s.Max, unit)
		}
	}
	str := func(what string) (string, bool) {
		out, ok := v.(string)
		if !ok {
			k.fail(path, "must be %s", what)
		}
		return out, ok
	}
	switch s.Type {
	case TypeString:
		if raw, isRaw := v.(rawBody); isRaw {
			v = string(raw)
		}
		if text, ok := str("a string"); ok {
			length(utf8.RuneCountInString(text), "characters")
			if s.Pattern != "" {
				if pattern, err := regexp.Compile(s.Pattern); err == nil && !pattern.MatchString(text) {
					k.fail(path, "does not match the expected format")
				}
			}
			if s.Format != "" && !Formatted(s.Format, text) {
				k.fail(path, "must be %s", strings.ToLower(Formats[s.Format][:1])+Formats[s.Format][1:])
			}
		}
	case TypeInteger, TypeNumber:
		number, ok := v.(json.Number)
		if !ok {
			k.fail(path, "must be a number")
			break
		}
		if _, err := strconv.ParseInt(number.String(), 10, 64); s.Type == TypeInteger && err != nil {
			k.fail(path, "must be a whole number")
			break
		}
		f, err := number.Float64()
		if err != nil {
			k.fail(path, "must be a number")
			break
		}
		if s.Min != nil && f < *s.Min {
			k.fail(path, "must be at least %v", *s.Min)
		}
		if s.Max != nil && f > *s.Max {
			k.fail(path, "must be at most %v", *s.Max)
		}
	case TypeBoolean:
		if _, ok := v.(bool); !ok {
			k.fail(path, "must be true or false")
		}
	case TypeBinary:
		if _, raw := v.(rawBody); !raw {
			str("binary content")
		}
	case TypeEnum:
		// An open enum may gain values, so one the platform did not list
		// reaches the caller.
		if text, ok := str("one of the listed values"); ok && !(s.Open && k.strip) && !slices.ContainsFunc(s.Enum, func(e *EnumValue) bool { return e.Value == text }) {
			k.fail(path, "%q is not one of the listed values", text)
		}
	case TypeID:
		if text, ok := str("an ID"); ok && !IsID(text) {
			k.fail(path, "must be an ID of 1 to 255 characters")
		}
	case TypeTimestamp:
		if text, ok := str("a timestamp"); ok && !IsTimestamp(text) {
			k.fail(path, "must be an RFC 3339 timestamp")
		}
	case TypeDate:
		if text, ok := str("a date"); ok && !Date(text).Valid() {
			k.fail(path, "must be a YYYY-MM-DD date")
		}
	case TypeCurrency:
		if text, ok := str("a currency code"); ok && !IsCurrencyCode(text) {
			k.fail(path, "must be an ISO 4217 currency code")
		}
	case TypeCountry:
		if text, ok := str("a country code"); ok && !IsCountryCode(text) {
			k.fail(path, "must be an ISO 3166-1 alpha-2 country code")
		}
	case TypeLanguage:
		if text, ok := str("a language tag"); ok && !IsLanguageTag(text) {
			k.fail(path, "must be a BCP 47 language tag")
		}
	case TypeDuration:
		if text, ok := str("a duration"); ok && (!duration.MatchString(text) || text == "P" || strings.HasSuffix(text, "T")) {
			k.fail(path, "must be an ISO 8601 duration")
		}
	case TypeMoney:
		return k.object(path, &Schema{Type: TypeObject, Fields: []*Field{
			{Name: "amount", Required: true, Schema: Schema{Type: TypeInteger}},
			{Name: "currency", Required: true, Schema: Schema{Type: TypeCurrency}},
		}}, v)
	case TypeObject:
		return k.object(path, s, v)
	case TypeArray:
		list, ok := v.([]any)
		if !ok {
			k.fail(path, "must be an array")
			break
		}
		length(len(list), "items")
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = k.value(path+"["+strconv.Itoa(i)+"]", s.Items, item)
		}
		return out
	case TypeMetadata:
		entries, ok := v.(map[string]any)
		if !ok {
			k.fail(path, "must be an object of text values")
			break
		}
		if len(entries) > MetadataKeys {
			k.fail(path, "allows at most %d keys", MetadataKeys)
		}
		for key, item := range entries {
			text, isText := item.(string)
			switch {
			case key == "" || len([]rune(key)) > MetadataKeyLength || strings.ContainsAny(key, "[]"):
				k.fail(path, "key %q must be 1 to %d characters without [ or ]", key, MetadataKeyLength)
			case !isText:
				k.fail(path+"."+key, "must be text")
			case len([]rune(text)) > MetadataValueLength:
				k.fail(path+"."+key, "allows at most %d characters", MetadataValueLength)
			}
		}
		return entries
	case TypeMap:
		entries, ok := v.(map[string]any)
		if !ok {
			k.fail(path, "must be an object")
			break
		}
		length(len(entries), "entries")
		out := make(map[string]any, len(entries))
		for key, item := range entries {
			out[key] = k.value(path+"."+key, s.Items, item)
		}
		return out
	case TypeOneOf:
		object, ok := v.(map[string]any)
		if !ok {
			k.fail(path, "must be an object")
			break
		}
		kind, _ := object[s.Discriminator].(string)
		variant := resolve(s.Variants[kind], k.models)
		if variant == nil {
			k.fail(path+"."+s.Discriminator, "must name one of the listed variants")
			break
		}
		return k.object(path, variant, v)
	}
	return v
}

func (k *checker) object(path string, s *Schema, v any) any {
	given, ok := v.(map[string]any)
	if !ok {
		k.fail(path, "must be an object")
		return v
	}
	out := make(map[string]any, len(given))
	for name := range given {
		if s.Field(name) == nil && !k.strip {
			k.fail(path+"."+name, "is not a field of this object")
		}
	}
	var variants []string
	selected := ""
	if key := s.Field(s.Keyed); s.Keyed != "" && key != nil {
		for _, e := range key.Enum {
			variants = append(variants, e.Value)
		}
		selected, _ = given[s.Keyed].(string)
	}
	for _, f := range s.Fields {
		at := path + "." + f.Name
		value, present := given[f.Name]
		// A null the app sends for an optional field means the field is unset.
		if k.strip && present && value == nil && !f.Required && !f.Nullable {
			present = false
		}
		if !present && len(f.Default) > 0 && !k.strip {
			if fallback, err := decodeJSON(f.Default); err == nil {
				value, present = fallback, true
			}
		}
		variant := slices.Contains(variants, f.Name)
		switch {
		case variant && f.Name != selected:
			if present {
				k.fail(at, "is only allowed when %s is %q", s.Keyed, f.Name)
			}
		case !present:
			if f.Required || (variant && k.needed(&f.Schema)) {
				k.fail(at, "is required")
			}
		default:
			out[f.Name] = k.value(at, &f.Schema, value)
		}
	}
	return out
}

// needed reports whether a value of s has anything the caller must supply.
func (k *checker) needed(s *Schema) bool {
	s = resolve(s, k.models)
	if s == nil || s.Type != TypeObject {
		return true
	}
	return slices.ContainsFunc(s.Fields, func(f *Field) bool { return f.Required })
}

// coerce turns the text of a query, path or header value into the JSON value
// its schema describes.
func (k *checker) coerce(s *Schema, v any) any {
	s = resolve(s, k.models)
	text, ok := v.(string)
	if s == nil {
		return v
	}
	if list, isList := v.([]any); isList && s.Type == TypeArray {
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = k.coerce(s.Items, item)
		}
		return out
	}
	if !ok {
		return v
	}
	switch s.Type {
	case TypeInteger, TypeNumber:
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return json.Number(text)
		}
	case TypeBoolean:
		if text == "true" || text == "false" {
			return text == "true"
		}
	case TypeArray:
		// A header or path segment lists values separated by commas.
		out := []any{}
		for _, part := range strings.Split(text, ",") {
			out = append(out, k.coerce(s.Items, part))
		}
		return out
	case TypeObject, TypeMap, TypeOneOf, TypeMoney:
		if decoded, err := decodeJSON([]byte(text)); err == nil {
			return decoded
		}
	}
	return v
}

// unchecked is what a request offers before it is validated: values by
// location, as text or as JSON values.
type unchecked struct {
	path, query, header map[string]any
	body                any
	hasBody             bool
}

// inputs validates what a request offers against the contract and returns the
// roots mapping rules read: path, query, header and body.
func (c *Contract) inputs(given unchecked, k *checker) map[string]any {
	path, query, header := map[string]any{}, map[string]any{}, map[string]any{}
	roots := map[string]any{"path": path, "query": query, "header": header}

	declared := map[string]bool{}
	for _, p := range c.Params {
		var from, into map[string]any
		name := p.Name
		switch p.In {
		case InPath:
			from, into = given.path, path
		case InQuery:
			from, into = given.query, query
			declared[p.Name] = true
		case InHeader:
			from, into = given.header, header
			name = strings.ToLower(p.Name)
		default:
			continue
		}
		at := p.In + "." + p.Name
		value, present := from[name]
		if list, many := value.([]any); many && resolve(&p.Schema, k.models) != nil && resolve(&p.Schema, k.models).Type != TypeArray {
			if len(list) != 1 {
				k.fail(at, "must be given once")
				continue
			}
			value = list[0]
		}
		if !present && len(p.Default) > 0 && !k.strip {
			if fallback, err := decodeJSON(p.Default); err == nil {
				value, present = fallback, true
			}
		}
		if !present {
			if p.Required {
				k.fail(at, "is required")
			}
			continue
		}
		into[name] = k.value(at, &p.Schema, k.coerce(&p.Schema, value))
	}
	if c.Paginated {
		declared[ParamLimit], declared[ParamCursor] = true, true
		low, high := float64(1), float64(LimitMax)
		limit := any(json.Number(strconv.Itoa(LimitDefault)))
		if value, present := single(given.query[ParamLimit]); present {
			limit = k.value("query."+ParamLimit, &Schema{Type: TypeInteger, Min: &low, Max: &high}, k.coerce(&Schema{Type: TypeInteger}, value))
		}
		query[ParamLimit] = limit
		if value, present := single(given.query[ParamCursor]); present {
			query[ParamCursor] = k.value("query."+ParamCursor, &Schema{Type: TypeString}, value)
		}
	}
	if !k.strip {
		for name := range given.query {
			if !declared[name] {
				k.fail("query."+name, "is not a parameter of this operation")
			}
		}
	}

	switch {
	case c.Body == nil:
		if given.hasBody && !k.strip {
			k.fail("body", "this operation takes no body")
		}
	case !given.hasBody:
		if c.Body.Required {
			k.fail("body", "is required")
		}
	default:
		roots["body"] = k.value("body", &c.Body.Schema, given.body)
	}
	return roots
}

// single unwraps a query value given once.
func single(v any) (any, bool) {
	if list, ok := v.([]any); ok {
		if len(list) == 0 {
			return nil, false
		}
		return list[0], true
	}
	return v, v != nil
}

// isJSON reports whether a content type carries JSON.
func isJSON(contentType string) bool {
	media, _, _ := strings.Cut(strings.ToLower(contentType), ";")
	media = strings.TrimSpace(media)
	return media == "" || media == "application/json" || strings.HasSuffix(media, "+json")
}

// read validates a caller's request and returns the roots mapping rules read.
func (c *Contract) read(in *Request) (map[string]any, error) {
	given := unchecked{path: map[string]any{}, query: map[string]any{}, header: map[string]any{}}
	for name, value := range in.Path {
		given.path[name] = value
	}
	for name, values := range in.Query {
		list := make([]any, len(values))
		for i, value := range values {
			list[i] = value
		}
		given.query[name] = list
	}
	for name, values := range in.Headers {
		if len(values) > 0 && !reservedHeader(name) {
			given.header[strings.ToLower(name)] = strings.Join(values, ",")
		}
	}
	k := &checker{models: c.Models}
	if len(in.Body) > 0 {
		given.hasBody = true
		switch {
		case c.Body == nil:
		case isJSON(c.Body.ContentType):
			body, err := decodeJSON(in.Body)
			if err != nil {
				return nil, &Error{Status: 400, Code: CodeValidationFailed, Message: "The request body is not valid JSON."}
			}
			given.body = body
		case strings.HasPrefix(strings.ToLower(c.Body.ContentType), "application/x-www-form-urlencoded"):
			form, err := url.ParseQuery(string(in.Body))
			if err != nil {
				return nil, &Error{Status: 400, Code: CodeValidationFailed, Message: "The request body is not a valid form."}
			}
			fields := map[string]any{}
			object := resolve(&c.Body.Schema, c.Models)
			for name, values := range form {
				var value any = values[0]
				if len(values) > 1 {
					list := make([]any, len(values))
					for i, v := range values {
						list[i] = v
					}
					value = list
				}
				if object != nil && object.Field(name) != nil {
					value = k.coerce(&object.Field(name).Schema, value)
				}
				fields[name] = value
			}
			given.body = fields
		default:
			given.body = rawBody(in.Body)
		}
	}
	roots := c.inputs(given, k)
	if len(k.problems) > 0 {
		var shown []string
		for _, problem := range k.sorted()[:min(len(k.problems), 5)] {
			shown = append(shown, problem.Param+": "+problem.Message)
		}
		return nil, &Error{Status: 400, Code: CodeValidationFailed, Message: "The request does not match this operation: " + strings.Join(shown, "; ") + ".", Fields: k.problems}
	}
	return roots, nil
}
