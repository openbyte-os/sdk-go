package openapi

import (
	"fmt"
	"regexp"
	"regexp/syntax"
)

// maxPattern bounds a pattern's length, and maxPatternProgram what it
// compiles to: a short pattern of counted alternations can compile to
// hundreds of thousands of instructions.
const (
	maxPattern        = 512
	maxPatternProgram = 10000
)

// instructionsPerValue is how many of a pattern's instructions cost as much
// as a value, so many distinct patterns spend the budget as their compiling
// costs.
const instructionsPerValue = 10

// pattern is a pattern as read: what is wrong with it, or what it compiles
// to.
type pattern struct {
	problem string
	re      *regexp.Regexp
}

// readPattern reads a pattern at, once for each distinct one. A pattern too
// large to compile is refused before it is compiled; it costs the budget as
// one at the bound would.
func (c *checker) readPattern(at, text string) *pattern {
	if p, seen := c.patterns[text]; seen {
		return p
	}
	p := &pattern{}
	c.patterns[text] = p
	if len(text) > maxPattern {
		p.problem = fmt.Sprintf("a pattern is at most %d bytes", maxPattern)
		return p
	}
	parsed, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		p.problem = fmt.Sprintf("is not a regular expression: %v", err)
		return p
	}
	size := patternSize(parsed)
	if !c.spend(at, min(size, maxPatternProgram)/instructionsPerValue) {
		return p
	}
	if size > maxPatternProgram {
		p.problem = fmt.Sprintf("is too complex a regular expression: at most %d instructions", maxPatternProgram)
		return p
	}
	p.re = regexp.MustCompile(text)
	return p
}

// patternSize is about how many instructions a parsed pattern compiles to,
// its start and its match included, past maxPatternProgram counted as
// maxPatternProgram+1.
func patternSize(re *syntax.Regexp) int { return bounded(programSize(re) + 2) }

// programSize is about how many instructions a parsed pattern's tree takes,
// past maxPatternProgram counted as maxPatternProgram+1: its literals and
// classes, each alternative and each copy a count makes.
func programSize(re *syntax.Regexp) int {
	size := 0
	for _, sub := range re.Sub {
		size = bounded(size + programSize(sub))
	}
	switch re.Op {
	case syntax.OpLiteral:
		return bounded(len(re.Rune))
	case syntax.OpAlternate:
		return bounded(size + len(re.Sub))
	case syntax.OpCapture:
		return bounded(size + 2)
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest:
		return bounded(size + 1)
	case syntax.OpRepeat:
		copies := re.Max
		if copies < 0 {
			copies = re.Min + 1
		}
		return bounded((size + 1) * max(copies, 1))
	case syntax.OpConcat:
		return size
	}
	return bounded(size + 1)
}

func bounded(size int) int { return min(size, maxPatternProgram+1) }
