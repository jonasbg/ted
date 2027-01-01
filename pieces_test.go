package main

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mappedFixture(t testing.TB, data string) *Buffer {
	t.Helper()
	if !canMap {
		t.Skip("no mapping backend")
	}
	path := filepath.Join(t.TempDir(), "sample.log")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := loadMapped(path, st)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMappedEditParity(t *testing.T) {
	text := strings.Repeat("ø🙂\r\n\nfoo\n漢字\r\n", 150) + "tail"
	b := mappedFixture(t, text)
	ref := newBuffer("")
	ref.setContentString(text)
	rng := rand.New(rand.NewPCG(1234, 98))
	check := func(step int) {
		if b.lineCount() != ref.lineCount() || b.text() != ref.text() {
			t.Fatalf("step %d: different contents", step)
		}
		for range 4 {
			i := rng.IntN(b.lineCount())
			if string(b.line(i)) != string(ref.line(i)) {
				t.Fatalf("step %d line %d", step, i)
			}
			p := Pos{i, rng.IntN(len(ref.line(i)) + 1)}
			off := ref.offsetOf(p)
			if b.offsetOf(p) != off || b.posAt(off) != p {
				t.Fatalf("step %d: %v offset got %d want %d, reverse %v", step, p, b.offsetOf(p), off, b.posAt(off))
			}
		}
	}
	check(-1)
	for step := range 160 {
		i := rng.IntN(b.lineCount())
		p := Pos{i, rng.IntN(len(ref.line(i)) + 1)}
		switch rng.IntN(5) {
		case 0:
			b.doUndo()
			ref.doUndo()
		case 1:
			b.doRedo()
			ref.doRedo()
		default:
			j := min(i+rng.IntN(4), ref.lineCount()-1)
			q := Pos{j, rng.IntN(len(ref.line(j)) + 1)}
			v := []rune([]string{"", "!", "\n", "a\nβ\n", "xy"}[rng.IntN(5)])
			b.replaceRange(p, q, v)
			ref.replaceRange(p, q, v)
		}
		check(step)
	}
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(b.path)
	if err != nil || string(got) != strings.ReplaceAll(ref.text(), "\n", "\r\n") {
		t.Fatal("save mismatch", err)
	}
}

func TestMappedSnapshot(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		text := strings.Repeat("one"+eol, 128) + "two" + eol
		b := mappedFixture(t, text)
		if err := os.Truncate(b.path, 0); err != nil {
			t.Fatal(err)
		}
		if string(b.line(128)) != "two" || b.lineCount() != 130 {
			t.Fatal("snapshot changed")
		}
		b.cur = Pos{128, 1}
		b.insert([]rune("ED\n"), "")
		if err := b.save(); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(b.path)
		if err != nil || string(got) != strings.Replace(text, "two", "tED"+eol+"wo", 1) {
			t.Fatalf("save: %v %q", err, got)
		}
		if !b.doUndo() || b.text() != strings.ReplaceAll(text, "\r\n", "\n") {
			t.Fatal("undo")
		}
	}
}

func TestMappedSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	b := mappedFixture(t, strings.Repeat("data\n", 1000))
	app := func() *App { return &App{th: newTheme("catppuccin-mocha"), tree: newTree("")} }
	a := app()
	a.bufs = []*Buffer{b}
	b.cur = Pos{500, 2}
	b.insert([]rune("unique\ntext"), "")
	if !a.saveSession() {
		t.Fatal("save session")
	}
	orig := b.large.src.backing
	b.insert([]rune("β"), "")
	if !a.saveSession() || b.large.src.backing != orig {
		t.Fatal("session backing not reused")
	}
	if err := os.WriteFile(b.path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	// A replacement on a coarse-resolution filesystem can share the timestamp.
	if err := os.Chtimes(b.path, b.modTime, b.modTime); err != nil {
		t.Fatal(err)
	}
	r := app()
	r.restoreSession("", true)
	got := r.buf()
	if got == nil || got.text() != b.text() || !got.dirty() {
		t.Fatalf("restore failed: %s", r.msg)
	}
	if !got.conflict {
		t.Fatal("size change with unchanged timestamp missed")
	}
	if !got.doUndo() || got.text() != "external" || got.dirty() {
		t.Fatal("undo recovery")
	}
	if !got.doRedo() || got.text() != b.text() {
		t.Fatal("redo recovery")
	}
	if err := got.save(); err != nil {
		t.Fatal(err)
	}
	if !r.saveSession() {
		t.Fatal("save clean")
	}
	if _, err := os.Stat(backingPath("", orig)); !os.IsNotExist(err) {
		t.Fatal("stale backing")
	}
}

func TestMappedReloadAndSearch(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("foo\n", 300)+"世界\n")
	b.cur = Pos{150, 0}
	b.insert([]rune("FOO\n"), "")
	for _, q := range []string{"FOO", "foo", "世界"} {
		ref := bufFrom(b.text())
		for _, fwd := range []bool{false, true} {
			p, ok := findFrom(b, []rune(q), b.cur, fwd)
			want, found := findFrom(ref, []rune(q), b.cur, fwd)
			if ok != found || p != want {
				t.Fatal(q, p, want)
			}
		}
	}
	old := b.text()
	if err := os.WriteFile(b.path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.reloadFromDisk(); err != nil {
		t.Fatal(err)
	}
	if b.text() != "replacement" || b.dirty() {
		t.Fatal("reload")
	}
	if !b.doUndo() || b.text() != old || !b.dirty() {
		t.Fatal("undo reload")
	}
	if !b.doRedo() || b.text() != "replacement" || b.dirty() {
		t.Fatal("redo reload")
	}
}

func TestMappedBulkDelete(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("abc\n", 4096)+"end")
	old := b.text()
	b.replaceRange(Pos{0, 1}, Pos{4096, 1}, []rune("λ"))
	if b.text() != "aλnd" || len(b.undo[0].edits[0].text) > 0 {
		t.Fatal("bulk replace")
	}
	for range 3 {
		if !b.doUndo() || b.text() != old || !b.doRedo() || b.text() != "aλnd" {
			t.Fatal("bulk undo/redo")
		}
	}
}

func TestMappedThreshold(t *testing.T) {
	if testing.Short() || !canMap {
		t.Skip("large file integration")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "big.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	block := strings.Repeat(strings.Repeat("x", 63)+"\n", 16384)
	for range 64 {
		if _, err = f.WriteString(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.WriteString("END"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := loadBuffer(path)
	if err != nil {
		t.Fatal(err)
	}
	if b.large == nil || b.lines != nil || b.lineCount() != 1048577 {
		t.Fatal("missing mapping")
	}
	if b.offsetOf(Pos{1048576, 0}) != 64<<20 || string(b.line(1048576)) != "END" {
		t.Fatal("last line")
	}
	if b.lineWidths != nil || b.blockLens != nil {
		t.Fatal("unexpected per-line caches")
	}
}

func BenchmarkMappedIndex(b *testing.B) {
	if !canMap {
		b.Skip()
	}
	b.Setenv("XDG_CACHE_HOME", b.TempDir())
	path := filepath.Join(b.TempDir(), "large.log")
	if err := os.WriteFile(path, []byte(strings.Repeat(strings.Repeat("x", 63)+"\n", 131072)), 0600); err != nil {
		b.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	m, err := snapshot(path, st)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(st.Size())
	for b.Loop() {
		m.count = 0
		m.buildIndex()
	}
}

func TestMappedFrame(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("data \t 😀\n", 5000))
	h := newHarness(t, t.TempDir())
	defer h.w.Release()
	h.a.placeBuffer(b, false)
	h.a.focus = focusEditor
	h.a.gotoPos(b, 4900, 4)
	h.frame()
	b.insert([]rune("test\n"), "")
	h.frame()
	if b.cur.L != 4900 || b.lineCount() != 5002 || b.lineWidths != nil || b.blockLens != nil {
		t.Fatal("unexpected state after rendering and editing mapped file")
	}
}
