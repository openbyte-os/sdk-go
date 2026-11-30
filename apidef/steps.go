package apidef

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Step is one change made to a value on its way between the public request or
// response and the app. A rule's steps run in order, each on the result of
// the one before, after the rule's enum and conversion.
type Step struct {
	// Op names the step: one of StepOps.
	Op string `json:"op"`
	// Arg is the step's setting, where it has one: the text to add for
	// prefix, the expression for expr, the layouts for date as "from>to".
	Arg string `json:"arg,omitempty"`
	// Map holds the pairs of replace and enum.
	Map map[string]string `json:"map,omitempty"`
}

// StepOps are the steps a rule can stack, with what each does.
var StepOps = map[string]string{
	"trim":     "Removes spaces from both ends",
	"lower":    "Makes text lower case",
	"upper":    "Makes text upper case",
	"collapse": "Turns every run of spaces into one space",
	"digits":   "Keeps only the digits",
	"prefix":   "Adds Arg to the start",
	"suffix":   "Adds Arg to the end",
	"replace":  "Replaces each key of Map with its value",
	"truncate": "Keeps the first Arg characters",
	"sha256":   "Replaces the value with its SHA-256, in hex",
	"multiply": "Multiplies a number by Arg",
	"divide":   "Divides a number by Arg",
	"round":    "Rounds a number to Arg decimal places",
	"date":     "Rewrites a date or time from one layout to another: Arg is from>to",
	"enum":     "Translates each key of Map to its value; Arg, when set, is the value for anything else",
	"default":  "Uses Arg, as JSON, when there is no value",
	"expr":     "Works the value out from the expression in Arg, which reads it as value",
}

// Date layouts a date step names, beside Go reference layouts such as
// 02/01/2006.
var dateLayouts = map[string]string{
	"rfc3339": time.RFC3339Nano, "date": time.DateOnly, "datetime": time.DateTime,
}

// maxStepText bounds what a step can make, so a stack cannot build
// unbounded values from small ones.
const maxStepText = 1 << 16

// runSteps applies steps in order to one value. A value that is absent stays
// absent, except where a default step gives it one.
func runSteps(steps []*Step, v any) (any, error) {
	for _, step := range steps {
		if step.Op == "default" {
			if v == absent || v == nil {
				var err error
				if v, err = decodeJSON([]byte(step.Arg)); err != nil {
					return nil, fmt.Errorf("default: %w", err)
				}
			}
			continue
		}
		if v == absent || v == nil {
			continue
		}
		next, err := step.apply(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", step.Op, err)
		}
		if s, ok := next.(string); ok && len(s) > maxStepText {
			return nil, fmt.Errorf("%s: the result is longer than %d characters", step.Op, maxStepText)
		}
		v = next
	}
	return v, nil
}

func (step *Step) apply(v any) (any, error) {
	textOf := func() (string, error) {
		s, ok := text(v)
		if !ok {
			return "", errors.New("needs text, a number or true/false")
		}
		return s, nil
	}
	numberOf := func() (float64, error) {
		s, ok := text(v)
		if !ok {
			return 0, errors.New("needs a number")
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0, errors.New("needs a number")
		}
		return f, nil
	}
	argNumber := func() (float64, error) {
		f, err := strconv.ParseFloat(step.Arg, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", step.Arg)
		}
		return f, nil
	}
	switch step.Op {
	case "trim", "lower", "upper", "collapse", "digits", "prefix", "suffix", "replace", "truncate", "sha256":
		s, err := textOf()
		if err != nil {
			return nil, err
		}
		switch step.Op {
		case "trim":
			return strings.TrimSpace(s), nil
		case "lower":
			return strings.ToLower(s), nil
		case "upper":
			return strings.ToUpper(s), nil
		case "collapse":
			return strings.Join(strings.Fields(s), " "), nil
		case "digits":
			return strings.Map(func(r rune) rune {
				if unicode.IsDigit(r) {
					return r
				}
				return -1
			}, s), nil
		case "prefix":
			return step.Arg + s, nil
		case "suffix":
			return s + step.Arg, nil
		case "replace":
			for _, from := range keys(step.Map, nil) {
				s = strings.ReplaceAll(s, from, step.Map[from])
			}
			return s, nil
		case "truncate":
			n, err := strconv.Atoi(step.Arg)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%q is not a length", step.Arg)
			}
			if runes := []rune(s); len(runes) > n {
				return string(runes[:n]), nil
			}
			return s, nil
		default:
			sum := sha256.Sum256([]byte(s))
			return hex.EncodeToString(sum[:]), nil
		}
	case "multiply", "divide", "round":
		f, err := numberOf()
		if err != nil {
			return nil, err
		}
		arg, err := argNumber()
		if err != nil {
			return nil, err
		}
		switch step.Op {
		case "multiply":
			f *= arg
		case "divide":
			if arg == 0 {
				return nil, errors.New("cannot divide by 0")
			}
			f /= arg
		default:
			scale := math.Pow(10, arg)
			f = math.Round(f*scale) / scale
		}
		return number(f), nil
	case "date":
		s, err := textOf()
		if err != nil {
			return nil, err
		}
		from, to, ok := strings.Cut(step.Arg, ">")
		if !ok {
			return nil, errors.New("the layouts are written from>to")
		}
		at, err := parseWhen(s, from)
		if err != nil {
			return nil, err
		}
		return formatWhen(at, to), nil
	case "enum":
		key, err := textOf()
		if err != nil {
			return nil, err
		}
		if out, listed := step.Map[key]; listed {
			return out, nil
		}
		if step.Arg != "" {
			return step.Arg, nil
		}
		return nil, fmt.Errorf("%q has no translation", key)
	case "expr":
		return evalExpr(step.Arg, v)
	}
	return nil, fmt.Errorf("unknown step %q", step.Op)
}

// number writes a float as a JSON number, without a fraction when it has none.
func number(f float64) json.Number {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return json.Number(strconv.FormatInt(int64(f), 10))
	}
	return json.Number(strconv.FormatFloat(f, 'f', -1, 64))
}

func layout(name string) string {
	if known, ok := dateLayouts[name]; ok {
		return known
	}
	return name
}

func parseWhen(s, from string) (time.Time, error) {
	switch from {
	case "epochSeconds", "epochMillis":
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("%q is not %s", s, from)
		}
		if from == "epochMillis" {
			return time.UnixMilli(n).UTC(), nil
		}
		return time.Unix(n, 0).UTC(), nil
	}
	at, err := time.Parse(layout(from), s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q does not match %s", s, from)
	}
	return at, nil
}

func formatWhen(at time.Time, to string) any {
	switch to {
	case "epochSeconds":
		return json.Number(strconv.FormatInt(at.Unix(), 10))
	case "epochMillis":
		return json.Number(strconv.FormatInt(at.UnixMilli(), 10))
	}
	return at.UTC().Format(layout(to))
}

// RunSteps applies steps in order to a value decoded from JSON, as a rule
// does. A nil value is no value: only a default step gives it one.
func RunSteps(steps []*Step, v any) (any, error) {
	if v == nil {
		v = absent
	}
	out, err := runSteps(steps, plain(v))
	if out == absent {
		return nil, err
	}
	return out, err
}

// StepProblems lists what is wrong with steps that can be seen without
// running them.
func StepProblems(steps []*Step) []string { return stepProblems(steps) }

// stepProblems lists what is wrong with a rule's steps that can be seen
// without running them.
func stepProblems(steps []*Step) []string {
	var out []string
	for i, step := range steps {
		at := fmt.Sprintf("step %d (%s)", i+1, step.Op)
		if _, known := StepOps[step.Op]; !known {
			out = append(out, at+": unknown step")
			continue
		}
		switch step.Op {
		case "prefix", "suffix", "multiply", "divide", "round", "truncate", "date", "default", "expr":
			if step.Arg == "" {
				out = append(out, at+": needs a setting")
			}
		case "replace", "enum":
			if len(step.Map) == 0 {
				out = append(out, at+": needs at least one pair")
			}
		}
		switch step.Op {
		case "multiply", "divide", "round":
			if _, err := strconv.ParseFloat(step.Arg, 64); err != nil {
				out = append(out, at+": "+step.Arg+" is not a number")
			}
		case "truncate":
			if n, err := strconv.Atoi(step.Arg); err != nil || n < 0 {
				out = append(out, at+": "+step.Arg+" is not a length")
			}
		case "date":
			if _, _, ok := strings.Cut(step.Arg, ">"); !ok {
				out = append(out, at+": the layouts are written from>to")
			}
		case "default":
			if !json.Valid([]byte(step.Arg)) {
				out = append(out, at+": the default is not JSON")
			}
		case "expr":
			if _, err := parseExpr(step.Arg); err != nil {
				out = append(out, at+": "+err.Error())
			}
		}
	}
	return out
}

// StepNames lists the step ops in sorted order.
func StepNames() []string {
	names := make([]string, 0, len(StepOps))
	for name := range StepOps {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
