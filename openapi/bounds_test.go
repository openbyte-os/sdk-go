package openapi

import (
	"fmt"
	"regexp/syntax"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// alternation is n two-letter literals, one of which a pattern matches.
func alternation(n int) string {
	literals := make([]string, n)
	for i := range literals {
		literals[i] = fmt.Sprintf("%c%c", 'a'+i%26, 'a'+i/26)
	}
	return strings.Join(literals, "|")
}

// A pattern's estimated size is at least what it compiles to, so one within
// the bound is never compiled past it.
func TestProgramSizeIsAtLeastTheCompiledProgram(t *testing.T) {
	for _, pattern := range []string{
		`(?:` + alternation(150) + `){1000}`, `(?:` + alternation(40) + `){100}`, `(?:a?){1000}`, `(?:(?:a?){30}){30}`,
		`[\p{L}\p{N}]{1000}`, `(?i:abcdefghijklmnop){60}`, `(?:a{0,1000})`, `(?:(?:a|b)?){1000}`, `^[a-z]+(-[a-z]+)*$`, `x*y+z?`, `(?:\b*)`, `(?:(?:a?)*b?)*`, `a{0,}`, `(?:ab){3,}`, `(?:(?:\b){0,}(?:\b){0,}(?:\b){0,}(?:\b){0,}(?:\b){0,}){900}`,
	} {
		parsed, err := syntax.Parse(pattern, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		program, err := syntax.Compile(parsed.Simplify())
		if err != nil {
			t.Fatal(err)
		}
		if size := patternSize(parsed); size <= maxPatternProgram && size < len(program.Inst) {
			t.Errorf("%.40s: estimated %d, compiles to %d", pattern, size, len(program.Inst))
		}
	}
}

// A document of distinct patterns, each too large to compile within the
// bound, is refused without compiling them.
func TestCheckRefusesPatternsTooLargeWithoutCompilingThem(t *testing.T) {
	worst := `(?:` + alternation(150) + `){1000}`
	var b strings.Builder
	for i := 0; b.Len() < 900<<10; i++ {
		fmt.Fprintf(&b, "        p%d: {type: string, pattern: '%s'}\n", i, strings.Replace(worst, "{1000}", fmt.Sprintf("{%d}", 1000-i%900), 1))
	}
	doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n"+b.String(), 1)
	if len(doc) > MaxSize {
		t.Fatalf("%d bytes, over the cap", len(doc))
	}
	measured(t, time.Second, 300, func() { refuses(t, doc, "is too complex a regular expression") })
}

// Matching a long default against a large pattern costs the budget, so it
// is refused rather than run.
func TestCheckChargesMatchingADefault(t *testing.T) {
	size := "        size: {type: integer, minimum: 1}\n"
	field := "        code: {type: string, pattern: \"(?:a?a?a?a?a?){600}z\", default: " + strings.Repeat("a", 900<<10) + "}\n"
	doc := strings.Replace(servedThings, size, size+field, 1)
	within(t, "a long default", time.Second, func() { refuses(t, doc, "the definition is too large") })
}

// deepProperty is a property nested depth objects deep, each named key and
// its depth, holding leaf.
func deepProperty(depth int, key, leaf string) string {
	var b strings.Builder
	indent := "        "
	b.WriteString(indent + "deep:\n")
	for i := 0; i < depth; i++ {
		inner := indent + "  "
		fmt.Fprintf(&b, "%stype: object\n%sproperties:\n%s  %q:\n", inner, inner, inner, key+fmt.Sprint(i))
		indent = inner + "  "
	}
	b.WriteString(indent + "  " + leaf + "\n")
	return b.String()
}

// A long list deep under long names costs its locations, so it is refused
// before each item's location is built.
func TestCheckChargesAListsItemsTheirLocation(t *testing.T) {
	key := strings.Repeat("/", 240)
	var list strings.Builder
	list.WriteString("type: [")
	for list.Len() < 380<<10 {
		list.WriteString("x,")
	}
	list.WriteString("x]")
	doc := strings.Replace(servedThings, "        size: {type: integer, minimum: 1}\n", "        size: {type: integer, minimum: 1}\n"+deepProperty(60, key, list.String()), 1)
	measured(t, 500*time.Millisecond, 300, func() {
		if _, err := Check([]byte(doc)); err == nil {
			t.Error("accepted")
		}
	})
}

// pastDepth nests objects levels deep under keys of keyLength slashes, the
// innermost holding n properties.
func pastDepth(levels, keyLength, n int) string {
	var b strings.Builder
	b.WriteString("        deep: ")
	for i := 0; i < levels; i++ {
		fmt.Fprintf(&b, "{type: object, properties: {? %s%d : ", strings.Repeat("/", keyLength), i)
	}
	b.WriteString("{type: object, properties: {")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "a%d: 0, ", i)
	}
	b.WriteString("}}" + strings.Repeat("}}", levels) + "\n")
	return b.String()
}

// An object's properties at the depth bound cost their locations too.
func TestCheckChargesPropertiesAtTheDepthBound(t *testing.T) {
	size := "        size: {type: integer, minimum: 1}\n"
	doc := strings.Replace(servedThings, size, size+pastDepth(62, 250, 80_000), 1)
	measured(t, 300*time.Millisecond, 300, func() {
		if _, err := Check([]byte(doc)); err == nil {
			t.Error("accepted")
		}
	})
}

// A 4xx's many bad lines under a long path cost their location.
func TestCheckChargesErrorLinesTheirLocation(t *testing.T) {
	long := "/v1/" + strings.Repeat("a", 240)
	doc := strings.Replace(servedThings, "paths:\n", "paths:\n  "+long+":\n    get:\n      operationId: getLong\n      responses:\n        \"204\": {description: Done.}\n        \"404\":\n          description: |-\n"+strings.Repeat("            x\n", 70_000)+"          content: {application/json: {schema: {$ref: \"#/components/schemas/ErrorEnvelope\"}}}\n", 1)
	if len(doc) > MaxSize {
		t.Fatalf("%d bytes, over the cap", len(doc))
	}
	measured(t, 500*time.Millisecond, 300, func() { refuses(t, doc, "the definition is too large") })
}

// A long name is cut short where a refusal names it.
func TestCheckCutsALongNameItEchoes(t *testing.T) {
	long := strings.Repeat("r", 500<<10)
	twice := strings.Replace(servedThings, "operationId: getThing", "operationId: a"+long, 1)
	twice = strings.Replace(twice, "paths:\n", "paths:\n  /v1/others:\n    get:\n      operationId: a"+long+"\n      responses: {\"204\": {description: Done.}}\n", 1)
	for name, doc := range map[string]string{
		"a required name": strings.Replace(servedThings, "      required: [id]\n", "      required: [id, \""+long+"\"]\n", 1),
		"an operationId":  twice,
		"a param name":    strings.Replace(servedThings, "{name: id, in: path", "{name: \""+long+"\", in: path", 1),
		"a param's in":    strings.Replace(servedThings, "{name: id, in: path", "{name: id, in: \""+long+"\"", 1),
		"a param twice":   strings.Replace(servedThings, "        - {name: id, in: path", "        - {name: \""+long+"\", in: query, schema: {type: string}}\n        - {name: \""+long+"\", in: query, schema: {type: string}}\n        - {name: id, in: path", 1),
	} {
		_, err := Check([]byte(doc))
		if err == nil || len(err.Error()) > 4000 {
			t.Errorf("%s: %d bytes of refusal", name, len(fmt.Sprint(err)))
		}
	}
}

// Each of HTTP's and the platform's headers is refused as an operation's
// header, and another is declared.
func TestCheckRefusesEachReservedHeader(t *testing.T) {
	idParam := "        - {name: id, in: path, required: true, schema: {type: string, format: id}}\n"
	headers := []string{
		"Authorization", "Idempotency-Key", "Content-Type", "Content-Length", "Host", "Cookie", "Forwarded",
		"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP",
		"Connection", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade",
		"Ob-Trace", "rubix-app", "X-KX-Workspace", "COOKIE",
	}
	for _, header := range headers {
		doc := strings.Replace(servedThings, idParam, idParam+"        - {name: "+header+", in: header, schema: {type: string}}\n", 1)
		refuses(t, doc, "not a header an operation can declare")
	}
	doc := strings.Replace(servedThings, idParam, idParam+"        - {name: X-Request-Source, in: header, schema: {type: string}}\n", 1)
	if _, err := Check([]byte(doc)); err != nil {
		t.Errorf("an app's own header: %v", err)
	}
}

// A key is at most 256 bytes.
func TestCheckBoundsAKeyAt256Bytes(t *testing.T) {
	size := "        size: {type: integer, minimum: 1}\n"
	at := strings.Replace(servedThings, size, size+"        "+strings.Repeat("a", 256)+": {type: string}\n", 1)
	if _, err := Check([]byte(at)); err != nil {
		t.Errorf("a key of 256 bytes: %v", err)
	}
	refuses(t, strings.Replace(servedThings, size, size+"        "+strings.Repeat("a", 257)+": {type: string}\n", 1), "a key is at most 256 bytes")
}

// MarshalYAML stops writing at MaxSize: deep text, whose every line is
// indented, is refused before it is written out in full.
func TestMarshalYAMLStopsAtMaxSize(t *testing.T) {
	text := &yaml.Node{Kind: yaml.ScalarNode, Value: strings.Repeat("a line\n", 100000), Style: yaml.LiteralStyle}
	doc := text
	for range 700 {
		doc = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "k"}, doc}}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := MarshalYAML(doc)
	runtime.ReadMemStats(&after)
	if err == nil || err.Error() != "api definition: an OpenAPI document is at most 1024 KiB" {
		t.Fatalf("got %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
		t.Errorf("allocated %d MB", allocated>>20)
	}
}

// MarshalYAML writes a document up to MaxSize, and refuses one past it.
func TestMarshalYAMLCapIsMaxSize(t *testing.T) {
	for _, c := range []struct {
		length int
		fits   bool
	}{{MaxSize, true}, {MaxSize + 1, false}} {
		text := &yaml.Node{Kind: yaml.ScalarNode, Value: strings.Repeat("a", c.length-len("\n"))}
		out, err := MarshalYAML(text)
		if wrote := err == nil; wrote != c.fits || (wrote && len(out) != c.length) {
			t.Errorf("%d bytes: wrote %d, %v", c.length, len(out), err)
		}
	}
}
