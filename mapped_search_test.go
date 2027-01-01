package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMappedFindIndex(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("ABaba aba\r\nAAAA\r\n", 300)+"世界\nÅÅ\naÅ\n\xff")
	b.cur = Pos{126, 1}
	b.insert([]rune("ab\naB\n世界"), "")
	b.deleteRange(Pos{260, 1}, Pos{261, 1}, "")
	ref := bufFrom(b.text())
	for _, query := range []string{"a", "ab", "aba", "AB", "aa", "AA", "世界", "å", "Å", "�", "missing", "\n"} {
		q := []rune(query)
		for _, forward := range []bool{false, true} {
			start := Pos{257, 2}
			want, found := findFrom(ref, q, start, forward)
			var got Pos
			hits := 0
			idx := scanMapped(t.Context(), b.large.copyTable(), query, nil, start, forward, func(p Pos) { got = p; hits++ })
			if (found && (hits != 1 || got != want)) || (!found && hits != 0) {
				t.Fatalf("%q forward %v first %v hits %d want %v found %v", query, forward, got, hits, want, found)
			}
			for _, p := range []Pos{{}, {127, 0}, {255, 2}, {600, 1}, {b.lineCount() - 1, 1}} {
				pos, ok := idx.next(b, p, forward)
				target, exists := findFrom(ref, q, p, forward)
				if pos != target || ok != exists {
					t.Fatalf("%q forward %v from %v next %v %v want %v %v", query, forward, p, pos, ok, target, exists)
				}
				rank, total := countMatches(ref, q, pos)
				if idx.rank(b, pos) != rank || idx.total() != total {
					t.Fatalf("%q %v rank %d/%d want %d/%d", query, pos, idx.rank(b, pos), idx.total(), rank, total)
				}
			}
		}
	}
}

func TestMappedFindParallel(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("abc\n", 100000)+"FOO\nfoo")
	idx := scanMapped(t.Context(), b.large.copyTable(), "fo", nil, Pos{}, true, nil)
	if idx.total() != 2 {
		t.Fatal(idx.total())
	}
	next := scanMapped(t.Context(), b.large.copyTable(), "foo", idx, Pos{}, true, nil)
	if next.total() != 2 {
		t.Fatal(next.total())
	}
	for _, forward := range []bool{false, true} {
		from := Pos{42000, 0}
		want, _ := findFrom(b, []rune("foo"), from, forward)
		var first Pos
		scanMapped(t.Context(), b.large.copyTable(), "foo", nil, from, forward, func(p Pos) { first = p })
		if first != want {
			t.Fatalf("first %v want %v", first, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if scanMapped(ctx, b.large.copyTable(), "x", nil, Pos{}, true, nil) != nil {
		t.Fatal("cancelled index published")
	}
}

func TestMappedFindBar(t *testing.T) {
	b := mappedFixture(t, strings.Repeat("abc\n", 100000)+"marker\nMARKER")
	a := &App{bufs: []*Buffer{b}, find: &FindBar{}}
	defer a.cancelFind()
	wait := func() {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		for a.job.index == nil {
			a.drainPending()
			if time.Now().After(until) {
				t.Fatal("search timeout")
			}
			time.Sleep(time.Millisecond)
		}
	}
	for _, s := range []string{"a", "missing", "mark"} {
		a.find.in.set(s)
		a.findIncremental()
	}
	wait()
	if a.find.info != "1 of 2" || b.anchor.L != 100000 {
		t.Fatal(a.find.info, b.anchor)
	}
	cached := a.job
	a.findStep(true)
	if a.job != cached || a.find.info != "2 of 2" || b.anchor.L != 100001 {
		t.Fatal(a.find.info, b.anchor)
	}
	a.findStep(false)
	if a.find.info != "1 of 2" {
		t.Fatal(a.find.info)
	}
	a.find.in.set("marker")
	a.findIncremental()
	b.cur = Pos{}
	b.selecting = false
	b.insert([]rune("marker\n"), "")
	a.findUpdate()
	wait()
	if a.find.info != "3 results" || b.hasSel() {
		t.Fatal(a.find.info, b.cur)
	}
	a.closeFind()
	if a.job != nil {
		t.Fatal("stale job")
	}
}

func BenchmarkMappedFind(b *testing.B) {
	if !canMap {
		b.Skip()
	}
	// Use the real mapping so the page-release path is exercised.
	buf := mappedFixture(b, strings.Repeat(strings.Repeat("x", 63)+"\n", 2<<20)+"TED_NEEDLE")
	for _, q := range []string{"TED_NEEDLE", "ted_needle", "ABSENT"} {
		b.Run(q, func(b *testing.B) {
			b.SetBytes(int64(len(buf.large.src.data)))
			for b.Loop() {
				scanMapped(b.Context(), buf.large.copyTable(), q, nil, Pos{}, true, nil)
			}
		})
	}
}
