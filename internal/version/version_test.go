package version

import (
	"strings"
	"testing"
)

func TestParseAndCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"2.9.99.4", "2.9.99.5", -1},
		{"1.0.10", "1.0.9", 1},
		{"2.26", "2.26.0", 0},
		{"v3.6.2", "3.6.2", 0},
		{"8.0-RC1", "8.0", -1},
		{"8.0-Beta1", "8.0-RC1", -1},
		{"6.1.5Beta", "6.1.5", -1},
		{"5.6.1p2", "5.6.1", 1},
		{"5.6.1p2", "5.6.2", -1},
		{"3.0.4pl2", "3.0.4pl10", -1},
		{"5.0.0-free", "5.0.0", 0},
		{"2.4.3 Pro", "2.4.3", 0},
		{"23.9.3039", "23.9.304", 1},
	}

	for _, tt := range tests {
		t.Run(tt.a+" vs "+tt.b, func(t *testing.T) {
			a, err := Parse(tt.a)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.a, err)
			}
			b, err := Parse(tt.b)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.b, err)
			}
			if got := a.Compare(b); got != tt.want {
				t.Errorf("Compare(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
			}
			if got := b.Compare(a); got != -tt.want {
				t.Errorf("Compare(%q, %q) = %d, want %d", tt.b, tt.a, got, -tt.want)
			}
			if got := a.String(); got != tt.a {
				t.Errorf("String() = %q, want %q", got, tt.a)
			}
			if got := b.String(); got != tt.b {
				t.Errorf("String() = %q, want %q", got, tt.b)
			}
		})
	}
}

func TestParseRejectsInvalidVersions(t *testing.T) {
	tests := []string{
		"",
		"   ",
		"@@version@@",
		"${version}",
		"2.1.4-j3sec",
		"trunk",
		"1..2",
		"1.2.x",
		"1.2.3" + strings.Repeat(" ", 60),
		"99999999999999999999",
		"1.0.0p99999999999999999999",
		"v",
		"1.0.0-",
	}

	for _, input := range tests {
		t.Run(input, func(t *testing.T) {
			if _, err := Parse(input); err == nil {
				t.Errorf("Parse(%q) succeeded, want an error", input)
			}
		})
	}
}

func TestParseTrimsSurroundingWhitespace(t *testing.T) {
	input := "  2.4.3 Pro \n"
	v, err := Parse(input)
	if err != nil {
		t.Fatalf("Parse(%q): %v", input, err)
	}
	base, err := Parse("2.4.3")
	if err != nil {
		t.Fatalf("Parse base: %v", err)
	}
	if got := v.Compare(base); got != 0 {
		t.Errorf("Compare = %d, want 0", got)
	}
	if got := v.String(); got != input {
		t.Errorf("String() = %q, want %q", got, input)
	}
}

func TestRangeContains(t *testing.T) {
	from100 := mustParse(t, "1.0.0")
	to200 := mustParse(t, "2.0.0")
	from226 := mustParse(t, "2.26")
	to2265 := mustParse(t, "2.26.5")

	tests := []struct {
		name string
		r    Range
		v    string
		want bool
	}{
		{"below lower bound", Range{From: &from100, To: &to200}, "0.9.9", false},
		{"at lower bound", Range{From: &from100, To: &to200}, "1.0.0", true},
		{"inside", Range{From: &from100, To: &to200}, "1.5.0", true},
		{"at exclusive upper bound", Range{From: &from100, To: &to200}, "2.0.0", false},
		{"at inclusive upper bound", Range{From: &from100, To: &to200, ToInclusive: true}, "2.0.0", true},
		{"above upper bound", Range{From: &from100, To: &to200, ToInclusive: true}, "2.0.1", false},
		{"open lower bound", Range{To: &to200, ToInclusive: true}, "0.0.1", true},
		{"open upper bound", Range{From: &from100}, "99.0.0", true},
		{"open range", Range{}, "1.2.3", true},
		{"equal bounds exclusive", Range{From: &from100, To: &from100}, "1.0.0", false},
		{"equal bounds inclusive", Range{From: &from100, To: &from100, ToInclusive: true}, "1.0.0", true},
		{"missing zero equal to bound", Range{From: &from226, To: &to2265, ToInclusive: true}, "2.26.0", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.r.Contains(mustParse(t, tt.v)); got != tt.want {
				t.Errorf("Contains(%q) = %v, want %v", tt.v, got, tt.want)
			}
		})
	}
}

func mustParse(t *testing.T, s string) Version {
	t.Helper()
	v, err := Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q): %v", s, err)
	}
	return v
}

func FuzzParse(f *testing.F) {
	seeds := [][2]string{
		{"2.9.99.4", "2.9.99.5"},
		{"8.0-RC1", "8.0"},
		{"5.0.0-free", "5.0.0"},
		{"1..2", "trunk"},
	}
	for _, seed := range seeds {
		f.Add(seed[0], seed[1])
	}

	f.Fuzz(func(t *testing.T, a, b string) {
		va, errA := Parse(a)
		vb, errB := Parse(b)
		if errA != nil || errB != nil {
			return
		}
		if got := va.Compare(va); got != 0 {
			t.Fatalf("Compare(%q, %q) = %d, want 0", a, a, got)
		}
		if got, reverse := va.Compare(vb), vb.Compare(va); got != -reverse {
			t.Fatalf("Compare(%q, %q) = %d, Compare reverse = %d", a, b, got, reverse)
		}
	})
}
