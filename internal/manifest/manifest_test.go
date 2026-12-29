package manifest

import (
	"errors"
	"strings"
	"testing"
)

func TestParseComponent(t *testing.T) {
	data := []byte(`<?xml version="1.0" encoding="utf-8"?>
<extension type="component" method="upgrade">
  <name>com_example</name>
  <author>Example Team</author>
  <version>1.2.3</version>
</extension>`)

	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Manifest{
		Type:    "component",
		Name:    "com_example",
		Version: "1.2.3",
		Author:  "Example Team",
	}
	if got != want {
		t.Errorf("Parse = %+v, want %+v", got, want)
	}
}

func TestParseTakesVersionDirectlyUnderRoot(t *testing.T) {
	inputs := []string{
		`<extension type="component"><version>1.2.3</version><updateservers><server type="collection"><version>9.9.9</version></server></updateservers></extension>`,
		`<extension type="component"><updateservers><server type="collection"><version>9.9.9</version></server></updateservers><version>1.2.3</version></extension>`,
	}

	for _, input := range inputs {
		got, err := Parse([]byte(input))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if got.Version != "1.2.3" {
			t.Errorf("Version = %q, want %q", got.Version, "1.2.3")
		}
	}
}

func TestParseIgnoresRootVersionAttribute(t *testing.T) {
	got, err := Parse([]byte(`<extension type="component" version="3.10"><name>com_example</name></extension>`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Version != "" {
		t.Errorf("Version = %q, want empty", got.Version)
	}
	if got.Type != "component" || got.Name != "com_example" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParsePluginGroup(t *testing.T) {
	data := []byte(`<extension type="plugin" group="system" method="upgrade">
  <name>plg_system_example</name>
  <version>1.0.0</version>
</extension>`)
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Type != "plugin" || got.Group != "system" || got.Name != "plg_system_example" || got.Version != "1.0.0" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParseClient(t *testing.T) {
	data := []byte(`<extension type="module" client="administrator" method="upgrade">
  <name>mod_example</name>
  <version>2.0.0</version>
</extension>`)
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Type != "module" || got.Client != "administrator" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParseInstallRoot(t *testing.T) {
	data := []byte(`<install version="1.5" type="component">
  <name>com_legacy</name>
  <version>2.5.0</version>
</install>`)
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Type != "component" || got.Name != "com_legacy" || got.Version != "2.5.0" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParseRejectsNonManifestRoots(t *testing.T) {
	inputs := []string{
		`<metafile><name>updates</name><version>1.0.0</version></metafile>`,
		`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>404 Not Found</title></head>
<body><h1>Not Found</h1></body>
</html>`,
		`<html><body>Error</body></html>`,
	}

	for _, input := range inputs {
		_, err := Parse([]byte(input))
		if !errors.Is(err, ErrNotManifest) {
			t.Errorf("Parse error = %v, want %v", err, ErrNotManifest)
		}
		if err == nil || err.Error() != "not a manifest" {
			t.Errorf("Parse error text = %v, want %q", err, "not a manifest")
		}
	}
}

func TestParseAllowsBOMAndLeadingBlankLines(t *testing.T) {
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte("\n\n  <?xml version=\"1.0\" encoding=\"utf-8\"?>\n<extension type=\"component\"><name>com_example</name><version>1.2.3</version></extension>")...)

	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Name != "com_example" || got.Version != "1.2.3" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParseWindows1251(t *testing.T) {
	data := []byte(`<?xml version="1.0" encoding="windows-1251"?><extension type="component"><name>com_example</name><version>1.0.0</version><author>`)
	data = append(data, 0xC8, 0xE2, 0xE0, 0xED, 0x20, 0xCF, 0xE5, 0xF2, 0xF0, 0xEE, 0xE2)
	data = append(data, []byte(`</author></extension>`)...)

	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Author != "Иван Петров" {
		t.Errorf("Author = %q, want %q", got.Author, "Иван Петров")
	}
}

func TestParseTrimsFieldWhitespace(t *testing.T) {
	data := []byte(`<extension type="component">
  <name> com_example </name>
  <version>
    1.2.3
  </version>
  <author> Example Team </author>
</extension>`)
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.Name != "com_example" || got.Version != "1.2.3" || got.Author != "Example Team" {
		t.Errorf("Parse = %+v", got)
	}
}

func TestParseRejectsTruncatedManifest(t *testing.T) {
	_, err := Parse([]byte(`<extension type="component"><name>com_example</name><version>1.2.3`))
	if err == nil {
		t.Fatal("Parse succeeded, want an error")
	}
	if errors.Is(err, ErrNotManifest) {
		t.Errorf("truncated manifest returned %v", err)
	}
}

func TestParseRejectsDeepNesting(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<extension type="component"><name>com_example</name><description>`)
	for range 70 {
		b.WriteString("<a>")
	}
	for range 70 {
		b.WriteString("</a>")
	}
	b.WriteString(`</description></extension>`)

	_, err := Parse([]byte(b.String()))
	if err == nil {
		t.Fatal("Parse succeeded, want an error")
	}
	if errors.Is(err, ErrNotManifest) {
		t.Errorf("deep nesting returned %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(`<extension type="component"><name>com_example</name><version>1.2.3</version></extension>`))
	f.Add([]byte(`<install version="1.5" type="component"><name>com_legacy</name><version>2.5.0</version></install>`))
	f.Add([]byte(`<metafile><name>updates</name></metafile>`))
	f.Add([]byte(`<!DOCTYPE html><html><body>404 Not Found</body></html>`))
	f.Add([]byte{0xEF, 0xBB, 0xBF, '<', 'e', 'x', 't', 'e', 'n', 's', 'i', 'o', 'n', ' ', 't', 'y', 'p', 'e', '=', '"', 'c', 'o', 'm', 'p', 'o', 'n', 'e', 'n', 't', '"', '/', '>'})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := Parse(data)
		if err != nil {
			return
		}
		again, err := Parse(data)
		if err != nil {
			t.Fatalf("second Parse failed: %v", err)
		}
		if got != again {
			t.Fatalf("Parse is not deterministic: %+v != %+v", got, again)
		}
	})
}
