package semver

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	for input, want := range map[string]bool{
		"1.4.0": true, "0.0.1": true, "1.0.0-rc.1": true, "1.0.0-alpha-1.x": true, "1.0.0+build.007": true, "1.0.0-0.3.7": true,
		"": false, "1.4": false, "v1.4.0": false, " 1.4.0": false, "01.4.0": false, "1.04.0": false, "1.4.00": false,
		"1.0.0-": false, "1.0.0-rc..1": false, "1.0.0-01": false, "1.0.0+": false, "1.0.0-rc_1": false, "65536.0.0": false, "1.-1.0": false,
		"1.0.0+a+b": false, "latest": false, "1.0.0-" + strings.Repeat("a", 123): false, "1.0.0-" + strings.Repeat("a", 122): true,
	} {
		if got := Valid(input); got != want {
			t.Errorf("Valid(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestCompare(t *testing.T) {
	// SemVer 2.0 §11's precedence example, lowest first.
	ordered := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "1.10.0", "2.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := Parse(a).Compare(Parse(b)); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", a, b, got, want)
			}
		}
	}
	if got := Parse("1.0.0-99999999999999999999").Compare(Parse("1.0.0-100000000000000000000")); got != -1 {
		t.Errorf("numbers past uint64 compare by value: %d", got)
	}
	if got := Parse("1.0.0+a").Compare(Parse("1.0.0+b")); got != 0 {
		t.Errorf("build metadata counted: %d", got)
	}
}

func TestRuleNamesTheLimits(t *testing.T) {
	if !strings.Contains(Rule, "65535") || !strings.Contains(Rule, "128") || Valid("1.0.70000") {
		t.Errorf("rule %q", Rule)
	}
}
