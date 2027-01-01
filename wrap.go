package main

import (
	"path/filepath"
	"sort"
	"strings"
)

// Soft wrap for prose: Markdown and plain-text files can wrap long lines at
// the window edge instead of scrolling sideways. Code never wraps. The wrap
// layout lists, for each line, where its continuation rows start; it is
// rebuilt when the text or the width changes.

// wrapLayout is how a buffer's lines break into screen rows.
type wrapLayout struct {
	ver, cols int
	starts    [][]int // per line: rune index of each row after the first
	vcs       [][]int // per line: visual column where each of those rows starts
	indent    []int   // per line: columns continuation rows are indented by
	rowOf     []int   // first screen row of each line; len(lines)+1 entries
}

// maxWrapLines keeps wrapping off for huge files, where rebuilding the
// layout on every edit would cost more than it is worth.
const maxWrapLines = 200000

// isProse reports files whose lines are paragraphs rather than code.
func isProse(b *Buffer) bool {
	if isMarkdown(b) {
		return true
	}
	if b == nil || b.virtualKey != "" || b.path == "" {
		return false
	}
	switch strings.ToLower(filepath.Ext(b.path)) {
	case ".txt", ".text", ".rst", ".adoc", ".asciidoc", ".org":
		return true
	}
	return false
}

// wrapping reports whether b's lines wrap at the window edge.
func (a *App) wrapping(b *Buffer) bool {
	return b != nil && b.large == nil && !a.noWrap && isProse(b) && b.image == nil && b.csv == nil && !b.diffView && b.lineCount() <= maxWrapLines
}

// wrapFor returns the layout for rows of cols columns, rebuilt if stale.
func (b *Buffer) wrapFor(cols int) *wrapLayout {
	cols = max(cols, 8)
	if w := b.wrap; w != nil && w.ver == b.version && w.cols == cols && len(w.rowOf) == b.lineCount()+1 {
		return w
	}
	w := b.wrap
	if w == nil {
		w = &wrapLayout{}
		b.wrap = w
	}
	n := b.lineCount()
	w.ver, w.cols = b.version, cols
	w.starts = resize(w.starts, n)
	w.vcs = resize(w.vcs, n)
	w.indent = resize(w.indent, n)
	w.rowOf = resize(w.rowOf, n+1)
	row := 0
	for i := 0; i < b.lineCount(); i++ {
		line := b.line(i)
		w.rowOf[i] = row
		w.starts[i], w.vcs[i], w.indent[i] = wrapLine(line, cols, w.starts[i][:0], w.vcs[i][:0])
		row += 1 + len(w.starts[i])
	}
	w.rowOf[n] = row
	return w
}

func resize[T any](s []T, n int) []T {
	if cap(s) >= n {
		return s[:n]
	}
	return append(s[:cap(s)], make([]T, n-cap(s))...)
}

// wrapIndent is where continuation rows of line start: under the text after
// the leading whitespace and any list, task or quote marker, so wrapped list
// items and quotes stay lined up.
func wrapIndent(line []rune) int {
	i := len(leadingWS(line))
	rest := string(line[i:])
	marker := 0
	switch {
	case strings.HasPrefix(rest, "- "), strings.HasPrefix(rest, "* "), strings.HasPrefix(rest, "+ "), strings.HasPrefix(rest, "> "):
		marker = 2
	default:
		d := 0
		for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
			d++
		}
		if d > 0 && d+1 < len(rest) && (rest[d] == '.' || rest[d] == ')') && rest[d+1] == ' ' {
			marker = d + 2
		}
	}
	if marker > 0 {
		if t := rest[marker:]; strings.HasPrefix(t, "[ ] ") || strings.HasPrefix(t, "[x] ") || strings.HasPrefix(t, "[X] ") {
			marker += 4
		}
	}
	return visCol(line, i+marker)
}

// wrapLine breaks one line into rows of at most cols columns, preferring to
// break after a space. Spaces may hang past the edge, as they are invisible.
func wrapLine(line []rune, cols int, starts, vcs []int) ([]int, []int, int) {
	ind := 0
	if visCol(line, len(line)) <= cols {
		return starts, vcs, 0
	}
	ind = min(wrapIndent(line), cols/2)
	rowStart, rowVC, capCols := 0, 0, cols
	brk, brkVC := -1, 0 // last place a row may start: after a space
	vc := 0
	for i, r := range line {
		w := runeW(r)
		if r == '\t' {
			w = tabW - vc%tabW
		}
		if r != ' ' && r != '\t' && vc+w-rowVC > capCols && i > rowStart {
			at, atVC := i, vc
			if brk > rowStart {
				at, atVC = brk, brkVC
			}
			starts = append(starts, at)
			vcs = append(vcs, atVC)
			rowStart, rowVC, capCols = at, atVC, cols-ind
			brk = -1
		}
		vc += w
		if r == ' ' || r == '\t' {
			brk, brkVC = i+1, vc
		}
	}
	return starts, vcs, ind
}

// rows is how many screen rows line li takes.
func (w *wrapLayout) rows(li int) int { return 1 + len(w.starts[li]) }

// total is the number of screen rows.
func (w *wrapLayout) total() int { return w.rowOf[len(w.rowOf)-1] }

// lineAt maps a screen row to its line and row within that line.
func (w *wrapLayout) lineAt(row int) (li, k int) {
	n := len(w.rowOf) - 1
	row = max(0, min(row, w.total()-1))
	li = sort.Search(n, func(i int) bool { return w.rowOf[i+1] > row })
	return li, row - w.rowOf[li]
}

// rowIn is the row of line li that holds rune index c; at a break the
// caret belongs to the start of the next row.
func (w *wrapLayout) rowIn(li, c int) int {
	return sort.Search(len(w.starts[li]), func(i int) bool { return w.starts[li][i] > c })
}

// span is row k of line li: its rune range, the visual columns it covers
// and how far it is indented, in columns. last is true for the final row.
func (w *wrapLayout) span(line []rune, li, k int) (s, e, sVC, eVC, ind int, last bool) {
	st, vs := w.starts[li], w.vcs[li]
	if k > 0 {
		s, sVC, ind = st[k-1], vs[k-1], w.indent[li]
	}
	if k < len(st) {
		return s, st[k], sVC, vs[k], ind, false
	}
	return s, len(line), sVC, visCol(line, len(line)), ind, true
}

// screenCol is the column on screen of position (li, c).
func (w *wrapLayout) screenCol(line []rune, li, c int) int {
	_, _, sVC, _, ind, _ := w.span(line, li, w.rowIn(li, c))
	return ind + visCol(line, c) - sVC
}

// posAt maps a screen row and column (fractional) to a buffer position.
func (w *wrapLayout) posAt(lines [][]rune, row int, col float32) Pos {
	li, k := w.lineAt(row)
	line := lines[li]
	s, e, sVC, _, ind, last := w.span(line, li, k)
	vc := max(float32(sVC), col-float32(ind)+float32(sVC))
	c := colFromVisRound(line, vc)
	c = max(c, s)
	if !last && c >= e {
		c = e - 1 // past the end of a wrapped row: before its last character
	}
	return Pos{li, c}
}

// wrapVmove moves the caret d screen rows, keeping its screen column.
func (a *App) wrapVmove(b *Buffer, w *wrapLayout, d int) {
	line := b.line(b.cur.L)
	if b.wantCol < 0 {
		b.wantCol = w.screenCol(line, b.cur.L, b.cur.C)
	}
	row := w.rowOf[b.cur.L] + w.rowIn(b.cur.L, b.cur.C) + d
	if row < 0 {
		b.cur = Pos{0, 0}
		return
	}
	if row >= w.total() {
		l := b.lineCount() - 1
		b.cur = Pos{l, len(b.line(l))}
		return
	}
	b.cur = w.posAt(b.lines, row, float32(b.wantCol))
}

// vmove moves the caret d rows: screen rows when wrapping, else lines.
func (a *App) vmove(b *Buffer, d int) {
	if a.wrapping(b) && b.wrap != nil {
		a.wrapVmove(b, b.wrapFor(b.wrap.cols), d)
		return
	}
	b.vmove(d)
}

// lineTop is the scroll offset that puts line li at the top of the view.
func (a *App) lineTop(b *Buffer, li int) float32 {
	if a.wrapping(b) && b.wrap != nil {
		w := b.wrapFor(b.wrap.cols)
		return float32(w.rowOf[max(0, min(li, b.lineCount()-1))] * a.ui.lineH)
	}
	return float32(li * a.ui.lineH)
}
