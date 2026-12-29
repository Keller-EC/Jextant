package joomla

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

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
		return isProtectionPage(resp.Body)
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

func isProtectionPage(body []byte) bool {
	lower := bytes.ToLower(body)
	markers := [][]byte{
		[]byte("just a moment..."),
		[]byte("attention required! | cloudflare"),
		[]byte("cf-browser-verification"),
		[]byte("checking your browser before accessing"),
		[]byte("sucuri_cloudproxy"),
		[]byte("request unsuccessful. incapsula"),
	}
	for _, marker := range markers {
		if bytes.Contains(lower, marker) {
			return true
		}
	}
	return false
}
