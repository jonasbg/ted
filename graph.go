package main

import (
	"image"
	"image/color"

	"gioui.org/f32"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
)

type graphLane struct {
	col   int
	color int
}

type graphEdge struct {
	fromCol int
	toCol   int
	color   int
}

type graphNode struct {
	commit    *gitCommit
	col       int
	color     int
	merge     bool
	topLanes  []graphLane // vertical rail entering top half of col (if !isNew)
	passLanes []graphLane // continuing vertical rails on other lanes (full height yt..yb)
	inEdges   []graphEdge // rails converging from top into col
	outEdges  []graphEdge // edges leaving col downward (first parent + merges)
	botLanes  []graphLane // all active rails exiting bottom (for expanded file pass-through)
	maxCols   int
}

// layoutBranchGraph assigns lanes, colors, and merge/branch edges for commits
// ordered topologically (newest first, as returned by `git log --all --topo-order`).
func layoutBranchGraph(commits []gitCommit) []graphNode {
	type slot struct {
		hash  string
		color int
	}
	var lanes []slot
	nextColor := 0
	allocColor := func() int {
		c := nextColor
		nextColor++
		return c
	}
	findHash := func(h string) int {
		for i, s := range lanes {
			if s.hash == h {
				return i
			}
		}
		return -1
	}
	allocSlot := func(h string, colIdx int) int {
		for i, s := range lanes {
			if s.hash == "" {
				lanes[i] = slot{hash: h, color: colIdx}
				return i
			}
		}
		lanes = append(lanes, slot{hash: h, color: colIdx})
		return len(lanes) - 1
	}

	out := make([]graphNode, len(commits))
	for i := range commits {
		c := &commits[i]
		col := findHash(c.hash)
		var colColor int
		isNew := col < 0
		if isNew {
			colColor = allocColor()
			col = allocSlot(c.hash, colColor)
		} else {
			colColor = lanes[col].color
		}

		var n graphNode
		n.commit = c
		n.col = col
		n.color = colColor
		n.merge = len(c.parents) > 1

		// Record lanes entering the top of this row.
		for j, s := range lanes {
			if s.hash == "" {
				continue
			}
			if j == col {
				if !isNew {
					n.topLanes = append(n.topLanes, graphLane{col: j, color: s.color})
				}
				continue
			}
			if s.hash == c.hash {
				// Another branch lane converges into this commit.
				n.inEdges = append(n.inEdges, graphEdge{fromCol: j, toCol: col, color: s.color})
				lanes[j] = slot{}
			} else {
				// Unrelated active branch: passes straight through this entire row (yt -> yb).
				n.passLanes = append(n.passLanes, graphLane{col: j, color: s.color})
			}
		}

		// Advance this lane to the first parent (or end if root commit).
		if len(c.parents) == 0 {
			lanes[col] = slot{}
		} else {
			p0 := c.parents[0]
			if existing := findHash(p0); existing >= 0 && existing != col {
				// First parent is already tracked in another lane: curve into it.
				n.outEdges = append(n.outEdges, graphEdge{fromCol: col, toCol: existing, color: colColor})
				lanes[col] = slot{}
			} else {
				lanes[col].hash = p0
				n.outEdges = append(n.outEdges, graphEdge{fromCol: col, toCol: col, color: colColor})
			}
		}

		// Additional parents (merge commits): connect to existing lane or open a new lane.
		if len(c.parents) > 1 {
			for _, mp := range c.parents[1:] {
				if existing := findHash(mp); existing >= 0 {
					n.outEdges = append(n.outEdges, graphEdge{fromCol: col, toCol: existing, color: lanes[existing].color})
				} else {
					mc := allocColor()
					j := allocSlot(mp, mc)
					n.outEdges = append(n.outEdges, graphEdge{fromCol: col, toCol: j, color: mc})
				}
			}
		}

		// Trim trailing empty slots so the graph stays compact.
		for len(lanes) > 0 && lanes[len(lanes)-1].hash == "" {
			lanes = lanes[:len(lanes)-1]
		}

		// Record active lanes exiting the bottom of this row.
		maxC := col + 1
		for j, s := range lanes {
			if s.hash != "" {
				n.botLanes = append(n.botLanes, graphLane{col: j, color: s.color})
				if j+1 > maxC {
					maxC = j + 1
				}
			}
		}
		for _, e := range n.inEdges {
			if e.fromCol+1 > maxC {
				maxC = e.fromCol + 1
			}
		}
		n.maxCols = maxC
		out[i] = n
	}
	return out
}

func graphPalette(th *Theme, idx int) color.NRGBA {
	cols := []color.NRGBA{
		th.accent,
		th.gitNew,
		th.orange,
		th.gitDel,
		th.gitMod,
		mixC(th.accent, th.gitDel, 0.5),
	}
	return cols[idx%len(cols)]
}

func drawGraphCurve(ops *op.Ops, x0, y0, x1, y1 float32, w float32, c color.NRGBA) {
	var p clip.Path
	p.Begin(ops)
	p.MoveTo(f32.Pt(x0, y0))
	midY := (y0 + y1) / 2
	p.CubeTo(f32.Pt(x0, midY), f32.Pt(x1, midY), f32.Pt(x1, y1))
	paint.FillShape(ops, c, clip.Stroke{Path: p.End(), Width: w}.Op())
}

// drawGraphNode renders the metro-style branch/merge graph for one commit row.
func drawGraphNode(ops *op.Ops, th *Theme, xBase, yTop, yMid, yBot, laneStep int, strokeW float32, n graphNode, isHead bool) {
	laneX := func(col int) float32 {
		if col > 5 {
			col = 5
		}
		return float32(xBase + col*laneStep)
	}
	yt, ym, yb := float32(yTop), float32(yMid), float32(yBot)

	// Pass-through vertical rails (continuous full-height yt -> yb, never broken by merges)
	for _, l := range n.passLanes {
		x := laneX(l.col)
		drawGraphCurve(ops, x, yt, x, yb, strokeW, graphPalette(th, l.color))
	}
	// Top vertical rail entering this commit's own lane
	for _, l := range n.topLanes {
		x := laneX(l.col)
		drawGraphCurve(ops, x, yt, x, ym, strokeW, graphPalette(th, l.color))
	}
	// Converging top edges
	for _, e := range n.inEdges {
		drawGraphCurve(ops, laneX(e.fromCol), yt, laneX(e.toCol), ym, strokeW, graphPalette(th, e.color))
	}
	// Outgoing bottom edges (first parent + merge parents)
	for _, e := range n.outEdges {
		drawGraphCurve(ops, laneX(e.fromCol), ym, laneX(e.toCol), yb, strokeW, graphPalette(th, e.color))
	}

	// Commit dot
	cx := int(laneX(n.col))
	dc := graphPalette(th, n.color)
	r := max(3, int(strokeW*2.2))
	if n.merge {
		// Merge commit: outer ring + cutout + inner dot
		outer := r + 1
		rrect(ops, image.Rect(cx-outer, yMid-outer, cx+outer+1, yMid+outer+1), outer+1, dc)
		inner := max(2, outer-2)
		rrect(ops, image.Rect(cx-inner, yMid-inner, cx+inner+1, yMid+inner+1), inner+1, th.sidebar)
		core := max(1, inner-1)
		rrect(ops, image.Rect(cx-core, yMid-core, cx+core+1, yMid+core+1), core+1, dc)
	} else if isHead {
		// HEAD commit: prominent accent ring
		outer := r + 1
		rrect(ops, image.Rect(cx-outer, yMid-outer, cx+outer+1, yMid+outer+1), outer+1, th.sidebar)
		strokeRRect(ops, image.Rect(cx-outer, yMid-outer, cx+outer+1, yMid+outer+1), outer+1, strokeW, dc)
		core := max(2, r-1)
		rrect(ops, image.Rect(cx-core, yMid-core, cx+core+1, yMid+core+1), core+1, dc)
	} else {
		rrect(ops, image.Rect(cx-r, yMid-r, cx+r+1, yMid+r+1), r+1, dc)
	}
}

// drawGraphPassThrough draws continuing vertical rails through expanded file rows.
func drawGraphPassThrough(ops *op.Ops, th *Theme, xBase, yTop, yBot, laneStep int, strokeW float32, lanes []graphLane) {
	yt, yb := float32(yTop), float32(yBot)
	for _, l := range lanes {
		col := l.col
		if col > 5 {
			col = 5
		}
		x := float32(xBase + col*laneStep)
		drawGraphCurve(ops, x, yt, x, yb, strokeW, withA(graphPalette(th, l.color), 0xb0))
	}
}
