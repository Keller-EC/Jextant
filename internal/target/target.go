// Package target parses scan targets and enforces scan boundaries.
package target

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// ErrOutside reports a relative path that escapes the target base path.
var ErrOutside = errors.New("path outside target")

// RedirectError reports a redirect that leaves the allowed site.
type RedirectError struct {
	URL string
}

func (e *RedirectError) Error() string {
	return fmt.Sprintf("redirect outside target: %s", e.URL)
}

// Target is a parsed scan target with a base URL below one host.
type Target struct {
	base     *url.URL
	fallback *url.URL
	entry    string
}

// Parse parses a user-supplied target address and derives its base URL.
func Parse(input string) (Target, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return Target{}, errors.New("empty target address")
	}

	hadScheme := strings.Contains(raw, "://")
	if !hadScheme {
		raw = "https://" + raw
	}

	u, err := url.Parse(raw)
	if err != nil {
		return Target{}, fmt.Errorf("parse target address: %w", err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return Target{}, fmt.Errorf("unsupported target scheme %q", u.Scheme)
	}
	if u.User != nil {
		return Target{}, errors.New("target address must not contain credentials")
	}
	if u.Hostname() == "" {
		return Target{}, errors.New("target address has no host")
	}

	base := &url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   basePath(u.Path),
	}
	t := Target{base: base, entry: entryPage(u.Path, base.Path)}
	if !hadScheme {
		t.fallback = &url.URL{
			Scheme: "http",
			Host:   u.Host,
			Path:   base.Path,
		}
	}
	return t, nil
}

// String returns the target base URL.
func (t Target) String() string {
	if t.base == nil {
		return ""
	}
	return t.base.String()
}

// HTTPS reports whether the target is reached over TLS.
func (t Target) HTTPS() bool {
	return t.base != nil && t.base.Scheme == "https"
}

// Entry returns the path of the page the user entered, without the query. It is
// empty when the address points to the base.
func (t Target) Entry() string {
	return t.entry
}

// Path returns the base path of the target. It starts and ends with a slash.
func (t Target) Path() string {
	if t.base == nil {
		return ""
	}
	return t.base.Path
}

// Rebase returns the target with its base moved to another directory on the
// same host. The directory comes from the site, so it must contain the current
// base or lie inside it. Anything else could be an unrelated application.
func (t Target) Rebase(dir string) (Target, error) {
	if t.base == nil {
		return Target{}, errors.New("target is not initialized")
	}
	if dir != "" && (dir[0] != '/' || strings.HasPrefix(dir, "//")) {
		return Target{}, fmt.Errorf("%w: %q", ErrOutside, dir)
	}
	clean := path.Clean("/" + dir)
	if clean != "/" {
		clean += "/"
	}
	if !strings.HasPrefix(t.base.Path, clean) && !strings.HasPrefix(clean, t.base.Path) {
		return Target{}, fmt.Errorf("%w: %q", ErrOutside, dir)
	}
	return Target{base: &url.URL{Scheme: t.base.Scheme, Host: t.base.Host, Path: clean}}, nil
}

// SameHost reports whether both targets use the same scheme, host and port.
func (t Target) SameHost(o Target) bool {
	return t.base != nil && o.base != nil &&
		t.base.Scheme == o.base.Scheme && strings.EqualFold(t.base.Host, o.base.Host)
}

// Fallback returns the http target to try when a bare host failed over https.
func (t Target) Fallback() (Target, bool) {
	if t.fallback == nil {
		return Target{}, false
	}
	u := *t.fallback
	return Target{base: &u}, true
}

// Resolve builds a full URL from a relative path inside the target base path.
func (t Target) Resolve(ref string) (string, error) {
	if t.base == nil {
		return "", errors.New("target is not initialized")
	}

	parsed, err := url.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", ErrOutside, ref, err)
	}
	if parsed.IsAbs() || parsed.Host != "" || parsed.User != nil {
		return "", fmt.Errorf("%w: %q", ErrOutside, ref)
	}
	if !strings.HasPrefix(parsed.Path, "/") {
		depth := 0
		for _, segment := range strings.Split(parsed.Path, "/") {
			switch segment {
			case "", ".":
			case "..":
				depth--
				if depth < 0 {
					return "", fmt.Errorf("%w: %q", ErrOutside, ref)
				}
			default:
				depth++
			}
		}
	}

	resolved := t.base.ResolveReference(parsed)
	if resolved.User != nil || !strings.EqualFold(resolved.Host, t.base.Host) {
		return "", fmt.Errorf("%w: %q", ErrOutside, ref)
	}
	cleanPath := path.Clean(resolved.Path)
	if cleanPath == "." {
		cleanPath = "/"
	}
	if strings.HasSuffix(resolved.Path, "/") && cleanPath != "/" {
		cleanPath += "/"
	}
	if !strings.HasPrefix(cleanPath, t.base.Path) {
		return "", fmt.Errorf("%w: %q", ErrOutside, ref)
	}
	resolved.Path = cleanPath
	resolved.RawPath = ""
	return resolved.String(), nil
}

// Redirect validates a redirect location and returns the new target base.
func (t Target) Redirect(rawURL string) (Target, error) {
	if t.base == nil {
		return Target{}, errors.New("target is not initialized")
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return Target{}, &RedirectError{URL: strings.TrimSpace(rawURL)}
	}
	resolved := t.base.ResolveReference(parsed)
	if !allowedRedirect(t.base, resolved) {
		return Target{}, redirectError(resolved)
	}
	base := &url.URL{
		Scheme: strings.ToLower(resolved.Scheme),
		Host:   resolved.Host,
		Path:   basePath(resolved.Path),
	}
	return Target{base: base}, nil
}

// basePath returns the directory a URL path points into. Joomla routes start at
// "index.php" and the back end at "administrator", so the site is above them.
func basePath(p string) string {
	base := "/"
	p = cleanPath(p)
	for _, segment := range strings.Split(p[:strings.LastIndex(p, "/")+1], "/") {
		if segment == "administrator" || segment == "index.php" {
			break
		}
		if segment != "" {
			base += segment + "/"
		}
	}
	return base
}

// entryPage returns the page to load first, or an empty string for the base
// itself. "/joomla" can be a directory or a page, only the server knows that.
func entryPage(p, base string) string {
	page := cleanPath(p)
	if page == base || strings.HasPrefix(page+"/", base+"administrator/") {
		return ""
	}
	return (&url.URL{Path: page}).EscapedPath()
}

func cleanPath(p string) string {
	clean := path.Clean("/" + p)
	if clean != "/" && strings.HasSuffix(p, "/") {
		clean += "/"
	}
	return clean
}

func allowedRedirect(from, to *url.URL) bool {
	if to.User != nil {
		return false
	}
	if to.Scheme != "http" && to.Scheme != "https" {
		return false
	}
	if !allowedScheme(from.Scheme, to.Scheme) {
		return false
	}
	if stripWWW(from.Hostname()) != stripWWW(to.Hostname()) {
		return false
	}
	return from.Port() == to.Port()
}

func allowedScheme(from, to string) bool {
	return from == to || (from == "http" && to == "https")
}

func stripWWW(host string) string {
	return strings.TrimPrefix(strings.ToLower(host), "www.")
}

func redirectError(u *url.URL) *RedirectError {
	clean := *u
	clean.User = nil
	return &RedirectError{URL: clean.String()}
}
