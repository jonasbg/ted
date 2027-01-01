package main

import (
	"bytes"
	"context"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// Keep one cumulative count per block, even for millions of matches.
// Navigation needs to decode at most the origin and destination blocks.
type matchIndex struct {
	query  string
	prefix []int
}

func (x *matchIndex) total() int { return x.prefix[len(x.prefix)-1] }

func (x *matchIndex) rank(b *Buffer, at Pos) int {
	if at.L < 0 || at.L >= b.lineCount() {
		return 0
	}
	k := at.L / indexStride
	if x.prefix[k] == x.prefix[k+1] {
		return 0
	}
	matches := b.lineMatcher([]rune(x.query))
	n := x.prefix[k]
	for i := k * indexStride; i <= at.L; i++ {
		ms := matches(i)
		if i == at.L {
			if j, ok := slices.BinarySearch(ms, at.C); ok {
				return n + j + 1
			}
			return 0
		}
		n += len(ms)
	}
	return 0
}

// Search a single block in document order, respecting the starting column.
func blockHit(b *Buffer, matches func(int) []int, k int, from Pos, forward bool) (Pos, bool) {
	lo, hi := k*indexStride, min((k+1)*indexStride, b.lineCount())
	if forward {
		for i := max(lo, from.L); i < hi; i++ {
			for _, c := range matches(i) {
				if i != from.L || c >= from.C {
					return Pos{i, c}, true
				}
			}
		}
	} else {
		for i := min(hi-1, from.L); i >= lo; i-- {
			ms := matches(i)
			for j := len(ms) - 1; j >= 0; j-- {
				if i != from.L || ms[j] < from.C {
					return Pos{i, ms[j]}, true
				}
			}
		}
	}
	return Pos{}, false
}

func (x *matchIndex) next(b *Buffer, from Pos, forward bool) (Pos, bool) {
	if x.total() == 0 {
		return from, false
	}
	matches := b.lineMatcher([]rune(x.query))
	k := from.L / indexStride
	if x.prefix[k+1] > x.prefix[k] {
		if p, ok := blockHit(b, matches, k, from, forward); ok {
			return p, true
		}
	}
	// Select the first hit after this block or the last one before it.
	rank := x.prefix[k+1] % x.total()
	start := Pos{}
	if !forward {
		rank = (x.prefix[k] + x.total() - 1) % x.total()
		start = Pos{L: b.lineCount()}
	}
	dest := sort.Search(len(x.prefix)-1, func(i int) bool { return x.prefix[i+1] > rank })
	return blockHit(b, matches, dest, start, forward)
}

// Fold ASCII without allocating a lowercased copy. Track both possible
// starts so a long run of one case never rescans the rest for the other.
func countFoldASCII(data, q []byte) int {
	lower, upper := q[0], q[0]
	if lower >= 'a' && lower <= 'z' {
		upper -= 32
	}
	count, a, z := 0, -1, -1
	for i := 0; i+len(q) <= len(data); {
		if a < i {
			a = bytes.IndexByte(data[i:], lower)
			if a < 0 {
				a = len(data)
			} else {
				a += i
			}
		}
		if z < i {
			z = bytes.IndexByte(data[i:], upper)
			if z < 0 {
				z = len(data)
			} else {
				z += i
			}
		}
		i = min(a, z)
		if i+len(q) > len(data) {
			break
		}
		j := 1
		for ; j < len(q); j++ {
			c := data[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != q[j] {
				break
			}
		}
		if j == len(q) {
			count++
			i += len(q)
		} else {
			i++
		}
	}
	return count
}

type blockScanner struct {
	t            *pieceTable
	q            []byte
	exact, ascii bool
	matches      func(int) []int
}

func newScanner(t *pieceTable, q string) *blockScanner {
	b := &Buffer{large: t}
	rs := []rune(q)
	plain := !strings.ContainsAny(q, "\r\n")
	return &blockScanner{
		t: t, q: []byte(q),
		exact:   plain && caseSensitive(rs) && !strings.ContainsRune(q, utf8.RuneError),
		ascii:   plain && len(q) == len(rs),
		matches: b.lineMatcher(rs),
	}
}

// Most blocks are a contiguous range in the immutable mapping. A query
// without line breaks cannot straddle two lines. Use the rune matcher for
// edited boundaries, invalid UTF-8 replacement queries and Unicode folding.
func (s *blockScanner) count(k int) int {
	t := s.t
	lo, hi := k*indexStride, min(t.count, (k+1)*indexStride)
	p := t.pieces[t.locate(lo)]
	if p.added == nil && hi <= p.start+p.count {
		first := p.first + lo - p.start
		end := first + hi - lo
		m := t.src
		if s.exact || (s.ascii && !m.index[first/indexStride].nonASCII && !m.index[(end-1)/indexStride].nonASCII) {
			data := m.data[t.boundary(first):t.boundary(end)]
			if s.exact {
				return bytes.Count(data, s.q)
			}
			return countFoldASCII(data, s.q)
		}
	}
	n := 0
	for i := lo; i < hi; i++ {
		n += len(s.matches(i))
	}
	return n
}

func (t *pieceTable) boundary(i int) int {
	if i == t.src.count {
		return len(t.src.data)
	}
	if i%indexStride == 0 {
		return t.src.index[i/indexStride].bytes
	}
	return t.byteAt(i)
}

// Walk independent groups in parallel, releasing mapped pages after use.
// Only the coordinator publishes hits, in search order even when workers
// finish out of order. Workers have private offset and line caches.
func scanMapped(ctx context.Context, t *pieceTable, q string, prev *matchIndex, from Pos, forward bool, hit func(Pos)) *matchIndex {
	defer runtime.KeepAlive(t.src)
	if ctx.Err() != nil {
		return nil
	}
	n := (t.count + indexStride - 1) / indexStride
	x := &matchIndex{query: q, prefix: make([]int, n+1)}
	if prev != nil && !strings.HasPrefix(q, prev.query) {
		prev = nil
	}
	first := from.L / indexStride
	b := &Buffer{large: t}
	matches := b.lineMatcher([]rune(q))
	if hit != nil {
		if p, ok := blockHit(b, matches, first, from, forward); ok {
			hit(p)
			hit = nil
		}
	}

	groups := (n + searchBatch - 1) / searchBatch
	done := make([]chan struct{}, groups)
	for i := range done {
		done[i] = make(chan struct{})
	}
	block := func(i int) int {
		if forward {
			return (first + i) % n
		}
		return (first + n - i) % n
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(groups, runtime.GOMAXPROCS(0), 6) {
		wg.Go(func() {
			worker := &pieceTable{src: t.src, pieces: t.pieces, count: t.count}
			scan := newScanner(worker, q)
			for {
				g := int(next.Add(1)) - 1
				if g >= groups || ctx.Err() != nil {
					return
				}
				lo, hi := g*searchBatch, min(n, (g+1)*searchBatch)
				scanned := false
				for i := lo; i < hi; i++ {
					if ctx.Err() != nil {
						return
					}
					k := block(i)
					if prev == nil || prev.prefix[k] != prev.prefix[k+1] {
						scanned = true
						x.prefix[k+1] = scan.count(k)
					}
				}
				if scanned {
					worker.releaseBlocks(block(lo), block(hi-1))
				}
				close(done[g])
			}
		})
	}
	defer wg.Wait()
	for g, ch := range done {
		select {
		case <-ctx.Done():
			return nil
		case <-ch:
		}
		if hit == nil {
			continue
		}
		for i := max(1, g*searchBatch); i < min(n, (g+1)*searchBatch); i++ {
			k := block(i)
			if x.prefix[k+1] == 0 {
				continue
			}
			start := Pos{}
			if !forward {
				start.L = t.count
			}
			if p, ok := blockHit(b, matches, k, start, forward); ok {
				hit(p)
				hit = nil
				break
			}
		}
	}
	for k := range n {
		x.prefix[k+1] += x.prefix[k]
	}
	if hit != nil {
		if p, ok := x.next(b, from, forward); ok {
			hit(p)
		}
	}
	return x
}

func (t *pieceTable) releaseBlocks(a, z int) {
	lo, hi := min(a, z)*indexStride, min(t.count, (max(a, z)+1)*indexStride)
	// A group spanning EOF has two disjoint ranges.
	if hi-lo > searchBatch*indexStride {
		return
	}
	for j := t.locate(lo); j < len(t.pieces) && t.pieces[j].start < hi; j++ {
		p := t.pieces[j]
		if p.added != nil {
			continue
		}
		start := t.boundary(p.first + max(0, lo-p.start))
		end := t.boundary(p.first + min(hi-p.start, p.count))
		forgetPages(t.src.data[start-start%pageSize : end])
	}
}

const searchBatch = 256

var pageSize = os.Getpagesize()

// All job state except the cancellation signal belongs to the UI goroutine.
type findJob struct {
	cancel  context.CancelFunc
	buf     *Buffer
	version int
	query   string
	index   *matchIndex
}

func (a *App) cancelFind() {
	if a.job != nil {
		a.job.cancel()
		a.job = nil
	}
}

// A count-only refresh follows edits or opening the bar. Incremental
// searches also move the selection, unless the user moved it meanwhile.
func (a *App) searchMapped(b *Buffer, q []rune, from Pos, forward, move bool) {
	f := a.find
	query := string(q)
	var prev *matchIndex
	if j := a.job; j != nil && j.buf == b && j.version == b.version {
		prev = j.index
		if j.query == query {
			if prev != nil {
				if move {
					p, ok := prev.next(b, from, forward)
					if ok {
						a.selectMatch(b, p, len(q))
					} else {
						b.selecting = false
					}
				}
				a.showCount(b, prev)
				return
			}
			if !move {
				return
			}
		}
	}
	a.cancelFind()
	ctx, cancel := context.WithCancel(context.Background())
	job := &findJob{cancel: cancel, buf: b, version: b.version, query: query}
	a.job = job
	if f != nil {
		f.info = "Searching…"
	}
	view := b.large.copyTable()
	cur, anchor, sel := b.cur, b.anchor, b.selecting
	current := func() bool { return a.job == job && a.find == f && a.buf() == b && b.version == job.version }
	unmoved := func() bool { return cur == b.cur && anchor == b.anchor && sel == b.selecting }
	var hit func(Pos)
	if move {
		hit = func(p Pos) {
			a.post(func() {
				if current() && unmoved() {
					a.selectMatch(b, p, len(q))
				}
			})
		}
	}
	go func() {
		idx := scanMapped(ctx, view, query, prev, from, forward, hit)
		if idx == nil {
			return
		}
		a.post(func() {
			if !current() {
				return
			}
			job.index = idx
			if move && idx.total() == 0 && unmoved() {
				b.selecting = false
			}
			a.showCount(b, idx)
		})
	}()
}

func (a *App) showCount(b *Buffer, idx *matchIndex) {
	if a.find == nil {
		if idx.total() == 0 {
			a.setErr("No results for %q", idx.query)
		}
		return
	}
	i := 0
	if b.hasSel() {
		s, _ := b.selRange()
		i = idx.rank(b, s)
	}
	a.find.setCount(i, idx.total())
}
