package markdown

import (
	"strings"
	"testing"
)

func TestRenderMarkdownExtensionsAndSanitization(t *testing.T) {
	out := Render("~~gone~~\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n<script>alert(1)</script>")
	for _, want := range []string{"<del>gone</del>", "<table>", "<td>1</td>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered markdown missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, "<script") {
		t.Fatalf("unsafe script survived sanitization: %s", out)
	}
}

func TestPlainTextStripsMarkupAndUnescapesEntities(t *testing.T) {
	got := Plain("A &amp; B\n\n**bold**")
	if got != "A & B bold" {
		t.Fatalf("Plain() = %q", got)
	}
}

func TestTableCellAlignmentSurvivesSanitization(t *testing.T) {
	out := Render("| Left | Center | Right |\n|:---|:---:|---:|\n| a | b | c |")
	for _, want := range []string{`style="text-align:left"`, `style="text-align:center"`, `style="text-align:right"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("alignment %q missing from sanitized table: %s", want, out)
		}
	}
}
