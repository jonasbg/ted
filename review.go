package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
)

// diffLineMeta records target-file coordinates and intra-line emphasis for one
// line of a unified diff buffer.
type diffLineMeta struct {
	kind      byte   // 0=meta, 'H'=hunk header, ' '=context, '+'=add, '-'=del
	file      string // repo-relative path for this hunk
	newLine   int    // 1-based line number in target file (0 if unknown)
	emphStart int    // rune column (inclusive) of intra-line change
	emphEnd   int    // rune column (exclusive) of intra-line change
}

type diffMeta struct {
	lines []diffLineMeta
	hunks []int // 0-based buffer line indices of @@ hunk headers
}

// gitGutter holds per-line git change markers for a normal file buffer.
type gitGutter struct {
	marks   map[int]byte // 0-based line -> 'A', 'M', 'D'
	hunks   []int        // 0-based hunk start lines
	running bool
	version int
	head    string
	gen     int // bumped whenever marks change (invalidates minimap cache)
}

// parseHunkHeader parses "@@ -oldStart[,oldCount] +newStart[,newCount] @@".
func parseHunkHeader(line string) (oldStart, oldCount, newStart, newCount int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, 0, 0, false
	}
	rest := line[3:]
	end := strings.Index(rest, " @@")
	if end < 0 {
		return 0, 0, 0, 0, false
	}
	fields := strings.Fields(rest[:end])
	if len(fields) < 2 {
		return 0, 0, 0, 0, false
	}
	parseRange := func(s string, prefix byte) (int, int, bool) {
		if len(s) < 2 || s[0] != prefix {
			return 0, 0, false
		}
		s = s[1:]
		if a, b, hasComma := strings.Cut(s, ","); hasComma {
			st, err1 := strconv.Atoi(a)
			cnt, err2 := strconv.Atoi(b)
			return st, cnt, err1 == nil && err2 == nil
		}
		st, err := strconv.Atoi(s)
		return st, 1, err == nil
	}
	var ok1, ok2 bool
	oldStart, oldCount, ok1 = parseRange(fields[0], '-')
	newStart, newCount, ok2 = parseRange(fields[1], '+')
	return oldStart, oldCount, newStart, newCount, ok1 && ok2
}

// analyzeDiff extracts file paths, target line numbers, hunk positions, and
// intra-line changed spans from a unified diff buffer.
func analyzeDiff(lines [][]rune, fallbackFile string) *diffMeta {
	m := &diffMeta{lines: make([]diffLineMeta, len(lines))}
	curFile := fallbackFile
	inHunk := false
	newLine := 0

	for i, rl := range lines {
		s := string(rl)
		switch {
		case strings.HasPrefix(s, "diff --git "):
			inHunk = false
			if _, bpart, ok := strings.Cut(s, " b/"); ok {
				curFile = bpart
			}
			m.lines[i] = diffLineMeta{file: curFile}
		case strings.HasPrefix(s, "+++ "):
			inHunk = false
			p := strings.TrimPrefix(s, "+++ ")
			if p != "/dev/null" {
				curFile = strings.TrimPrefix(p, "b/")
			}
			m.lines[i] = diffLineMeta{file: curFile}
		case strings.HasPrefix(s, "--- "):
			inHunk = false
			p := strings.TrimPrefix(s, "--- ")
			if p != "/dev/null" && curFile == "" {
				curFile = strings.TrimPrefix(p, "a/")
			}
			m.lines[i] = diffLineMeta{file: curFile}
		case strings.HasPrefix(s, "@@ "):
			if _, _, ns, _, ok := parseHunkHeader(s); ok {
				inHunk = true
				newLine = max(1, ns)
				m.hunks = append(m.hunks, i)
				m.lines[i] = diffLineMeta{kind: 'H', file: curFile, newLine: newLine}
				continue
			}
			m.lines[i] = diffLineMeta{file: curFile}
		case inHunk && len(rl) > 0 && rl[0] == '+':
			m.lines[i] = diffLineMeta{kind: '+', file: curFile, newLine: newLine}
			newLine++
		case inHunk && len(rl) > 0 && rl[0] == '-':
			m.lines[i] = diffLineMeta{kind: '-', file: curFile, newLine: newLine}
		case inHunk && (len(rl) == 0 || rl[0] == ' '):
			m.lines[i] = diffLineMeta{kind: ' ', file: curFile, newLine: newLine}
			newLine++
		case inHunk && len(rl) > 0 && rl[0] == '\\':
			// "\ No newline at end of file"
			m.lines[i] = diffLineMeta{file: curFile, newLine: newLine}
		default:
			inHunk = false
			m.lines[i] = diffLineMeta{file: curFile}
		}
	}

	// Compute intra-line emphasis spans for adjacent '-' and '+' blocks.
	for i := 0; i < len(lines); {
		if m.lines[i].kind != '-' {
			i++
			continue
		}
		delStart := i
		for i < len(lines) && m.lines[i].kind == '-' {
			i++
		}
		delEnd := i
		addStart := i
		for i < len(lines) && m.lines[i].kind == '+' {
			i++
		}
		addEnd := i
		pairs := min(delEnd-delStart, addEnd-addStart)
		for k := 0; k < pairs; k++ {
			di, ai := delStart+k, addStart+k
			oldR := lines[di][1:]
			newR := lines[ai][1:]
			ds, de, as, ae := inlineDiffSpan(oldR, newR)
			if de > ds {
				m.lines[di].emphStart, m.lines[di].emphEnd = ds+1, de+1
			}
			if ae > as {
				m.lines[ai].emphStart, m.lines[ai].emphEnd = as+1, ae+1
			}
		}
	}
	return m
}

// inlineDiffSpan finds the differing middle slice between two lines using
// common prefix and suffix. Returns empty spans if the lines are identical
// or completely unrelated (less than 20% shared).
func inlineDiffSpan(a, b []rune) (aStart, aEnd, bStart, bEnd int) {
	na, nb := len(a), len(b)
	pre := 0
	for pre < na && pre < nb && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < na-pre && suf < nb-pre && a[na-1-suf] == b[nb-1-suf] {
		suf++
	}
	if pre == na && pre == nb {
		return 0, 0, 0, 0
	}
	// If almost nothing matches, highlighting the entire line adds visual noise.
	shared := pre + suf
	longer := max(na, nb)
	if longer > 0 && shared*5 < longer {
		return 0, 0, 0, 0
	}
	return pre, na - suf, pre, nb - suf
}

// computeDiffSpans highlights a unified diff buffer using the actual language
// lexer for each file's code lines while keeping diff headers clearly styled.
func computeDiffSpans(theme *Theme, lines [][]rune, meta *diffMeta) [][]span {
	out := make([][]span, len(lines))
	if meta == nil || len(meta.lines) != len(lines) {
		return out
	}
	hdrBold := tokStyle{fg: theme.fg, bold: true}
	hdrDim := tokStyle{fg: theme.dim}
	hunkSt := tokStyle{fg: theme.accent, bold: true}
	addSign := tokStyle{fg: theme.gitNew, bold: true}
	delSign := tokStyle{fg: theme.gitDel, bold: true}
	ctxSign := tokStyle{fg: theme.faint}

	// Highlight code lines per file by collecting each file's code body,
	// tokenising with the file's real lexer, and shifting spans by +1 column.
	type fileRun struct {
		file    string
		lineIdx []int
		text    strings.Builder
	}
	var runs []*fileRun
	byFile := map[string]*fileRun{}

	for i, lm := range meta.lines {
		switch lm.kind {
		case 'H':
			out[i] = []span{{0, hunkSt}}
		case '+', '-', ' ':
			r := byFile[lm.file]
			if r == nil {
				r = &fileRun{file: lm.file}
				byFile[lm.file] = r
				runs = append(runs, r)
			}
			if len(r.lineIdx) > 0 {
				r.text.WriteByte('\n')
			}
			r.lineIdx = append(r.lineIdx, i)
			if len(lines[i]) > 1 {
				r.text.WriteString(string(lines[i][1:]))
			}
		default:
			s := string(lines[i])
			switch {
			case strings.HasPrefix(s, "diff --git "), strings.HasPrefix(s, "commit "):
				out[i] = []span{{0, hdrBold}}
			case strings.HasPrefix(s, "+++ ") || strings.HasPrefix(s, "--- "):
				out[i] = []span{{0, tokStyle{fg: theme.accent}}}
			default:
				out[i] = []span{{0, hdrDim}}
			}
		}
	}

	lexerCache := map[string]chroma.Lexer{}
	for _, r := range runs {
		l, cached := lexerCache[r.file]
		if !cached {
			sample := r.text.String()
			if len(sample) > 2048 {
				sample = sample[:2048]
			}
			l = lexerFor(r.file, sample)
			lexerCache[r.file] = l
		}
		var codeSpans [][]span
		if l != nil {
			codeSpans = computeSpans(l, theme, r.text.String())
		}
		for k, li := range r.lineIdx {
			sign := ctxSign
			switch meta.lines[li].kind {
			case '+':
				sign = addSign
			case '-':
				sign = delSign
			}
			row := []span{{0, sign}}
			if k < len(codeSpans) && len(codeSpans[k]) > 0 {
				for _, sp := range codeSpans[k] {
					row = append(row, span{start: sp.start + 1, st: sp.st})
				}
			} else {
				row = append(row, span{start: 1, st: tokStyle{fg: theme.fg}})
			}
			out[li] = row
		}
	}
	return out
}

// jumpFromDiff opens the real file at the exact line corresponding to line li
// in a diff buffer. Returns true if a jump target was found.
func (a *App) jumpFromDiff(b *Buffer, li int) bool {
	if b == nil || !b.diffView || b.diffMeta == nil || li < 0 || li >= len(b.diffMeta.lines) {
		return false
	}
	lm := b.diffMeta.lines[li]
	if lm.file == "" {
		return false
	}
	root := a.tree.gitRoot
	if root == "" {
		root = a.root
	}
	if root == "" {
		return false
	}
	full := filepath.Join(root, filepath.FromSlash(lm.file))
	line := lm.newLine
	if line < 1 {
		line = 1
	}
	a.openFile(full, line, 1)
	return true
}

// jumpChange moves the cursor to the next (dir > 0) or previous (dir < 0)
// hunk in a diff view or git-changed line in a normal file.
func (a *App) jumpChange(dir int) {
	b := a.buf()
	if b == nil {
		return
	}
	var targets []int
	if b.diffView && b.diffMeta != nil {
		targets = b.diffMeta.hunks
	} else if b.gitGutter != nil {
		targets = b.gitGutter.hunks
	}
	if len(targets) == 0 {
		a.setMsg("No changes to jump to")
		return
	}
	cur := b.cur.L
	next := -1
	if dir > 0 {
		for _, t := range targets {
			if t > cur {
				next = t
				break
			}
		}
		if next < 0 {
			next = targets[0] // wrap around
		}
	} else {
		for i := len(targets) - 1; i >= 0; i-- {
			if targets[i] < cur {
				next = targets[i]
				break
			}
		}
		if next < 0 {
			next = targets[len(targets)-1] // wrap around
		}
	}
	b.cur = b.clamp(Pos{L: next, C: 0})
	b.selecting = false
	b.centerOnCursor = true
	a.follow = true
}

// copyReference returns a concise path:Lstart[-Lend] reference for the current
// cursor or selection, suitable for pasting into an AI agent prompt.
func (a *App) copyReference(b *Buffer) (string, bool) {
	if b == nil {
		return "", false
	}
	root := a.tree.gitRoot
	if root == "" {
		root = a.root
	}
	if b.diffView && b.diffMeta != nil && b.cur.L < len(b.diffMeta.lines) {
		lm := b.diffMeta.lines[b.cur.L]
		if lm.file == "" {
			return "", false
		}
		if b.hasSel() {
			s, e := b.selRange()
			l1 := b.diffMeta.lines[s.L].newLine
			l2 := b.diffMeta.lines[e.L].newLine
			if l1 > 0 && l2 > 0 && l2 != l1 {
				if l1 > l2 {
					l1, l2 = l2, l1
				}
				return fmt.Sprintf("%s:L%d-L%d", lm.file, l1, l2), true
			}
		}
		if lm.newLine > 0 {
			return fmt.Sprintf("%s:L%d", lm.file, lm.newLine), true
		}
		return lm.file, true
	}
	if b.path == "" {
		return "", false
	}
	rel := b.path
	if root != "" {
		if r, err := filepath.Rel(root, b.path); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
	}
	if b.hasSel() {
		s, e := b.selRange()
		l1, l2 := s.L+1, e.L+1
		if e.C == 0 && l2 > l1 {
			l2--
		}
		if l2 > l1 {
			return fmt.Sprintf("%s:L%d-L%d", rel, l1, l2), true
		}
		return fmt.Sprintf("%s:L%d", rel, l1), true
	}
	return fmt.Sprintf("%s:L%d", rel, b.cur.L+1), true
}
