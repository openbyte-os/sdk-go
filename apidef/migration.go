package apidef

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Migration is the step that serves an older shape of an operation through
// the next one. It upgrades the older request into the next shape's request,
// and downgrades the next shape's response back into the older one.
//
// Op paths address the body (user.name). A parameter or header is addressed
// as $query.x, $path.x or $header.X, and a paginated response's cursor as
// $nextCursor. When a body is a list, the ops that address the body run on
// each of its items.
type Migration struct {
	UpgradeRequest    []*Op     `json:"upgradeRequest,omitempty"`
	DowngradeResponse StatusOps `json:"downgradeResponse,omitempty"`
	// Errors renames an error code of the next shape into one the older shape
	// declares.
	Errors map[string]string `json:"errors,omitempty"`
	Tests  []MigrationTest   `json:"tests,omitempty"`
}

// Limits that keep a step's work bounded: the ops in one list, counting
// those inside each; the size of a value set or default writes; the tests a
// step holds; and the values one request's steps may copy or write.
const (
	maxStepOps      = 64
	maxValueBytes   = 4 << 10
	maxStepTests    = 50
	maxCopiedValues = 100_000
)

// AnyStatus keys the DowngradeResponse ops that apply to every success status.
const AnyStatus = "*"

// StatusOps are response ops keyed by success status. Written as a bare
// list, they apply to every success status, under AnyStatus.
type StatusOps map[string][]*Op

func (s *StatusOps) UnmarshalJSON(raw []byte) error {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '[' {
		var ops []*Op
		if err := strictJSON(raw, &ops); err != nil {
			return err
		}
		*s = StatusOps{AnyStatus: ops}
		return nil
	}
	var byStatus map[string][]*Op
	if err := strictJSON(raw, &byStatus); err != nil {
		return err
	}
	*s = byStatus
	return nil
}

func (s StatusOps) MarshalJSON() ([]byte, error) {
	if ops, ok := s[AnyStatus]; ok && len(s) == 1 {
		return json.Marshal(ops)
	}
	return json.Marshal(map[string][]*Op(s))
}

// For returns the ops that downgrade a response with status.
func (s StatusOps) For(status string) []*Op {
	if ops, ok := s[status]; ok {
		return ops
	}
	return s[AnyStatus]
}

// Op is one change a step makes. Exactly one of its fields is set.
type Op struct {
	Rename  *Move      `json:"rename,omitempty"`
	Copy    *Move      `json:"copy,omitempty"`
	Set     *Write     `json:"set,omitempty"`
	Default *Write     `json:"default,omitempty"`
	Remove  string     `json:"remove,omitempty"`
	Each    *EachOp    `json:"each,omitempty"`
	Format  *FormatOp  `json:"format,omitempty"`
	Convert *ConvertOp `json:"convert,omitempty"`
	Flags   *FlagsOp   `json:"flags,omitempty"`
	Labels  *LabelsOp  `json:"labels,omitempty"`
}

// Move names a value's source and destination.
type Move struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Write puts a constant at a path.
type Write struct {
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// EachOp runs Ops on every item of the list at Path, with paths relative to
// the item.
type EachOp struct {
	Path string `json:"path"`
	Ops  []*Op  `json:"ops"`
}

// MigrationTest is one saved case a step must pass: a request in the older
// shape and the next shape's response to it.
type MigrationTest struct {
	Name    string      `json:"name"`
	Request TestMessage `json:"request"`
	// Upgraded is the request the step must produce, when given.
	Upgraded *TestMessage `json:"upgraded,omitempty"`
	Next     TestMessage  `json:"next"`
	Expect   TestMessage  `json:"expect"`
}

// releaseMonth matches a release name, YYYY-MM.
var releaseMonth = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)

// ValidReleaseMonth reports whether name is written as a release, YYYY-MM.
func ValidReleaseMonth(name string) bool { return releaseMonth.MatchString(name) }

func strictJSON(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(into)
}

// ParseMigration reads a step, refusing keys it does not know.
func ParseMigration(raw []byte) (*Migration, error) {
	m := &Migration{}
	if err := strictJSON(raw, m); err != nil {
		return nil, err
	}
	return m, nil
}

const (
	sideRequest  = "upgradeRequest"
	sideResponse = "downgradeResponse"
)

// dollarRoots are the roots a $-path may name on each side of a step.
var dollarRoots = map[string][]string{
	sideRequest:  {"$query", "$path", "$header"},
	sideResponse: {"$header", "$nextCursor"},
}

// Problems lists everything wrong with the step that can be told without
// the shapes it moves between.
func (m *Migration) Problems() []string {
	var out []string
	fail := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	checkOps(sideRequest, sideRequest, m.UpgradeRequest, false, fail)
	for _, status := range slices.Sorted(maps.Keys(m.DowngradeResponse)) {
		where := sideResponse + " " + status
		if status == AnyStatus {
			where = sideResponse
		} else if !isSuccessStatus(status) {
			fail("%s: a response is keyed by a success status", where)
		}
		checkOps(sideResponse, where, m.DowngradeResponse[status], false, fail)
	}
	for _, next := range slices.Sorted(maps.Keys(m.Errors)) {
		if next == "" || m.Errors[next] == "" {
			fail("errors: rename one code to another")
		}
	}
	if len(m.Tests) > maxStepTests {
		fail("tests: a step has at most %d tests", maxStepTests)
	}
	seen := map[string]bool{}
	for _, test := range m.Tests {
		if test.Name == "" || seen[test.Name] {
			fail("tests: each test has its own name")
		}
		seen[test.Name] = true
	}
	return out
}

// checkOps checks each op of one list in order. A path renamed or removed
// may not be read again until something writes it.
func checkOps(side, where string, ops []*Op, inItem bool, fail func(string, ...any)) {
	if !inItem && countOps(ops) > maxStepOps {
		fail("%s: a list has at most %d ops, counting those inside each", where, maxStepOps)
	}
	var gone []string
	for i, op := range ops {
		at := fmt.Sprintf("%s op %d", where, i+1)
		path := func(p string) bool {
			if problem := pathProblem(side, p, inItem); problem != "" {
				fail("%s: %s", at, problem)
				return false
			}
			return true
		}
		read := func(p string) {
			if path(p) {
				for _, g := range gone {
					if within(p, g) {
						fail("%s: reads %s, which an earlier op renamed or removed", at, p)
					}
				}
			}
		}
		write := func(p string) {
			if path(p) {
				gone = slices.DeleteFunc(gone, func(g string) bool { return within(g, p) })
			}
		}
		switch {
		case op == nil || op.kindCount() != 1:
			fail("%s: an op is exactly one of rename, copy, set, default, remove, each, format, convert, flags or labels", at)
		case op.Rename != nil:
			read(op.Rename.From)
			write(op.Rename.To)
			gone = append(gone, op.Rename.From)
		case op.Copy != nil:
			read(op.Copy.From)
			write(op.Copy.To)
		case op.Set != nil, op.Default != nil:
			w := op.write()
			if _, err := decodeJSON(w.Value); err != nil {
				fail("%s: value must be JSON", at)
			}
			if len(w.Value) > maxValueBytes {
				fail("%s: a value is at most %d bytes", at, maxValueBytes)
			}
			write(w.Path)
		case op.Remove != "":
			read(op.Remove)
			gone = append(gone, op.Remove)
		case op.Each != nil:
			if inItem {
				fail("%s: each cannot be nested", at)
			}
			read(op.Each.Path)
			if len(op.Each.Ops) == 0 {
				fail("%s: each needs ops", at)
			}
			checkOps(side, at+" each", op.Each.Ops, true, fail)
		default:
			reads, writes := op.valueOpPaths()
			for _, p := range reads {
				read(p)
			}
			for _, p := range writes {
				write(p)
			}
			for _, problem := range op.valueOpProblems() {
				fail("%s: %s", at, problem)
			}
		}
	}
}

func countOps(ops []*Op) int {
	n := len(ops)
	for _, op := range ops {
		if op != nil && op.Each != nil {
			n += countOps(op.Each.Ops)
		}
	}
	return n
}

// pathProblem describes what is wrong with an op path on one side of a step.
func pathProblem(side, path string, inItem bool) string {
	segments := strings.Split(path, ".")
	if path == "" || slices.Contains(segments, "") || strings.ContainsAny(path, "[]{}") {
		return fmt.Sprintf("%q is not a path", path)
	}
	if !strings.HasPrefix(path, "$") {
		return ""
	}
	root := segments[0]
	switch {
	case inItem:
		return fmt.Sprintf("%s: inside each, paths are relative to the item", path)
	case !slices.Contains(dollarRoots[side], root):
		return fmt.Sprintf("%s: %s reads and writes %s", path, side, strings.Join(dollarRoots[side], ", "))
	case root == "$nextCursor" && len(segments) != 1, root != "$nextCursor" && len(segments) != 2:
		return fmt.Sprintf("%q is not a path", path)
	}
	return ""
}

// within reports whether path is at or under ancestor.
func within(path, ancestor string) bool {
	return path == ancestor || strings.HasPrefix(path, ancestor+".")
}

// isSuccessStatus reports whether status is a 2xx status code.
func isSuccessStatus(status string) bool {
	return len(status) == 3 && status[0] == '2' && strings.Trim(status, "0123456789") == ""
}

func (op *Op) kindCount() int {
	n := 0
	for _, set := range []bool{op.Rename != nil, op.Copy != nil, op.Set != nil, op.Default != nil, op.Remove != "", op.Each != nil,
		op.Format != nil, op.Convert != nil, op.Flags != nil, op.Labels != nil} {
		if set {
			n++
		}
	}
	return n
}

// moved is the move a rename or copy makes, or nil.
func (op *Op) moved() *Move {
	switch {
	case op == nil:
		return nil
	case op.Rename != nil:
		return op.Rename
	}
	return op.Copy
}

func (op *Op) write() *Write {
	if op.Set != nil {
		return op.Set
	}
	return op.Default
}

// message is a request or response as a step changes it, keyed by the roots
// op paths name: body, and $query, $path, $header or $nextCursor.
type message map[string]any

// address splits an op path into its root and the steps under it.
func address(path string) (string, []string) {
	segments := strings.Split(path, ".")
	if !strings.HasPrefix(path, "$") {
		return "body", segments
	}
	if segments[0] == "$header" && len(segments) > 1 {
		segments[1] = strings.ToLower(segments[1])
	}
	return segments[0], segments[1:]
}

// touchesBody reports whether op reads or writes the body.
func (op *Op) touchesBody() bool {
	var paths []string
	switch {
	case op.Rename != nil:
		paths = []string{op.Rename.From, op.Rename.To}
	case op.Copy != nil:
		paths = []string{op.Copy.From, op.Copy.To}
	case op.Set != nil, op.Default != nil:
		paths = []string{op.write().Path}
	case op.Remove != "":
		paths = []string{op.Remove}
	case op.Each != nil:
		paths = []string{op.Each.Path}
	default:
		reads, writes := op.valueOpPaths()
		paths = append(reads, writes...)
	}
	return slices.ContainsFunc(paths, func(p string) bool { return !strings.HasPrefix(p, "$") })
}

// opRun applies steps' ops, counting the values they copy or write. One
// opRun serves every step of a request.
type opRun struct{ copied int }

// spend counts the values of v, failing once the budget is spent.
func (r *opRun) spend(v any) error {
	r.copied += countValues(v, maxCopiedValues-r.copied)
	if r.copied > maxCopiedValues {
		return fmt.Errorf("copies or writes more than %d values", maxCopiedValues)
	}
	return nil
}

// run applies ops to msg in order. When the body is a list, an op that
// touches the body runs on each item.
func run(ops []*Op, msg message) error { return (&opRun{}).run(ops, msg) }

func (r *opRun) run(ops []*Op, msg message) error {
	for i, op := range ops {
		items, list := msg["body"].([]any)
		if !list || !op.touchesBody() {
			if err := r.apply(op, msg); err != nil {
				return fmt.Errorf("op %d: %w", i+1, err)
			}
			continue
		}
		for n := range items {
			msg["body"] = items[n]
			err := r.apply(op, msg)
			items[n] = msg["body"]
			if err != nil {
				msg["body"] = items
				return fmt.Errorf("op %d, item %d: %w", i+1, n, err)
			}
		}
		msg["body"] = items
	}
	return nil
}

func (r *opRun) apply(op *Op, msg message) error {
	switch {
	case op.Rename != nil:
		if v, ok := msg.get(op.Rename.From); ok {
			msg.remove(op.Rename.From)
			return msg.set(op.Rename.To, v)
		}
	case op.Copy != nil:
		if v, ok := msg.get(op.Copy.From); ok {
			if err := r.spend(v); err != nil {
				return err
			}
			return msg.set(op.Copy.To, clonePlain(v))
		}
	case op.Set != nil, op.Default != nil:
		w := op.write()
		if _, present := msg.get(w.Path); present && op.Default != nil {
			return nil
		}
		v, err := decodeJSON(w.Value)
		if err != nil {
			return err
		}
		if err := r.spend(v); err != nil {
			return err
		}
		return msg.set(w.Path, v)
	case op.Remove != "":
		msg.remove(op.Remove)
	case op.Each != nil:
		v, ok := msg.get(op.Each.Path)
		if !ok {
			return nil
		}
		items, list := v.([]any)
		if !list {
			return fmt.Errorf("%s is not a list", op.Each.Path)
		}
		for n, item := range items {
			inner := message{"body": item}
			if err := r.run(op.Each.Ops, inner); err != nil {
				return fmt.Errorf("%s item %d: %w", op.Each.Path, n, err)
			}
			items[n] = inner["body"]
		}
	default:
		return r.applyValueOp(op, msg)
	}
	return nil
}

func (msg message) get(path string) (any, bool) {
	root, steps := address(path)
	v, ok := msg[root]
	for _, s := range steps {
		object, isObject := v.(map[string]any)
		if !ok || !isObject {
			return nil, false
		}
		v, ok = object[s]
	}
	return v, ok
}

func (msg message) set(path string, value any) error {
	root, steps := address(path)
	if len(steps) == 0 {
		msg[root] = value
		return nil
	}
	parent, ok := msg[root].(map[string]any)
	if !ok {
		if msg[root] != nil {
			return fmt.Errorf("%s: %s is not an object", path, root)
		}
		parent = map[string]any{}
		msg[root] = parent
	}
	for i, s := range steps[:len(steps)-1] {
		child, present := parent[s]
		next, isObject := child.(map[string]any)
		switch {
		case !present || child == nil:
			next = map[string]any{}
			parent[s] = next
		case !isObject:
			return fmt.Errorf("%s: %s is not an object", path, strings.Join(steps[:i+1], "."))
		}
		parent = next
	}
	parent[steps[len(steps)-1]] = value
	return nil
}

func (msg message) remove(path string) {
	root, steps := address(path)
	if len(steps) == 0 {
		delete(msg, root)
		return
	}
	parent, ok := msg[root].(map[string]any)
	for _, s := range steps[:len(steps)-1] {
		if !ok {
			return
		}
		parent, ok = parent[s].(map[string]any)
	}
	if ok {
		delete(parent, steps[len(steps)-1])
	}
}

// countValues counts the values in v, stopping once past limit.
func countValues(v any, limit int) int {
	n := 1
	switch t := v.(type) {
	case map[string]any:
		for _, item := range t {
			if n > limit {
				break
			}
			n += countValues(item, limit-n)
		}
	case []any:
		for _, item := range t {
			if n > limit {
				break
			}
			n += countValues(item, limit-n)
		}
	}
	return n
}

// clonePlain copies a decoded JSON value, so a copy and its source can change
// apart.
func clonePlain(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = clonePlain(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = clonePlain(item)
		}
		return out
	}
	return v
}

// upgrade turns the roots of an older request into the next shape's
// unchecked request.
func (m *Migration) upgrade(r *opRun, roots map[string]any) (unchecked, error) {
	msg := message{}
	for root, key := range map[string]string{"$query": "query", "$path": "path", "$header": "header"} {
		object, _ := clonePlain(roots[key]).(map[string]any)
		if object == nil {
			object = map[string]any{}
		}
		msg[root] = object
	}
	if body, ok := roots["body"]; ok {
		msg["body"] = clonePlain(body)
	}
	if err := r.run(m.UpgradeRequest, msg); err != nil {
		return unchecked{}, err
	}
	given := unchecked{}
	given.query, _ = msg["$query"].(map[string]any)
	given.path, _ = msg["$path"].(map[string]any)
	given.header, _ = msg["$header"].(map[string]any)
	given.body, given.hasBody = msg["body"]
	return given, nil
}

// downgrade turns the next shape's response into what the older shape's
// rules would build: body, header and nextCursor. status is the older
// shape's status for the response, which picks the ops.
func (m *Migration) downgrade(r *opRun, out *outcome, status int) (map[string]any, error) {
	header, _ := clonePlain(out.header).(map[string]any)
	if header == nil {
		header = map[string]any{}
	}
	msg := message{"$header": header}
	if out.body != nil {
		msg["body"] = clonePlain(out.body)
	}
	if out.next != nil {
		msg["$nextCursor"] = out.next
	}
	if err := r.run(m.DowngradeResponse.For(strconv.Itoa(status)), msg); err != nil {
		return nil, err
	}
	built := map[string]any{"header": msg["$header"]}
	if body, ok := msg["body"]; ok {
		built["body"] = body
	}
	if next, ok := msg["$nextCursor"]; ok {
		built["nextCursor"] = next
	}
	return built, nil
}

// renamed is the error the older shape returns for err from the next shape:
// err itself when older declares its code, the renamed code when the step
// renames it to one older declares, and otherwise nothing.
func (m *Migration) renamed(older *Revision, err *Error) *Error {
	if declared := older.errorCode(err.Code); declared != nil {
		return declaredError(declared, err.Detail)
	}
	to, ok := m.Errors[err.Code]
	declared := older.errorCode(to)
	if !ok || declared == nil {
		return nil
	}
	return declaredError(declared, err.Detail)
}
