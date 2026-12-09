package apidef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// OpenAPIExtensions are the x-ob- keys an operation may carry.
var OpenAPIExtensions = []string{"x-ob-permissions", "x-ob-paginated"}

// BuiltKey is the info key of a served OpenAPI document that holds the day
// the app was built, which Handler adds.
const BuiltKey = "x-ob-built"

// platformFile is k4's file of the platform's shared schemas, as an app's
// files name it.
const platformFile = "platform.yaml"

// internalRef is where a $ref in a served document may point: a model or a
// shared response of the document itself.
var internalRef = regexp.MustCompile(`^#/components/(schemas|responses)/[^/%]+$`)

var pointerEscaper = strings.NewReplacer("~", "~0", "/", "~1")

func escapePointer(s string) string { return pointerEscaper.Replace(s) }

// IsOpenAPI reports whether raw is an OpenAPI document, in YAML or JSON.
func IsOpenAPI(raw []byte) bool {
	var head struct {
		OpenAPI string `yaml:"openapi"`
	}
	return yaml.Unmarshal(raw, &head) == nil && head.OpenAPI != ""
}

// ParseOpenAPI reads the one OpenAPI 3.1 document an app serves, every $ref
// internal, as the API the gateway serves. Each field and param is given
// info.version as its since.
func ParseOpenAPI(raw []byte) (*API, error) {
	api, _, err := parseOpenAPI(raw)
	return api, err
}

func parseOpenAPI(raw []byte) (*API, *Document, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	if err := checkServedYAML(&root); err != nil {
		return nil, nil, err
	}
	doc, err := jsonValues(&root)
	if err != nil {
		return nil, nil, fmt.Errorf("api definition: %w", err)
	}
	api, err := convertOpenAPI(doc)
	if err != nil {
		return nil, nil, err
	}
	latest, err := LatestOf(api.Source())
	if err != nil {
		return nil, nil, err
	}
	return api, latest, nil
}

// checkServedYAML refuses what a served document must not hold: YAML
// anchors, aliases and << merges, a key written twice, and a $ref to
// anything but the document's own models and shared responses.
func checkServedYAML(n *yaml.Node) error {
	var errs []error
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		switch {
		case n.Kind == yaml.AliasNode:
			errs = append(errs, fmt.Errorf("api definition:%d: alias *%s: a served document has no YAML anchors, aliases or <<", n.Line, n.Value))
		case n.Anchor != "":
			errs = append(errs, fmt.Errorf("api definition:%d: anchor &%s: a served document has no YAML anchors, aliases or <<", n.Line, n.Anchor))
		case n.Tag == "!!merge":
			errs = append(errs, fmt.Errorf("api definition:%d: <<: a served document has no YAML anchors, aliases or <<", n.Line))
		}
		if n.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if seen[k.Value] {
					errs = append(errs, fmt.Errorf("api definition:%d: %s is written twice", k.Line, k.Value))
				}
				seen[k.Value] = true
				if k.Value == "$ref" && (v.Kind != yaml.ScalarNode || !internalRef.MatchString(v.Value)) {
					errs = append(errs, fmt.Errorf("api definition:%d: $ref %q is not the document's own: it points at #/components/schemas/<Name> or #/components/responses/<Name>", v.Line, v.Value))
				}
			}
		}
		for _, child := range n.Content {
			walk(child)
		}
	}
	walk(n)
	return errors.Join(errs...)
}

// jsonValues decodes a YAML document as JSON values, numbers kept as
// written, which is how the conversion reads it.
func jsonValues(root *yaml.Node) (map[string]any, error) {
	var v any
	if err := root.Decode(&v); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(asJSON(v))
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// asJSON turns a decoded YAML value into one JSON can encode: keys become
// strings, so a status written as 200 keys its response, and a date is
// written as YAML spelled it.
func asJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			t[k] = asJSON(item)
		}
		return t
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[fmt.Sprint(k)] = asJSON(item)
		}
		return out
	case []any:
		for i, item := range t {
			t[i] = asJSON(item)
		}
		return t
	case time.Time:
		if t.Equal(t.Truncate(24 * time.Hour)) {
			return t.Format(time.DateOnly)
		}
		return t.Format(time.RFC3339Nano)
	}
	return v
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
	var info *yaml.Node
	top := root.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "info" {
			info = top.Content[i+1]
		}
	}
	if info == nil || info.Kind != yaml.MappingNode {
		return nil, errors.New("api definition: info is not a mapping")
	}
	for i := 0; i+1 < len(info.Content); i += 2 {
		if info.Content[i].Value == BuiltKey {
			return nil, fmt.Errorf("api definition: info.%s is the platform's", BuiltKey)
		}
	}
	info.Content = append(info.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: BuiltKey},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(built)})
	return MarshalYAML(&root)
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
