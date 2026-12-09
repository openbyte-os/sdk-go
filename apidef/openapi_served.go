package apidef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// OpenAPIExtensions are the x-ob- keys an operation may carry.
var OpenAPIExtensions = []string{"x-ob-permissions", "x-ob-paginated"}

// BuiltKey is the info key of a served OpenAPI document that holds the day
// the app was built, which Handler adds.
const BuiltKey = "x-ob-built"

// internalRef is where a $ref in a served document may point: a model or a
// shared response of the document itself.
var internalRef = regexp.MustCompile(`^#/components/(schemas|responses)/[^/%]+$`)

// maxKeyLength bounds a mapping key, far past any name an API declares:
// every location under a key repeats it, so a longer one multiplies work.
const maxKeyLength = 256

// statusKey is a key written as digits, as a response's status is.
var statusKey = regexp.MustCompile(`^[1-9][0-9]*$`)

// textOrStatus reports whether a key is text, or a status written as digits.
// A << key is refused as a merge.
func textOrStatus(k *yaml.Node) bool {
	switch k.ShortTag() {
	case "!!str", "!!merge":
		return true
	case "!!int":
		return statusKey.MatchString(k.Value)
	}
	return false
}

var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

func escapePointer(s string) string { return pointerEscaper.Replace(s) }

// problems collects a refusal's problems, up to maxProblems, as
// FieldVersions lists its own.
type problems struct {
	errs []error
	more int
}

func (p *problems) add(err error) {
	if len(p.errs) < maxProblems {
		p.errs = append(p.errs, err)
		return
	}
	p.more++
}

func (p *problems) err() error {
	errs := p.errs
	if p.more > 0 {
		errs = append(slices.Clone(errs), fmt.Errorf("and %d more", p.more))
	}
	return errors.Join(errs...)
}

// shown is a value as a problem quotes it, and shownAt where a problem is:
// each cut short when longer than any an API declares.
func shown(s string) string { return cut(s, 80) }

func shownAt(s string) string { return cut(s, 300) }

func cut(s string, most int) string {
	if runes := []rune(s); len(runes) > most {
		return string(runes[:most]) + "…"
	}
	return s
}

// MaxOpenAPISize bounds a served OpenAPI document, far past a bundled API.
const MaxOpenAPISize = 1 << 20

// IsOpenAPI reports whether raw is an OpenAPI document: JSON with an openapi
// key, or YAML whose first line, past a byte order mark, blank lines,
// comments, directives and one --- marker, is its openapi key. A directive
// is then refused by ParseOpenAPI, so it reads as a bad document, not as no
// document. It reads no more than that, so a reply that is something else,
// such as an app's catch-all page, costs no YAML parse.
func IsOpenAPI(raw []byte) bool {
	if json.Valid(raw) {
		var head struct {
			OpenAPI string `json:"openapi"`
		}
		return json.Unmarshal(raw, &head) == nil && head.OpenAPI != ""
	}
	line, _ := firstLine(raw)
	return bytes.HasPrefix(line, []byte("openapi:"))
}

// firstLine is a YAML document's first line of content, past a byte order
// mark, blank lines, comments, directives and one --- marker, and whether a
// directive (%YAML, %TAG) came before it.
func firstLine(raw []byte) (line []byte, directive bool) {
	started := false
	for line := range bytes.Lines(bytes.TrimPrefix(raw, []byte("\uFEFF"))) {
		trimmed := bytes.TrimSpace(line)
		switch {
		case len(trimmed) == 0 || trimmed[0] == '#':
		case trimmed[0] == '%' && !started:
			directive = true
		case bytes.Equal(trimmed, []byte("---")) && !started:
			started = true
		default:
			return line, directive
		}
	}
	return nil, directive
}

// ParseOpenAPI reads the one OpenAPI 3.1 document an app serves, every $ref
// internal, as the API the gateway serves. Each field and param is given
// info.version as its since.
func ParseOpenAPI(raw []byte) (*API, error) {
	api, _, err := parseOpenAPI(raw)
	return api, err
}

func parseOpenAPI(raw []byte) (*API, *Document, error) {
	if len(raw) > MaxOpenAPISize {
		return nil, nil, fmt.Errorf("api definition: an OpenAPI document is at most %d KiB", MaxOpenAPISize>>10)
	}
	// yaml.v3 refuses any %YAML version but 1.1.
	if _, directive := firstLine(raw); directive {
		return nil, nil, errors.New("api definition: a served document has no YAML directives, such as %YAML; drop them")
	}
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&root); err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("api definition: a served document is one YAML document")
	}
	if err := checkServedYAML(&root); err != nil {
		return nil, nil, err
	}
	doc, err := jsonValues(&root)
	if err != nil {
		return nil, nil, fmt.Errorf("api definition:%w", err)
	}
	api, err := convertOpenAPI(doc)
	if err != nil {
		return nil, nil, err
	}
	latest, err := LatestOf(api.Source())
	if err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	return api, latest, nil
}

// checkServedYAML refuses what a served document must not hold: YAML
// anchors, aliases, << merges and tags; a key that is neither text nor a
// status, or is written twice; and a $ref to anything but the document's own
// models and shared responses. Each is refused as written, before decoding
// can read it otherwise.
func checkServedYAML(n *yaml.Node) error {
	const plainYAML = "a served document has no YAML anchors, aliases, << or tags"
	var errs problems
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		switch {
		case n.Kind == yaml.AliasNode:
			errs.add(fmt.Errorf("api definition:%d: alias *%s: %s", n.Line, shown(n.Value), plainYAML))
		case n.Anchor != "":
			errs.add(fmt.Errorf("api definition:%d: anchor &%s: %s", n.Line, shown(n.Anchor), plainYAML))
		case n.Tag == "!!merge":
			errs.add(fmt.Errorf("api definition:%d: <<: %s", n.Line, plainYAML))
		case n.Style&yaml.TaggedStyle != 0:
			errs.add(fmt.Errorf("api definition:%d: tag %s: %s", n.Line, shown(n.Tag), plainYAML))
		}
		if n.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if !textOrStatus(k) {
					errs.add(fmt.Errorf("api definition:%d: key %s: a key is text, or a status written as digits", k.Line, shown(k.Value)))
				}
				if len(k.Value) > maxKeyLength {
					errs.add(fmt.Errorf("api definition:%d: key %s: a key is at most %d bytes", k.Line, shown(k.Value), maxKeyLength))
				}
				if seen[k.Value] {
					errs.add(fmt.Errorf("api definition:%d: %s is written twice", k.Line, shown(k.Value)))
				}
				seen[k.Value] = true
				if k.Value == "$ref" && (v.Kind != yaml.ScalarNode || !internalRef.MatchString(v.Value)) {
					errs.add(fmt.Errorf("api definition:%d: $ref %q is not the document's own: it points at #/components/schemas/<Name> or #/components/responses/<Name>", v.Line, shown(v.Value)))
				}
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(n)
	return errs.err()
}

// jsonValues reads a checked YAML document as JSON values, numbers as
// json.Number, which is how the conversion reads it. It walks the node tree
// itself: yaml's Decode compares each key of a mapping with every other,
// which a document of many keys turns into quadratic work, and the check has
// already refused a repeated key.
func jsonValues(root *yaml.Node) (map[string]any, error) {
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%d: not a YAML mapping", root.Line)
	}
	v, err := nodeValue(root.Content[0])
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func nodeValue(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			v, err := nodeValue(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			out[n.Content[i].Value] = v
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, len(n.Content))
		for i, item := range n.Content {
			v, err := nodeValue(item)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	return scalarValue(n)
}

// scalarValue is a scalar as YAML resolves it, as a JSON value: a number as
// encoding/json writes it, and a timestamp as a date when it has no time of
// day, else as RFC 3339.
func scalarValue(n *yaml.Node) (any, error) {
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	switch t := v.(type) {
	case int:
		return json.Number(strconv.Itoa(t)), nil
	case int64:
		return json.Number(strconv.FormatInt(t, 10)), nil
	case uint64:
		return json.Number(strconv.FormatUint(t, 10)), nil
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			return nil, fmt.Errorf("%d: %s is not a JSON number", n.Line, shown(n.Value))
		}
		number, err := json.Marshal(t)
		return json.Number(number), err
	case time.Time:
		if t.Equal(t.Truncate(24 * time.Hour)) {
			return t.Format(time.DateOnly), nil
		}
		return t.Format(time.RFC3339Nano), nil
	}
	return v, nil
}

// withBuilt is a served OpenAPI document with info's BuiltKey set to built.
func withBuilt(raw []byte, built Date) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if len(root.Content) != 1 {
		return nil, errors.New("api definition: not a YAML document")
	}
	info := mappingValue(root.Content[0], "info")
	if info == nil || info.Kind != yaml.MappingNode {
		return nil, errors.New("api definition: info is not a mapping")
	}
	if mappingValue(info, BuiltKey) != nil {
		return nil, fmt.Errorf("api definition: info.%s is the platform's", BuiltKey)
	}
	info.Content = append(info.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: BuiltKey},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(built)})
	return MarshalYAML(&root)
}

// mappingValue is the value of key in the mapping m, or nil.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// MarshalYAML writes v as YAML indented by two spaces, as the API files are.
func MarshalYAML(v any) ([]byte, error) {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
