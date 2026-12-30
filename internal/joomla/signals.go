// Package joomla detects Joomla sites, their core version and baseline responses.
package joomla

import (
	"bytes"
	"encoding/json"
	"strings"

	"golang.org/x/net/html"
)

// Signal identifiers used in reports.
const (
	SignalJoomlaXML     = "joomla_xml"
	SignalLanguageFile  = "language_file"
	SignalScriptOptions = "script_options"
	SignalGenerator     = "generator"
	SignalMediaPaths    = "media_paths"
	SignalOptionCom     = "option_com"
)

var mediaPathPrefixes = []string{
	"/media/system/js/",
	"/media/jui/",
	"/media/vendor/joomla-custom-elements/",
}

// Signals is the set of Joomla signals found during a scan.
type Signals struct {
	joomlaXML     bool
	languageFile  bool
	scriptOptions bool
	generator     bool
	mediaPaths    bool
	optionCom     bool
}

// Merge returns the union of two signal sets.
func (s Signals) Merge(other Signals) Signals {
	return Signals{
		joomlaXML:     s.joomlaXML || other.joomlaXML,
		languageFile:  s.languageFile || other.languageFile,
		scriptOptions: s.scriptOptions || other.scriptOptions,
		generator:     s.generator || other.generator,
		mediaPaths:    s.mediaPaths || other.mediaPaths,
		optionCom:     s.optionCom || other.optionCom,
	}
}

// HasStrong reports whether at least one strong signal is present.
func (s Signals) HasStrong() bool {
	return s.joomlaXML || s.languageFile || s.scriptOptions
}

// Detected reports whether the signals prove Joomla: one strong signal or
// two different weak signals.
func (s Signals) Detected() bool {
	if s.HasStrong() {
		return true
	}
	weak := 0
	for _, present := range []bool{s.generator, s.mediaPaths, s.optionCom} {
		if present {
			weak++
		}
	}
	return weak >= 2
}

// List returns the signal identifiers in a stable order.
func (s Signals) List() []string {
	out := []string{}
	if s.joomlaXML {
		out = append(out, SignalJoomlaXML)
	}
	if s.languageFile {
		out = append(out, SignalLanguageFile)
	}
	if s.scriptOptions {
		out = append(out, SignalScriptOptions)
	}
	if s.generator {
		out = append(out, SignalGenerator)
	}
	if s.mediaPaths {
		out = append(out, SignalMediaPaths)
	}
	if s.optionCom {
		out = append(out, SignalOptionCom)
	}
	return out
}

// ParseHTML extracts Joomla signals from HTML attributes and script tags.
// Text content is ignored.
func ParseHTML(data []byte) Signals {
	z := html.NewTokenizer(bytes.NewReader(data))
	var out Signals
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return out
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		tok := z.Token()
		out = out.Merge(signalsFromTag(tok))
	}
}

// InstallPath returns the installation path that Joomla writes to the
// "system.paths" script option. It is empty for a site in the web root.
func InstallPath(data []byte) (string, bool) {
	z := html.NewTokenizer(bytes.NewReader(data))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return "", false
		}
		if tt != html.StartTagToken || !isScriptOptions(z.Token()) || z.Next() != html.TextToken {
			continue
		}
		var options struct {
			Paths struct {
				Root *string `json:"root"`
			} `json:"system.paths"`
		}
		if err := json.Unmarshal(z.Text(), &options); err == nil && options.Paths.Root != nil {
			return *options.Paths.Root, true
		}
	}
}

func isScriptOptions(tok html.Token) bool {
	return strings.EqualFold(tok.Data, "script") &&
		strings.EqualFold(attrValue(tok, "type"), "application/json") &&
		hasClass(tok, "joomla-script-options")
}

func signalsFromTag(tok html.Token) Signals {
	s := Signals{scriptOptions: isScriptOptions(tok)}
	tag := strings.ToLower(tok.Data)

	if tag == "meta" {
		if strings.EqualFold(attrValue(tok, "name"), "generator") &&
			strings.HasPrefix(strings.TrimSpace(attrValue(tok, "content")), "Joomla!") {
			s.generator = true
		}
	}

	for _, attr := range tok.Attr {
		key := strings.ToLower(attr.Key)
		switch key {
		case "src", "href", "action":
			if hasMediaPath(attr.Val) {
				s.mediaPaths = true
			}
			if key == "href" || key == "action" {
				if hasOptionCom(attr.Val) {
					s.optionCom = true
				}
			}
		case "name":
			if strings.EqualFold(strings.TrimSpace(attr.Val), "option") &&
				strings.HasPrefix(strings.ToLower(strings.TrimSpace(attrValue(tok, "value"))), "com_") {
				s.optionCom = true
			}
		}
	}
	return s
}

func attrValue(tok html.Token, name string) string {
	for _, attr := range tok.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val
		}
	}
	return ""
}

func hasClass(tok html.Token, class string) bool {
	for _, field := range strings.Fields(attrValue(tok, "class")) {
		if strings.EqualFold(field, class) {
			return true
		}
	}
	return false
}

func hasMediaPath(value string) bool {
	for _, prefix := range mediaPathPrefixes {
		if strings.Contains(value, prefix) {
			return true
		}
	}
	trimmed := strings.TrimPrefix(value, "./")
	for _, prefix := range mediaPathPrefixes {
		if strings.HasPrefix(trimmed, strings.TrimPrefix(prefix, "/")) {
			return true
		}
	}
	return false
}

func hasOptionCom(value string) bool {
	lower := strings.ToLower(value)
	if strings.Contains(lower, "?option=com_") ||
		strings.Contains(lower, "&option=com_") ||
		strings.HasPrefix(lower, "option=com_") {
		return true
	}
	return false
}
