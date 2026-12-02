package main

import (
	"fmt"
	"image"
	"path/filepath"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
)

// Sidebar views.
const (
	sideFiles = iota
	sideReview
	activitySettings
)

// Review sub-views (merged into the single Review sidebar).
const (
	reviewWorking = iota
	reviewBranch
	reviewCommits
)

type scmRow struct {
	section string     // header row when c == nil
	count   int        // header: number of files
	c       *gitChange // file row
}

type commitRow struct {
	commit *gitCommit // commit row when file == nil
	file   *gitChange // expanded file row under commit
}

const (
	branchRowSection = iota
	branchRowDiffFile
	branchRowGraphHeader
	branchRowCommit
	branchRowCommitFile
)

type branchRow struct {
	kind   int
	title  string
	count  int
	file   *gitChange
	node   *graphNode
	commit *gitCommit
	lanes  []graphLane // continuing lanes for expanded commit files
}

type scmState struct {
	mode int // reviewWorking, reviewBranch, reviewCommits

	changes       []gitChange
	branchChanges []gitChange
	branchGraph   []gitCommit
	graphNodes    []graphNode
	baseBranch    string
	branchLoaded  bool
	commits       []gitCommit
	head          string
	ahead, behind int
	upstream      bool
	logLoaded     bool

	rows      []scmRow
	collapsed map[string]bool
	sel       int
	vy        float32
	follow    bool

	branchRows     []branchRow
	expandedBranch string
	branchSel      int
	branchVy       float32
	branchFollow   bool

	// Commits view: commits can expand inline to show their changed files.
	expandedCommit string
	commitFiles    map[string][]gitChange
	commitLoading  map[string]bool
	commitRows     []commitRow
	histSel        int
	histVy         float32
	histFollow     bool

	hover         int
	scopeRects    [3]image.Rectangle
	scopeHover    int
	tabRects      [3]image.Rectangle
	tabHover      int
	tag           int
	tabsTag       int
	scrollTag     int
	scrollDrag    bool
	scrollDragOff float32
	scrollHover   bool
}

var sectionOrder = []string{"Merge Conflicts", "Staged Changes", "Changes", "Untracked"}

func (s *scmState) rebuild() {
	if s.collapsed == nil {
		s.collapsed = map[string]bool{}
	}
	by := map[string][]*gitChange{}
	for i := range s.changes {
		c := &s.changes[i]
		for _, sec := range c.sections() {
			by[sec] = append(by[sec], c)
		}
	}
	s.rows = s.rows[:0]
	for _, sec := range sectionOrder {
		cs := by[sec]
		if len(cs) == 0 {
			continue
		}
		s.rows = append(s.rows, scmRow{section: sec, count: len(cs)})
		if s.collapsed[sec] {
			continue
		}
		for _, c := range cs {
			s.rows = append(s.rows, scmRow{section: sec, c: c})
		}
	}
	if s.sel >= len(s.rows) {
		s.sel = max(0, len(s.rows)-1)
	}
	s.rebuildBranch()
	s.rebuildCommits()
}

func (s *scmState) rebuildBranch() {
	if s.collapsed == nil {
		s.collapsed = map[string]bool{}
	}
	s.branchRows = s.branchRows[:0]
	if len(s.branchChanges) > 0 {
		sec := "Changed vs " + s.baseBranch
		s.branchRows = append(s.branchRows, branchRow{kind: branchRowSection, title: sec, count: len(s.branchChanges)})
		if !s.collapsed[sec] {
			for i := range s.branchChanges {
				s.branchRows = append(s.branchRows, branchRow{kind: branchRowDiffFile, file: &s.branchChanges[i]})
			}
		}
	}
	if len(s.graphNodes) > 0 {
		if len(s.branchChanges) > 0 {
			s.branchRows = append(s.branchRows, branchRow{kind: branchRowGraphHeader, title: "Branch Tree", count: len(s.graphNodes)})
		}
		for i := range s.graphNodes {
			n := &s.graphNodes[i]
			s.branchRows = append(s.branchRows, branchRow{kind: branchRowCommit, node: n, commit: n.commit})
			if n.commit.hash == s.expandedBranch {
				files := s.commitFiles[n.commit.hash]
				for j := range files {
					s.branchRows = append(s.branchRows, branchRow{
						kind:   branchRowCommitFile,
						commit: n.commit,
						file:   &files[j],
						lanes:  n.botLanes,
					})
				}
			}
		}
	}
	if s.branchSel >= len(s.branchRows) {
		s.branchSel = max(0, len(s.branchRows)-1)
	}
}

func (s *scmState) rebuildCommits() {
	s.commitRows = s.commitRows[:0]
	for i := range s.commits {
		c := &s.commits[i]
		s.commitRows = append(s.commitRows, commitRow{commit: c})
		if c.hash == s.expandedCommit {
			files := s.commitFiles[c.hash]
			for j := range files {
				s.commitRows = append(s.commitRows, commitRow{commit: c, file: &files[j]})
			}
		}
	}
	if s.histSel >= len(s.commitRows) {
		s.histSel = max(0, len(s.commitRows)-1)
	}
}

func (s *scmState) changeCount() int {
	if len(s.changes) > 0 {
		return len(s.changes)
	}
	return len(s.branchChanges)
}

// applyGit takes a fresh snapshot from the background refresh.
func (a *App) applyGit(g gitSnapshot) {
	s := &a.scm
	s.changes = g.changes
	s.head = g.head
	s.ahead, s.behind, s.upstream = g.ahead, g.behind, g.upstream
	if g.logLoaded {
		s.commits = g.commits
		s.logLoaded = true
	}
	if g.branchLoaded {
		s.baseBranch = g.baseBranch
		s.branchChanges = g.branchChanges
		s.branchGraph = g.branchGraph
		s.graphNodes = layoutBranchGraph(s.branchGraph)
		s.branchLoaded = true
	}
	s.rebuild()
	a.refreshVirtual()
	a.refreshActiveGutter()
}

func (a *App) showSideView(v int) {
	a.closeOverlay()
	if a.root == "" {
		a.setMsg("Open a folder with ted <folder> to browse the project")
		return
	}
	a.sideView = v
	a.showSidebar = true
	a.focus = focusTree
	if v == sideReview {
		a.refreshGit()
	}
}

func (a *App) showReview(mode int) {
	a.scm.mode = mode
	a.showSideView(sideReview)
}

// ---- read-only virtual tabs (diffs, commits) ----

// openVirtual shows generated, read-only text in a (preview) tab. src
// regenerates the content when git state changes.
func (a *App) openVirtual(key, title, diffFile string, src func() string, preview bool) {
	for i, b := range a.bufs {
		if b.virtualKey == key {
			a.active = i
			a.focus = focusEditor
			if !preview {
				b.preview = false
			}
			a.updateVirtual(b)
			return
		}
	}
	b := newBuffer("")
	b.title, b.virtualKey, b.virtualSrc = title, key, src
	b.readOnly, b.diffView, b.diffFile = true, true, diffFile
	b.setContent([]byte(src()))
	b.diffMeta = analyzeDiff(b.lines, diffFile)
	h := b.hl
	h.resolved, h.manual = true, true
	h.lang = "Diff"
	if diffFile != "" {
		if l := lexerFor(diffFile, ""); l != nil {
			h.lang = "Diff · " + l.Config().Name
		}
	}
	b.preview = preview
	a.placeBuffer(b, preview)
	a.focus = focusEditor
}

func (a *App) applyVirtualText(b *Buffer, txt string) {
	if txt == b.text() {
		return
	}
	cur, vy := b.cur, b.vy
	b.setContentString(txt)
	b.diffMeta = analyzeDiff(b.lines, b.diffFile)
	b.hl.version = -1
	b.cur = b.clamp(cur)
	b.vy = vy
	b.selecting = false
}

func (a *App) updateVirtual(b *Buffer) {
	if b.virtualSrc == nil {
		return
	}
	a.applyVirtualText(b, b.virtualSrc())
}

// refreshVirtual regenerates open working-tree and branch diffs off the UI
// goroutine so background git polls never stall frame rendering.
func (a *App) refreshVirtual() {
	for _, b := range a.bufs {
		if (!strings.HasPrefix(b.virtualKey, "diff:") && !strings.HasPrefix(b.virtualKey, "branch:")) || b.virtualSrc == nil || b.reloading {
			continue
		}
		b.reloading = true
		src := b.virtualSrc
		go func(buf *Buffer) {
			txt := src()
			a.post(func() {
				buf.reloading = false
				if a.indexOf(buf) < 0 {
					return
				}
				a.applyVirtualText(buf, txt)
			})
		}(b)
	}
}

func (a *App) openChange(r scmRow, preview bool) {
	if r.c == nil {
		return
	}
	root := a.tree.gitRoot
	c := *r.c
	sec := r.section
	name := filepath.Base(c.path)
	label := map[string]string{"Staged Changes": "Staged", "Changes": "Working Tree", "Untracked": "Untracked", "Merge Conflicts": "Conflict"}[sec]
	a.openVirtual("diff:"+sec+":"+c.path, name+" ("+label+")", c.path, func() string {
		return diffFor(root, sec, c)
	}, preview)
}

func (a *App) openBranchChange(c gitChange, preview bool) {
	root := a.tree.gitRoot
	base := a.scm.baseBranch
	name := filepath.Base(c.path)
	a.openVirtual("branch:"+base+":"+c.path, name+" (vs "+base+")", c.path, func() string {
		return gitBranchDiff(root, base, c.path)
	}, preview)
}

func (a *App) openCommit(c gitCommit, preview bool) {
	root := a.tree.gitRoot
	subj := c.subject
	if len([]rune(subj)) > 32 {
		subj = string([]rune(subj)[:31]) + "…"
	}
	a.openVirtual("commit:"+c.hash, c.short+" "+subj, "", func() string { return commitText(root, c.hash) }, preview)
}

func (a *App) openCommitFile(c gitCommit, f gitChange, preview bool) {
	root := a.tree.gitRoot
	name := filepath.Base(f.path)
	a.openVirtual("commitfile:"+c.hash+":"+f.path, name+" ("+c.short+")", f.path, func() string {
		return gitCommitFileDiff(root, c.hash, f.path)
	}, preview)
}

func (a *App) toggleCommitExpand(hash string, forBranch bool) {
	s := &a.scm
	target := &s.expandedCommit
	if forBranch {
		target = &s.expandedBranch
	}
	if *target == hash {
		*target = ""
		s.rebuildBranch()
		s.rebuildCommits()
		return
	}
	*target = hash
	if s.commitFiles == nil {
		s.commitFiles = map[string][]gitChange{}
	}
	if s.commitLoading == nil {
		s.commitLoading = map[string]bool{}
	}
	if _, ok := s.commitFiles[hash]; ok {
		s.rebuildBranch()
		s.rebuildCommits()
		return
	}
	if !s.commitLoading[hash] {
		s.commitLoading[hash] = true
		root := a.tree.gitRoot
		go func() {
			files := gitCommitFiles(root, hash)
			a.post(func() {
				s.commitLoading[hash] = false
				s.commitFiles[hash] = files
				s.rebuildBranch()
				s.rebuildCommits()
			})
		}()
	}
	s.rebuildBranch()
	s.rebuildCommits()
}

// openFileDiff opens the working-tree (or staged) diff for an open file buffer.
func (a *App) openFileDiff(b *Buffer) {
	if b == nil || b.path == "" || a.tree.gitRoot == "" {
		return
	}
	rel, err := filepath.Rel(a.tree.gitRoot, b.path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return
	}
	rel = filepath.ToSlash(rel)
	root := a.tree.gitRoot
	name := filepath.Base(rel)
	a.openVirtual("diff:HEAD:"+rel, name+" (Changes)", rel, func() string {
		out, _ := gitOut(root, "diff", "--no-color", "HEAD", "--", rel)
		if len(out) == 0 {
			out, _ = gitOut(root, "diff", "--no-color", "--no-index", "--", "/dev/null", rel)
		}
		if len(out) == 0 {
			return "No changes in " + rel + ".\n"
		}
		return string(out)
	}, true)
}

// ---- activity bar: icons that switch the sidebar view ----

func (a *App) drawActivityBar(gtx layout.Context) {
	ops := gtx.Ops
	th := a.th
	s := &a.scm
	r := a.ui.activity
	fill(ops, r, th.activityBg)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.tabsTag, Kinds: pointer.Press | pointer.Move | pointer.Leave})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		pt := image.Pt(int(e.Position.X), int(e.Position.Y))
		s.tabHover = -1
		for i, tr := range s.tabRects {
			if pt.In(tr) {
				s.tabHover = i
			}
		}
		if e.Kind == pointer.Leave {
			s.tabHover = -1
		}
		if e.Kind == pointer.Press && e.Buttons == pointer.ButtonPrimary && s.tabHover >= 0 {
			if s.tabHover == activitySettings {
				a.openSettings()
				continue
			}
			if a.showSidebar && a.sideView == s.tabHover {
				// clicking the active view's icon hides the panel, as in VS Code
				a.showSidebar = false
				if a.focus == focusTree {
					a.focus = focusEditor
				}
			} else {
				a.showSideView(s.tabHover)
			}
		}
	}
	st := clip.Rect(r).Push(ops)
	event.Op(ops, &s.tabsTag)
	st.Pop()

	size := gtx.Dp(48)
	for i := range s.tabRects {
		tr := image.Rect(r.Min.X, r.Min.Y+gtx.Dp(4)+i*size, r.Max.X, r.Min.Y+gtx.Dp(4)+(i+1)*size)
		if i == activitySettings {
			tr = image.Rect(r.Min.X, r.Max.Y-size, r.Max.X, r.Max.Y)
		}
		s.tabRects[i] = tr
		active := a.showSidebar && a.sideView == i
		col := mixC(th.activityBg, th.fg, 0.45)
		if active {
			col = th.fg
			fill(ops, image.Rect(tr.Min.X, tr.Min.Y+gtx.Dp(10), tr.Min.X+gtx.Dp(2), tr.Max.Y-gtx.Dp(10)), th.orange)
		} else if s.tabHover == i {
			col = mixC(th.activityBg, th.fg, 0.8)
		}
		cx, cy := (tr.Min.X+tr.Max.X)/2, (tr.Min.Y+tr.Max.Y)/2
		unit := float32(gtx.Dp(1))
		switch i {
		case activitySettings:
			for j, pos := range []int{-4, 4, -2} {
				y := cy + (j-1)*gtx.Dp(6)
				x := cx + pos*gtx.Dp(1)
				fill(ops, image.Rect(cx-gtx.Dp(10), y, cx+gtx.Dp(10), y+gtx.Dp(1)), col)
				rrect(ops, image.Rect(x-gtx.Dp(2), y-gtx.Dp(2), x+gtx.Dp(2), y+gtx.Dp(3)), gtx.Dp(1), col)
			}
		case sideFiles:
			iconFiles(ops, cx, cy, unit, col)
		case sideReview:
			iconBranch(ops, cx, cy, unit, col)
			if n := s.changeCount(); n > 0 {
				txt := fmt.Sprint(n)
				if n > 99 {
					txt = "99+"
				}
				px := gtx.Sp(9)
				w := max(gtx.Dp(16), a.tc.width(fUIBold, px, txt)+gtx.Dp(8))
				br := image.Rect(cx+gtx.Dp(2), cy+gtx.Dp(3), cx+gtx.Dp(2)+w, cy+gtx.Dp(3)+gtx.Dp(16))
				rrect(ops, br, gtx.Dp(8), th.accent)
				tw := a.tc.width(fUIBold, px, txt)
				a.tc.draw(ops, fUIBold, px, br.Min.X+(br.Dx()-tw)/2, a.uiBaseline(br.Min.Y, br.Dy()), txt, th.onAccent)
			}
		}
		handCursor(ops, tr)
	}
}

// ---- Unified Review view (Working + Branch + Commits) ----

func (a *App) drawReview(gtx layout.Context, list image.Rectangle) {
	ops := gtx.Ops
	th := a.th
	u := &a.ui
	s := &a.scm
	if a.tree.gitRoot == "" {
		a.sideEmpty(gtx, list, "Not a git repository")
		return
	}
	infoH := gtx.Dp(24)
	scopeH := gtx.Dp(28)
	info := image.Rect(list.Min.X, list.Min.Y, list.Max.X, list.Min.Y+infoH)
	scopeBar := image.Rect(list.Min.X, info.Max.Y, list.Max.X, info.Max.Y+scopeH)
	body := image.Rect(list.Min.X, scopeBar.Max.Y+gtx.Dp(2), list.Max.X, list.Max.Y)

	// Layout scope tabs: Working | Branch | Commits
	labels := [3]string{"Working", "Branch", "Commits"}
	if n := len(s.changes); n > 0 {
		labels[0] = fmt.Sprintf("Working %d", n)
	}
	if n := len(s.branchChanges); n > 0 {
		labels[1] = fmt.Sprintf("Branch %d", n)
	}
	tabW := scopeBar.Dx() / 3
	for i := 0; i < 3; i++ {
		x0 := scopeBar.Min.X + i*tabW
		x1 := x0 + tabW
		if i == 2 {
			x1 = scopeBar.Max.X
		}
		s.scopeRects[i] = image.Rect(x0, scopeBar.Min.Y, x1, scopeBar.Max.Y)
	}

	viewH := body.Dy()
	rowH := u.rowH
	commitRowH := gtx.Dp(46)

	// Keep selection in view for current mode.
	switch s.mode {
	case reviewWorking:
		if s.follow {
			s.follow = false
			top := float32(s.sel * rowH)
			if top < s.vy {
				s.vy = top
			}
			if top+float32(rowH) > s.vy+float32(viewH) {
				s.vy = top + float32(rowH) - float32(viewH)
			}
		}
	case reviewBranch:
		if s.branchFollow {
			s.branchFollow = false
			top, rh := s.branchRowTop(s.branchSel, commitRowH, rowH)
			if float32(top) < s.branchVy {
				s.branchVy = float32(top)
			}
			if float32(top+rh) > s.branchVy+float32(viewH) {
				s.branchVy = float32(top+rh) - float32(viewH)
			}
		}
	case reviewCommits:
		if s.histFollow {
			s.histFollow = false
			top, rh := s.commitRowTop(s.histSel, commitRowH, rowH)
			if float32(top) < s.histVy {
				s.histVy = float32(top)
			}
			if float32(top+rh) > s.histVy+float32(viewH) {
				s.histVy = float32(top+rh) - float32(viewH)
			}
		}
	}

	maxVy := float32(0)
	switch s.mode {
	case reviewWorking:
		maxVy = float32(max(0, len(s.rows)*rowH-viewH+rowH))
		s.vy = max(0, min(s.vy, maxVy))
	case reviewBranch:
		totalH := s.branchTotalHeight(commitRowH, rowH)
		maxVy = float32(max(0, totalH-viewH+rowH))
		s.branchVy = max(0, min(s.branchVy, maxVy))
	case reviewCommits:
		totalH := s.commitTotalHeight(commitRowH, rowH)
		maxVy = float32(max(0, totalH-viewH+rowH))
		s.histVy = max(0, min(s.histVy, maxVy))
	}

	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.tag, Kinds: pointer.Press | pointer.Move | pointer.Leave | pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		pt := image.Pt(int(e.Position.X), int(e.Position.Y))

		// Hit-test scope tabs.
		scopeHit := -1
		for i, sr := range s.scopeRects {
			if pt.In(sr) {
				scopeHit = i
			}
		}
		if e.Kind == pointer.Leave {
			s.hover = -1
			s.scopeHover = -1
			continue
		}
		s.scopeHover = scopeHit

		if e.Kind == pointer.Press && e.Buttons == pointer.ButtonPrimary && scopeHit >= 0 {
			a.focus = focusTree
			s.mode = scopeHit
			s.hover = -1
			if scopeHit == reviewCommits && !s.logLoaded || scopeHit == reviewBranch && !s.branchLoaded {
				a.refreshGit()
			}
			continue
		}

		// Hit-test body rows.
		idx := -1
		if e.Position.Y >= float32(body.Min.Y) {
			switch s.mode {
			case reviewWorking:
				i := int((e.Position.Y - float32(body.Min.Y) + s.vy) / float32(rowH))
				if i >= 0 && i < len(s.rows) {
					idx = i
				}
			case reviewBranch:
				yOff := int(e.Position.Y - float32(body.Min.Y) + s.branchVy)
				idx = s.branchRowAt(yOff, commitRowH, rowH)
			case reviewCommits:
				yOff := int(e.Position.Y - float32(body.Min.Y) + s.histVy)
				idx = s.commitRowAt(yOff, commitRowH, rowH)
			}
		}

		switch e.Kind {
		case pointer.Move:
			s.hover = idx
		case pointer.Scroll:
			dy := scrollDelta(gtx, e.Scroll).Y
			switch s.mode {
			case reviewWorking:
				s.vy = max(0, min(s.vy+dy, maxVy))
			case reviewBranch:
				s.branchVy = max(0, min(s.branchVy+dy, maxVy))
			case reviewCommits:
				s.histVy = max(0, min(s.histVy+dy, maxVy))
			}
		case pointer.Press:
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			a.focus = focusTree
			if idx < 0 {
				continue
			}
			switch s.mode {
			case reviewWorking:
				s.sel = idx
				r := s.rows[idx]
				if r.c == nil {
					s.collapsed[r.section] = !s.collapsed[r.section]
					s.rebuild()
					continue
				}
				a.openChange(r, !u.isDoubleClick(gtx.Now, "scm", idx))
			case reviewBranch:
				s.branchSel = idx
				br := s.branchRows[idx]
				switch br.kind {
				case branchRowSection:
					s.collapsed[br.title] = !s.collapsed[br.title]
					s.rebuildBranch()
				case branchRowDiffFile:
					a.openBranchChange(*br.file, !u.isDoubleClick(gtx.Now, "branch", idx))
				case branchRowCommit:
					a.toggleCommitExpand(br.commit.hash, true)
					a.openCommit(*br.commit, !u.isDoubleClick(gtx.Now, "bcommit", idx))
				case branchRowCommitFile:
					a.openCommitFile(*br.commit, *br.file, !u.isDoubleClick(gtx.Now, "bfile", idx))
				}
			case reviewCommits:
				s.histSel = idx
				cr := s.commitRows[idx]
				if cr.file == nil {
					a.toggleCommitExpand(cr.commit.hash, false)
					a.openCommit(*cr.commit, !u.isDoubleClick(gtx.Now, "hist", idx))
				} else {
					a.openCommitFile(*cr.commit, *cr.file, !u.isDoubleClick(gtx.Now, "histfile", idx))
				}
			}
		}
	}

	st := clip.Rect(list).Push(ops)
	event.Op(ops, &s.tag)

	// Branch info line
	px := gtx.Sp(12)
	x := list.Min.X + gtx.Dp(14)
	bl := a.uiBaseline(info.Min.Y, info.Dy())
	if a.branch != "" {
		x += a.tc.draw(ops, fUIBold, px, x, bl, a.branch, th.fg) + gtx.Dp(8)
	}
	if s.mode == reviewBranch && s.baseBranch != "" {
		a.tc.draw(ops, fUI, gtx.Sp(11), x, bl, "vs "+s.baseBranch, th.dim)
	} else if s.upstream {
		sync := fmt.Sprintf("↑%d ↓%d", s.ahead, s.behind)
		a.tc.draw(ops, fUI, px, x, bl, sync, th.dim)
	}

	// Scope switcher tabs
	fill(ops, image.Rect(scopeBar.Min.X+gtx.Dp(10), scopeBar.Max.Y-1, scopeBar.Max.X-gtx.Dp(10), scopeBar.Max.Y), th.border)
	spx := gtx.Sp(11)
	sbl := a.uiBaseline(scopeBar.Min.Y, scopeBar.Dy())
	for i := 0; i < 3; i++ {
		sr := s.scopeRects[i]
		handCursor(ops, sr)
		active := s.mode == i
		f := fUI
		col := th.dim
		if active {
			f = fUIBold
			col = th.fg
			fill(ops, image.Rect(sr.Min.X+gtx.Dp(6), sr.Max.Y-gtx.Dp(2), sr.Max.X-gtx.Dp(6), sr.Max.Y), th.accent)
		} else if s.scopeHover == i {
			col = th.fg
		}
		lbl := a.tc.truncate(f, spx, sr.Dx()-gtx.Dp(6), labels[i])
		lw := a.tc.width(f, spx, lbl)
		a.tc.draw(ops, f, spx, sr.Min.X+(sr.Dx()-lw)/2, sbl, lbl, col)
	}

	bs := clip.Rect(body).Push(ops)
	var activeVy *float32
	switch s.mode {
	case reviewWorking:
		activeVy = &s.vy
		a.drawWorkingList(gtx, body, rowH)
	case reviewBranch:
		activeVy = &s.branchVy
		a.drawBranchList(gtx, body, commitRowH, rowH)
	case reviewCommits:
		activeVy = &s.histVy
		a.drawCommitsList(gtx, body, commitRowH, rowH)
	}
	if maxVy > 0 && activeVy != nil {
		a.drawSideScrollbar(gtx, body, activeVy, maxVy)
	}
	bs.Pop()
	st.Pop()
}

func (a *App) drawSideScrollbar(gtx layout.Context, body image.Rectangle, vy *float32, maxVy float32) {
	ops := gtx.Ops
	s := &a.scm
	viewH := float32(body.Dy())
	if maxVy <= 0 || viewH <= 0 {
		return
	}
	contentH := maxVy + viewH
	trackW := gtx.Dp(10)
	track := image.Rect(body.Max.X-trackW, body.Min.Y, body.Max.X, body.Max.Y)
	thumbH := max(float32(gtx.Dp(24)), viewH*viewH/contentH)
	ty := float32(body.Min.Y) + *vy/maxVy*(viewH-thumbH)

	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.scrollTag, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Enter | pointer.Leave})
		if !ok {
			break
		}
		e := ev.(pointer.Event)
		switch e.Kind {
		case pointer.Enter:
			s.scrollHover = true
		case pointer.Leave:
			s.scrollHover = false
		case pointer.Press:
			if e.Buttons != pointer.ButtonPrimary {
				continue
			}
			s.scrollDrag = true
			if e.Position.Y >= ty && e.Position.Y <= ty+thumbH {
				s.scrollDragOff = e.Position.Y - ty
			} else {
				s.scrollDragOff = thumbH / 2
			}
			fallthrough
		case pointer.Drag:
			if s.scrollDrag && viewH > thumbH {
				p := (e.Position.Y - s.scrollDragOff - float32(body.Min.Y)) / (viewH - thumbH)
				*vy = max(0, min(maxVy, p*maxVy))
				ty = float32(body.Min.Y) + *vy/maxVy*(viewH-thumbH)
			}
		case pointer.Release, pointer.Cancel:
			s.scrollDrag = false
		}
	}

	alpha := uint8(0x38)
	if s.scrollDrag {
		alpha = 0x88
	} else if s.scrollHover {
		alpha = 0x60
	}
	thumb := image.Rect(track.Min.X+gtx.Dp(2), int(ty)+gtx.Dp(1), track.Max.X-gtx.Dp(2), int(ty+thumbH)-gtx.Dp(1))
	rrect(ops, thumb, gtx.Dp(3), withA(a.th.fg, alpha))
	ts := clip.Rect(track).Push(ops)
	pointer.CursorDefault.Add(ops)
	event.Op(ops, &s.scrollTag)
	ts.Pop()
}

func (a *App) drawWorkingList(gtx layout.Context, body image.Rectangle, rowH int) {
	ops := gtx.Ops
	th := a.th
	u := &a.ui
	s := &a.scm
	if len(s.rows) == 0 {
		a.tc.draw(ops, fUI, u.uiPx, body.Min.X+gtx.Dp(14), a.uiBaseline(body.Min.Y+gtx.Dp(4), rowH), "No working tree changes.", th.dim)
		return
	}
	first := int(s.vy) / rowH
	for i := first; i < len(s.rows); i++ {
		y := body.Min.Y + i*rowH - int(s.vy)
		if y > body.Max.Y {
			break
		}
		r := s.rows[i]
		row := image.Rect(body.Min.X, y, body.Max.X, y+rowH)
		switch {
		case i == s.sel && a.focus == focusTree:
			rowBg(gtx, row, th.sideSel)
		case i == s.hover:
			rowBg(gtx, row, th.hover)
		}
		handCursor(ops, row)
		bl := a.uiBaseline(y, rowH)
		if r.c == nil {
			chevron(ops, body.Min.X+gtx.Dp(16), y+rowH/2, gtx.Dp(7), !s.collapsed[r.section], float32(gtx.Dp(1.3)), th.dim)
			a.tc.draw(ops, fUIBold, gtx.Sp(11), body.Min.X+gtx.Dp(28), bl, strings.ToUpper(r.section), th.dim)
			cnt := fmt.Sprint(r.count)
			cw := a.tc.width(fUIBold, gtx.Sp(11), cnt)
			a.tc.draw(ops, fUIBold, gtx.Sp(11), body.Max.X-gtx.Dp(14)-cw, bl, cnt, th.dim)
			continue
		}
		a.drawChangeFileRow(gtx, row, y, rowH, gtx.Dp(28), r.c.path, r.c.letter(r.section))
	}
}

func (a *App) drawBranchList(gtx layout.Context, body image.Rectangle, commitRowH, fileRowH int) {
	ops := gtx.Ops
	th := a.th
	u := &a.ui
	s := &a.scm
	if len(s.branchRows) == 0 {
		msg := "No commits yet."
		if !s.branchLoaded {
			msg = "Loading branch tree…"
		}
		a.tc.draw(ops, fUI, u.uiPx, body.Min.X+gtx.Dp(14), a.uiBaseline(body.Min.Y+gtx.Dp(4), fileRowH), msg, th.dim)
		return
	}
	laneStep := gtx.Dp(12)
	strokeW := float32(max(1, gtx.Dp(1.5)))
	xBase := body.Min.X + gtx.Dp(16)
	y := body.Min.Y - int(s.branchVy)

	for i, br := range s.branchRows {
		rh := fileRowH
		if br.kind == branchRowCommit {
			rh = commitRowH
		}
		if y+rh < body.Min.Y {
			y += rh
			continue
		}
		if y > body.Max.Y {
			break
		}
		row := image.Rect(body.Min.X, y, body.Max.X, y+rh)
		if br.kind != branchRowGraphHeader {
			switch {
			case i == s.branchSel && a.focus == focusTree:
				rowBg(gtx, row, th.sideSel)
			case i == s.hover:
				rowBg(gtx, row, th.hover)
			}
			handCursor(ops, row)
		}

		switch br.kind {
		case branchRowSection:
			bl := a.uiBaseline(y, rh)
			chevron(ops, body.Min.X+gtx.Dp(16), y+rh/2, gtx.Dp(7), !s.collapsed[br.title], float32(gtx.Dp(1.3)), th.dim)
			a.tc.draw(ops, fUIBold, gtx.Sp(11), body.Min.X+gtx.Dp(28), bl, strings.ToUpper(br.title), th.dim)
			cnt := fmt.Sprint(br.count)
			cw := a.tc.width(fUIBold, gtx.Sp(11), cnt)
			a.tc.draw(ops, fUIBold, gtx.Sp(11), body.Max.X-gtx.Dp(14)-cw, bl, cnt, th.dim)
		case branchRowDiffFile:
			a.drawChangeFileRow(gtx, row, y, rh, gtx.Dp(28), br.file.path, br.file.x)
		case branchRowGraphHeader:
			bl := a.uiBaseline(y, rh)
			a.tc.draw(ops, fUIBold, gtx.Sp(11), body.Min.X+gtx.Dp(14), bl, strings.ToUpper(br.title), th.dim)
		case branchRowCommitFile:
			drawGraphPassThrough(ops, th, xBase, y, y+rh, laneStep, strokeW, br.lanes)
			pad := gtx.Dp(20) + min(4, len(br.lanes))*laneStep
			a.drawChangeFileRow(gtx, row, y, rh, pad, br.file.path, br.file.x)
		case branchRowCommit:
			n := *br.node
			c := *br.commit
			drawGraphNode(ops, th, xBase, y, y+gtx.Dp(18), y+rh, laneStep, strokeW, n, c.hash == s.head)
			cols := min(6, max(1, n.maxCols))
			tx := xBase + (cols-1)*laneStep + gtx.Dp(12)
			avail := body.Max.X - tx - gtx.Dp(10)

			// Draw branch/tag ref pills inline before subject.
			px := gtx.Sp(10)
			curX := tx
			for _, ref := range c.refs {
				if avail-(curX-tx) < gtx.Dp(54) {
					break
				}
				lbl := a.tc.truncate(fUIBold, px, gtx.Dp(96), ref.name)
				lw := a.tc.width(fUIBold, px, lbl)
				pw := lw + gtx.Dp(8)
				pr := image.Rect(curX, y+gtx.Dp(7), curX+pw, y+gtx.Dp(22))
				pillBg := mixC(th.sidebar, th.accent, 0.22)
				pillFg := th.accent
				switch ref.kind {
				case 'H':
					pillBg = th.accent
					pillFg = th.onAccent
				case 'B':
					pillBg = mixC(th.sidebar, th.gitNew, 0.22)
					pillFg = th.gitNew
				case 'T':
					pillBg = mixC(th.sidebar, th.orange, 0.22)
					pillFg = th.orange
				case 'R':
					pillBg = mixC(th.sidebar, th.dim, 0.20)
					pillFg = th.dim
				}
				rrect(ops, pr, gtx.Dp(4), pillBg)
				a.tc.draw(ops, fUIBold, px, curX+gtx.Dp(4), a.uiBaseline(pr.Min.Y, pr.Dy()), lbl, pillFg)
				curX += pw + gtx.Dp(5)
			}

			subAvail := body.Max.X - curX - gtx.Dp(10)
			if subAvail > gtx.Dp(24) {
				a.tc.draw(ops, fUI, u.uiPx, curX, y+gtx.Dp(19), a.tc.truncate(fUI, u.uiPx, subAvail, c.subject), th.fg)
			}
			meta := c.short + "  " + c.author + "  " + relTime(c.when)
			if n.merge {
				meta = c.short + "  merge  " + relTime(c.when)
			}
			if c.hash == s.expandedBranch {
				if fs, ok := s.commitFiles[c.hash]; ok {
					meta = fmt.Sprintf("%s  %d files  %s", c.short, len(fs), relTime(c.when))
				} else if s.commitLoading[c.hash] {
					meta = c.short + "  loading files…"
				}
			}
			a.tc.draw(ops, fUI, gtx.Sp(11), tx, y+gtx.Dp(37), a.tc.truncate(fUI, gtx.Sp(11), avail, meta), th.dim)
		}
		y += rh
	}
}

func (a *App) drawCommitsList(gtx layout.Context, body image.Rectangle, commitRowH, fileRowH int) {
	ops := gtx.Ops
	th := a.th
	u := &a.ui
	s := &a.scm
	if len(s.commitRows) == 0 {
		msg := "No commits yet"
		if !s.logLoaded {
			msg = "Loading history…"
		}
		a.tc.draw(ops, fUI, u.uiPx, body.Min.X+gtx.Dp(14), a.uiBaseline(body.Min.Y+gtx.Dp(4), u.rowH), msg, th.dim)
		return
	}
	y := body.Min.Y - int(s.histVy)
	for i, cr := range s.commitRows {
		rh := commitRowH
		if cr.file != nil {
			rh = fileRowH
		}
		if y+rh < body.Min.Y {
			y += rh
			continue
		}
		if y > body.Max.Y {
			break
		}
		row := image.Rect(body.Min.X, y, body.Max.X, y+rh)
		switch {
		case i == s.histSel && a.focus == focusTree:
			rowBg(gtx, row, th.sideSel)
		case i == s.hover:
			rowBg(gtx, row, th.hover)
		}
		handCursor(ops, row)

		if cr.file != nil {
			// Indented file row under expanded commit.
			lx := body.Min.X + gtx.Dp(18)
			fill(ops, image.Rect(lx, y, lx+1, y+rh), mixC(th.sidebar, th.fg, 0.22))
			a.drawChangeFileRow(gtx, row, y, rh, gtx.Dp(32), cr.file.path, cr.file.x)
			y += rh
			continue
		}

		c := *cr.commit
		lx := body.Min.X + gtx.Dp(18)
		line := mixC(th.sidebar, th.fg, 0.28)
		if i > 0 {
			fill(ops, image.Rect(lx, y, lx+1, y+gtx.Dp(15)), line)
		}
		if i < len(s.commitRows)-1 {
			fill(ops, image.Rect(lx, y+gtx.Dp(23), lx+1, y+rh), line)
		}
		dc := th.dim
		if c.hash == s.head {
			dc = th.accent
		}
		strokeRRect(ops, image.Rect(lx-gtx.Dp(4), y+gtx.Dp(15), lx+gtx.Dp(5), y+gtx.Dp(24)), gtx.Dp(5), float32(gtx.Dp(1.5)), dc)
		tx := lx + gtx.Dp(14)
		avail := body.Max.X - tx - gtx.Dp(10)
		a.tc.draw(ops, fUI, u.uiPx, tx, y+gtx.Dp(20), a.tc.truncate(fUI, u.uiPx, avail, c.subject), th.fg)
		meta := c.short + "  " + c.author + "  " + relTime(c.when)
		if c.hash == s.expandedCommit {
			if fs, ok := s.commitFiles[c.hash]; ok {
				meta = fmt.Sprintf("%s  %d files  %s", c.short, len(fs), relTime(c.when))
			} else if s.commitLoading[c.hash] {
				meta = c.short + "  loading files…"
			}
		}
		a.tc.draw(ops, fUI, gtx.Sp(11), tx, y+gtx.Dp(37), a.tc.truncate(fUI, gtx.Sp(11), avail, meta), th.dim)
		y += rh
	}
}

func (a *App) drawChangeFileRow(gtx layout.Context, row image.Rectangle, y, rowH, padLeft int, path string, letter byte) {
	ops := gtx.Ops
	th := a.th
	u := &a.ui
	bl := a.uiBaseline(y, rowH)
	col := th.gitMod
	switch letter {
	case 'A', 'U', '?':
		col = th.gitNew
	case 'D', '!':
		col = th.gitDel
	}
	name, dir := splitDir(path)
	tx := row.Min.X + padLeft
	lw := a.tc.width(fUIBold, gtx.Sp(11), string(letter))
	avail := row.Max.X - tx - gtx.Dp(24) - lw
	nameF := fUI
	if letter == 'D' {
		nameF = fUIItalic
	}
	nm := a.tc.truncate(nameF, u.uiPx, avail, name)
	nw := a.tc.draw(ops, nameF, u.uiPx, tx, bl, nm, th.fg)
	tx += nw
	if dir != "." && avail-nw > gtx.Dp(30) {
		d := a.tc.truncateLeft(fUI, gtx.Sp(11), avail-nw-gtx.Dp(8), dir)
		a.tc.draw(ops, fUI, gtx.Sp(11), tx+gtx.Dp(8), bl, d, th.dim)
	}
	a.tc.draw(ops, fUIBold, gtx.Sp(11), row.Max.X-gtx.Dp(14)-lw, bl, string(letter), col)
}

func (s *scmState) branchTotalHeight(commitH, fileH int) int {
	h := 0
	for _, br := range s.branchRows {
		if br.kind == branchRowCommit {
			h += commitH
		} else {
			h += fileH
		}
	}
	return h
}

func (s *scmState) branchRowTop(idx, commitH, fileH int) (int, int) {
	y := 0
	for i, br := range s.branchRows {
		rh := fileH
		if br.kind == branchRowCommit {
			rh = commitH
		}
		if i == idx {
			return y, rh
		}
		y += rh
	}
	return y, fileH
}

func (s *scmState) branchRowAt(yOff, commitH, fileH int) int {
	if yOff < 0 {
		return -1
	}
	y := 0
	for i, br := range s.branchRows {
		rh := fileH
		if br.kind == branchRowCommit {
			rh = commitH
		}
		if yOff < y+rh {
			return i
		}
		y += rh
	}
	return -1
}

func (s *scmState) commitTotalHeight(commitH, fileH int) int {
	h := 0
	for _, cr := range s.commitRows {
		if cr.file != nil {
			h += fileH
		} else {
			h += commitH
		}
	}
	return h
}

func (s *scmState) commitRowTop(idx, commitH, fileH int) (int, int) {
	y := 0
	for i, cr := range s.commitRows {
		rh := commitH
		if cr.file != nil {
			rh = fileH
		}
		if i == idx {
			return y, rh
		}
		y += rh
	}
	return y, commitH
}

func (s *scmState) commitRowAt(yOff, commitH, fileH int) int {
	if yOff < 0 {
		return -1
	}
	y := 0
	for i, cr := range s.commitRows {
		rh := commitH
		if cr.file != nil {
			rh = fileH
		}
		if yOff < y+rh {
			return i
		}
		y += rh
	}
	return -1
}

func (a *App) sideEmpty(gtx layout.Context, list image.Rectangle, msg string) {
	a.tc.draw(gtx.Ops, fUI, a.ui.uiPx, list.Min.X+gtx.Dp(14), a.uiBaseline(list.Min.Y+gtx.Dp(4), a.ui.rowH), msg, a.th.dim)
}

// ---- keyboard ----

func (a *App) scmKey(e key.Event) {
	s := &a.scm
	// Left/Right switches between Working / Branch / Commits scopes.
	if e.Name == key.NameLeftArrow {
		s.mode = (s.mode + 2) % 3
		if s.mode == reviewCommits && !s.logLoaded || s.mode == reviewBranch && !s.branchLoaded {
			a.refreshGit()
		}
		return
	}
	if e.Name == key.NameRightArrow {
		s.mode = (s.mode + 1) % 3
		if s.mode == reviewCommits && !s.logLoaded || s.mode == reviewBranch && !s.branchLoaded {
			a.refreshGit()
		}
		return
	}

	switch s.mode {
	case reviewCommits:
		n := len(s.commitRows)
		switch e.Name {
		case key.NameUpArrow:
			s.histSel = max(0, s.histSel-1)
		case key.NameDownArrow:
			s.histSel = max(0, min(n-1, s.histSel+1))
		case key.NamePageUp:
			s.histSel = max(0, s.histSel-10)
		case key.NamePageDown:
			s.histSel = max(0, min(n-1, s.histSel+10))
		case key.NameReturn, key.NameEnter, key.NameSpace:
			if s.histSel < n {
				cr := s.commitRows[s.histSel]
				preview := e.Name == key.NameSpace
				if cr.file == nil {
					a.toggleCommitExpand(cr.commit.hash, false)
					a.openCommit(*cr.commit, preview)
				} else {
					a.openCommitFile(*cr.commit, *cr.file, preview)
				}
				if preview {
					a.focus = focusTree
				}
			}
		case key.NameEscape:
			if a.buf() != nil {
				a.focus = focusEditor
			}
		}
		s.histFollow = true
		return

	case reviewBranch:
		n := len(s.branchRows)
		switch e.Name {
		case key.NameUpArrow:
			s.branchSel = max(0, s.branchSel-1)
		case key.NameDownArrow:
			s.branchSel = max(0, min(n-1, s.branchSel+1))
		case key.NamePageUp:
			s.branchSel = max(0, s.branchSel-10)
		case key.NamePageDown:
			s.branchSel = max(0, min(n-1, s.branchSel+10))
		case key.NameReturn, key.NameEnter, key.NameSpace:
			if s.branchSel < n {
				br := s.branchRows[s.branchSel]
				preview := e.Name == key.NameSpace
				switch br.kind {
				case branchRowSection:
					s.collapsed[br.title] = !s.collapsed[br.title]
					s.rebuildBranch()
				case branchRowDiffFile:
					a.openBranchChange(*br.file, preview)
				case branchRowCommit:
					a.toggleCommitExpand(br.commit.hash, true)
					a.openCommit(*br.commit, preview)
				case branchRowCommitFile:
					a.openCommitFile(*br.commit, *br.file, preview)
				}
				if preview {
					a.focus = focusTree
				}
			}
		case key.NameEscape:
			if a.buf() != nil {
				a.focus = focusEditor
			}
		}
		s.branchFollow = true
		return
	}

	n := len(s.rows)
	switch e.Name {
	case key.NameUpArrow:
		s.sel = max(0, s.sel-1)
	case key.NameDownArrow:
		s.sel = max(0, min(n-1, s.sel+1))
	case key.NameReturn, key.NameEnter, key.NameSpace:
		if s.sel < n {
			r := s.rows[s.sel]
			if r.c == nil {
				s.collapsed[r.section] = !s.collapsed[r.section]
				s.rebuild()
			} else {
				a.openChange(r, e.Name == key.NameSpace)
				if e.Name == key.NameSpace {
					a.focus = focusTree
				}
			}
		}
	case key.NameEscape:
		if a.buf() != nil {
			a.focus = focusEditor
		}
	}
	s.follow = true
}
