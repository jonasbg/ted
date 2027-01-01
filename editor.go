package main

import (
	"image"
	"image/color"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
)

func (a *App) drawEditor(gtx layout.Context, b *Buffer) {
	ops := gtx.Ops
	u := &a.ui
	th := a.th
	r := u.editor
	lineH, charW := u.lineH, u.charW

	digits := max(3, len(strconv.Itoa(b.lineCount())))
	gutterW := (digits+3)*charW + gtx.Dp(6)
	u.gutter = image.Rect(r.Min.X, r.Min.Y, r.Min.X+gutterW, r.Max.Y)
	u.text = image.Rect(r.Min.X+gutterW, r.Min.Y, r.Max.X, r.Max.Y)
	wrap := a.wrapping(b)
	minimap := a.showMinimap(gtx, r.Dx()) && !wrap
	if minimap {
		u.text.Max.X -= gtx.Dp(minimapDp)
	}
	viewH := r.Dy()
	textW := u.text.Dx() - u.padLeft - gtx.Dp(14)
	var wl *wrapLayout
	maxVy := float32(max(0, (b.lineCount()-1)*lineH))
	// the widest line bounds horizontal scrolling
	maxVx := float32(0)
	if wrap {
		wl = b.wrapFor(textW / charW)
		maxVy = float32(max(0, (wl.total()-1)*lineH))
		b.vx = 0
	} else {
		b.wrap = nil
		if b.large != nil {
			first := max(0, int(b.vy)/lineH)
			for i := first; i < min(b.lineCount(), first+viewH/lineH+2); i++ {
				line := b.line(i)
				b.widest = max(b.widest, visCol(line, len(line)))
			}
			b.widest = max(b.widest, visCol(b.line(b.cur.L), b.cur.C))
		}
		maxVx = float32(max(0, b.maxCols()*charW+8*charW-textW))
	}
	// caretRow is the screen row of the caret
	caretRow := b.cur.L
	if wl != nil {
		caretRow = wl.rowOf[b.cur.L] + wl.rowIn(b.cur.L, b.cur.C)
	}
	a.editorPointer(gtx, b, maxVy, maxVx)
	a.scroll.tick(gtx, b, &b.vy, maxVy)

	// scroll to keep the caret in view
	if b.centerOnCursor {
		b.centerOnCursor = false
		b.vy = float32(caretRow*lineH - viewH/2 + lineH)
		a.follow = true
	}
	if a.follow {
		a.follow = false
		margin := float32(min(3*lineH, viewH/4))
		cy := float32(caretRow * lineH)
		if cy < b.vy+margin {
			b.vy = cy - margin
		}
		if cy+float32(lineH)+float32(u.padTop) > b.vy+float32(viewH)-margin {
			b.vy = cy + float32(lineH+u.padTop) - float32(viewH) + margin
		}
		cx := float32(visCol(b.line(b.cur.L), b.cur.C) * charW)
		if wrap {
			cx = 0
		}
		if cx < b.vx {
			b.vx = max(0, cx-float32(8*charW))
		}
		if cx > b.vx+float32(textW-2*charW) {
			b.vx = cx - float32(textW) + float32(8*charW)
		}
	}
	b.vy = max(0, min(b.vy, maxVy))
	b.vx = max(0, min(b.vx, maxVx))
	if b != a.lastScrollBuf || b.vy != a.lastVy || b.vx != a.lastVx {
		if b == a.lastScrollBuf {
			a.scrollAt = gtx.Now // the view moved: show scroll indicators
		}
		a.lastScrollBuf, a.lastVy, a.lastVx = b, b.vy, b.vx
	}
	first := int(b.vy) / lineH // first screen row
	off := int(b.vy) % lineH
	b.scrollY = first
	if wl != nil {
		b.scrollY, _ = wl.lineAt(first)
	}
	visible := viewH/lineH + 2
	// rows on screen: line, rune range, visual columns and indent of each
	type screenRow struct {
		li, s, e, sVC, eVC, ind, k int
		last                       bool
	}
	rows := make([]screenRow, 0, visible)
	if wl != nil {
		if first < wl.total() {
			li, k := wl.lineAt(first)
			for len(rows) < visible && li < b.lineCount() {
				s, e, sVC, eVC, ind, last := wl.span(b.line(li), li, k)
				rows = append(rows, screenRow{li, s, e, sVC, eVC, ind, k, last})
				if k++; last {
					li, k = li+1, 0
				}
			}
		}
	} else {
		for i := 0; i < visible && first+i < b.lineCount(); i++ {
			rows = append(rows, screenRow{li: first + i, e: len(b.line(first + i)), last: true})
		}
	}

	// pointer target over the whole editor
	st := clip.Rect(r).Push(ops)
	event.Op(ops, &u.editorTag)
	pointer.CursorText.Add(ops)
	st.Pop()

	editorFocused := a.focus == focusEditor && a.overlay == nil
	hasSel := b.hasSel()
	var selS, selE Pos
	if hasSel {
		selS, selE = b.selRange()
	}
	// what to highlight as "matches"
	var q []rune
	if a.find != nil && len(a.find.in.r) > 0 {
		q = a.find.in.r
	} else if hasSel && selS.L == selE.L && selE.C-selS.C <= 200 {
		t := b.selText()
		word := true
		for _, r := range t {
			if !isWordRune(r) {
				word = false
			}
		}
		if word {
			q = t
		}
	}
	cs := caseSensitive(q)
	// bracket match
	var brs []Pos
	if !hasSel {
		for _, c := range []int{b.cur.C, b.cur.C - 1} {
			if p, ok := matchBracket(b, Pos{b.cur.L, c}); ok {
				brs = []Pos{{b.cur.L, c}, p}
				break
			}
		}
	}
	iw := tabW
	if b.indent != "\t" {
		iw = max(1, len(b.indent))
	}

	xs := u.text.Min.X + u.padLeft - int(b.vx)
	baseX := func(vc int) int { return xs + vc*charW }
	ts := clip.Rect(u.text).Push(ops)
	for i, sr := range rows {
		li := sr.li
		line := b.line(li)
		y := r.Min.Y + u.padTop + i*lineH - off
		baseline := y + (lineH-(u.codeAsc+u.codeDesc))/2 + u.codeAsc
		row := image.Rect(u.text.Min.X, y, u.text.Max.X, y+lineH)
		// colX places a visual column of this line on this row
		colX := func(vc int) int { return xs + (sr.ind+vc-sr.sVC)*charW }
		c0 := int(b.vx)/charW - 2
		c1 := c0 + textW/charW + 6
		// hl fills a highlight from x0 to x1, kept within this row's part of the line
		lo, hi := u.text.Min.X, u.text.Max.X
		if wl != nil {
			c0, c1 = sr.sVC, sr.eVC-1
			if sr.k > 0 {
				lo = colX(sr.sVC)
			}
			if !sr.last {
				hi = colX(sr.eVC)
			}
		}
		hl := func(x0, y0, x1, y1 int, c color.NRGBA) {
			x0, x1 = max(x0, lo), min(x1, hi)
			if x1 > x0 {
				fill(ops, image.Rect(x0, y0, x1, y1), c)
			}
		}

		if li == b.cur.L && !hasSel && editorFocused {
			fill(ops, row, th.curLine)
		}
		if b.diffView {
			if c := diffLineBg(th, line); c.A != 0 {
				fill(ops, row, c)
			}
			if b.diffMeta != nil && li < len(b.diffMeta.lines) {
				lm := b.diffMeta.lines[li]
				if lm.emphEnd > lm.emphStart && lm.emphEnd <= len(line) {
					x0, x1 := colX(visCol(line, lm.emphStart)), colX(visCol(line, lm.emphEnd))
					ec := th.diffAddEmph
					if lm.kind == '-' {
						ec = th.diffDelEmph
					}
					rrect(ops, image.Rect(x0, y+1, x1, y+lineH-1), gtx.Dp(2), ec)
				}
			}
		} else if !b.flashAt.IsZero() && li >= b.flashStart && li <= b.flashEnd {
			const flashDur = 2 * time.Second
			if elapsed := time.Since(b.flashAt); elapsed < flashDur {
				t := 1.0 - float64(elapsed)/float64(flashDur)
				alpha := uint8(0x36 * t * t)
				if alpha > 0 {
					fill(ops, row, withA(th.gitNew, alpha))
				}
				if a.focused {
					gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(33 * time.Millisecond)})
				}
			} else {
				b.flashAt = time.Time{}
			}
		}
		// base64 decoded in place
		for _, sp := range b.b64 {
			if li < sp.a.L || li > sp.c.L {
				continue
			}
			sc, ec := 0, len(line)
			if li == sp.a.L {
				sc = sp.a.C
			}
			if li == sp.c.L {
				ec = sp.c.C
			}
			x0, x1 := colX(visCol(line, sc)), colX(visCol(line, ec))
			hl(x0, y, x1, y+lineH, withA(th.accent, 0x1c))
			hl(x0, y+lineH-gtx.Dp(1), x1, y+lineH, withA(th.accent, 0x80))
		}
		// indent guides
		ind := indentCols(b, li)
		for k := 0; k*iw < ind; k++ {
			gx := baseX(k * iw)
			if gx >= u.text.Min.X {
				fill(ops, image.Rect(gx, y, gx+1, y+lineH), th.indentGuide)
			}
		}
		// selection
		if hasSel && li >= selS.L && li <= selE.L {
			sc, ec := 0, len(line)
			if li == selS.L {
				sc = selS.C
			}
			if li == selE.L {
				ec = selE.C
			}
			x0, x1 := colX(visCol(line, sc)), colX(visCol(line, ec))
			if li < selE.L {
				x1 += charW / 2
			}
			col := th.selection
			if !editorFocused && a.focus != focusFind {
				col = th.selInactive
			}
			hl(x0, y, x1, y+lineH, col)
		}
		// CSV cell block
		if b.csv != nil {
			for _, f := range b.blockCells(li) {
				x0, x1 := colX(visCol(line, f.start)), colX(visCol(line, f.end))
				if x1 == x0 {
					x1 += charW / 2 // keep empty cells visible
				}
				fill(ops, image.Rect(x0, y, x1, y+lineH), th.selection)
			}
		}
		// search matches: single forward pass clipped to visible columns [c0, c1]
		// so long lines with many matches stay O(visible) instead of O(matches * lineLen).
		if len(q) > 0 && len(q) <= len(line) {
			vc := 0
			qlen := len(q)
			for i := 0; i+qlen <= len(line); {
				if vc > c1 {
					break
				}
				r := line[i]
				rw := 1
				if r == '\t' {
					rw = tabW - vc%tabW
				} else if r >= 0x7f {
					rw = runeW(r)
				}
				if vc+qlen*2 < c0 { // fast skip well before viewport
					vc += rw
					i++
					continue
				}
				matched := true
				for j, qr := range q {
					c := line[i+j]
					if c != qr && (cs || unicode.ToLower(c) != unicode.ToLower(qr)) {
						matched = false
						break
					}
				}
				if !matched {
					vc += rw
					i++
					continue
				}
				startVC := vc
				for j := 0; j < qlen; j++ {
					mr := line[i+j]
					if mr == '\t' {
						vc += tabW - vc%tabW
					} else if mr < 0x7f {
						vc++
					} else {
						vc += runeW(mr)
					}
				}
				if vc >= c0 && startVC <= c1 {
					p := Pos{li, i}
					mr := image.Rect(colX(startVC), y+1, colX(vc), y+lineH-1)
					if mr.Min.X < lo || mr.Max.X > hi {
						mr.Min.X, mr.Max.X = max(mr.Min.X, lo), min(mr.Max.X, hi)
					}
					if hasSel && p == selS {
						if a.find != nil {
							strokeRRect(ops, mr, 2, float32(gtx.Dp(1)), th.matchCur)
						}
					} else {
						fill(ops, mr, th.match)
					}
				}
				i += qlen
			}
		}
		for _, p := range brs {
			if p.L == li && p.C >= sr.s && (p.C < sr.e || sr.last) {
				x := colX(visCol(line, p.C))
				strokeRRect(ops, image.Rect(x, y+1, x+charW, y+lineH-1), 2, float32(gtx.Dp(1)), th.bracket)
			}
		}
		if wl != nil {
			a.recordLineText(gtx.Ops, b, li, line, baseline, colX, c0, c1)
		} else {
			a.drawLineText(gtx, b, li, line, xs, baseline, colX, c0, c1)
		}
	}
	// caret
	u.caret = image.Rectangle{}
	if cy := caretRow - first; cy >= 0 && cy < len(rows) {
		y := r.Min.Y + u.padTop + cy*lineH - off
		sr := rows[cy]
		x := xs + (sr.ind+visCol(b.line(b.cur.L), b.cur.C)-sr.sVC)*charW
		u.caret = image.Rect(x, y, x+max(2, gtx.Dp(2)), y+lineH)
		if editorFocused && a.caretVisible(gtx) {
			fill(ops, u.caret, th.caret)
		} else if a.focus == focusFind && a.find != nil {
			// keep a faint caret so you know where you are
			fill(ops, u.caret, withA(th.caret, 0x60))
		}
	}
	ts.Pop()

	// gutter
	g := u.gutter
	fill(ops, g, th.bg)
	barW := max(2, gtx.Dp(3))
	barX := g.Max.X - gtx.Dp(5)
	for i, sr := range rows {
		li := sr.li
		y := r.Min.Y + u.padTop + i*lineH - off
		baseline := y + (lineH-(u.codeAsc+u.codeDesc))/2 + u.codeAsc
		if sr.k == 0 {
			var num string
			if b.diffView && b.diffMeta != nil && li < len(b.diffMeta.lines) {
				lm := b.diffMeta.lines[li]
				if (lm.kind == '+' || lm.kind == ' ') && lm.newLine > 0 {
					num = strconv.Itoa(lm.newLine)
				}
			} else {
				num = strconv.Itoa(li + 1)
			}
			col := th.gutter
			if li == b.cur.L {
				col = th.gutterCur
			}
			if num != "" {
				x := g.Max.X - gtx.Dp(14) - len(num)*charW
				a.tc.drawCell(ops, fMono, u.codePx, charW, x, baseline, num, col)
			}
		}
		if !b.diffView && b.gitGutter != nil && b.gitGutter.marks != nil {
			switch b.gitGutter.marks[li] {
			case 'A':
				fill(ops, image.Rect(barX, y, barX+barW, y+lineH), th.gitNew)
			case 'M':
				fill(ops, image.Rect(barX, y, barX+barW, y+lineH), th.gitMod)
			case 'D':
				if sr.last {
					fill(ops, image.Rect(barX-gtx.Dp(1), y+lineH-gtx.Dp(3), barX+barW, y+lineH), th.gitDel)
				}
			}
		}
	}
	// shadow at the gutter edge when scrolled horizontally
	if b.vx > 0 {
		for k := 0; k < gtx.Dp(6); k++ {
			fill(ops, image.Rect(g.Max.X+k, r.Min.Y, g.Max.X+k+1, r.Max.Y), color.NRGBA{0, 0, 0, uint8(40 - k*40/gtx.Dp(6))})
		}
	}

	if minimap {
		a.drawMinimap(gtx, b, maxVy)
	} else {
		a.drawScrollbar(gtx, &b.vy, maxVy)
	}
	if maxVx > 0 {
		a.drawHScrollbar(gtx, &b.vx, maxVx)
	}
	a.scheduleHighlight(b, visible)

	// keep auto-scrolling while dragging outside the text
	if u.dragEditor {
		if u.dragPos.Y < float32(r.Min.Y) || u.dragPos.Y > float32(r.Max.Y) ||
			u.dragPos.X < float32(u.text.Min.X) || u.dragPos.X > float32(u.text.Max.X) {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(16 * time.Millisecond)})
		}
	}
}

// indentCols is the indentation (in columns) used for indent guides; blank
// lines borrow it from their neighbours so guides stay continuous.
func indentCols(b *Buffer, li int) int {
	line := b.line(li)
	ws := leadingWS(line)
	if len(ws) < len(line) {
		return visCol(line, len(ws))
	}
	prev, next := 0, 0
	for k := li - 1; k >= 0 && k > li-100; k-- {
		if l := b.line(k); len(leadingWS(l)) < len(l) {
			prev = visCol(l, len(leadingWS(l)))
			break
		}
	}
	for k := li + 1; k < b.lineCount() && k < li+100; k++ {
		if l := b.line(k); len(leadingWS(l)) < len(l) {
			next = visCol(l, len(leadingWS(l)))
			break
		}
	}
	return min(prev, next)
}

type lineOpEntry struct {
	ops  *op.Ops
	call op.CallOp
}

type lineOpCache struct {
	ver    int
	hlVer  int
	hlFrom int
	hlLen  int
	theme  *Theme
	codePx int
	charW  int
	tcGen  int
	hasCSV bool
	items  map[int]*lineOpEntry
}

// drawLineText draws one line's text, replaying a cached per-line GPU CallOp
// for normal-length lines so scrolling avoids re-walking runes and spans.
func (a *App) drawLineText(gtx layout.Context, b *Buffer, li int, line []rune, xs, baseline int, colX func(int) int, c0, c1 int) {
	if len(line) == 0 {
		return
	}
	u := &a.ui
	if len(line) <= 512 {
		lc := b.lineCache
		hlLen := len(b.hl.spans)
		hasCSV := b.csv != nil
		if lc == nil || lc.ver != b.version || lc.hlVer != b.hl.version || lc.hlFrom != b.hl.from ||
			lc.hlLen != hlLen || lc.theme != a.th || lc.codePx != u.codePx || lc.charW != u.charW ||
			lc.tcGen != a.tc.gen || lc.hasCSV != hasCSV {
			lc = &lineOpCache{
				ver: b.version, hlVer: b.hl.version, hlFrom: b.hl.from, hlLen: hlLen,
				theme: a.th, codePx: u.codePx, charW: u.charW, tcGen: a.tc.gen, hasCSV: hasCSV,
				items: make(map[int]*lineOpEntry, 64),
			}
			b.lineCache = lc
		}
		e := lc.items[li]
		if e == nil {
			if len(lc.items) >= 512 {
				clear(lc.items)
			}
			e = &lineOpEntry{ops: new(op.Ops)}
			m := op.Record(e.ops)
			a.recordLineText(e.ops, b, li, line, 0, func(vc int) int { return vc * u.charW }, 0, 1<<20)
			e.call = m.Stop()
			lc.items[li] = e
		}
		t := op.Offset(image.Pt(xs, baseline)).Push(gtx.Ops)
		e.call.Add(gtx.Ops)
		t.Pop()
		return
	}
	a.recordLineText(gtx.Ops, b, li, line, baseline, colX, c0, c1)
}

func (a *App) recordLineText(ops *op.Ops, b *Buffer, li int, line []rune, baseline int, colX func(int) int, c0, c1 int) {
	u := &a.ui
	def := tokStyle{fg: a.th.fg}
	spans := a.spansFor(b, li)
	si := 0
	var seg []rune
	segStart := -1
	var segSt tokStyle
	flush := func() {
		if len(seg) > 0 {
			a.tc.drawCell(ops, monoFace(segSt), u.codePx, u.charW, colX(segStart), baseline, string(seg), segSt.fg)
		}
		seg = seg[:0]
		segStart = -1
	}
	vc := 0
	for ci, r := range line {
		w := runeW(r)
		if r == '\t' {
			w = tabW - vc%tabW
		}
		if vc < c0 {
			vc += w
			continue
		}
		if vc > c1 {
			break
		}
		st := def
		for si+1 < len(spans) && spans[si+1].start <= ci {
			si++
		}
		if si < len(spans) && spans[si].start <= ci {
			st = spans[si].st
		}
		if segStart < 0 || st != segSt {
			flush()
			segStart, segSt = vc, st
		}
		switch {
		case r == '\t':
			flush()
		case r < 32 || r == 0x7f:
			flush()
			a.tc.draw(ops, fMono, u.codePx, colX(vc), baseline, "?", a.th.errorFg)
		case w > 1 || unicode.Is(unicode.Mn, r):
			// draw wide runes on their own so the grid stays aligned
			flush()
			a.tc.draw(ops, monoFace(st), u.codePx, colX(vc), baseline, string(r), st.fg)
		default:
			seg = append(seg, r)
		}
		vc += w
		if segStart < 0 {
			segStart, segSt = vc, st
		}
	}
	flush()
}

func (a *App) drawScrollbar(gtx layout.Context, vy *float32, maxVy float32) {
	ops := gtx.Ops
	u := &a.ui
	r := u.editor
	viewH := float32(r.Dy())
	contentH := maxVy + viewH
	u.thumb = image.Rectangle{}
	if maxVy <= 0 {
		return
	}
	trackW := gtx.Dp(12)
	track := image.Rect(r.Max.X-trackW, r.Min.Y, r.Max.X, r.Max.Y)
	thumbH := max(float32(gtx.Dp(28)), viewH*viewH/contentH)
	ty := float32(r.Min.Y) + *vy/maxVy*(viewH-thumbH)

	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &u.thumbTag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		switch e.Kind {
		case pointer.Enter:
			u.hoverThumb = true
		case pointer.Leave:
			u.hoverThumb = false
		case pointer.Press:
			a.scroll.stop()
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			u.dragThumb = true
			if e.Position.Y >= ty && e.Position.Y <= ty+thumbH {
				u.dragThumbOff = e.Position.Y - ty
			} else {
				u.dragThumbOff = thumbH / 2
			}
			fallthrough
		case pointer.Drag:
			if u.dragThumb {
				p := (e.Position.Y - u.dragThumbOff - float32(r.Min.Y)) / (viewH - thumbH)
				*vy = max(0, min(maxVy, p*maxVy))
				ty = float32(r.Min.Y) + *vy/maxVy*(viewH-thumbH)
			}
		case pointer.Release, pointer.Cancel:
			u.dragThumb = false
		}
	}
	th := a.th
	alpha := float32(0x38)
	if u.dragThumb {
		alpha = 0x70
	}
	u.thumb = image.Rect(track.Min.X+gtx.Dp(3), int(ty), track.Max.X-gtx.Dp(3), int(ty+thumbH))
	// hidden until you scroll or hover over it
	if vis := a.scrollVisibility(gtx, u.hoverThumb || u.dragThumb); vis > 0 {
		rrect(ops, u.thumb, gtx.Dp(3), withA(th.fg, uint8(alpha*vis)))
	}
	st := clip.Rect(track).Push(ops)
	pointer.CursorDefault.Add(ops)
	event.Op(ops, &u.thumbTag)
	st.Pop()
}

func (a *App) drawHScrollbar(gtx layout.Context, vx *float32, maxVx float32) {
	ops := gtx.Ops
	u := &a.ui
	r := u.text
	viewW := float32(r.Dx())
	if maxVx <= 0 || viewW <= 0 {
		return
	}
	contentW := maxVx + viewW
	trackH := gtx.Dp(10)
	track := image.Rect(r.Min.X, r.Max.Y-trackH, r.Max.X, r.Max.Y)
	thumbW := max(float32(gtx.Dp(28)), viewW*viewW/contentW)
	if viewW <= thumbW {
		return
	}
	tx := float32(r.Min.X) + *vx/maxVx*(viewW-thumbW)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &u.hthumbTag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		switch e.Kind {
		case pointer.Enter:
			u.hoverHThumb = true
		case pointer.Leave:
			u.hoverHThumb = false
		case pointer.Press:
			a.scroll.stop()
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			u.dragHThumb = true
			if e.Position.X >= tx && e.Position.X <= tx+thumbW {
				u.dragHThumbOff = e.Position.X - tx
			} else {
				u.dragHThumbOff = thumbW / 2
			}
			fallthrough
		case pointer.Drag:
			if u.dragHThumb {
				p := (e.Position.X - u.dragHThumbOff - float32(r.Min.X)) / (viewW - thumbW)
				*vx = max(0, min(maxVx, p*maxVx))
				tx = float32(r.Min.X) + *vx/maxVx*(viewW-thumbW)
			}
		case pointer.Release, pointer.Cancel:
			u.dragHThumb = false
		}
	}
	alpha := float32(0x38)
	if u.dragHThumb {
		alpha = 0x70
	}
	thumb := image.Rect(int(tx), track.Min.Y+gtx.Dp(2), int(tx+thumbW), track.Max.Y-gtx.Dp(2))
	if vis := a.scrollVisibility(gtx, u.hoverHThumb || u.dragHThumb); vis > 0 {
		rrect(ops, thumb, gtx.Dp(3), withA(a.th.fg, uint8(alpha*vis)))
	}
	st := clip.Rect(track).Push(ops)
	pointer.CursorDefault.Add(ops)
	event.Op(ops, &u.hthumbTag)
	st.Pop()
}

// posAtPoint maps a window coordinate to a buffer position.
func (a *App) posAtPoint(b *Buffer, p f32.Point) Pos {
	u := &a.ui
	ly := p.Y - float32(u.editor.Min.Y+u.padTop) + b.vy
	if w := b.wrap; w != nil && a.wrapping(b) {
		w = b.wrapFor(w.cols)
		if ly < 0 && b.vy == 0 {
			return Pos{0, 0}
		}
		row := int(ly) / u.lineH
		if ly < 0 {
			row = 0
		}
		if row >= w.total() {
			l := b.lineCount() - 1
			return Pos{l, len(b.line(l))}
		}
		return w.posAt(b.lines, row, (p.X-float32(u.text.Min.X+u.padLeft))/float32(u.charW))
	}
	l := int(ly) / u.lineH
	if ly < 0 {
		l = 0
		if b.vy == 0 {
			return Pos{0, 0}
		}
	}
	if l >= b.lineCount() {
		l = b.lineCount() - 1
		return Pos{l, len(b.line(l))}
	}
	vc := (p.X - float32(u.text.Min.X+u.padLeft) + b.vx) / float32(u.charW)
	if vc < 0 {
		vc = 0
	}
	return Pos{l, colFromVisRound(b.line(l), vc)}
}

func (a *App) editorPointer(gtx layout.Context, b *Buffer, maxVy, maxVx float32) {
	u := &a.ui
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &u.editorTag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Scroll | pointer.Cancel,
			ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}, ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		switch e.Kind {
		case pointer.Scroll:
			// Lock to the dominant axis so a vertical swipe doesn't drift
			// sideways and a sideways swipe doesn't nudge the view up or down.
			sd := a.scroll.apply(gtx, b, e.Scroll, e.Time)
			dx, dy := sd.X, sd.Y
			if e.Modifiers.Contain(key.ModShift) && dx == 0 {
				dx, dy = dy, 0 // shift+wheel scrolls sideways on plain mice
			}
			if abs32(dx) > 2*abs32(dy) {
				dy = 0
			} else {
				dx = 0
			}
			b.vy = max(0, min(maxVy, b.vy+dy))
			if dx != 0 {
				// Only as far as the lines on screen overflow, so a stray
				// swipe does nothing when everything visible already fits.
				// Scrolling back left is always allowed.
				limit := min(maxVx, a.visibleOverflow(b))
				if dx < 0 {
					limit = max(limit, b.vx)
				}
				b.vx = max(0, min(limit, b.vx+dx))
			}
		case pointer.Press:
			a.scroll.stop()
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			a.focus = focusEditor
			a.blinkStart = gtx.Now
			a.editorClick(b, e)
		case pointer.Drag:
			if u.dragEditor {
				u.dragPos = e.Position
				a.editorDrag(b)
			}
		case pointer.Release, pointer.Cancel:
			u.dragEditor = false
		}
	}
	// auto-scroll while the drag is held outside the view
	if u.dragEditor {
		r := u.editor
		moved := false
		step := float32(u.lineH) / 2
		if u.dragPos.Y < float32(r.Min.Y) {
			b.vy = max(0, b.vy-step*(1+(float32(r.Min.Y)-u.dragPos.Y)/20))
			moved = true
		} else if u.dragPos.Y > float32(r.Max.Y) {
			b.vy = min(maxVy, b.vy+step*(1+(u.dragPos.Y-float32(r.Max.Y))/20))
			moved = true
		}
		hstep := float32(u.charW) * 2
		if u.dragPos.X < float32(u.text.Min.X) && b.vx > 0 {
			b.vx = max(0, b.vx-hstep*(1+(float32(u.text.Min.X)-u.dragPos.X)/30))
			moved = true
		} else if u.dragPos.X > float32(u.text.Max.X) && maxVx > 0 {
			b.vx = min(maxVx, b.vx+hstep*(1+(u.dragPos.X-float32(u.text.Max.X))/30))
			moved = true
		}
		if moved {
			a.editorDrag(b)
		}
	}
}

func (a *App) editorClick(b *Buffer, e pointer.Event) {
	u := &a.ui
	p := a.posAtPoint(b, e.Position)
	now := time.Now()
	if now.Sub(u.lastClick) < 450*time.Millisecond && u.lastClickPos.L == p.L && abs(u.lastClickPos.C-p.C) <= 1 {
		u.clickCount++
	} else {
		u.clickCount = 1
	}
	u.lastClick, u.lastClickPos = now, p
	b.wantCol = -1
	b.breakUndo()
	u.dragEditor = true
	u.dragPos = e.Position
	inGutter := e.Position.X < float32(u.gutter.Max.X)
	u.dragBlock = false
	if e.Modifiers.Contain(key.ModShortcut) && !inGutter && b.image == nil && a.toggleBase64(b, p) {
		u.dragEditor = false
		u.clickCount = 0
		return
	}
	if b.csv != nil {
		// Alt+click selects cells (a header cell takes the whole column);
		// any other click drops the cell selection.
		if e.Modifiers.Contain(key.ModAlt) && !inGutter {
			b.startBlock(p, e.Modifiers.Contain(key.ModShift))
			u.dragBlock = true
			return
		}
		b.clearBlock()
	}
	switch {
	case inGutter:
		b.anchor = Pos{p.L, 0}
		if p.L+1 < b.lineCount() {
			b.cur = Pos{p.L + 1, 0}
		} else {
			b.cur = Pos{p.L, len(b.line(p.L))}
		}
		u.dragAnchorS, u.dragAnchorE = b.anchor, b.cur
		b.selecting = true
		u.clickCount = 3
	case e.Modifiers.Contain(key.ModShift):
		if !b.hasSel() {
			b.anchor = b.cur
		}
		b.cur = p
		b.selecting = true
	case u.clickCount == 2:
		if b.diffView && !inGutter && a.jumpFromDiff(b, p.L) {
			u.dragEditor = false
			u.clickCount = 0
			return
		}
		s, en := b.wordBounds(p)
		b.anchor, b.cur = Pos{p.L, s}, Pos{p.L, en}
		u.dragAnchorS, u.dragAnchorE = b.anchor, b.cur
		b.selecting = true
	case u.clickCount >= 3:
		b.anchor = Pos{p.L, 0}
		if p.L+1 < b.lineCount() {
			b.cur = Pos{p.L + 1, 0}
		} else {
			b.cur = Pos{p.L, len(b.line(p.L))}
		}
		u.dragAnchorS, u.dragAnchorE = b.anchor, b.cur
		b.selecting = true
	default:
		b.cur, b.anchor = p, p
		b.selecting = true // becomes a real selection once dragged
	}
}

func (a *App) editorDrag(b *Buffer) {
	u := &a.ui
	p := a.posAtPoint(b, u.dragPos)
	if u.dragBlock && b.csv != nil {
		b.dragBlock(p)
		return
	}
	switch {
	case u.clickCount == 2:
		s, e := b.wordBounds(p)
		if p.Less(u.dragAnchorS) {
			b.anchor = u.dragAnchorE
			b.cur = Pos{p.L, s}
		} else {
			b.anchor = u.dragAnchorS
			b.cur = Pos{p.L, e}
		}
	case u.clickCount >= 3:
		if p.Less(u.dragAnchorS) {
			b.anchor = u.dragAnchorE
			b.cur = Pos{p.L, 0}
		} else {
			b.anchor = u.dragAnchorS
			if p.L+1 < b.lineCount() {
				b.cur = Pos{p.L + 1, 0}
			} else {
				b.cur = Pos{p.L, len(b.line(p.L))}
			}
		}
	default:
		b.cur = p
	}
	b.selecting = true
}

// reportIME tells the platform text-input system where the caret is, so
// input methods, dead keys and accent menus work.
func (a *App) reportIME(gtx layout.Context) {
	b := a.buf()
	if b == nil || a.overlay != nil || a.focus != focusEditor || b.previewing() || b.image != nil {
		return
	}
	anc := b.cur
	if b.hasSel() {
		anc = b.anchor
	}
	sel := key.Range{Start: b.offsetOf(anc), End: b.offsetOf(b.cur)}
	c := a.ui.caret
	caret := key.Caret{Pos: f32.Pt(float32(c.Min.X), float32(c.Max.Y-a.ui.codeDesc)), Ascent: float32(a.ui.codeAsc), Descent: float32(a.ui.codeDesc)}
	if sel != a.imeSel {
		a.imeSel = sel
		gtx.Execute(key.SelectionCmd{Tag: &a.keyTag, Range: sel, Caret: caret})
	}
	ls := b.offsetOf(Pos{b.cur.L, 0})
	sn := key.Snippet{Range: key.Range{Start: ls, End: ls + len(b.line(b.cur.L))}, Text: string(b.line(b.cur.L))}
	if sn != a.imeSnippet {
		a.imeSnippet = sn
		gtx.Execute(key.SnippetCmd{Tag: &a.keyTag, Snippet: sn})
	}
}

func abs32(x float32) float32 {
	if x < 0 {
		return -x
	}
	return x
}

// diffLineBg tints added, removed and hunk-header lines in diff views.
func diffLineBg(th *Theme, line []rune) color.NRGBA {
	if len(line) == 0 {
		return color.NRGBA{}
	}
	s := string(line[:min(4, len(line))])
	switch {
	case line[0] == '+' && !strings.HasPrefix(s, "+++"):
		return th.diffAdd
	case line[0] == '-' && !strings.HasPrefix(s, "---"):
		return th.diffDel
	case strings.HasPrefix(s, "@@"):
		return th.diffHunk
	}
	return color.NRGBA{}
}

// visibleOverflow is how far the widest line on screen runs past the
// right edge of the text area, in pixels; 0 when every visible line fits.
func (a *App) visibleOverflow(b *Buffer) float32 {
	u := &a.ui
	lineH, charW := max(1, u.lineH), u.charW
	b.maxCols() // make sure lineWidths is filled
	first := max(0, int(b.vy)/lineH)
	last := min(b.lineCount(), first+u.text.Dy()/lineH+2)
	widest := 0
	for i := first; i < last; i++ {
		if b.large != nil {
			l := b.line(i)
			widest = max(widest, visCol(l, len(l)))
		} else {
			widest = max(widest, b.lineWidths[i])
		}
	}
	textW := u.text.Dx() - u.padLeft - charW
	return float32(max(0, widest*charW+2*charW-textW))
}
