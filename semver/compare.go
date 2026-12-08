package semver

import (
	"cmp"
	"strconv"
	"strings"
)

// Valid reports whether input is a SemVer 2.0 version, written exactly:
// no "v" prefix, no surrounding space, no leading zeros in a number, and
// each core number within Version's range.
func Valid(input string) bool {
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
// below text, text in ASCII order.
func compareIdentifier(a, b string) int {
	an, aErr := strconv.ParseUint(a, 10, 64)
	bn, bErr := strconv.ParseUint(b, 10, 64)
	switch {
	case aErr == nil && bErr == nil:
		return cmp.Compare(an, bn)
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	return strings.Compare(a, b)
}
