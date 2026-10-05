package service

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func render(t *testing.T, name string) string {
	t.Helper()
	p := params{
		Exe:  "/Users/k/My Tools/agentcron",
		Home: "/Users/k/.agent-cron",
		Log:  "/Users/k/.agent-cron/daemon.log",
		Env:  map[string]string{"PATH": "/usr/bin:/bin", "WEIRD": `a&b <"c"> 100%`},
	}
	var buf bytes.Buffer
	tmpl := unitTemplate
	if name == "plist" {
		tmpl = plistTemplate
	}
	if err := tmpl.Execute(&buf, p); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestPlistIsWellFormed(t *testing.T) {
	out := render(t, "plist")
	dec := xml.NewDecoder(strings.NewReader(out))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, out)
		}
	}
	for _, want := range []string{"<string>/Users/k/My Tools/agentcron</string>", "AbandonProcessGroup", "a&amp;b &lt;&#34;c&#34;&gt; 100%"} {
		if !strings.Contains(out, want) {
			t.Errorf("plist missing %q", want)
		}
	}
}

func TestUnitQuoting(t *testing.T) {
	out := render(t, "unit")
	for _, want := range []string{
		`ExecStart="/Users/k/My Tools/agentcron" daemon`,
		`Environment="WEIRD=a&b <\"c\"> 100%%"`,
		"KillMode=process",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("unit missing %q:\n%s", want, out)
		}
	}
}
