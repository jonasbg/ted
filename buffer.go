package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// Pos is a position in a buffer: line index and rune index within the line.
type Pos struct{ L, C int }

func (a Pos) Less(b Pos) bool { return a.L < b.L || (a.L == b.L && a.C < b.C) }

func orderPos(a, b Pos) (Pos, Pos) {
	if b.Less(a) {
		return b, a
	}
	return a, b
}

type editKind int

const (
	editInsert editKind = iota
	editDelete
)

type edit struct {
	table *pieceTable // bulk deletion swaps descriptors during undo and redo
	kind  editKind
	at    Pos
	text  []rune
	curB  Pos // cursor before
	curA  Pos // cursor after
}

type undoGroup struct {
	swap  *document
	id    int
	edits []edit
	when  time.Time
	kind  string // "type", "del", or "" (never merges)
	// the decoded base64 regions before and after this group, so undo
	// and redo put them back with the text
	before, after []b64Span
}

// Buffer holds one open file.
type Buffer struct {
	path      string // absolute path, "" for untitled
	lines     [][]rune
	large     *pieceTable
	crlf      bool
	indent    string // indent unit: "\t" or N spaces
	mode      os.FileMode
	modTime   time.Time
	size      int64
	diskGone  bool // file was deleted on disk
	conflict  bool // changed on disk while we have unsaved edits
	preview   bool // VS Code style preview tab: replaced by the next preview
	untitledN int  // number shown for unsaved new buffers
	metaDirty bool // a change that isn't a text edit (line endings)

	// generated, read-only content (diffs, commits)
	title      string
	virtualKey string
	virtualSrc func() string
	readOnly   bool
	diffView   bool
	diffFile   string
	diffMeta   *diffMeta

	// per-line git change indicators (normal files) and external reload flash
	gitGutter  *gitGutter
	flashStart int
	flashEnd   int
	flashAt    time.Time
	lineCache  *lineOpCache

	cur       Pos
	anchor    Pos
	selecting bool
	wantCol   int // sticky visual column for vertical movement

	// view state (pixels), owned by the UI
	scrollY        int     // first visible line, kept for the highlighter
	vy, vx         float32 // scroll offsets in pixels
	centerOnCursor bool
	widest         int         // cached width of the widest line, in columns
	lineWidths     []int       // width of each line, in columns; nil until first display
	widthCount     map[int]int // how many lines have each width
	blockLens      []int       // chunked rune counts (len(line)+1) per lineBlockSize lines
	blockVer       int
	blockLines     int

	undo    []undoGroup
	redo    []undoGroup
	nextID  int
	savedID int

	version int // bumped on every change; used by the highlighter
	hl      *highlightState
	csv     *csvState   // set for delimited files (rainbow columns)
	md      *mdState    // Markdown preview, once opened
	wrap    *wrapLayout // soft-wrapped rows, while the lines wrap
	image   *imageView  // set for image files, shown instead of text
	b64     []b64Span   // base64 decoded in place (Cmd/Ctrl+click)
	// jsonView: minified JSON on disk, shown formatted (not an edit).
	// jsonRaw: the user asked to see this file as it is on disk.
	jsonView, jsonRaw bool
	spansPending      []b64Span // decoded regions before the edit in progress
	spansNoted        bool
	inUndo            bool
	inB64Encode       bool
	reloading         bool // a large file is being read in the background
}

func newBuffer(path string) *Buffer {
	b := &Buffer{path: path, lines: [][]rune{{}}, indent: "    ", mode: 0o644}
	b.hl = &highlightState{}
	return b
}

var errBinary = errors.New("binary file")

func loadBuffer(path string) (*Buffer, error) {
	b := newBuffer(path)
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			b.indent = defaultIndent(path)
			return b, nil // new file
		}
		return nil, err
	}
	if st.IsDir() {
		return nil, errors.New("is a directory")
	}
	if canMap && st.Mode().IsRegular() && st.Size() > mapThreshold && int64(int(st.Size())) == st.Size() {
		return loadMapped(path, st)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	head := data
	if len(head) > 8000 {
		head = head[:8000]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return nil, errBinary
	}
	s := unsafe.String(unsafe.SliceData(data), len(data))
	if (isJSONPath(path) || unclaimedName(path)) && len(data) <= 64<<20 {
		if out, ok := structuredJSON(path, s, "  "); ok {
			crlf := bytes.Contains(data, []byte("\r\n"))
			b.setContentString(out)
			b.crlf, b.jsonView = crlf, true
		} else {
			b.setContentString(s)
		}
	} else {
		b.setContentString(s)
	}
	b.mode = st.Mode().Perm()
	b.modTime = st.ModTime()
	b.size = st.Size()
	return b, nil
}

func (b *Buffer) setContent(data []byte) {
	b.setContentString(string(data))
}

func (b *Buffer) setContentString(s string) {
	b.crlf = strings.Contains(s, "\r\n")
	if b.crlf {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	b.large = nil
	b.lines = splitLines(s)
	b.lineWidths, b.widthCount = nil, nil
	b.blockLens = nil
	b.widest = 0
	b.indent = detectIndent(b.lines, b.path)
	b.version++
}

func splitLines(s string) [][]rune {
	// Pack short lines into 32 KiB blocks. An edit replaces a line, so
	// cap each slice at its end and bound how much a surviving line retains.
	const block = 8192
	lines := make([][]rune, strings.Count(s, "\n")+1)
	var space []rune
	for i := range lines {
		line, rest, _ := strings.Cut(s, "\n")
		if len(line) > block/4 {
			lines[i] = []rune(line)
		} else {
			// A byte is an upper bound of one rune, even for malformed UTF-8.
			if len(space) < len(line) {
				space = make([]rune, min(block, len(s)))
			}
			n := 0
			for _, r := range line {
				space[n] = r
				n++
			}
			lines[i] = space[:n:n]
			space = space[n:]
		}
		s = rest
	}
	return lines
}

func (b *Buffer) text() string {
	if b.large == nil {
		return textOf(b.lines)
	}
	var out strings.Builder
	_ = b.large.writeTo(&out, false)
	return out.String()
}

// textOf joins lines with newlines. Edits replace a line's slice rather
// than write into it, so a copy of b.lines can be read on another
// goroutine while the buffer changes.
func textOf(lines [][]rune) string {
	n := max(0, len(lines)-1)
	for _, line := range lines {
		for _, r := range line {
			switch l := utf8.RuneLen(r); {
			case r < utf8.RuneSelf:
				n++
			case l > 0:
				n += l
			default:
				n += 3 // AppendRune writes U+FFFD for invalid runes
			}
		}
	}
	if n == 0 {
		return ""
	}
	buf := make([]byte, 0, n)
	for i, line := range lines {
		if i > 0 {
			buf = append(buf, '\n')
		}
		for _, r := range line {
			if r < utf8.RuneSelf {
				buf = append(buf, byte(r))
			} else {
				buf = utf8.AppendRune(buf, r)
			}
		}
	}
	// buf is never touched again, so the string can share its memory
	return unsafe.String(unsafe.SliceData(buf), len(buf))
}

func (b *Buffer) name() string {
	if b.title != "" {
		return b.title
	}
	if b.path == "" {
		return fmt.Sprintf("Untitled-%d", max(1, b.untitledN))
	}
	return filepath.Base(b.path)
}

func (b *Buffer) dirty() bool { return b.topID() != b.savedID || b.metaDirty }

func (b *Buffer) topID() int {
	if len(b.undo) == 0 {
		return 0
	}
	return b.undo[len(b.undo)-1].id
}

func (b *Buffer) save() error {
	if b.path == "" {
		return errors.New("no file name")
	}
	if b.jsonView && !b.dirty() && !b.diskGone {
		if st, err := os.Stat(b.path); err == nil && st.ModTime().Equal(b.modTime) && st.Size() == b.size {
			return nil // only the view is formatted; the file is unchanged
		}
	}
	b.encodeAllSpans()
	b.jsonView = false // edited: the formatted text is what gets saved
	var data string
	if b.large == nil {
		data = b.text()
	}
	if b.crlf {
		data = strings.ReplaceAll(data, "\n", "\r\n")
	}
	target := b.path
	if r, err := filepath.EvalSymlinks(target); err == nil {
		target = r
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Write atomically: temp file in the same dir, then rename.
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".ted-*")
	if err != nil {
		if b.large != nil {
			return err
		}
		// Directory not writable for temp files; fall back to in-place write.
		if err2 := os.WriteFile(target, []byte(data), b.mode); err2 != nil {
			return err2
		}
	} else {
		var werr error
		if b.large != nil {
			werr = b.large.writeTo(tmp, b.crlf)
		} else {
			_, werr = tmp.WriteString(data)
		}
		cerr := tmp.Close()
		if werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = os.Chmod(tmp.Name(), b.mode)
		}
		if werr == nil {
			werr = os.Rename(tmp.Name(), target)
		}
		if werr != nil {
			os.Remove(tmp.Name())
			return werr
		}
	}
	if st, err := os.Stat(b.path); err == nil {
		b.modTime, b.size = st.ModTime(), st.Size()
	}
	b.savedID = b.topID()
	b.metaDirty = false
	b.conflict, b.diskGone = false, false
	return nil
}

// ---- primitive edits ----

func (b *Buffer) clamp(p Pos) Pos {
	if p.L < 0 {
		return Pos{0, 0}
	}
	if p.L >= b.lineCount() {
		l := b.lineCount() - 1
		return Pos{l, len(b.line(l))}
	}
	if p.C < 0 {
		p.C = 0
	}
	if p.C > len(b.line(p.L)) {
		p.C = len(b.line(p.L))
	}
	return p
}

func (b *Buffer) splice(lo, hi int, lines [][]rune) {
	if b.large != nil {
		b.large.replace(lo, hi, lines)
		return
	}
	b.lines = slices.Replace(b.lines, lo, hi, lines...)
}

// rawInsert inserts text at p and returns the end position.
func (b *Buffer) rawInsert(p Pos, text []rune) Pos {
	b.noteSpans()
	b.version++
	line := b.line(p.L)
	tail := append([]rune(nil), line[p.C:]...)
	head := line[:p.C]
	var segs [][]rune
	start := 0
	for i, r := range text {
		if r == '\n' {
			segs = append(segs, text[start:i])
			start = i + 1
		}
	}
	segs = append(segs, text[start:])
	if len(segs) == 1 {
		oldLen := len(line)
		nl := make([]rune, 0, len(head)+len(text)+len(tail))
		nl = append(append(append(nl, head...), text...), tail...)
		b.splice(p.L, p.L+1, [][]rune{nl})
		b.updateBlockSingle(p.L, len(nl)-oldLen)
		b.updateWidths(p.L, 1, 1)
		end := Pos{p.L, p.C + len(text)}
		b.shiftB64Insert(p, end)
		return end
	}
	newLines := make([][]rune, len(segs))
	newLines[0] = append(append([]rune(nil), head...), segs[0]...)
	for i := 1; i < len(segs)-1; i++ {
		newLines[i] = append([]rune(nil), segs[i]...)
	}
	last := segs[len(segs)-1]
	newLines[len(segs)-1] = append(append([]rune(nil), last...), tail...)
	b.hl.spliceLines(p.L+1, 0, len(segs)-1)
	b.splice(p.L, p.L+1, newLines)
	b.blockLens = nil
	b.updateWidths(p.L, 1, len(newLines))
	end := Pos{p.L + len(segs) - 1, len(last)}
	b.shiftB64Insert(p, end)
	return end
}

func (b *Buffer) textRange(a, c Pos) []rune {
	a, c = orderPos(a, c)
	if a.L == c.L {
		return append([]rune(nil), b.line(a.L)[a.C:c.C]...)
	}
	var out []rune
	out = append(out, b.line(a.L)[a.C:]...)
	for l := a.L + 1; l < c.L; l++ {
		out = append(out, '\n')
		out = append(out, b.line(l)...)
	}
	out = append(out, '\n')
	out = append(out, b.line(c.L)[:c.C]...)
	return out
}

func (b *Buffer) recordDelete(a, c Pos) edit {
	e := edit{kind: editDelete, at: a, curB: b.cur, curA: a}
	if b.large != nil && c.L-a.L >= indexStride {
		// Retain descriptors rather than expanding a huge selection to runes.
		e.table = b.large.copyTable()
	} else {
		e.text = b.textRange(a, c)
	}
	b.rawDelete(a, c)
	return e
}

func (b *Buffer) rawDelete(a, c Pos) {
	b.noteSpans()
	b.version++
	if len(b.b64) > 0 {
		b.shiftB64Delete(a, c)
	}
	head := b.line(a.L)[:a.C]
	tail := b.line(c.L)[c.C:]
	nl := make([]rune, 0, len(head)+len(tail))
	nl = append(append(nl, head...), tail...)
	if a.L == c.L {
		oldLen := len(b.line(a.L))
		b.splice(a.L, a.L+1, [][]rune{nl})
		b.updateBlockSingle(a.L, len(nl)-oldLen)
		b.updateWidths(a.L, 1, 1)
		return
	}
	b.hl.spliceLines(a.L+1, c.L-a.L, 0)
	b.splice(a.L, c.L+1, [][]rune{nl})
	b.blockLens = nil
	b.updateWidths(a.L, c.L-a.L+1, 1)
}

// ---- undoable edits ----

func (b *Buffer) pushEdit(e edit, kind string) {
	b.redo = nil
	now := time.Now()
	if kind != "" && len(b.undo) > 0 {
		g := &b.undo[len(b.undo)-1]
		if g.kind == kind && now.Sub(g.when) < 1500*time.Millisecond && g.id != b.savedID {
			last := g.edits[len(g.edits)-1]
			if last.curA == e.curB {
				g.edits = append(g.edits, e)
				g.when = now
				b.spansNoted = false
				return
			}
		}
	}
	b.nextID++
	b.undo = append(b.undo, undoGroup{id: b.nextID, edits: []edit{e}, when: now, kind: kind, before: b.takeSpans()})
	b.trimUndo()
}

// maxUndoRunes bounds memory held by the undo history (~128 MB of runes),
// while always keeping at least the most recent undo group.
const maxUndoRunes = 32 << 20

func (b *Buffer) trimUndo() {
	if len(b.undo) <= 1 {
		return
	}
	total, reloads := 0, 0
	for i := len(b.undo) - 1; i >= 0; i-- {
		if b.undo[i].swap != nil {
			reloads++
		}
		for _, e := range b.undo[i].edits {
			total += len(e.text)
			if e.table != nil {
				total += len(e.table.pieces)*12 + 4096
			}
		}
		if (total > maxUndoRunes || reloads > 1) && i < len(b.undo)-1 {
			drop := i + 1
			for _, g := range b.undo[:drop] {
				if g.id == b.savedID {
					b.savedID = -1
				}
			}
			if b.savedID == 0 {
				b.savedID = -1
			}
			b.undo = append([]undoGroup(nil), b.undo[drop:]...)
			return
		}
	}
}

// setLastCurA adjusts the post-edit cursor recorded on the newest undo edit,
// so redo lands at the same position as the original operation (e.g. inside an
// auto-paired bracket or between braces on Enter).
func (b *Buffer) setLastCurA(p Pos) {
	if len(b.undo) == 0 {
		return
	}
	g := &b.undo[len(b.undo)-1]
	if len(g.edits) == 0 {
		return
	}
	g.edits[len(g.edits)-1].curA = p
}

// breakUndo makes the next edit start a new undo group.
func (b *Buffer) breakUndo() {
	if len(b.undo) > 0 {
		b.undo[len(b.undo)-1].kind = ""
	}
}

// insert inserts text at the cursor (replacing the selection) and records undo.
func (b *Buffer) insert(text []rune, kind string) {
	if b.readOnly {
		return
	}
	if b.hasSel() {
		b.deleteSel()
		kind = ""
	}
	before := b.cur
	end := b.rawInsert(b.cur, text)
	b.cur = end
	b.pushEdit(edit{kind: editInsert, at: before, text: append([]rune(nil), text...), curB: before, curA: end}, kind)
	b.selecting = false
}

func (b *Buffer) deleteRange(a, c Pos, kind string) {
	if b.readOnly {
		return
	}
	a, c = orderPos(a, c)
	if a == c {
		return
	}
	e := b.recordDelete(a, c)
	b.cur = a
	b.pushEdit(e, kind)
	b.selecting = false
}

// replaceRange is a delete+insert recorded as one undo group.
func (b *Buffer) replaceRange(a, c Pos, text []rune) Pos {
	if b.readOnly {
		return a
	}
	a, c = orderPos(a, c)
	b.breakUndo()
	var g []edit
	if a != c {
		g = append(g, b.recordDelete(a, c))
	}
	end := a
	if len(text) > 0 {
		end = b.rawInsert(a, text)
		g = append(g, edit{kind: editInsert, at: a, text: append([]rune(nil), text...), curB: a, curA: end})
	}
	if len(g) > 0 {
		b.redo = nil
		b.nextID++
		b.undo = append(b.undo, undoGroup{id: b.nextID, edits: g, when: time.Now(), before: b.takeSpans()})
		b.trimUndo()
	}
	return end
}

// beginGroup / endGroup allow several edits to collapse into one undo step.
func (b *Buffer) groupSince(n int) {
	if len(b.undo)-n <= 1 {
		if len(b.undo) > n {
			b.undo[len(b.undo)-1].kind = ""
		}
		return
	}
	merged := undoGroup{id: b.undo[len(b.undo)-1].id, when: time.Now(), before: b.undo[n].before}
	for _, g := range b.undo[n:] {
		merged.edits = append(merged.edits, g.edits...)
	}
	b.undo = append(b.undo[:n], merged)
}

func (b *Buffer) doUndo() bool {
	if len(b.undo) == 0 {
		return false
	}
	b.undo[len(b.undo)-1].after = slices.Clone(b.b64)
	g := b.undo[len(b.undo)-1]
	b.inUndo = true
	defer func() { b.inUndo = false; b.b64 = slices.Clone(g.before) }()
	b.undo[len(b.undo)-1] = undoGroup{}
	b.undo = b.undo[:len(b.undo)-1]
	if g.swap != nil {
		b.swapDocument(g.swap)
	}
	for i := len(g.edits) - 1; i >= 0; i-- {
		e := &g.edits[i]
		if e.table != nil {
			b.swapTable(e)
		} else if e.kind == editInsert {
			b.rawDelete(e.at, endOf(e.at, e.text))
		} else {
			b.rawInsert(e.at, e.text)
		}
		b.cur = e.curB
	}
	b.redo = append(b.redo, g)
	b.selecting = false
	b.cur = b.clamp(b.cur)
	return true
}

func (b *Buffer) doRedo() bool {
	if len(b.redo) == 0 {
		return false
	}
	g := b.redo[len(b.redo)-1]
	b.inUndo = true
	defer func() { b.inUndo = false; b.b64 = slices.Clone(g.after) }()
	b.redo[len(b.redo)-1] = undoGroup{}
	b.redo = b.redo[:len(b.redo)-1]
	if g.swap != nil {
		b.swapDocument(g.swap)
	}
	for i := range g.edits {
		e := &g.edits[i]
		if e.table != nil {
			b.swapTable(e)
		} else if e.kind == editInsert {
			b.rawInsert(e.at, e.text)
		} else {
			b.rawDelete(e.at, endOf(e.at, e.text))
		}
		b.cur = e.curA
	}
	g.kind = ""
	b.undo = append(b.undo, g)
	b.selecting = false
	b.cur = b.clamp(b.cur)
	return true
}

// noteSpans remembers the decoded regions before the first raw change of
// an edit; the undo group the edit makes takes them as its "before".
func (b *Buffer) noteSpans() {
	if b.inUndo || b.spansNoted {
		return
	}
	b.spansPending = slices.Clone(b.b64)
	b.spansNoted = true
}

func (b *Buffer) takeSpans() []b64Span {
	s := b.spansPending
	b.spansPending, b.spansNoted = nil, false
	return s
}

func endOf(p Pos, text []rune) Pos {
	for _, r := range text {
		if r == '\n' {
			p.L++
			p.C = 0
		} else {
			p.C++
		}
	}
	return p
}

// ---- selection ----

func (b *Buffer) hasSel() bool { return b.selecting && b.anchor != b.cur }

func (b *Buffer) selRange() (Pos, Pos) { return orderPos(b.anchor, b.cur) }

func (b *Buffer) selText() []rune {
	if !b.hasSel() {
		return nil
	}
	a, c := b.selRange()
	return b.textRange(a, c)
}

func (b *Buffer) deleteSel() {
	if !b.hasSel() {
		return
	}
	a, c := b.selRange()
	b.deleteRange(a, c, "")
}

// ---- reload from disk ----

// reloadFromDisk replaces the content with what's on disk as a single undoable
// edit covering only the changed region, so the cursor stays put and the
// change can be undone with Ctrl+Z.
func (b *Buffer) reloadFromDisk() error {
	if st, err := os.Stat(b.path); b.large != nil || (err == nil && canMap && st.Size() > mapThreshold) {
		fresh, err := loadBuffer(b.path)
		if err != nil {
			return err
		}
		if fresh.modTime.IsZero() {
			return os.ErrNotExist
		}
		b.applyDocument(fresh)
		return nil
	}
	d, err := readDiskText(b.path, b.jsonRaw, b.indent)
	if err != nil {
		return err
	}
	b.applyDisk(d, diffText(b.text(), d.s))
	return nil
}

// diskText is a file as the buffer will show it, read without touching the
// buffer so a large file can be read, formatted and diffed off the UI
// goroutine.
type diskText struct {
	s       string // text to show: LF line endings, minified JSON formatted
	crlf    bool
	view    bool // s is a formatted view of minified JSON
	modTime time.Time
	size    int64
}

func readDiskText(path string, jsonRaw bool, indent string) (diskText, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return diskText{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return diskText{}, err
	}
	d := diskText{s: string(data), modTime: st.ModTime(), size: st.Size()}
	if d.crlf = strings.Contains(d.s, "\r\n"); d.crlf {
		d.s = strings.ReplaceAll(d.s, "\r\n", "\n")
	}
	if !jsonRaw {
		if out, ok := structuredJSON(path, d.s, indent); ok {
			d.s, d.view = out, true
		}
	}
	return d, nil
}

// applyDisk puts text read by readDiskText into the buffer as one undo
// step, where df is the difference from the buffer's text when it was read.
func (b *Buffer) applyDisk(d diskText, df textDiff) {
	b.crlf = d.crlf
	b.modTime, b.size = d.modTime, d.size
	b.conflict, b.diskGone = false, false
	b.jsonView = d.view
	if startL, endL, ok := b.applyDiffRange(df); ok {
		b.flashStart, b.flashEnd, b.flashAt = startL, endL, time.Now()
	}
	b.savedID = b.topID()
}

// textDiff is the one region where two texts differ: preR runes in, oldR
// runes long in the old text, replaced by mid.
type textDiff struct {
	same       bool
	preR, oldR int
	mid        string
}

// diffText finds the common ends on bytes; only the middle is counted in
// runes. It touches no buffer, so it can run on any goroutine.
func diffText(oldS, newS string) textDiff {
	if oldS == newS {
		return textDiff{same: true}
	}
	pre := 0
	for pre < len(oldS) && pre < len(newS) && oldS[pre] == newS[pre] {
		pre++
	}
	for pre > 0 && (pre < len(oldS) && !utf8.RuneStart(oldS[pre]) || pre < len(newS) && !utf8.RuneStart(newS[pre])) {
		pre--
	}
	suf := 0
	for suf < len(oldS)-pre && suf < len(newS)-pre && oldS[len(oldS)-1-suf] == newS[len(newS)-1-suf] {
		suf++
	}
	for suf > 0 && !utf8.RuneStart(oldS[len(oldS)-suf]) {
		suf--
	}
	return textDiff{
		preR: utf8.RuneCountInString(oldS[:pre]),
		oldR: utf8.RuneCountInString(oldS[pre : len(oldS)-suf]),
		mid:  newS[pre : len(newS)-suf],
	}
}

// replaceAllMinimal makes the buffer hold newS by replacing only the region
// that differs, as one undo step, keeping the cursor on unchanged content.
// It reports whether anything changed.
func (b *Buffer) replaceAllMinimal(newS string) bool {
	return b.applyDiff(diffText(b.text(), newS))
}

func (b *Buffer) applyDiff(df textDiff) bool {
	_, _, ok := b.applyDiffRange(df)
	return ok
}

func (b *Buffer) applyDiffRange(df textDiff) (startL, endL int, changed bool) {
	if df.same {
		return 0, 0, false
	}
	a := b.posFromOffset(df.preR)
	c := b.posFromOffset(df.preR + df.oldR)
	cur := b.cur
	oldLines := b.lineCount()
	end := b.replaceRange(a, c, []rune(df.mid))
	b.breakUndo()
	// Keep the cursor stable relative to unchanged content.
	switch {
	case cur.Less(a):
		b.cur = cur
	case !cur.Less(c) && cur.L == c.L:
		b.cur = Pos{end.L, end.C + cur.C - c.C}
	case !cur.Less(c):
		b.cur = Pos{cur.L + b.lineCount() - oldLines, cur.C}
	default:
		b.cur = a
	}
	b.cur = b.clamp(b.cur)
	b.selecting = false
	return a.L, end.L, true
}

func (b *Buffer) posFromOffset(off int) Pos {
	return b.posAt(off)
}

func runesEq(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---- indentation helpers ----

func defaultIndent(path string) string {
	base := strings.ToLower(filepath.Base(path))
	ext := filepath.Ext(base)
	if ext == ".go" || base == "makefile" || base == "gnumakefile" || ext == ".mk" {
		return "\t"
	}
	switch ext {
	case ".js", ".ts", ".tsx", ".jsx", ".json", ".yaml", ".yml", ".rb", ".html", ".css", ".scss", ".vue", ".svelte", ".lua", ".nix", ".tf", ".dart":
		return "  "
	}
	return "    "
}

func detectIndent(lines [][]rune, path string) string {
	tabs, spaces := 0, 0
	counts := map[int]int{}
	prev := 0
	n := 0
	for _, l := range lines {
		if n > 2000 {
			break
		}
		if len(l) == 0 {
			continue
		}
		n++
		if l[0] == '\t' {
			tabs++
			continue
		}
		sp := 0
		for sp < len(l) && l[sp] == ' ' {
			sp++
		}
		if sp == len(l) {
			continue
		}
		if sp > 0 {
			spaces++
		}
		if d := sp - prev; d >= 2 && d <= 8 {
			counts[d]++
		}
		prev = sp
	}
	if tabs > spaces && tabs > 0 {
		return "\t"
	}
	if spaces > 0 {
		best, bc := 0, 0
		for d, c := range counts {
			if c > bc || (c == bc && d < best) {
				best, bc = d, c
			}
		}
		if best > 0 {
			return strings.Repeat(" ", best)
		}
	}
	return defaultIndent(path)
}

func hasIndentedLine(lines [][]rune) bool {
	for _, l := range lines {
		if ws := leadingWS(l); len(ws) > 0 && len(ws) < len(l) {
			return true
		}
	}
	return false
}

func leadingWS(l []rune) []rune {
	i := 0
	for i < len(l) && (l[i] == ' ' || l[i] == '\t') {
		i++
	}
	return l[:i]
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// Widths are measured on first display; after that edits only measure the
// lines they change, and a per-width line count finds the next widest line
// without rescanning the file.
func (b *Buffer) maxCols() int {
	if b.large != nil {
		return b.widest
	}
	if b.lineWidths == nil {
		b.lineWidths = make([]int, b.lineCount())
		b.widthCount = make(map[int]int)
		b.widest = 0
		for i := 0; i < b.lineCount(); i++ {
			line := b.line(i)
			w := visCol(line, len(line))
			b.lineWidths[i] = w
			b.widthCount[w]++
			b.widest = max(b.widest, w)
		}
	}
	return b.widest
}

// updateWidths re-measures lines after oldCount lines starting at first were
// replaced by newCount lines.
func (b *Buffer) updateWidths(first, oldCount, newCount int) {
	if b.lineWidths == nil {
		return
	}
	for _, w := range b.lineWidths[first : first+oldCount] {
		if b.widthCount[w]--; b.widthCount[w] <= 0 {
			delete(b.widthCount, w)
		}
	}
	if newCount < oldCount {
		b.lineWidths = slices.Delete(b.lineWidths, first+newCount, first+oldCount)
	} else if newCount > oldCount {
		b.lineWidths = slices.Insert(b.lineWidths, first+oldCount, make([]int, newCount-oldCount)...)
	}
	for i := first; i < first+newCount; i++ {
		line := b.line(i)
		w := visCol(line, len(line))
		b.lineWidths[i] = w
		b.widthCount[w]++
		b.widest = max(b.widest, w)
	}
	if b.widthCount[b.widest] > 0 {
		return
	}
	// The widest line got narrower or went away: step down to the next width
	// in use. Shortening a line by a few columns costs a few steps; after a
	// big drop (a minified line deleted) take the max over the distinct widths.
	for steps := 0; b.widest > 0 && b.widthCount[b.widest] == 0; steps++ {
		if steps == 256 {
			b.widest = 0
			for w := range b.widthCount {
				b.widest = max(b.widest, w)
			}
			break
		}
		b.widest--
	}
}
