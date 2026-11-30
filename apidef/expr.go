package apidef

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// An expression works a value out in one line, for an expr step. It reads the
// value as value, and is made of text in double quotes, numbers, true, false,
// calls of the functions in exprFuncs, + (adding numbers or joining text), the
// comparisons == and !=, and cond ? then : else. There are no loops,
// variables or side effects, so an expression always finishes, in time
// proportional to its length.
//
//	upper(trim(value))
//	value == "1" ? "ACTIVE" : "INACTIVE"
//	"GB-" + substr(value, 0, 6)

// maxExprLength bounds an expression.
const maxExprLength = 500

var exprFuncs = map[string]func(args []any) (any, error){
	"trim":    oneText(strings.TrimSpace),
	"lower":   oneText(strings.ToLower),
	"upper":   oneText(strings.ToUpper),
	"len":     func(a []any) (any, error) { s, err := textArg(a, 1); return number(float64(len([]rune(s)))), err },
	"string":  func(a []any) (any, error) { return textArg(a, 1) },
	"number":  func(a []any) (any, error) { return numberArg(a, 0, 1) },
	"replace": func(a []any) (any, error) { return threeText(a, strings.ReplaceAll) },
	"contains": func(a []any) (any, error) {
		s, sub, err := twoText(a)
		return strings.Contains(s, sub), err
	},
	"startsWith": func(a []any) (any, error) {
		s, sub, err := twoText(a)
		return strings.HasPrefix(s, sub), err
	},
	"endsWith": func(a []any) (any, error) {
		s, sub, err := twoText(a)
		return strings.HasSuffix(s, sub), err
	},
	"substr": func(a []any) (any, error) {
		if len(a) != 3 {
			return nil, errors.New("substr takes text, a start and a length")
		}
		s, _ := text(a[0])
		start, err := numberArg(a, 1, 3)
		if err != nil {
			return nil, err
		}
		n, err := numberArg(a, 2, 3)
		if err != nil {
			return nil, err
		}
		runes := []rune(s)
		from := min(max(int(start), 0), len(runes))
		to := min(from+max(int(n), 0), len(runes))
		return string(runes[from:to]), nil
	},
	"coalesce": func(a []any) (any, error) {
		for _, v := range a {
			if v != nil && v != "" {
				return v, nil
			}
		}
		return nil, nil
	},
}

func textArg(a []any, want int) (string, error) {
	if len(a) != want {
		return "", fmt.Errorf("takes %d value", want)
	}
	s, ok := text(a[0])
	if !ok {
		return "", errors.New("needs text")
	}
	return s, nil
}

func numberArg(a []any, i, want int) (float64, error) {
	if len(a) != want {
		return 0, fmt.Errorf("takes %d values", want)
	}
	s, ok := text(a[i])
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if !ok || err != nil {
		return 0, fmt.Errorf("%v is not a number", a[i])
	}
	return f, nil
}

func oneText(f func(string) string) func([]any) (any, error) {
	return func(a []any) (any, error) {
		s, err := textArg(a, 1)
		return f(s), err
	}
}

func twoText(a []any) (string, string, error) {
	if len(a) != 2 {
		return "", "", errors.New("takes 2 values")
	}
	s, _ := text(a[0])
	t, _ := text(a[1])
	return s, t, nil
}

func threeText(a []any, f func(string, string, string) string) (any, error) {
	if len(a) != 3 {
		return nil, errors.New("takes 3 values")
	}
	s, _ := text(a[0])
	t, _ := text(a[1])
	u, _ := text(a[2])
	return f(s, t, u), nil
}

// node is a parsed expression.
type node struct {
	kind  string // literal, value, call, plus, eq, ne, cond
	value any
	name  string
	args  []*node
}

type exprParser struct {
	src string
	at  int
}

func parseExpr(src string) (*node, error) {
	if len(src) > maxExprLength {
		return nil, fmt.Errorf("an expression is at most %d characters", maxExprLength)
	}
	p := &exprParser{src: src}
	n, err := p.cond()
	if err != nil {
		return nil, err
	}
	p.space()
	if p.at != len(p.src) {
		return nil, fmt.Errorf("unexpected %q at %d", p.src[p.at:], p.at+1)
	}
	return n, nil
}

func (p *exprParser) space() {
	for p.at < len(p.src) && p.src[p.at] == ' ' {
		p.at++
	}
}

func (p *exprParser) take(token string) bool {
	p.space()
	if strings.HasPrefix(p.src[p.at:], token) {
		p.at += len(token)
		return true
	}
	return false
}

func (p *exprParser) cond() (*node, error) {
	test, err := p.compare()
	if err != nil || !p.take("?") {
		return test, err
	}
	then, err := p.cond()
	if err != nil {
		return nil, err
	}
	if !p.take(":") {
		return nil, errors.New(`a ? needs a matching :`)
	}
	otherwise, err := p.cond()
	return &node{kind: "cond", args: []*node{test, then, otherwise}}, err
}

func (p *exprParser) compare() (*node, error) {
	left, err := p.sum()
	if err != nil {
		return nil, err
	}
	for _, op := range []struct{ token, kind string }{{"==", "eq"}, {"!=", "ne"}} {
		if p.take(op.token) {
			right, err := p.sum()
			return &node{kind: op.kind, args: []*node{left, right}}, err
		}
	}
	return left, nil
}

func (p *exprParser) sum() (*node, error) {
	left, err := p.term()
	for err == nil && p.take("+") {
		var right *node
		right, err = p.term()
		left = &node{kind: "plus", args: []*node{left, right}}
	}
	return left, err
}

func (p *exprParser) term() (*node, error) {
	p.space()
	if p.at >= len(p.src) {
		return nil, errors.New("the expression ends too soon")
	}
	switch c := p.src[p.at]; {
	case c == '"':
		end := p.at + 1
		for end < len(p.src) && p.src[end] != '"' {
			if p.src[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(p.src) {
			return nil, errors.New("text is missing its closing quote")
		}
		s, err := strconv.Unquote(p.src[p.at : end+1])
		p.at = end + 1
		return &node{kind: "literal", value: s}, err
	case c == '(':
		p.at++
		n, err := p.cond()
		if err == nil && !p.take(")") {
			err = errors.New("a ( needs a matching )")
		}
		return n, err
	case c == '-' || unicode.IsDigit(rune(c)):
		end := p.at + 1
		for end < len(p.src) && (unicode.IsDigit(rune(p.src[end])) || p.src[end] == '.') {
			end++
		}
		if _, err := strconv.ParseFloat(p.src[p.at:end], 64); err != nil {
			return nil, fmt.Errorf("%q is not a number", p.src[p.at:end])
		}
		n := &node{kind: "literal", value: number(must(strconv.ParseFloat(p.src[p.at:end], 64)))}
		p.at = end
		return n, nil
	case unicode.IsLetter(rune(c)):
		end := p.at
		for end < len(p.src) && (unicode.IsLetter(rune(p.src[end])) || unicode.IsDigit(rune(p.src[end]))) {
			end++
		}
		name := p.src[p.at:end]
		p.at = end
		switch name {
		case "value":
			return &node{kind: "value"}, nil
		case "true", "false":
			return &node{kind: "literal", value: name == "true"}, nil
		}
		if exprFuncs[name] == nil {
			return nil, fmt.Errorf("unknown name %q", name)
		}
		if !p.take("(") {
			return nil, fmt.Errorf("%s is called as %s(...)", name, name)
		}
		call := &node{kind: "call", name: name}
		if p.take(")") {
			return call, nil
		}
		for {
			arg, err := p.cond()
			if err != nil {
				return nil, err
			}
			call.args = append(call.args, arg)
			if p.take(")") {
				return call, nil
			}
			if !p.take(",") {
				return nil, errors.New("arguments are separated by commas")
			}
		}
	}
	return nil, fmt.Errorf("unexpected %q at %d", p.src[p.at:], p.at+1)
}

func must(f float64, _ error) float64 { return f }

func (n *node) eval(v any) (any, error) {
	switch n.kind {
	case "literal":
		return n.value, nil
	case "value":
		return v, nil
	}
	args := make([]any, len(n.args))
	for i, arg := range n.args {
		if n.kind == "cond" && i > 0 {
			break
		}
		var err error
		if args[i], err = arg.eval(v); err != nil {
			return nil, err
		}
	}
	switch n.kind {
	case "cond":
		if truth, _ := args[0].(bool); truth {
			return n.args[1].eval(v)
		}
		return n.args[2].eval(v)
	case "eq", "ne":
		a, _ := text(args[0])
		b, _ := text(args[1])
		return (a == b) == (n.kind == "eq"), nil
	case "plus":
		a, aText := args[0].(string)
		b, bText := args[1].(string)
		if aText || bText {
			if !aText {
				a, _ = text(args[0])
			}
			if !bText {
				b, _ = text(args[1])
			}
			return a + b, nil
		}
		x, err := numberArg(args, 0, 2)
		if err != nil {
			return nil, err
		}
		y, err := numberArg(args, 1, 2)
		return number(x + y), err
	}
	out, err := exprFuncs[n.name](args)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", n.name, err)
	}
	return out, nil
}

func evalExpr(src string, v any) (any, error) {
	n, err := parseExpr(src)
	if err != nil {
		return nil, err
	}
	return n.eval(v)
}
