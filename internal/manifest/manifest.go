// Package manifest parses Joomla extension manifests.
package manifest

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/net/html/charset"
)

const maxDepth = 64

// ErrNotManifest reports that the input is not an extension manifest.
var ErrNotManifest = errors.New("not a manifest")

// Manifest holds the fields read from an extension manifest.
type Manifest struct {
	Type    string // component, module, plugin, template, package, library, file
	Group   string // plugin group
	Client  string // site or administrator
	Name    string
	Version string
	Author  string
}

// Parse reads a Joomla extension manifest from XML data.
func Parse(data []byte) (Manifest, error) {
	dec := xml.NewDecoder(bytes.NewReader(trimPreamble(data)))
	dec.CharsetReader = charset.NewReaderLabel

	var (
		m          Manifest
		depth      int
		rootFound  bool
		rootClosed bool
		field      string
		fieldDepth int
		fieldText  strings.Builder
	)

	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Manifest{}, fmt.Errorf("parse manifest: %w", err)
		}

		switch t := token.(type) {
		case xml.StartElement:
			if rootClosed {
				return Manifest{}, errors.New("parse manifest: unexpected element after root")
			}
			depth++
			if depth > maxDepth {
				return Manifest{}, fmt.Errorf("parse manifest: xml nesting exceeds %d levels", maxDepth)
			}
			if !rootFound {
				rootFound = true
				name := t.Name.Local
				if name != "extension" && name != "install" {
					return Manifest{}, ErrNotManifest
				}
				for _, attr := range t.Attr {
					switch attr.Name.Local {
					case "type":
						m.Type = strings.TrimSpace(attr.Value)
					case "group":
						m.Group = strings.TrimSpace(attr.Value)
					case "client":
						m.Client = strings.TrimSpace(attr.Value)
					}
				}
				continue
			}
			if depth == 2 {
				switch t.Name.Local {
				case "name", "version", "author":
					field = t.Name.Local
					fieldDepth = depth
					fieldText.Reset()
				}
			}

		case xml.CharData:
			if !rootFound {
				if len(bytes.TrimSpace(t)) > 0 {
					return Manifest{}, ErrNotManifest
				}
				continue
			}
			if rootClosed {
				if len(bytes.TrimSpace(t)) > 0 {
					return Manifest{}, errors.New("parse manifest: unexpected text after root")
				}
				continue
			}
			if field != "" && depth == fieldDepth {
				fieldText.Write(t)
			}

		case xml.EndElement:
			if field != "" && depth == fieldDepth {
				value := strings.TrimSpace(fieldText.String())
				switch field {
				case "name":
					m.Name = value
				case "version":
					m.Version = value
				case "author":
					m.Author = value
				}
				field = ""
			}
			depth--
			if depth == 0 {
				rootClosed = true
			}
		}
	}

	if !rootFound {
		return Manifest{}, ErrNotManifest
	}
	if !rootClosed {
		return Manifest{}, errors.New("parse manifest: unclosed root element")
	}
	return m, nil
}

func trimPreamble(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	return bytes.TrimLeft(data, " \t\r\n")
}
