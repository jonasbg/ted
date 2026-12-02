package main

import (
	"image"
	"strings"
	"unicode/utf8"
)

// Text selection in the Markdown preview. A selection runs between two
// places in the laid-out text, each a text item and a byte offset into it;
// items are in reading order, so everything between them is selected.

type mdPos struct{ item, off int }

func (p mdPos) less(q mdPos) bool { return p.item < q.item || p.item == q.item && p.off < q.off }

// mdSelection is the preview's selection; empty when a == b.
type mdSelection struct {
	a, b     mdPos
	dragging bool
	moved    bool // the press turned into a drag
}

func (s *mdSelection) empty() bool { return s.a == s.b }

func (s *mdSelection) ordered() (mdPos, mdPos) {
	if s.b.less(s.a) {
		return s.b, s.a
	}
	return s.a, s.b
}

// textX is the x offset of byte off within text item it.
func (a *App) mdTextX(it *mdItem, off int) int {
	if it.cell > 0 {
		return utf8.RuneCountInString(it.s[:off]) * it.cell
	}
	return a.tc.width(it.f, it.px, it.s[:off])
}

// itemBand is the vertical extent of a text item's line.
func (a *App) mdItemBand(it *mdItem) (int, int) {
	asc, _ := a.tc.metrics(it.f, it.px)
	return it.r.Min.Y - asc, it.r.Max.Y
}

// mdHit finds the place in the text nearest to p (content coordinates).
func (a *App) mdHit(d *mdDoc, p image.Point) (mdPos, bool) {
	best, bestD := -1, 1<<62
	for i := range d.items {
		it := &d.items[i]
		if it.kind != miText || it.s == "" {
			continue
		}
		top, bot := a.mdItemBand(it)
		dy := 0
		if p.Y < top {
			dy = top - p.Y
		} else if p.Y > bot {
			dy = p.Y - bot
		}
		x0 := it.r.Min.X
		x1 := x0 + a.mdTextX(it, len(it.s))
		dx := 0
		if p.X < x0 {
			dx = x0 - p.X
		} else if p.X > x1 {
			dx = p.X - x1
		}
		// rows first, then the nearest item along the row
		if dist := dy<<20 + dx; dist < bestD {
			best, bestD = i, dist
		}
	}
	if best < 0 {
		return mdPos{}, false
	}
	it := &d.items[best]
	off, prev := 0, 0
	for i := range it.s {
		if i == 0 {
			continue
		}
		x := it.r.Min.X + a.mdTextX(it, i)
		if x > p.X {
			if p.X-prev < x-p.X {
				return mdPos{best, off}, true
			}
			return mdPos{best, i}, true
		}
		off, prev = i, x
	}
	end := it.r.Min.X + a.mdTextX(it, len(it.s))
	if off == 0 {
		prev = it.r.Min.X
	}
	if p.X-prev < end-p.X {
		return mdPos{best, off}, true
	}
	return mdPos{best, len(it.s)}, true
}

// mdSelRange is the selected byte range of item i, if any.
func mdSelRange(s *mdSelection, i int, it *mdItem) (int, int, bool) {
	if s == nil || s.empty() {
		return 0, 0, false
	}
	lo, hi := s.ordered()
	if i < lo.item || i > hi.item {
		return 0, 0, false
	}
	from, to := 0, len(it.s)
	if i == lo.item {
		from = lo.off
	}
	if i == hi.item {
		to = hi.off
	}
	return from, to, to > from
}

// mdSelectAll selects the whole document.
func (md *mdState) selectAll() {
	d := md.doc
	if d == nil {
		return
	}
	first, last := -1, -1
	for i := range d.items {
		if d.items[i].kind == miText {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return
	}
	md.sel = mdSelection{a: mdPos{first, 0}, b: mdPos{last, len(d.items[last].s)}}
}

// selText is the selected text, with line breaks where lines end, blank
// lines between blocks and tabs between table cells.
func (a *App) mdSelText(md *mdState) string {
	d := md.doc
	if d == nil || md.sel.empty() {
		return ""
	}
	lo, hi := md.sel.ordered()
	var sb strings.Builder
	prevBase, prevBot, prevX := 0, 0, 0
	started := false
	for i := lo.item; i <= hi.item && i < len(d.items); i++ {
		it := &d.items[i]
		if it.kind != miText {
			continue
		}
		from, to, ok := mdSelRange(&md.sel, i, it)
		if !ok {
			continue
		}
		top, bot := a.mdItemBand(it)
		if started {
			switch {
			case it.cont: // the same paragraph, wrapped to fit
			case it.r.Min.Y != prevBase && top-prevBot > it.px/2:
				sb.WriteString("\n\n")
			case it.r.Min.Y != prevBase:
				sb.WriteString("\n")
			case it.r.Min.X-prevX > 2*it.px:
				sb.WriteString("\t")
			}
		}
		started = true
		sb.WriteString(it.s[from:to])
		prevBase, prevBot, prevX = it.r.Min.Y, bot, it.r.Min.X+a.mdTextX(it, len(it.s))
	}
	return strings.TrimRight(sb.String(), " ")
}
