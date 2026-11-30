package apidef

import (
	"regexp"
	"strings"
	"unicode"
)

// PublicName is the platform's camelCase spelling of a name the app uses,
// such as display_name or DisplayName for displayName.
func PublicName(name string) string {
	var b strings.Builder
	upper := false
	for _, r := range name {
		switch {
		case r == '_' || r == '-' || r == ' ' || r == '.':
			upper = b.Len() > 0
		case b.Len() == 0:
			b.WriteRune(unicode.ToLower(r))
		case upper:
			b.WriteRune(unicode.ToUpper(r))
			upper = false
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" || !unicode.IsLetter(rune(out[0])) {
		out = "value" + out
	}
	return out
}

// appPrefix is the start of an app path that says it is an API, and which
// version: /api, /api/v1, /v2.
var appPrefix = regexp.MustCompile(`^(/api)?(/v[0-9]+)?(/|$)`)

// PublicPath is an app path as a public path: without a leading /api or
// version segment, since the public API has its own versions.
func PublicPath(path string) string {
	out := appPrefix.ReplaceAllString(path, "/")
	if out == "/" && path != "/" {
		return path
	}
	return out
}

// Mirror makes a public operation from an endpoint of the app's own API: the
// same method, path, parameters, body and responses, with names in the
// platform's spelling, and a mapping that carries every value across under
// its own name. It is the starting point a developer adjusts.
func Mirror(endpoint *Contract) *Revision {
	rev := &Revision{Contract: Contract{
		Method: endpoint.Method, Summary: endpoint.Summary, Description: endpoint.Description, Tags: endpoint.Tags,
		Paginated: endpoint.Paginated, Models: map[string]*Schema{},
	}}
	call := &Call{Name: "app", Method: endpoint.Method, Path: endpoint.Path}
	mapping := &Mapping{Calls: []*Call{call}, Response: map[string][]*Rule{}}

	// The public path is the app's, less a leading /api and version, with
	// its placeholders in the platform's spelling.
	rev.Path = placeholder.ReplaceAllStringFunc(PublicPath(endpoint.Path), func(match string) string {
		return "{" + PublicName(match[1:len(match)-1]) + "}"
	})
	for _, p := range endpoint.Params {
		public := &Param{Name: PublicName(p.Name), In: p.In, Required: p.Required || p.In == InPath, Schema: *publicSchema(&p.Schema, rev.Models, endpoint.Models)}
		if p.In == InHeader {
			public.Name = p.Name
		}
		rev.Params = append(rev.Params, public)
		call.Send = append(call.Send, &Rule{To: p.In + "." + p.Name, From: p.In + "." + public.Name})
	}
	if endpoint.Body != nil {
		rev.Body = &Body{ContentType: endpoint.Body.ContentType, Required: endpoint.Body.Required, Schema: *publicSchema(&endpoint.Body.Schema, rev.Models, endpoint.Models)}
		for _, pair := range pairs("body", "body", &endpoint.Body.Schema, endpoint.Models, 0) {
			call.Send = append(call.Send, &Rule{To: pair[1], From: pair[0]})
		}
	}
	for status, response := range endpoint.Responses {
		rev.Responses = mapValues(rev.Responses, status, &Response{Description: response.Description, ContentType: response.ContentType})
		if response.Schema == nil {
			continue
		}
		rev.Responses[status].Schema = publicSchema(response.Schema, rev.Models, endpoint.Models)
		for _, pair := range pairs("body", "app.body", response.Schema, endpoint.Models, 0) {
			mapping.Response[status] = append(mapping.Response[status], &Rule{To: pair[0], From: pair[1]})
		}
	}
	rev.Mapping = mapping
	return rev
}

func mapValues(m map[string]*Response, key string, v *Response) map[string]*Response {
	if m == nil {
		m = map[string]*Response{}
	}
	m[key] = v
	return m
}

// publicSchema copies an app schema with its field and model names in the
// platform's spelling, adding the models it refers to.
func publicSchema(s *Schema, into, from map[string]*Schema) *Schema {
	out := clone(s)
	var rename func(*Schema)
	rename = func(s *Schema) {
		if s == nil {
			return
		}
		if s.Type == TypeRef {
			name := publicModelName(s.Ref)
			if into[name] == nil && from[s.Ref] != nil {
				into[name] = &Schema{}
				*into[name] = *publicSchema(from[s.Ref], into, from)
			}
			s.Ref = name
		}
		for _, f := range s.Fields {
			f.Name = PublicName(f.Name)
			// The app's own key-value pairs are the platform's metadata, so
			// they are checked the same way on every API.
			if f.Name == "metadata" && f.Type == TypeMap && f.Items != nil && f.Items.Type == TypeString {
				f.Schema = Schema{Type: TypeMetadata, Description: f.Description}
			}
			rename(&f.Schema)
		}
		rename(s.Items)
		for _, v := range s.Variants {
			rename(v)
		}
	}
	rename(out)
	return out
}

func publicModelName(name string) string {
	public := PublicName(name)
	return strings.ToUpper(public[:1]) + public[1:]
}

// pairs lists the leaf values of an app schema as (public path, app path)
// pairs: the public path written under to, the app path read under from.
func pairs(to, from string, s *Schema, models map[string]*Schema, depth int) [][2]string {
	s = resolve(s, models)
	if s == nil || depth > 8 {
		return nil
	}
	switch {
	case s.Type == TypeObject && len(s.Fields) > 0:
		var out [][2]string
		for _, f := range s.Fields {
			out = append(out, pairs(to+"."+PublicName(f.Name), from+"."+f.Name, &f.Schema, models, depth+1)...)
		}
		return out
	case s.Type == TypeArray && s.Items != nil:
		return pairs(to+"[]", from+"[]", s.Items, models, depth+1)
	}
	return [][2]string{{to, from}}
}
