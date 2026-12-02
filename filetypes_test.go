package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
)

// Every ending Info.plist declares a type for is listed on the settings
// page, so the list and what macOS hands to ted stay in step.
func TestFileTypesCoverPlist(t *testing.T) {
	plist, err := os.ReadFile("packaging/Info.plist")
	if err != nil {
		t.Fatal(err)
	}
	listed := append(defaultExts(), openWithOnly...)
	block := regexp.MustCompile(`(?s)<key>public\.filename-extension</key>\s*<array>(.*?)</array>`)
	ext := regexp.MustCompile(`<string>([^<]+)</string>`)
	n := 0
	for _, b := range block.FindAllSubmatch(plist, -1) {
		for _, m := range ext.FindAllSubmatch(b[1], -1) {
			n++
			if e := string(m[1]); !slices.Contains(listed, e) {
				t.Errorf(".%s is declared in Info.plist but not listed in fileTypes", e)
			}
		}
	}
	if n < 50 {
		t.Fatalf("found only %d declared endings in Info.plist", n)
	}
}

func TestMarkdownIsNotGDScript(t *testing.T) {
	sample := "# Title\n\nSome text with a [link](x.md).\n\n- item\n- item\n\n```go\nfunc main() {}\n```\n"
	name := func(p string) string {
		if l := lexerFor(p, sample); l != nil {
			return l.Config().Name
		}
		return ""
	}
	if got := name("/x/README.MD"); got != "markdown" {
		t.Errorf("README.MD detected as %q", got)
	}
	if got := name("/x/notes"); strings.HasPrefix(got, "GDScript") {
		t.Errorf("Markdown without an ending detected as %q", got)
	}
	if got := name("/x/player.gd"); !strings.HasPrefix(got, "GDScript") {
		t.Errorf(".gd detected as %q", got)
	}
}

func TestPastedMarkdownIsRecognised(t *testing.T) {
	skill := "---\nname: code-security\ndescription: Secure code review.\nmetadata:\n  author: someone\n  version: \"0.1.0\"\n---\n\n" +
		"# Application code security\n\nUse this skill to **audit** (report only) or **harden** (change code).\n\n" +
		"If a rule looks out of date, check the live page.\n\n## Workflow\n\n1. **Understand the system.** Read the README.\n" +
		"   - assets: what data matters;\n   - entry points: HTTP routes;\n   This is the start of a threat model. See\n" +
		"   [references/threat-model.md](references/threat-model.md).\n"
	h := newHarness(t, t.TempDir())
	h.a.newUntitled()
	b := h.a.buf()
	b.replaceRange(Pos{0, 0}, Pos{0, 0}, []rune(skill))
	h.settle()
	if !isMarkdown(b) {
		t.Fatalf("pasted Markdown detected as %q", b.hl.lang)
	}
	h.keys(press("V", key.ModShortcut, key.ModShift))
	h.settle()
	h.shot("pasted-markdown-preview")
	if !b.previewing() || len(b.md.astFront) != 3 {
		t.Fatalf("preview %v, frontmatter %+v", b.previewing(), b.md.astFront)
	}

	for name, src := range map[string]string{
		"yaml":   "# settings\nitems:\n  - a\n  - b\n# more\nkey: value\n",
		"shell":  "#!/bin/sh\n# install it\nset -e\necho \"done\"\n",
		"python": "# helper\nimport os\n\ndef f(*args, **kwargs):\n    return [x for x in args]\n",
	} {
		if looksLikeMarkdown(src) {
			t.Errorf("%s taken for Markdown", name)
		}
	}
}
