package target

import (
	"errors"
	"strings"
	"testing"
)

func TestParseTargets(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"https://example.com", "https://example.com/"},
		{"example.com", "https://example.com/"},
		{"https://example.com/joomla/index.php?id=1", "https://example.com/joomla/"},
		{"https://example.com/administrator/", "https://example.com/"},
		{"https://example.com/joomla/administrator/", "https://example.com/joomla/"},
		{"http://example.com:8080/site/", "http://example.com:8080/site/"},
		{"  https://example.com  ", "https://example.com/"},
		{"https://example.com/joomla/page.html", "https://example.com/joomla/"},
		{"https://example.com/en/about", "https://example.com/en/"},
		{"https://example.com/index.php/en/about", "https://example.com/"},
		{"https://example.com/administrator", "https://example.com/"},
		{"https://example.com/administrator/index.php", "https://example.com/"},
		{"https://example.com/joomla/administrator/index.php?option=com_users", "https://example.com/joomla/"},
		{"https://example.com/my-administrator/", "https://example.com/my-administrator/"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := Parse(tt.input)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tt.input, err)
			}
			if got.String() != tt.want {
				t.Errorf("Parse(%q) = %q, want %q", tt.input, got.String(), tt.want)
			}
		})
	}
}

func TestParseFallback(t *testing.T) {
	got, err := Parse("example.com")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	fallback, ok := got.Fallback()
	if !ok {
		t.Fatal("Fallback() = false, want true")
	}
	if fallback.String() != "http://example.com/" {
		t.Errorf("fallback = %q, want %q", fallback.String(), "http://example.com/")
	}
	if _, ok := fallback.Fallback(); ok {
		t.Error("fallback has another fallback")
	}

	withScheme, err := Parse("https://example.com")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, ok := withScheme.Fallback(); ok {
		t.Error("scheme given explicitly, fallback must be absent")
	}
}

func TestParseRejectsInvalidTargets(t *testing.T) {
	inputs := []string{
		"",
		"   ",
		"ftp://example.com",
		"https://user:pass@example.com/",
		"https://user@example.com/",
		"https://",
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			if _, err := Parse(input); err == nil {
				t.Errorf("Parse(%q) succeeded, want an error", input)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	base, err := Parse("https://example.com/joomla/")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	valid := []struct {
		ref  string
		want string
	}{
		{"", "https://example.com/joomla/"},
		{"administrator/manifests/files/joomla.xml", "https://example.com/joomla/administrator/manifests/files/joomla.xml"},
		{"./media/foo.js?x=1", "https://example.com/joomla/media/foo.js?x=1"},
		{"/joomla/foo", "https://example.com/joomla/foo"},
		{"sub/../foo", "https://example.com/joomla/foo"},
	}
	for _, tt := range valid {
		t.Run("valid "+tt.ref, func(t *testing.T) {
			got, err := base.Resolve(tt.ref)
			if err != nil {
				t.Fatalf("Resolve(%q): %v", tt.ref, err)
			}
			if got != tt.want {
				t.Errorf("Resolve(%q) = %q, want %q", tt.ref, got, tt.want)
			}
		})
	}

	invalid := []string{
		"../../x",
		"../x",
		"//evil.test/x",
		"https://evil.test/x",
		"https://example.com/x",
		"%2e%2e/x",
	}
	for _, ref := range invalid {
		t.Run("invalid "+ref, func(t *testing.T) {
			if _, err := base.Resolve(ref); err == nil {
				t.Errorf("Resolve(%q) succeeded, want an error", ref)
			} else if !errors.Is(err, ErrOutside) {
				t.Errorf("Resolve(%q) error = %v, want ErrOutside", ref, err)
			}
		})
	}

	root, err := Parse("https://example.com/")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, err := root.Resolve("../../x"); !errors.Is(err, ErrOutside) {
		t.Errorf("root Resolve(../../x) error = %v, want ErrOutside", err)
	}
}

func TestEntry(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"https://example.com", ""},
		{"https://example.com/", ""},
		{"https://example.com/joomla/", ""},
		{"https://example.com/joomla", "/joomla"},
		{"https://example.com/joomla3.10", "/joomla3.10"},
		{"https://example.com/en/about", "/en/about"},
		{"https://example.com/a:b", "/a:b"},
		{"https://example.com/x/..", ""},
		{"https://example.com/a%20b", "/a%20b"},
		{"https://example.com/index.php/en/", "/index.php/en/"},
		{"https://example.com/index.php?option=com_users&task=user.logout", "/index.php"},
		{"https://example.com/administrator", ""},
		{"https://example.com/joomla/administrator/index.php", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			tgt, err := Parse(tt.input)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got := tgt.Entry()
			if got != tt.want {
				t.Errorf("Entry() = %q, want %q", got, tt.want)
			}
			if _, err := tgt.Resolve(got); err != nil {
				t.Errorf("Resolve(%q): %v", got, err)
			}
		})
	}
}

func TestRebase(t *testing.T) {
	tests := []struct {
		base string
		dir  string
		want string
	}{
		{"https://example.com/en/", "", "https://example.com/"},
		{"https://example.com/en/", "/", "https://example.com/"},
		{"https://example.com/joomla/en/", "/joomla", "https://example.com/joomla/"},
		{"https://example.com/", "/joomla", "https://example.com/joomla/"},
		{"https://example.com/joomla/", "/joomla/", "https://example.com/joomla/"},
	}
	for _, tt := range tests {
		t.Run(tt.base+" -> "+tt.dir, func(t *testing.T) {
			base, err := Parse(tt.base)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got, err := base.Rebase(tt.dir)
			if err != nil {
				t.Fatalf("Rebase(%q): %v", tt.dir, err)
			}
			if got.String() != tt.want {
				t.Errorf("Rebase(%q) = %q, want %q", tt.dir, got, tt.want)
			}
		})
	}

	base, err := Parse("https://example.com/joomla/")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, dir := range []string{"/other", "/joomla2", "/joomla/../other", "//evil.test", "https://evil.test/", "joomla"} {
		if got, err := base.Rebase(dir); !errors.Is(err, ErrOutside) {
			t.Errorf("Rebase(%q) = %q, %v, want ErrOutside", dir, got, err)
		}
	}
}

func TestSameHost(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"https://example.com/", "https://EXAMPLE.com/joomla/", true},
		{"https://example.com/", "http://example.com/", false},
		{"https://example.com/", "https://www.example.com/", false},
		{"https://example.com/", "https://example.com:8443/", false},
	}
	for _, tt := range tests {
		a, errA := Parse(tt.a)
		b, errB := Parse(tt.b)
		if errA != nil || errB != nil {
			t.Fatalf("Parse: %v, %v", errA, errB)
		}
		if got := a.SameHost(b); got != tt.want {
			t.Errorf("SameHost(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestRedirectAllowsSameSite(t *testing.T) {
	tests := []struct {
		base string
		to   string
		want string
	}{
		{"http://example.com/", "https://www.example.com/joomla/", "https://www.example.com/joomla/"},
		{"https://www.example.com/joomla/", "https://example.com/", "https://example.com/"},
		{"https://example.com/old/", "/new/", "https://example.com/new/"},
		{"https://example.com/", "/index.php/en/", "https://example.com/"},
		{"https://example.com/", "/home", "https://example.com/"},
		{"http://example.com:8080/", "https://www.example.com:8080/site/", "https://www.example.com:8080/site/"},
	}

	for _, tt := range tests {
		t.Run(tt.base+" -> "+tt.to, func(t *testing.T) {
			base, err := Parse(tt.base)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			next, err := base.Redirect(tt.to)
			if err != nil {
				t.Fatalf("Redirect(%q): %v", tt.to, err)
			}
			if next.String() != tt.want {
				t.Errorf("Redirect(%q) = %q, want %q", tt.to, next.String(), tt.want)
			}
			if _, ok := next.Fallback(); ok {
				t.Error("redirected target must not keep the scheme fallback")
			}
		})
	}
}

func TestRedirectRejectsOutsideTarget(t *testing.T) {
	tests := []struct {
		base string
		to   string
	}{
		{"https://example.com/", "https://evil.test/next"},
		{"https://example.com/", "http://example.com/"},
		{"http://example.com:8080/", "http://example.com:9090/"},
		{"https://example.com/", "ftp://example.com/"},
		{"https://example.com/", "https://user:pass@example.com/"},
	}

	for _, tt := range tests {
		t.Run(tt.base+" -> "+tt.to, func(t *testing.T) {
			base, err := Parse(tt.base)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			_, err = base.Redirect(tt.to)
			if err == nil {
				t.Fatalf("Redirect(%q) succeeded, want an error", tt.to)
			}
			var redirectErr *RedirectError
			if !errors.As(err, &redirectErr) {
				t.Fatalf("error = %v, want RedirectError", err)
			}
			if !strings.Contains(err.Error(), redirectErr.URL) {
				t.Errorf("error %q does not contain URL %q", err, redirectErr.URL)
			}
			if redirectErr.URL == "" {
				t.Error("RedirectError.URL is empty")
			}
		})
	}
}
