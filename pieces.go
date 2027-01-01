package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"runtime"
	"slices"
	"sort"
	"unicode/utf8"
)

// Keep the existing JSON auto-format path for files up to its 64 MiB limit.
const mapThreshold = 64 << 20
const indexStride = 128
const pageWindow = 8 << 20

// One byte and rune checkpoint per 128 original lines. The mapping and
// index are immutable, so background snapshots can share them.
type checkpoint struct {
	bytes, runes int
	nonASCII     bool
}
type mappedSource struct {
	backing  string // session recovery file, protected by App.sessionMu
	data     []byte
	index    []checkpoint
	count    int
	crlf, lf bool
}

func loadMapped(path string, st os.FileInfo) (*Buffer, error) {
	m, err := snapshot(path, st)
	if err != nil {
		return nil, err
	}
	defer runtime.KeepAlive(m)
	m.buildIndex()
	b := newBuffer(path)
	b.lines = nil
	b.large = &pieceTable{src: m, pieces: []linePiece{{count: m.count}}, count: m.count}
	b.crlf = m.crlf
	b.modTime, b.size, b.mode = st.ModTime(), st.Size(), st.Mode().Perm()
	b.version++
	// Bound indentation detection even when the first line is enormous.
	sample := m.data[:min(len(m.data), 128<<10)]
	b.indent = detectIndent(splitLines(string(sample)), path)
	return b, nil
}

func (m *mappedSource) buildIndex() {
	defer runtime.KeepAlive(m)
	m.index = make([]checkpoint, 0, len(m.data)/(64*indexStride)+1)
	at, runes, discard := 0, 0, 0
	for {
		m.index = append(m.index, checkpoint{bytes: at, runes: runes})
		start := at
		for range indexStride {
			m.count++
			n := bytes.IndexByte(m.data[at:], '\n')
			if n < 0 {
				m.index[len(m.index)-1].nonASCII = utf8.RuneCount(m.data[start:]) != len(m.data)-start
				forgetPages(m.data[discard:])
				return
			}
			if n > 0 && m.data[at+n-1] == '\r' {
				m.crlf = true
				runes--
			} else {
				m.lf = true
			}
			at += n + 1
		}
		nr := utf8.RuneCount(m.data[start:at])
		m.index[len(m.index)-1].nonASCII = nr != at-start
		runes += nr
		if end := at / pageWindow * pageWindow; end > discard {
			forgetPages(m.data[discard:end])
			discard = end
		}
	}
}

// A piece references consecutive source lines or immutable replacement
// lines. Edits split pieces at line boundaries, copying only the touched
// lines. start is the logical line, first is the original line.
type linePiece struct {
	start, first, count int
	added               [][]rune
}

func (p linePiece) sub(lo, hi int) linePiece {
	p.start += lo
	p.count = hi - lo
	if p.added == nil {
		p.first += lo
	} else {
		p.added = p.added[lo:hi:hi]
	}
	return p
}

type pieceTable struct {
	src    *mappedSource
	pieces []linePiece
	count  int
	starts []int // lazily accumulated rune offsets for piece starts
	// Read caches belong to this reader, never to the shared source.
	block   int // 1-based
	offsets [indexStride + 1]int
	window  int
	cache   [512]struct {
		line int
		text []rune
	}
}

func (t *pieceTable) locate(i int) int {
	return sort.Search(len(t.pieces), func(k int) bool { return t.pieces[k].start > i }) - 1
}

func (t *pieceTable) replace(lo, hi int, lines [][]rune) {
	a, z := t.locate(lo), t.locate(hi-1)
	left, right := t.pieces[a], t.pieces[z]
	delta := len(lines) - (hi - lo)
	var buf [3]linePiece
	next := buf[:0]
	if lo > left.start {
		next = append(next, left.sub(0, lo-left.start))
	}
	next = append(next, linePiece{start: lo, count: len(lines), added: lines})
	if hi < right.start+right.count {
		next = append(next, right.sub(hi-right.start, right.count))
	}
	t.pieces = slices.Replace(t.pieces, a, z+1, next...)
	t.starts = t.starts[:min(len(t.starts), a+1)]
	if delta != 0 {
		for i := len(t.pieces) - 1; i >= 0 && t.pieces[i].start >= hi; i-- {
			t.pieces[i].start += delta
		}
	}
	t.count += delta
}

// Expand only the requested block into byte offsets. Drop file-backed
// resident pages behind a sequential search instead of accumulating RSS.
func (t *pieceTable) byteAt(i int) int {
	m := t.src
	if i == m.count {
		return len(m.data)
	}
	k := i / indexStride
	if t.block != k+1 {
		defer runtime.KeepAlive(m)
		at := m.index[k].bytes
		t.offsets[0] = at
		for j := 1; j <= min(indexStride, m.count-k*indexStride); j++ {
			n := bytes.IndexByte(m.data[at:], '\n')
			if n < 0 {
				at = len(m.data)
			} else {
				at += n + 1
			}
			t.offsets[j] = at
		}
		if win := m.index[k].bytes / pageWindow * pageWindow; win != t.window {
			forgetPages(m.data[t.window:min(t.window+pageWindow, len(m.data))])
			t.window = win
		}
		t.block = k + 1
	}
	return t.offsets[i%indexStride]
}

// raw borrows the mapping. Callers must keep src alive until done.
func (t *pieceTable) raw(i int) []byte {
	a := t.byteAt(i)
	end := t.offsets[i%indexStride+1]
	line := t.src.data[a:end]
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
	}
	return line
}

func (b *Buffer) lineCount() int {
	if b.large != nil {
		return b.large.count
	}
	return len(b.lines)
}

func (b *Buffer) line(i int) []rune {
	if b.large == nil {
		return b.lines[i]
	}
	return b.large.line(i)
}
func (t *pieceTable) line(i int) []rune {
	p := t.pieces[t.locate(i)]
	if p.added != nil {
		return p.added[i-p.start]
	}
	n := p.first + i - p.start
	// Avoid retaining hundreds of very long decoded lines.
	slot := n % (len(t.cache) - 2)
	if c := &t.cache[slot]; c.line == n+1 {
		return c.text
	}
	if c := &t.cache[len(t.cache)-2+n%2]; c.line == n+1 {
		return c.text
	}
	raw := t.raw(n)
	if len(raw) > 16<<10 {
		slot = len(t.cache) - 2 + n%2
	}
	c := &t.cache[slot]
	c.text = []rune(string(raw))
	runtime.KeepAlive(t.src)
	c.line = n + 1
	return c.text
}
func (b *Buffer) lineRange(lo, hi int) [][]rune {
	if b.large == nil {
		return b.lines[lo:hi]
	}
	out := make([][]rune, hi-lo)
	for i := range out {
		out[i] = b.line(lo + i)
	}
	return out
}

func (t *pieceTable) originalOffset(i int) int {
	defer runtime.KeepAlive(t.src)
	// Count a virtual newline after the last line, like ensureBlocks.
	k := min(i, t.src.count-1) / indexStride
	c := t.src.index[k]
	end := t.byteAt(i)
	data := t.src.data[c.bytes:end]
	n := c.runes + utf8.RuneCount(data)
	if t.src.crlf {
		n -= bytes.Count(data, []byte("\r\n"))
	}
	if i == t.src.count {
		n++
	}
	return n
}
func (t *pieceTable) length(p linePiece, n int) int {
	if n == 0 {
		return 0
	}
	if p.added == nil {
		return t.originalOffset(p.first+n) - t.originalOffset(p.first)
	}
	total := 0
	for _, l := range p.added[:n] {
		total += len(l) + 1
	}
	return total
}

func (t *pieceTable) offset(i int) int {
	k := t.locate(i)
	if len(t.starts) == 0 {
		t.starts = append(t.starts, 0)
	}
	for len(t.starts) <= k {
		j := len(t.starts) - 1
		p := t.pieces[j]
		t.starts = append(t.starts, t.starts[j]+t.length(p, p.count))
	}
	p := t.pieces[k]
	return t.starts[k] + t.length(p, i-p.start)
}

// During a full search, skip UTF-8 decoding for exact misses and reuse
// scratch space for smart-case matches. Never evict the viewport cache.
func (b *Buffer) lineMatcher(q []rune) func(int) []int {
	cs := caseSensitive(q)
	if b.large == nil {
		return func(i int) []int { return matchesInLine(b.lines[i], q, cs) }
	}
	t := b.large
	needle := []byte(string(q))
	exact := cs && !slices.Contains(q, utf8.RuneError)
	var scratch []rune
	return func(i int) []int {
		p := t.pieces[t.locate(i)]
		if p.added != nil {
			return matchesInLine(p.added[i-p.start], q, cs)
		}
		defer runtime.KeepAlive(t.src)
		data := t.raw(p.first + i - p.start)
		if exact && !bytes.Contains(data, needle) {
			return nil
		}
		scratch = scratch[:0]
		for len(data) > 0 {
			r, n := utf8.DecodeRune(data)
			scratch = append(scratch, r)
			data = data[n:]
		}
		return matchesInLine(scratch, q, cs)
	}
}

// Copy unchanged spans directly, in bounded windows. Mixed endings or
// explicit line-ending changes use the same normalization as small files.
func (t *pieceTable) writeTo(dst io.Writer, crlf bool) error {
	defer runtime.KeepAlive(t.src)
	w := bufio.NewWriterSize(dst, 64<<10)
	eol := "\n"
	if crlf {
		eol = "\r\n"
	}
	for _, p := range t.pieces {
		if p.added == nil && ((!crlf && !t.src.crlf) || (crlf && !t.src.lf)) {
			start, end := t.byteAt(p.first), t.byteAt(p.first+p.count)
			for start < end {
				stop := min(end, (start/pageWindow+1)*pageWindow)
				if _, err := w.Write(t.src.data[start:stop]); err != nil {
					return err
				}
				forgetPages(t.src.data[start/pageWindow*pageWindow : stop])
				start = stop
			}
			continue
		}
		for j := 0; j < p.count; j++ {
			if p.added != nil {
				if _, err := w.WriteString(string(p.added[j])); err != nil {
					return err
				}
			} else if _, err := w.Write(t.raw(p.first + j)); err != nil {
				return err
			}
			if p.start+j+1 < t.count {
				if _, err := w.WriteString(eol); err != nil {
					return err
				}
			}
		}
	}
	return w.Flush()
}

// A disk reload can replace every line. Swap document storage as a single
// undo step instead of allocating two complete rune copies for a diff.
type document struct {
	lines          [][]rune
	large          *pieceTable
	cur            Pos
	crlf, jsonView bool
}

func (b *Buffer) swapDocument(d *document) {
	b.large, d.large = d.large, b.large
	b.lines, d.lines = d.lines, b.lines
	b.crlf, d.crlf = d.crlf, b.crlf
	b.jsonView, d.jsonView = d.jsonView, b.jsonView
	b.cur, d.cur = d.cur, b.cur
	b.cur = b.clamp(b.cur)
	b.version++
	b.selecting = false
	b.blockLens, b.lineWidths, b.widthCount = nil, nil, nil
	b.widest = 0
	b.wrap, b.md, b.csv = nil, nil, nil
	b.hl = &highlightState{}
}

func (b *Buffer) applyDocument(fresh *Buffer) {
	d := &document{lines: fresh.lines, large: fresh.large, cur: b.cur, crlf: fresh.crlf, jsonView: fresh.jsonView}
	b.nextID++
	b.undo = append(b.undo, undoGroup{id: b.nextID, swap: d, before: b.b64})
	b.redo = nil
	b.b64 = nil
	b.swapDocument(d)
	b.trimUndo()
	b.modTime, b.size, b.mode = fresh.modTime, fresh.size, fresh.mode
	b.diskGone, b.conflict, b.metaDirty = false, false, false
	b.savedID = b.topID()
}

func (t *pieceTable) copyTable() *pieceTable {
	return &pieceTable{src: t.src, pieces: slices.Clone(t.pieces), count: t.count}
}
func (b *Buffer) swapTable(e *edit) {
	b.large, e.table = e.table, b.large
	b.version++
	b.hl.spans = nil
}
