package joomla

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/net/html/charset"
)

const maxLanguageDepth = 64

type languageFile struct {
	Author  string
	Version string
}

func parseLanguageFile(data []byte) (languageFile, error) {
	dec := xml.NewDecoder(bytes.NewReader(trimXMLPreamble(data)))
	dec.CharsetReader = charset.NewReaderLabel

	var (
		file       languageFile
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
			return languageFile{}, fmt.Errorf("parse language file: %w", err)
		}

		switch t := token.(type) {
		case xml.StartElement:
			if rootClosed {
				return languageFile{}, errors.New("parse language file: unexpected element after root")
			}
			depth++
			if depth > maxLanguageDepth {
				return languageFile{}, fmt.Errorf("parse language file: xml nesting exceeds %d levels", maxLanguageDepth)
			}
			if !rootFound {
				rootFound = true
				if t.Name.Local != "metafile" {
					return languageFile{}, errors.New("not a language file")
				}
				continue
			}
			if depth == 2 {
				switch t.Name.Local {
				case "author", "version":
					field = t.Name.Local
					fieldDepth = depth
					fieldText.Reset()
				}
			}

		case xml.CharData:
			if rootClosed {
				if len(bytes.TrimSpace(t)) > 0 {
					return languageFile{}, errors.New("parse language file: unexpected text after root")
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
				case "author":
					file.Author = value
				case "version":
					file.Version = value
				}
				field = ""
			}
			depth--
			if depth == 0 {
				rootClosed = true
			}
		}
	}

	if !rootFound || !rootClosed {
		return languageFile{}, errors.New("parse language file: incomplete document")
	}
	return file, nil
}

func trimXMLPreamble(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	return bytes.TrimLeft(data, " \t\r\n")
}
