// Package version parses and compares Joomla extension versions.
package version

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const maxTextLength = 64

const (
	suffixDev = iota
	suffixAlpha
	suffixBeta
	suffixRC
	suffixNone
	suffixPL
)

var suffixRanks = map[string]int{
	"dev":   suffixDev,
	"alpha": suffixAlpha,
	"a":     suffixAlpha,
	"beta":  suffixBeta,
	"b":     suffixBeta,
	"rc":    suffixRC,
	"pl":    suffixPL,
	"p":     suffixPL,
}

var editionWords = []string{
	"free", "pro", "lite", "core", "starter", "essential",
	"business", "enterprise", "premium", "stable",
}

// Version is a parsed Joomla extension version.
type Version struct {
	raw          string
	numbers      []int64
	suffix       int
	suffixNumber int64
}

// Parse reads a version in the format used by Joomla manifests.
func Parse(s string) (Version, error) {
	if len(s) > maxTextLength {
		return Version{}, fmt.Errorf("parse version: text is longer than %d characters", maxTextLength)
	}

	text := strings.ToLower(strings.TrimSpace(s))
	if text == "" {
		return Version{}, errors.New("parse version: empty text")
	}
	text = stripEdition(text)
	if text == "" {
		return Version{}, fmt.Errorf("parse version %q: empty text after edition", s)
	}
	if text[0] == 'v' {
		text = text[1:]
	}

	pos := 0
	var numbers []int64
	for {
		start := pos
		for pos < len(text) && isDigit(text[pos]) {
			pos++
		}
		if start == pos {
			return Version{}, fmt.Errorf("parse version %q: expected a number", s)
		}
		n, err := strconv.ParseInt(text[start:pos], 10, 64)
		if err != nil {
			return Version{}, fmt.Errorf("parse version %q: number %q: %w", s, text[start:pos], err)
		}
		numbers = append(numbers, n)
		if pos+1 < len(text) && text[pos] == '.' && isDigit(text[pos+1]) {
			pos++
			continue
		}
		break
	}

	suffix := suffixNone
	var suffixNumber int64
	if pos < len(text) {
		if isSeparator(text[pos]) {
			pos++
		}
		if pos >= len(text) {
			return Version{}, fmt.Errorf("parse version %q: missing suffix", s)
		}

		start := pos
		for pos < len(text) && text[pos] >= 'a' && text[pos] <= 'z' {
			pos++
		}
		if start == pos {
			return Version{}, fmt.Errorf("parse version %q: expected a suffix", s)
		}
		rank, ok := suffixRanks[text[start:pos]]
		if !ok {
			return Version{}, fmt.Errorf("parse version %q: unknown suffix %q", s, text[start:pos])
		}
		suffix = rank

		if pos < len(text) {
			start = pos
			for pos < len(text) && isDigit(text[pos]) {
				pos++
			}
			if pos != len(text) {
				return Version{}, fmt.Errorf("parse version %q: unexpected %q", s, text[pos:])
			}
			if start < pos {
				n, err := strconv.ParseInt(text[start:pos], 10, 64)
				if err != nil {
					return Version{}, fmt.Errorf("parse version %q: suffix number %q: %w", s, text[start:pos], err)
				}
				suffixNumber = n
			}
		}
	}

	return Version{
		raw:          s,
		numbers:      numbers,
		suffix:       suffix,
		suffixNumber: suffixNumber,
	}, nil
}

// Compare returns -1, 0 or 1 when v is less than, equal to or greater than o.
func (v Version) Compare(o Version) int {
	count := max(len(v.numbers), len(o.numbers))
	for i := range count {
		var a, b int64
		if i < len(v.numbers) {
			a = v.numbers[i]
		}
		if i < len(o.numbers) {
			b = o.numbers[i]
		}
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
	}
	if v.suffix < o.suffix {
		return -1
	}
	if v.suffix > o.suffix {
		return 1
	}
	if v.suffixNumber < o.suffixNumber {
		return -1
	}
	if v.suffixNumber > o.suffixNumber {
		return 1
	}
	return 0
}

// String returns the original text passed to Parse.
func (v Version) String() string {
	return v.raw
}

// Range is an interval of versions. A nil bound is unbounded on that side.
type Range struct {
	From, To    *Version
	ToInclusive bool
}

// Contains reports whether v lies inside the range.
func (r Range) Contains(v Version) bool {
	if r.From != nil && v.Compare(*r.From) < 0 {
		return false
	}
	if r.To != nil {
		cmp := v.Compare(*r.To)
		if cmp > 0 || (cmp == 0 && !r.ToInclusive) {
			return false
		}
	}
	return true
}

func stripEdition(s string) string {
	for _, word := range editionWords {
		if !strings.HasSuffix(s, word) {
			continue
		}
		rest := s[:len(s)-len(word)]
		if rest == "" {
			return ""
		}
		if isSeparator(rest[len(rest)-1]) {
			rest = rest[:len(rest)-1]
		}
		return rest
	}
	return s
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isSeparator(b byte) bool {
	return b == '-' || b == '_' || b == '.' || b == ' '
}
