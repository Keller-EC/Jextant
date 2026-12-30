package joomla

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/Keller-EC/Jextant/internal/fetch"
)

// Baseline records what non-existent paths reveal about a site.
type Baseline struct {
	Soft404    bool
	XMLBlocked bool
}

// CheckBaseline requests two non-existent paths before checking known files.
func CheckBaseline(ctx context.Context, g Getter) (Baseline, error) {
	manifestPath, mediaPath := probePaths()
	var result Baseline
	probes := []struct {
		path string
		xml  bool
	}{
		{path: manifestPath, xml: true},
		{path: mediaPath, xml: false},
	}
	for _, probe := range probes {
		resp, err := g.Get(ctx, probe.path)
		if err != nil {
			if fatalFetchError(ctx, err) {
				return result, err
			}
			continue
		}
		if probe.xml && (resp.Status == statusUnauthorized ||
			resp.Status == statusForbidden ||
			resp.Status == statusNotAcceptable) {
			result.XMLBlocked = true
		}
		if resp.Status == statusOK && isHTMLResponse(resp) {
			result.Soft404 = true
		}
	}
	return result, nil
}

// IsBlockedResponse reports whether a homepage response looks like a block page.
func IsBlockedResponse(resp *fetch.Response) bool {
	if resp == nil {
		return false
	}
	switch resp.Status {
	case statusUnauthorized, statusForbidden, statusNotAcceptable,
		statusProxyAuthRequired, statusTooManyRequests:
		return true
	case statusOK, statusServiceUnavailable:
		return isProtectionPage(resp.Status, resp.Body)
	default:
		return false
	}
}

func probePaths() (manifestPath, mediaPath string) {
	token := randomToken()
	manifestPath = "administrator/components/com_jextant" + token + "/jextant" + token + ".xml"
	mediaPath = "media/jextant" + token + ".txt"
	return manifestPath, mediaPath
}

func randomToken() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 16)
}

func isHTMLResponse(resp *fetch.Response) bool {
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml") {
		return true
	}
	head := bytes.TrimSpace(resp.Body)
	if len(head) > 64 {
		head = head[:64]
	}
	lower := bytes.ToLower(head)
	return bytes.HasPrefix(lower, []byte("<!doctype html")) ||
		bytes.HasPrefix(lower, []byte("<html"))
}

// isProtectionPage looks for challenge pages of known protection services.
// They replace the page of the site, so a page with Joomla signals is never one.
// Phrases that an article can contain count only in the title or with a 503.
func isProtectionPage(status int, body []byte) bool {
	if len(ParseHTML(body).List()) > 0 {
		return false
	}
	title := strings.ToLower(pageTitle(body))
	if strings.HasPrefix(title, "just a moment...") ||
		strings.HasPrefix(title, "attention required! | cloudflare") {
		return true
	}

	markers := []string{
		"cf-browser-verification",
		"sucuri_cloudproxy",
		"request unsuccessful. incapsula",
	}
	if status == statusServiceUnavailable {
		markers = append(markers, "checking your browser before accessing")
	}
	lower := bytes.ToLower(body)
	for _, marker := range markers {
		if bytes.Contains(lower, []byte(marker)) {
			return true
		}
	}
	return false
}

func pageTitle(body []byte) string {
	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			if z.Token().Data == "title" && z.Next() == html.TextToken {
				return strings.TrimSpace(z.Token().Data)
			}
		}
	}
}
