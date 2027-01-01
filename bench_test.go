package main

import (
	"io"
	"os"
	"testing"
	"time"
)

func TestBigFileTiming(t *testing.T) {
	p := os.Getenv("TED_BIG")
	if p == "" {
		t.Skip()
	}
	t0 := time.Now()
	b, err := loadBuffer(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("load %d lines: %v", b.lineCount(), time.Since(t0))
	b.resolveLexer()
	t0 = time.Now()
	if b.hl.lexer != nil {
		end := b.lineCount()
		if b.large != nil {
			end = min(end, 80+hlWindowMargin)
		}
		sp := computeSpans(b.hl.lexer, newTheme("catppuccin-mocha"), textOf(b.lineRange(0, end)))
		t.Logf("highlight: %v (%d lines)", time.Since(t0), len(sp))
	}
	t0 = time.Now()
	b.cur = Pos{b.lineCount() / 2, 0}
	for i := 0; i < 100; i++ {
		b.insert([]rune("x"), "type")
	}
	b.insert([]rune("\n"), "")
	t.Logf("101 edits mid-file: %v", time.Since(t0))
	t0 = time.Now()
	if b.large != nil {
		if err := b.large.writeTo(io.Discard, b.crlf); err != nil {
			t.Fatal(err)
		}
		t.Logf("stream to discard: %v", time.Since(t0))
		return
	}
	_ = b.text()
	t.Logf("text(): %v", time.Since(t0))
}
