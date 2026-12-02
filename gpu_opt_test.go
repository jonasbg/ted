package main

import (
	"os"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
)

func TestASCIIGlyphCacheAndLineOpCache(t *testing.T) {
	tc := newTextCache(func() {})
	var ops op.Ops

	// ASCII runs in drawCell should use the bounded [95] glyph table and leave tc.m empty.
	adv := tc.drawCell(&ops, fMono, 14, 8, 0, 14, "func main() { return 42 }", newTheme("catppuccin-mocha").fg)
	if adv != len("func main() { return 42 }")*8 {
		t.Fatalf("adv = %d, want %d", adv, len("func main() { return 42 }")*8)
	}
	if len(tc.m) != 0 {
		t.Fatalf("expected tc.m to remain empty for ASCII code runs, got %d entries", len(tc.m))
	}
	if tbl := tc.ascii[[2]int{int(fMono), 14}]; tbl == nil || tbl['f'-0x21] == nil {
		t.Fatalf("expected 'f' to be cached in ascii table")
	}

	// Non-ASCII strings should still work via getCell fallback.
	if adv := tc.drawCell(&ops, fMono, 14, 8, 0, 14, "héllo", newTheme("catppuccin-mocha").fg); adv <= 0 {
		t.Fatalf("non-ASCII drawCell returned adv=%d", adv)
	}

	// Verify per-line CallOp cache populates and invalidates on edit.
	a := &App{th: newTheme("catppuccin-mocha"), tc: tc}
	a.ui.codePx, a.ui.charW = 14, 8
	b := newBuffer("test.go")
	b.setContentString("package main\nfunc main() { println(\"hi\") }\n")
	b.resolveLexer()
	b.hl.spans = computeSpans(b.hl.lexer, a.th, b.text())
	b.hl.version = b.version

	gtx := layout.Context{Ops: &ops}
	a.drawLineText(gtx, b, 1, b.lines[1], 0, 14, func(vc int) int { return vc * 8 }, 0, 120)
	if b.lineCache == nil || b.lineCache.items[1] == nil {
		t.Fatal("expected line 1 to be cached in b.lineCache")
	}
	firstEntry := b.lineCache.items[1]
	// Second draw with same state must reuse the exact cached CallOp entry.
	a.drawLineText(gtx, b, 1, b.lines[1], 10, 28, func(vc int) int { return 10 + vc*8 }, 0, 120)
	if b.lineCache.items[1] != firstEntry {
		t.Fatal("expected line 1 cache hit on second draw")
	}
	// Editing bumps b.version and must invalidate the cache.
	b.insert([]rune("// "), "type")
	a.drawLineText(gtx, b, 1, b.lines[1], 0, 14, func(vc int) int { return vc * 8 }, 0, 120)
	if b.lineCache.items[1] == firstEntry {
		t.Fatal("expected lineCache invalidation after edit")
	}
}

func TestMinimapGitChangeBlocks(t *testing.T) {
	th := newTheme("catppuccin-mocha")
	a := &App{th: th}
	b := newBuffer("demo.go")
	b.setContentString("line0\nline1\nline2\nline3\n")
	b.gitGutter = &gitGutter{
		marks: map[int]byte{1: 'A', 2: 'D'},
		gen:   1,
	}
	img := a.rasterMinimap(b, 0, 4, 80, 2, 1, nil)
	// Line 0 (unchanged) right edge should be transparent.
	if img.RGBAAt(75, 0).A != 0 {
		t.Fatalf("expected unchanged line 0 right edge to be transparent, got %v", img.RGBAAt(75, 0))
	}
	// Line 1 (added) should span the full minimap width in green.
	p1 := img.RGBAAt(75, 2)
	if p1.A == 0 || p1.G <= p1.R {
		t.Fatalf("expected full-width green block on line 1, got %v", p1)
	}
	// Line 2 (deleted) should span the full minimap width in red.
	p2 := img.RGBAAt(75, 5)
	if p2.A == 0 || p2.R <= p2.G {
		t.Fatalf("expected full-width red deletion line on line 2, got %v", p2)
	}
}

func BenchmarkDrawEditorLines(b *testing.B) {
	data, err := os.ReadFile("editor.go")
	if err != nil {
		b.Fatal(err)
	}
	th := newTheme("catppuccin-mocha")
	tc := newTextCache(func() {})
	a := &App{th: th, tc: tc}
	a.ui.codePx, a.ui.charW = 14, 8
	buf := newBuffer("editor.go")
	buf.setContent(data)
	buf.resolveLexer()
	buf.hl.spans = computeSpans(buf.hl.lexer, th, buf.text())
	buf.hl.version = buf.version

	var ops op.Ops
	colX := func(vc int) int { return vc * 8 }

	b.Run("cached_scroll_50_lines", func(b *testing.B) {
		// Warm cache for 50 visible lines.
		ops.Reset()
		gtx := layout.Context{Ops: &ops}
		for i := 0; i < 50; i++ {
			a.drawLineText(gtx, buf, i, buf.lines[i], 0, i*20, colX, 0, 120)
		}
		b.ResetTimer()
		for n := 0; n < b.N; n++ {
			ops.Reset()
			gtx := layout.Context{Ops: &ops}
			for i := 0; i < 50; i++ {
				a.drawLineText(gtx, buf, i, buf.lines[i], 0, i*20, colX, 0, 120)
			}
		}
	})

	b.Run("uncached_record_50_lines", func(b *testing.B) {
		b.ResetTimer()
		for n := 0; n < b.N; n++ {
			ops.Reset()
			for i := 0; i < 50; i++ {
				a.recordLineText(&ops, buf, i, buf.lines[i], i*20, colX, 0, 120)
			}
		}
	})
}
