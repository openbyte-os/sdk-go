package apidef

import "encoding/json"

// Contract is the public shape of one operation revision.
type Contract struct {
	Method      string       `json:"method,omitempty"`
	Path        string       `json:"path,omitempty"` // relative to the app's public prefix
	Summary     string       `json:"summary,omitempty"`
	Description string       `json:"description,omitempty"`
	Tags        []string     `json:"tags,omitempty"`
	Deprecated  *Deprecation `json:"deprecated,omitempty"`

	// Paginated gives a list operation the platform's cursor pagination: the
	// limit and cursor query parameters, and a 200 body of
	// {"items": [...], "hasMore": bool, "nextCursor": ...} wrapped around the
	// declared array.
	Paginated bool `json:"paginated,omitempty"`

	Params    []*Param             `json:"params,omitempty"`
	Body      *Body                `json:"body,omitempty"`
	Responses map[string]*Response `json:"responses,omitempty"` // keyed by status code
	// Errors are the public error codes this operation can return in the
	// platform's shared error envelope.
	Errors []*ErrorCode `json:"errors,omitempty"`

	// Models are the named schemas this revision refers to. Each revision
	// carries its own copy, so a later edit to a model leaves it untouched.
	Models map[string]*Schema `json:"models,omitempty"`
}

// Deprecation marks something callers should stop using. It keeps working.
type Deprecation struct {
	// Since is the day an operation was deprecated. Apply fills it in.
	Since Date   `json:"since,omitempty"`
	Note  string `json:"note,omitempty"` // what to use instead
}

// Param is a query, path or header input.
type Param struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required,omitempty"`
	// Since is the app version that introduced it (see FieldVersions).
	Since string `json:"since,omitempty"`
	Schema
}

const (
	InQuery  = "query"
	InPath   = "path"
	InHeader = "header"
)

type Body struct {
	ContentType string `json:"contentType,omitempty"` // application/json when empty
	Required    bool   `json:"required,omitempty"`
	Schema
}

type Response struct {
	Description string `json:"description,omitempty"`
	ContentType string `json:"contentType,omitempty"` // application/json when empty
	// Schema is nil for a response without a body.
	Schema *Schema `json:"schema,omitempty"`
}

type ErrorCode struct {
	Code        string `json:"code"`
	Status      int    `json:"status"`
	Description string `json:"description,omitempty"`
}

// Schema types. The platform types carry a fixed public representation that is
// the same for every app.
const (
	TypeString  = "string"
	TypeInteger = "integer"
	TypeNumber  = "number"
	TypeBoolean = "boolean"
	TypeBinary  = "binary"
	TypeEnum    = "enum"
	TypeObject  = "object"
	TypeArray   = "array"
	TypeMap     = "map"   // string keys, Items values
	TypeRef     = "ref"   // the model named by Ref
	TypeOneOf   = "oneOf" // inline variants chosen by Discriminator

	TypeID        = "id"        // opaque string
	TypeTimestamp = "timestamp" // RFC 3339, UTC
	TypeDate      = "date"      // YYYY-MM-DD
	TypeMoney     = "money"     // {"amount": minor units, "currency": ISO 4217}
	TypeCurrency  = "currency"  // ISO 4217
	TypeCountry   = "country"   // ISO 3166-1 alpha-2
	TypeLanguage  = "language"  // BCP 47
	TypeDuration  = "duration"  // ISO 8601
	// TypeMetadata is a caller's own key-value pairs on a record: up to
	// MetadataKeys string keys of up to MetadataKeyLength characters, without
	// [ or ], each with a string of up to MetadataValueLength characters.
	TypeMetadata = "metadata"
)

// Limits of a metadata value, the same as Stripe's.
const (
	MetadataKeys        = 50
	MetadataKeyLength   = 40
	MetadataValueLength = 500
)

// Schema describes a value.
type Schema struct {
	Type        string          `json:"type,omitempty"`
	Ref         string          `json:"ref,omitempty"`
	Description string          `json:"description,omitempty"`
	Example     json.RawMessage `json:"example,omitempty"`
	Deprecated  *Deprecation    `json:"deprecated,omitempty"`
	Nullable    bool            `json:"nullable,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`

	// Min and Max bound a number's value, a string's length, or the number of
	// entries in an array or map.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
	// ExclusiveMin, ExclusiveMax, MultipleOf and Unique are declared and
	// documented; the gateway does not enforce them. ExclusiveMin and
	// ExclusiveMax bound a number, the bound itself excluded. MultipleOf is a
	// number a value is an exact multiple of. Unique says an array of scalars
	// holds distinct items.
	ExclusiveMin *float64 `json:"exclusiveMin,omitempty"`
	ExclusiveMax *float64 `json:"exclusiveMax,omitempty"`
	MultipleOf   *float64 `json:"multipleOf,omitempty"`
	Unique       bool     `json:"unique,omitempty"`
	Pattern      string   `json:"pattern,omitempty"`
	// Format is a shape a string must have: one of Formats.
	Format string `json:"format,omitempty"`

	Enum []*EnumValue `json:"enum,omitempty"`
	// Open marks an enum that may gain values without a new version. A
	// caller must accept a value it does not list.
	Open   bool     `json:"open,omitempty"`
	Fields []*Field `json:"fields,omitempty"`
	Items  *Schema  `json:"items,omitempty"`

	// Keyed names an enum field of an object. The object then holds exactly one
	// further field, named after that field's value:
	// {"type": "recurring", "recurring": {...}}.
	Keyed string `json:"keyed,omitempty"`

	// Discriminator and Variants describe a oneOf: the variant is chosen by the
	// value of the discriminator field, which every variant declares.
	Discriminator string             `json:"discriminator,omitempty"`
	Variants      map[string]*Schema `json:"variants,omitempty"`
}

type EnumValue struct {
	Value       string       `json:"value"`
	Description string       `json:"description,omitempty"`
	Deprecated  *Deprecation `json:"deprecated,omitempty"`
}

// Field is a named member of an object.
type Field struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
	// Since is the app version that introduced it (see FieldVersions).
	Since string `json:"since,omitempty"`
	Schema
}

// Field returns the member called name, or nil.
func (s *Schema) Field(name string) *Field {
	for _, f := range s.Fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// resolve follows refs through models and returns the schema they lead to.
// A dangling or circular ref returns nil.
func resolve(s *Schema, models map[string]*Schema) *Schema {
	for hops := 0; s != nil && s.Type == TypeRef; hops++ {
		if hops > len(models) {
			return nil
		}
		s = models[s.Ref]
	}
	return s
}

// walk calls visit for s and every schema nested inside it. Refs are visited
// as refs; visit decides whether to follow them.
func walk(s *Schema, visit func(*Schema)) {
	if s == nil {
		return
	}
	visit(s)
	for _, f := range s.Fields {
		walk(&f.Schema, visit)
	}
	walk(s.Items, visit)
	for _, v := range s.Variants {
		walk(v, visit)
	}
}

// schemas calls visit for every top-level schema of the contract: params, the
// body and each response.
func (c *Contract) schemas(visit func(where string, s *Schema)) {
	for _, p := range c.Params {
		visit(p.In+"."+p.Name, &p.Schema)
	}
	if c.Body != nil {
		visit("body", &c.Body.Schema)
	}
	for status, r := range c.Responses {
		if r != nil && r.Schema != nil {
			visit("response."+status, r.Schema)
		}
	}
}

// Formats are the shapes a string field can be held to, with what each allows.
var Formats = map[string]string{
	"email":        "An email address",
	"uuid":         "A UUID, such as 123e4567-e89b-12d3-a456-426614174000",
	"uri":          "An absolute http or https URL",
	"hostname":     "A host name, such as api.example.com",
	"ip":           "An IPv4 or IPv6 address",
	"phone":        "A phone number in E.164, such as +447700900123",
	"slug":         "Lower-case letters, digits and hyphens",
	"alphanumeric": "Letters and digits only",
	"numeric":      "Digits only",
	"plain":        "Printable text with no control characters or markup",
}
