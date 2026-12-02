package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
)

func TestWrapLine(t *testing.T) {
	line := []rune("the quick brown fox jumps over the lazy dog")
	starts, vcs, ind := wrapLine(line, 16, nil, nil)
	if ind != 0 {
		t.Fatalf("plain text indented by %d", ind)
	}
	var rows []string
	prev := 0
	for _, s := range starts {
		rows = append(rows, string(line[prev:s]))
		prev = s
	}
	rows = append(rows, string(line[prev:]))
	want := []string{"the quick brown ", "fox jumps over ", "the lazy dog"}
	if strings.Join(rows, "|") != strings.Join(want, "|") {
		t.Fatalf("rows %q, want %q", rows, want)
	}
	if vcs[0] != 16 || vcs[1] != 31 {
		t.Fatalf("row columns %v", vcs)
	}
	// a word longer than the row is cut
	starts, _, _ = wrapLine([]rune(strings.Repeat("x", 40)), 16, nil, nil)
	if len(starts) != 2 || starts[0] != 16 || starts[1] != 32 {
		t.Fatalf("long word rows %v", starts)
	}
	// list items continue under their text
	if _, _, ind := wrapLine([]rune("  - [ ] "+strings.Repeat("word ", 10)), 20, nil, nil); ind != 8 {
		t.Fatalf("task item continuation indent %d, want 8", ind)
	}
	if _, _, ind := wrapLine([]rune("12. "+strings.Repeat("word ", 10)), 20, nil, nil); ind != 4 {
		t.Fatalf("numbered item continuation indent %d, want 4", ind)
	}
}

func TestSoftWrapInMarkdown(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("lorem ipsum dolor sit amet ", 40)
	md := filepath.Join(dir, "notes.md")
	os.WriteFile(md, []byte("# Title\n\n"+long+"\n\n- "+long+"\nlast\n"), 0o644)
	code := filepath.Join(dir, "x.go")
	os.WriteFile(code, []byte("package x\n\nvar s = \""+long+"\"\n"), 0o644)

	h := newHarness(t, dir, code, md)
	b := h.a.buf()
	if b.previewing() {
		h.a.toggleMarkdownPreview() // test soft wrap in source mode
	}
	h.settle()
	h.shot("wrap-1-markdown")
	if !h.a.wrapping(b) || b.wrap == nil {
		t.Fatal("Markdown does not wrap")
	}
	w := b.wrap
	if w.rows(2) < 3 || w.rows(4) < 3 {
		t.Fatalf("long lines took %d and %d rows", w.rows(2), w.rows(4))
	}
	if b.vx != 0 {
		t.Fatal("wrapped text scrolled sideways")
	}

	// Down walks the rows of a wrapped line before leaving it
	b.cur = Pos{2, 0}
	h.keys(press(key.NameDownArrow))
	if b.cur.L != 2 || b.cur.C == 0 {
		t.Fatalf("Down left the wrapped line: %+v", b.cur)
	}
	if got := w.rowIn(2, b.cur.C); got != 1 {
		t.Fatalf("Down went to row %d of the line", got)
	}
	h.keys(press(key.NameUpArrow))
	if b.cur != (Pos{2, 0}) {
		t.Fatalf("Up did not come back: %+v", b.cur)
	}

	// a click on the second row of the paragraph lands in that row
	u := &h.a.ui
	y := u.editor.Min.Y + u.padTop - int(b.vy) + (w.rowOf[2]+1)*u.lineH + u.lineH/2
	x := u.text.Min.X + u.padLeft + 3*u.charW
	h.click(x, y)
	if b.cur.L != 2 || w.rowIn(2, b.cur.C) != 1 {
		t.Fatalf("click on the second row put the caret at %+v", b.cur)
	}
	// the caret is drawn on that row
	if u.caret.Min.Y > y || u.caret.Max.Y < y {
		t.Fatalf("caret drawn at y %v, clicked at %d", u.caret, y)
	}

	// code does not wrap
	h.a.active = 0
	h.frame()
	if h.a.wrapping(h.a.buf()) {
		t.Fatal("Go code wraps")
	}

	// the setting turns it off
	h.a.active = 1
	h.a.noWrap = true
	h.frame()
	if h.a.wrapping(b) || b.wrap != nil {
		t.Fatal("wrapping stayed on with the setting off")
	}
}

func TestFrontmatter(t *testing.T) {
	src := "---\ntitle: \"Hello\"\ntags: [a, b]\nauthors:\n  - Ann\n  - Bo\nnested:\n  key: v\n---\n# Body\n"
	fm, rest, ok := splitFrontmatter([]byte(src))
	if !ok || len(fm) != 7 {
		t.Fatalf("frontmatter %q ok=%v", fm, ok)
	}
	if len(rest) != len(src) || strings.Count(string(rest), "\n") != strings.Count(src, "\n") || !strings.HasSuffix(string(rest), "# Body\n") {
		t.Fatalf("rest does not line up with the source: %q", rest)
	}
	es := parseFrontmatter(fm, false)
	if len(es) != 4 {
		t.Fatalf("entries %+v", es)
	}
	if es[0].key != "title" || es[0].value != "Hello" {
		t.Errorf("title %+v", es[0])
	}
	if strings.Join(es[1].list, ",") != "a,b" || strings.Join(es[2].list, ",") != "Ann,Bo" {
		t.Errorf("lists %+v %+v", es[1], es[2])
	}
	if len(es[3].raw) != 1 {
		t.Errorf("nested %+v", es[3])
	}
	if _, _, ok := splitFrontmatter([]byte("---\nno end\n")); ok {
		t.Error("an unclosed block counted as frontmatter")
	}
	if es := parseFrontmatter([]string{`title = "x"`, `draft = false`}, true); len(es) != 2 || es[0].value != "x" {
		t.Errorf("toml %+v", es)
	}
}

func TestPreviewFrontmatterAndSelection(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "post.md")
	os.WriteFile(p, []byte("---\ntitle: A post\ntags: [go, gio]\ndate: 2026-12-02\n---\n\n# Heading\n\nFirst paragraph with some words.\n\nSecond paragraph.\n"), 0o644)
	h := newHarness(t, dir)
	h.a.mdOpen = true
	h.a.openFile(p, 0, 0)
	b := h.a.buf()
	if !b.previewing() {
		t.Fatal("the Markdown file did not open in the preview")
	}
	h.settle()
	h.shot("fm-1-preview")
	d := b.md.doc
	var texts []string
	for _, it := range d.items {
		if it.kind == miText {
			texts = append(texts, it.s)
		}
	}
	all := strings.Join(texts, "")
	if !strings.Contains(all, "title") || !strings.Contains(all, "A post") || strings.Contains(all, "---") {
		t.Fatalf("frontmatter not shown as a table: %q", all)
	}

	// drag across the first paragraph and copy it
	first, last := -1, -1
	for i, it := range d.items {
		if it.kind == miText && strings.HasPrefix(it.s, "First") {
			first = i
		}
		if it.kind == miText && strings.HasPrefix(it.s, "words.") {
			last = i
		}
	}
	if first < 0 || last < 0 {
		t.Fatalf("paragraph not found in %q", texts)
	}
	u := &h.a.ui
	r := u.editor
	ox := r.Min.X + (r.Dx()-b.md.key.width)/2
	oy := r.Min.Y + 48 - int(b.md.vy)
	at := func(i, off int) f32.Point {
		it := &d.items[i]
		return f32.Pt(float32(ox+it.r.Min.X+h.a.mdTextX(it, off)), float32(oy+it.r.Min.Y-it.px/3))
	}
	from, to := at(first, 0), at(last, len("words."))
	h.r.Queue(pointer.Event{Kind: pointer.Move, Position: from, Source: pointer.Mouse})
	h.r.Queue(pointer.Event{Kind: pointer.Press, Position: from, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Move, Position: to, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse})
	h.r.Queue(pointer.Event{Kind: pointer.Release, Position: to, Source: pointer.Mouse})
	h.frame()
	h.frame()
	h.shot("fm-2-selection")
	if got := h.a.mdSelText(b.md); got != "First paragraph with some words." {
		t.Fatalf("selected %q", got)
	}
	h.keys(press("A", key.ModShortcut))
	if got := h.a.mdSelText(b.md); !strings.Contains(got, "Heading\n\nFirst") || !strings.HasSuffix(got, "Second paragraph.") {
		t.Fatalf("select all gave %q", got)
	}
	// Esc clears the selection first, then leaves the preview
	h.keys(press(key.NameEscape))
	if !b.previewing() || !b.md.sel.empty() {
		t.Fatal("Esc did not just clear the selection")
	}
	h.keys(press(key.NameEscape))
	if b.previewing() {
		t.Fatal("second Esc did not go to the source")
	}
}
