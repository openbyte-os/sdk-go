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
// as one value of the budget.
const instructionsPerValue = 10

// pattern is a pattern as read: what is wrong with it, or what it compiles
// to.
type pattern struct {
	problem string
	re      *regexp.Regexp
	size    int
}

// stepsPerValue is how many steps of matching a pattern cost as much as one
// value of the budget: a match takes up to a step per instruction for each
// byte of the text.
const stepsPerValue = 1000

// matches reports whether text matches p, once the budget has paid for it.
func (c *checker) matches(at string, p *pattern, text string) bool {
	if !c.spend(at, len(text)*p.size/stepsPerValue) {
		return true
	}
	return p.re.MatchString(text)
}

// readPattern parses and sizes each distinct pattern once, and charges the
// budget for it; one over the bound is refused uncompiled.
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
	p.re, p.size = regexp.MustCompile(text), size
	return p
}

// patternSize is about how many instructions a parsed pattern compiles to,
// its start and its match included.
func patternSize(re *syntax.Regexp) int { return bounded(programSize(re) + 2) }

// programSize is about how many instructions a parsed pattern's tree takes:
// its literals and classes, each alternative and each copy a count makes.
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
		return bounded(size + 2)
	case syntax.OpRepeat:
		if re.Max < 0 {
			// x{n,} compiles as n copies and a star, each of which may be
			// nullable and cost two instructions.
			return bounded((size + 2) * (re.Min + 1))
		}
		return bounded((size + 1) * max(re.Max, 1))
	case syntax.OpConcat:
		return size
	}
	return bounded(size + 1)
}

// bounded counts any size past maxPatternProgram as maxPatternProgram+1.
func bounded(size int) int { return min(size, maxPatternProgram+1) }
