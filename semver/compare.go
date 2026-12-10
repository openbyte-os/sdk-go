package semver

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// MaxLength bounds a version, which travels in a header on every call.
const MaxLength = 128

// MaxNumber is the largest major, minor or patch number Version holds.
const MaxNumber = 1<<16 - 1

// Rule describes what Valid accepts, for messages that refuse a version.
var Rule = fmt.Sprintf("MAJOR.MINOR.PATCH, each at most %d, with an optional -pre-release and +build, at most %d characters, such as 1.4.0", MaxNumber, MaxLength)

// Valid reports whether input is a SemVer 2.0 version, written exactly:
// no "v" prefix, no surrounding space, no leading zeros in a number, each
// core number within Version's range, and at most MaxLength characters.
func Valid(input string) bool {
	if len(input) > MaxLength {
		return false
	}
	coreAndPreRelease, build, hasBuild := strings.Cut(input, "+")
	core, preRelease, hasPreRelease := strings.Cut(coreAndPreRelease, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if !number(part) {
			return false
		}
		if _, err := strconv.ParseUint(part, 10, 16); err != nil {
			return false
		}
	}
	return (!hasPreRelease || identifiers(preRelease, true)) && (!hasBuild || identifiers(build, false))
}

func number(s string) bool {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return false
	}
	return strings.Trim(s, "0123456789") == ""
}

// identifiers reports whether s is dot-separated identifiers of
// [0-9A-Za-z-]. Pre-release numbers have no leading zeros.
func identifiers(s string, preRelease bool) bool {
	for id := range strings.SplitSeq(s, ".") {
		if id == "" || strings.Trim(id, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-") != "" {
			return false
		}
		if preRelease && strings.Trim(id, "0123456789") == "" && !number(id) {
			return false
		}
	}
	return true
}

// Compare orders v and o by SemVer precedence: -1 when v is lower, 0 when
// they are equal, +1 when v is higher. Build metadata does not count.
func (v Version) Compare(o Version) int {
	if c := cmp.Or(cmp.Compare(v.Major, o.Major), cmp.Compare(v.Minor, o.Minor), cmp.Compare(v.Patch, o.Patch)); c != 0 {
		return c
	}
	switch {
	case len(v.PreRelease) == 0 && len(o.PreRelease) == 0:
		return 0
	case len(v.PreRelease) == 0:
		return 1
	case len(o.PreRelease) == 0:
		return -1
	}
	for i := range min(len(v.PreRelease), len(o.PreRelease)) {
		if c := compareIdentifier(v.PreRelease[i], o.PreRelease[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(v.PreRelease), len(o.PreRelease))
}

// compareIdentifier orders pre-release identifiers: numbers numerically and
// below text, text in ASCII order. A number of any length compares by its
// digits, since it has no leading zeros.
func compareIdentifier(a, b string) int {
	aNumber, bNumber := digits(a), digits(b)
	switch {
	case aNumber && bNumber:
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	case aNumber:
		return -1
	case bNumber:
		return 1
	}
	return strings.Compare(a, b)
}

func digits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }
