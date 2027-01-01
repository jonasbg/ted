package main

import (
	"context"
	"fmt"
	"image"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
)

type focusArea int

const (
	focusEditor focusArea = iota
	focusTree
	focusFind
)

// Background results, delivered to the UI goroutine through App.post.
type tickEvent struct{}
type filesEvent struct{ files []string }
type gitEvent struct{ s gitSnapshot }
type grepEvent struct {
	gen       int
	hits      []grepHit
	truncated bool
}
type openEvent struct{ targets []target }

type target struct {
	path      string
	line, col int
}

type App struct {
	w     *app.Window
	th    *Theme
	tc    *textCache
	root  string
	tree  *Tree
	title string

	bufs   []*Buffer
	active int
	focus  focusArea

	showSidebar bool
	sidebarDp   float32
	fontSp      float32

	msg     string
	msgErr  bool
	msgTime time.Time

	overlay *Overlay
	find    *FindBar
	job     *findJob
	findBuf *Buffer
	findVer int
	lastQ   []rune // last search, for find-next and match highlights

	closedTabs []target // recently closed files, for Cmd/Ctrl+Shift+T

	mu         sync.Mutex
	pending    []any
	done       chan struct{}
	stopOnce   sync.Once
	listener   net.Listener
	focusedA   bool // atomic-like mirror of focused under mu for ticker/Wayland gating
	seenFocusA bool // true once the first ConfigEvent has reported focus state

	files           []string
	filesLoading    bool
	treeLoading     bool
	searchScope     searchScope // Cmd+K scope last chosen with Tab
	lastGitRefresh  time.Time
	gitBusy         bool
	gitAgain        bool // a refresh was asked for while one ran; rerun when it lands
	branch          string
	tickN           int
	sessionSig      string
	sessionBackings map[string]bool
	sessionSeq      uint64     // last session snapshot taken (UI goroutine)
	sessionMu       sync.Mutex // serializes session file writes
	sessionDone     uint64     // newest snapshot written, under sessionMu

	lineCopy    string
	pasteTarget focusArea
	follow      bool // scroll the caret into view on the next frame
	focused     bool // window has OS focus
	blinkStart  time.Time
	keyTag      int // focus target for all keyboard input
	imeSel      key.Range
	imeSnippet  key.Snippet

	noSession bool
	socket    string

	settingDefaults bool
	mm              minimapState

	omarchy    *omarchyTheme // set when following the Omarchy desktop theme
	themeFixed bool          // --theme or TED_THEME was given

	scrollAt      time.Time // last time the editor view scrolled
	lastVy        float32
	lastVx        float32
	lastScrollBuf *Buffer
	scroll        scrollPhysics

	sideView int // sideFiles or sideReview
	scm      scmState

	// welcome screen state (recent folders & files + hover/click hit targets)
	recentFolders []string
	recentFiles   []string
	recentsLoaded bool
	recentsBusy   bool
	welcomeTag    int
	welcomeHover  string
	welcomeHits   []welcomeHit

	nativeView     uintptr // NSView on macOS, for title bar styling
	nativeTitlebar bool    // keep the standard title bar
	lastSize       [2]int

	ui uiState

	// web content for Markdown previews (link cards, remote images)
	noWeb   bool
	noWrap  bool // Markdown and text files scroll sideways instead of wrapping
	mdOpen  bool // Markdown files open in the preview
	og      map[string]*ogCard
	webImgs map[string]*webImage
	webVer  int
}

func newApp(w *app.Window, root string, th *Theme, fontSp float32) *App {
	return newAppWithFonts(w, root, th, fontSp, faceFonts)
}

func newAppWithFonts(w *app.Window, root string, th *Theme, fontSp float32, fonts [nFaces]font.Font) *App {
	a := &App{w: w, th: th, root: root, showSidebar: root != "", sidebarDp: 250, fontSp: fontSp, follow: true, mdOpen: true, done: make(chan struct{})}
	a.tc = newTextCacheWithFonts(fonts, func() {
		if a.w != nil {
			a.w.Invalidate()
		}
	})
	a.tree = newTree(root)
	if root != "" {
		a.tree.gitRoot = gitToplevel(root)
	}
	a.blinkStart = time.Now()
	a.ui.hoverTab, a.ui.hoverRow = -1, -1
	a.scm.hover, a.scm.tabHover = -1, -1
	return a
}

// stop tears down background goroutines and the IPC socket when a window closes.
func (a *App) stop() {
	a.stopOnce.Do(func() {
		a.cancelFind()
		if a.done != nil {
			close(a.done)
		}
		a.mu.Lock()
		l := a.listener
		sock := a.socket
		a.listener = nil
		a.socket = ""
		a.mu.Unlock()
		if l != nil {
			l.Close()
		}
		if sock != "" {
			os.Remove(sock)
		}
	})
}

func (a *App) post(v any) {
	a.mu.Lock()
	a.pending = append(a.pending, v)
	// On Wayland (Hyprland/Omarchy), invalidating an occluded/unfocused window
	// repeatedly exhausts the EGL swapchain (unreleased buffers) and blocks
	// eglSwapBuffers, preventing Gio from answering xdg_wm_base.ping and
	// triggering "app is not responding" notifications. Queue events quietly
	// while unfocused and flush them on focus return (except openEvent, which
	// explicitly raises the window).
	_, isOpen := v.(openEvent)
	shouldInvalidate := isOpen || !a.seenFocusA || a.focusedA
	a.mu.Unlock()
	if shouldInvalidate && a.w != nil {
		a.w.Invalidate()
	}
}

func (a *App) buf() *Buffer {
	if a.active >= 0 && a.active < len(a.bufs) {
		return a.bufs[a.active]
	}
	return nil
}

func (a *App) setMsg(format string, args ...any) {
	a.msg = fmt.Sprintf(format, args...)
	a.msgErr = false
	a.msgTime = time.Now()
}

func (a *App) setErr(format string, args ...any) {
	a.setMsg(format, args...)
	a.msgErr = true
}

func (a *App) rel(p string) string {
	if p == "" {
		return "untitled"
	}
	if r, err := filepath.Rel(a.root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}

func (a *App) abs(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(a.root, p)
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	return filepath.Clean(p)
}

// ---- opening and closing files ----

// openFile opens path in a permanent tab.
func (a *App) openFile(path string, line, col int) bool {
	return a.open(path, line, col, false)
}

// openPreview opens path in the preview tab (shown in italics), which is
// reused by the next preview unless it gets pinned, VS Code style.
func (a *App) openPreview(path string, line, col int) bool {
	return a.open(path, line, col, true)
}

func (a *App) open(path string, line, col int, preview bool) bool {
	path = a.abs(expandHome(path))
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		return a.openFolder(path)
	}
	for i, b := range a.bufs {
		if b.path == path {
			if !preview {
				b.preview = false
			}
			a.active = i
			a.focus = focusEditor
			if line > 0 {
				b.diskLines()
				a.gotoPos(b, line, col)
			}
			a.tree.reveal(path)
			return true
		}
	}
	var b *Buffer
	var err error
	if isImagePath(path) {
		b, err = loadImageBuffer(path)
	} else {
		b, err = loadBuffer(path)
	}
	if err != nil {
		if err == errBinary {
			a.setErr("%s is a binary file", a.rel(path))
		} else {
			a.setErr("Can't open %s: %v", a.rel(path), err)
		}
		return false
	}
	_, statErr := os.Stat(path)
	if os.IsNotExist(statErr) {
		a.setMsg("New file: %s (created when you save)", a.rel(path))
	}
	b.preview = preview
	if b.large == nil && a.mdOpen && line <= 0 && isMarkdown(b) && statErr == nil && len(b.text()) > 0 {
		b.md = &mdState{on: true, hoverLink: -1, sync: -1}
	}
	a.placeBuffer(b, preview)
	a.focus = focusEditor
	b.resolveLexer()
	if b.large == nil && b.hl.lexer != nil && b.lineCount() < 20000 {
		// highlight small files before the first paint to avoid a flash
		if t := b.text(); len(t) < 128<<10 {
			b.hl.spans = computeSpans(b.hl.lexer, a.th, t)
			b.hl.version = b.version
		}
	}
	if line > 0 {
		b.diskLines()
		a.gotoPos(b, line, col)
	}
	a.tree.reveal(path)
	a.refreshGutter(b)
	a.follow = true
	return true
}

// placeBuffer adds b as a tab: into the reusable preview slot, over a
// pristine untitled buffer, or at the end.
func (a *App) placeBuffer(b *Buffer, preview bool) {
	pi := -1
	if preview {
		for i, x := range a.bufs {
			if x.preview && !x.dirty() {
				pi = i
				break
			}
		}
	}
	cb := a.buf()
	switch {
	case pi >= 0:
		a.bufs[pi] = b
		a.active = pi
	case cb != nil && cb.path == "" && cb.virtualKey == "" && !cb.dirty() && cb.lineCount() == 1 && len(cb.line(0)) == 0:
		a.bufs[a.active] = b
	default:
		a.bufs = append(a.bufs, b)
		a.active = len(a.bufs) - 1
	}
}

func (a *App) gotoPos(b *Buffer, line, col int) {
	if b.md != nil {
		b.md.on = false // a jump to a line means the source
	}
	b.cur = b.clamp(Pos{line - 1, max(col-1, 0)})
	b.selecting = false
	b.wantCol = -1
	b.centerOnCursor = true
	a.follow = true
}

func (a *App) newUntitled() {
	b := newBuffer("")
	// lowest number not already used by an open untitled tab
	used := map[int]bool{}
	for _, x := range a.bufs {
		if x.path == "" {
			used[x.untitledN] = true
		}
	}
	for b.untitledN = 1; used[b.untitledN]; b.untitledN++ {
	}
	a.bufs = append(a.bufs, b)
	a.active = len(a.bufs) - 1
	a.focus = focusEditor
}

func (a *App) closeBuffer(i int) {
	if i < 0 || i >= len(a.bufs) {
		return
	}
	if b := a.bufs[i]; b.path != "" {
		a.closedTabs = append(a.closedTabs, target{path: b.path, line: b.cur.L + 1, col: b.cur.C + 1})
		if len(a.closedTabs) > 20 {
			a.closedTabs = a.closedTabs[len(a.closedTabs)-20:]
		}
	}
	a.cancelFind()
	a.bufs = slices.Delete(a.bufs, i, i+1)
	if a.active >= len(a.bufs) {
		a.active = len(a.bufs) - 1
	} else if a.active > i {
		a.active--
	}
	if len(a.bufs) == 0 {
		if a.root != "" {
			a.focus = focusTree
		}
		a.find = nil
	}
	a.saveSessionIfChanged()
}

func (a *App) reopenClosedTab() {
	for len(a.closedTabs) > 0 {
		t := a.closedTabs[len(a.closedTabs)-1]
		a.closedTabs = a.closedTabs[:len(a.closedTabs)-1]
		if _, err := os.Stat(t.path); err != nil {
			continue
		}
		if a.openFile(t.path, t.line, t.col) {
			return
		}
	}
	a.setMsg("No recently closed tabs")
}

func (a *App) saveBufferAs(b *Buffer) {
	if b == nil || b.readOnly {
		if b != nil {
			a.setMsg("%s is a read-only view", b.name())
		}
		return
	}
	initial := ""
	if b.path != "" {
		initial = a.rel(b.path)
	} else if a.showSidebar {
		if d := a.rel(a.targetDir(a.tree.selected())); d != "." {
			initial = d + "/"
		}
	}
	a.prompt("Save "+b.name()+" as", initial, true, func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || strings.HasSuffix(s, "/") {
			return
		}
		p := a.abs(s)
		commit := func() {
			b.path = p
			b.untitledN = 0
			b.modTime = time.Time{}
			b.size = 0
			b.conflict = false
			b.diskGone = false
			b.hl.resolved = false
			b.hl.lexer = nil
			b.hl.version = -1
			b.csv = nil
			b.resolveLexer()
			a.saveBuffer(b, nil)
			a.tree.reveal(p)
			a.loadFiles()
		}
		if p != b.path {
			if _, err := os.Stat(p); err == nil {
				a.confirm(fmt.Sprintf("%s already exists. Replace it?", a.rel(p)), []button{
					{"Replace", 'r', commit},
					{"Cancel", 'c', func() {}},
				})
				return
			}
		}
		commit()
	})
}

func (a *App) requestClose(i int) {
	if i < 0 || i >= len(a.bufs) {
		return
	}
	b := a.bufs[i]
	if !b.dirty() {
		a.closeBuffer(i)
		return
	}
	a.active = i
	a.confirm(fmt.Sprintf("Save changes to %s before closing?", b.name()), []button{
		{"Save", 's', func() { a.saveBuffer(b, func() { a.closeBuffer(a.indexOf(b)) }) }},
		{"Don't Save", 'd', func() { a.closeBuffer(a.indexOf(b)) }},
		{"Cancel", 'c', func() {}},
	})
}

func (a *App) indexOf(b *Buffer) int {
	for i, x := range a.bufs {
		if x == b {
			return i
		}
	}
	return -1
}

func (a *App) saveBuffer(b *Buffer, then func()) {
	if b.readOnly {
		a.setMsg("%s is a read-only view", b.name())
		return
	}
	if b.path == "" {
		dir := ""
		if a.showSidebar {
			if d := a.rel(a.targetDir(a.tree.selected())); d != "." {
				dir = d + "/"
			}
		}
		a.prompt("Save "+b.name()+" as", dir, true, func(s string) {
			s = strings.TrimSpace(s)
			if s == "" || strings.HasSuffix(s, "/") {
				return
			}
			p := a.abs(s)
			commit := func() {
				b.path = p
				b.untitledN = 0
				b.hl.resolved = false
				b.hl.lexer = nil
				b.hl.version = -1
				b.resolveLexer()
				a.saveBuffer(b, then)
				a.tree.reveal(p)
				a.loadFiles()
			}
			if _, err := os.Stat(p); err == nil {
				a.confirm(fmt.Sprintf("%s already exists. Replace it?", a.rel(p)), []button{
					{"Replace", 'r', commit},
					{"Cancel", 'c', func() {}},
				})
				return
			}
			commit()
		})
		return
	}
	if st, err := os.Stat(b.path); err == nil && !b.modTime.IsZero() && (!st.ModTime().Equal(b.modTime) || st.Size() != b.size) {
		b.conflict = true
	}
	if b.conflict {
		a.confirm(fmt.Sprintf("%s changed on disk since you opened it.", b.name()), []button{
			{"Overwrite", 'o', func() { b.conflict = false; a.saveBuffer(b, then) }},
			{"Load Disk Version", 'l', func() { a.reload(b) }},
			{"Cancel", 'c', func() {}},
		})
		return
	}
	decoded := len(b.b64) > 0
	if err := b.save(); err != nil {
		a.setErr("Save failed: %v", err)
		return
	}
	if decoded {
		a.setMsg("Saved %s (decoded base64 was encoded again first)", a.rel(b.path))
	} else {
		a.setMsg("Saved %s", a.rel(b.path))
	}
	a.tree.refresh()
	a.refreshGit()
	if then != nil {
		then()
	}
}

func (a *App) reload(b *Buffer) {
	if b.path == "" {
		return
	}
	if err := b.reloadFromDisk(); err != nil {
		a.setErr("Reload failed: %v", err)
		return
	}
	a.setMsg("Reloaded %s from disk (undo restores your version)", b.name())
}

func (a *App) quit() {
	if a.noSession {
		dirty := 0
		for _, b := range a.bufs {
			if b.dirty() {
				dirty++
			}
		}
		if dirty > 0 {
			a.confirm(fmt.Sprintf("Discard unsaved changes in %d file(s)?", dirty), []button{
				{"Discard & Quit", 'd', func() {
					if a.w != nil {
						a.w.Perform(system.ActionClose)
					}
				}},
				{"Cancel", 'c', func() {}},
			})
			return
		}
	}
	if !a.saveSession() {
		return
	}
	if a.w != nil {
		a.w.Perform(system.ActionClose)
	}
}

// ---- background work ----

func (a *App) scheduleHighlight(b *Buffer, visibleLines int) {
	if b == nil {
		return
	}
	if b.diffView {
		h := b.hl
		if h.running || h.version == b.version {
			return
		}
		lines := slices.Clone(b.lines)
		meta := b.diffMeta
		h.running = true
		ver, th := b.version, a.th
		go func() {
			a.post(hlResult{th, b, ver, 0, false, computeDiffSpans(th, lines, meta)})
		}()
		return
	}
	b.resolveLexer()
	h := b.hl
	if h.lexer == nil || h.running {
		return
	}
	size := 0
	if b.large != nil {
		size = fullHighlightBytes + 1
	}
	for _, l := range b.lines {
		size += len(l) + 1
		if size > fullHighlightBytes {
			break
		}
	}
	windowed := size > fullHighlightBytes
	if !windowed && h.version == b.version && !h.windowed {
		return
	}
	from, to := 0, b.lineCount()
	if windowed {
		top, bot := b.scrollY, min(b.lineCount(), b.scrollY+visibleLines+1)
		if h.version == b.version && h.windowed && top >= h.from && bot <= h.from+len(h.spans) {
			return
		}
		from = max(0, top-hlWindowMargin)
		to = min(b.lineCount(), bot+hlWindowMargin)
	}
	// Line slices are immutable once created, so cloning only the slice headers
	// lets text serialization happen off the UI goroutine.
	lines := slices.Clone(b.lineRange(from, to))
	h.running = true
	ver, lexer, th := b.version, h.lexer, a.th
	go func() {
		text := textOf(lines)
		a.post(hlResult{th, b, ver, from, windowed, computeSpans(lexer, th, text)})
	}()
}

func (a *App) loadFiles() {
	if a.root == "" || a.filesLoading {
		return
	}
	a.filesLoading = true
	root := a.root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		a.post(filesEvent{listFiles(ctx, root)})
	}()
}

func (a *App) gitPollInterval() time.Duration {
	if a.focused && a.showSidebar && a.sideView == sideReview {
		return 2 * time.Second
	}
	return 15 * time.Second
}

func (a *App) refreshGit() {
	if a.tree.gitRoot == "" {
		return
	}
	if a.gitBusy {
		// The running snapshot may predate the change that asked for this one.
		a.gitAgain = true
		return
	}
	a.gitBusy = true
	a.lastGitRefresh = time.Now()
	root := a.tree.gitRoot
	prev := a.scm.head
	wantLog := (!a.scm.logLoaded || !a.scm.branchLoaded) && a.sideView == sideReview
	go func() { a.post(gitEvent{gitSnapshotFor(root, prev, wantLog)}) }()
}

// refreshActiveGutter refreshes per-line git change markers for the active file.
func (a *App) refreshActiveGutter() {
	if b := a.buf(); b != nil {
		a.refreshGutter(b)
	}
}

func (a *App) refreshGutter(b *Buffer) {
	if b == nil || b.path == "" || b.diffView || b.image != nil || a.tree.gitRoot == "" {
		return
	}
	if b.gitGutter == nil {
		b.gitGutter = &gitGutter{version: -1}
	}
	g := b.gitGutter
	if g.running {
		return
	}
	g.running = true
	root, path, ver, head := a.tree.gitRoot, b.path, b.version, a.scm.head
	untracked := a.tree.git[path] == '?'
	lineCount := b.lineCount()
	go func() {
		var marks map[int]byte
		var hunks []int
		if untracked && lineCount > 0 && lineCount <= 10000 {
			marks = make(map[int]byte, lineCount)
			for i := 0; i < lineCount; i++ {
				marks[i] = 'A'
			}
			hunks = []int{0}
		} else {
			marks, hunks = gitFileLineChanges(root, path)
		}
		a.post(func() {
			g.running = false
			g.marks = marks
			g.hunks = hunks
			g.version = ver
			g.head = head
			g.gen++
		})
	}()
}

// checkDisk notices files changed by other programs (AI agents, git, ...).
func (a *App) checkDisk() {
	for _, b := range a.bufs {
		if b.path == "" {
			continue
		}
		st, err := os.Stat(b.path)
		if err != nil {
			if os.IsNotExist(err) && !b.modTime.IsZero() && !b.diskGone {
				b.diskGone = true
				if b == a.buf() {
					a.setErr("%s was deleted on disk", b.name())
				}
			}
			continue
		}
		b.diskGone = false
		if b.modTime.IsZero() || (st.ModTime().Equal(b.modTime) && st.Size() == b.size) {
			continue
		}
		if b.image != nil {
			a.imageChanged(b, st)
			continue
		}
		if b.dirty() {
			if !b.conflict {
				b.conflict = true
				a.setErr("%s changed on disk while you have unsaved edits", b.name())
			}
			continue
		}
		if b.large != nil || (canMap && st.Size() > mapThreshold) {
			a.reloadMapped(b)
			continue
		}
		if st.Size() > asyncReloadSize {
			a.reloadInBackground(b)
			continue
		}
		if err := b.reloadFromDisk(); err == nil {
			a.refreshGutter(b)
			if b == a.buf() {
				a.setMsg("%s changed on disk and was reloaded (undo restores the previous text)", b.name())
			}
		}
	}
}

// Files larger than this reload off the UI goroutine: reading, formatting
// minified JSON and finding the changed region take tens of milliseconds.
const asyncReloadSize = 1 << 20

// reloadInBackground reads, formats and diffs b's file on another goroutine;
// the UI goroutine only applies the changed region. If b is edited in the
// meantime the result is dropped, and the next disk check tries again.
func (a *App) reloadInBackground(b *Buffer) {
	if b.reloading {
		return
	}
	b.reloading = true
	path, raw, indent := b.path, b.jsonRaw, b.indent
	lines, ver := slices.Clone(b.lines), b.version
	go func() {
		d, err := readDiskText(path, raw, indent)
		var df textDiff
		if err == nil {
			df = diffText(textOf(lines), d.s)
		}
		a.post(func() {
			b.reloading = false
			if err != nil || b.version != ver || b.dirty() || b.path != path || b.jsonRaw != raw || !slices.Contains(a.bufs, b) {
				return
			}
			b.applyDisk(d, df)
			a.refreshGutter(b)
			if b == a.buf() {
				a.setMsg("%s changed on disk and was reloaded (undo restores the previous text)", b.name())
			}
		})
	}()
}

func (a *App) startTicker() {
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-a.done:
				return
			case <-t.C:
				a.mu.Lock()
				foc := a.focusedA
				seen := a.seenFocusA
				a.mu.Unlock()
				// Don't wake or commit frames while unfocused: on Wayland an
				// occluded window stops getting wl_buffer.release callbacks, so
				// background redraws would stall eglSwapBuffers and trip the
				// compositor's unresponsive-window watchdog. Focus return
				// immediately posts a catch-up tick.
				if seen && !foc {
					continue
				}
				a.post(tickEvent{})
			}
		}
	}()
}

// refreshTreeAsync reads loaded directories off the UI goroutine and merges
// the results back onto the tree.
func (a *App) refreshTreeAsync() {
	if a.root == "" || !a.showSidebar || a.treeLoading {
		return
	}
	type dirJob struct {
		n    *node
		path string
	}
	var jobs []dirJob
	var collect func(n *node)
	collect = func(n *node) {
		if !n.loaded {
			return
		}
		jobs = append(jobs, dirJob{n, n.path})
		for _, c := range n.children {
			if c.isDir && c.loaded {
				collect(c)
			}
		}
	}
	collect(a.tree.root)
	if len(jobs) == 0 {
		return
	}
	a.treeLoading = true
	showHidden := a.tree.showHidden
	go func() {
		results := make([][]treeEntry, len(jobs))
		for i, j := range jobs {
			results[i] = readDirEntries(j.path, showHidden)
		}
		a.post(func() {
			a.treeLoading = false
			if a.tree.showHidden != showHidden {
				return
			}
			for i, j := range jobs {
				if j.n.loaded {
					a.tree.applyEntries(j.n, results[i])
				}
			}
			a.tree.flatten()
		})
	}()
}

func (a *App) drainPending() {
	a.mu.Lock()
	evs := a.pending
	a.pending = nil
	a.mu.Unlock()
	for _, d := range evs {
		switch d := d.(type) {
		case func():
			d()
		case hlResult:
			h := d.buf.hl
			h.running = false
			if d.theme != a.th {
				continue
			}
			// If edits happened while this highlight ran and we already have
			// line-spliced spans, don't clobber them with stale un-spliced ones.
			if d.version != d.buf.version && len(h.spans) > 0 {
				continue
			}
			h.spans = d.spans
			h.from = d.from
			h.windowed = d.windowed
			h.version = d.version
		case filesEvent:
			a.filesLoading = false
			a.files = d.files
			if o := a.overlay; o != nil && o.kind == ovSearch && o.scope == scopeFolder {
				o.updateQuick(a)
			}
		case gitEvent:
			a.gitBusy = false
			a.tree.git = d.s.status
			a.branch = d.s.branch
			a.applyGit(d.s)
			if a.gitAgain {
				a.gitAgain = false
				a.refreshGit()
			}
		case grepEvent:
			if o := a.overlay; o != nil && o.kind == ovSearch && o.gen == d.gen {
				o.grepHits = d.hits
				o.truncated = d.truncated
				o.busy = false
				if o.sel >= len(o.quickHits) {
					o.sel, o.scroll = 0, 0
				}
			}
		case openEvent:
			for _, t := range d.targets {
				a.openFile(t.path, t.line, t.col)
			}
			if a.w != nil {
				a.w.Perform(system.ActionRaise)
			}
		case defaultsResult:
			a.settingDefaults = false
			if d.err != nil {
				a.setErr("%v", d.err)
			} else {
				a.setMsg("%s", d.msg)
			}
			if o := a.overlay; o != nil && o.kind == ovSettings {
				a.refreshDefaults(o)
			}
		case tickEvent:
			a.tickN++
			a.checkDisk()
			a.checkMdImages()
			a.trimWebCache()
			a.checkOmarchyTheme()
			if a.tickN%2 == 0 {
				a.refreshTreeAsync()
			}
			if time.Since(a.lastGitRefresh) >= a.gitPollInterval() {
				a.refreshGit()
			}
			if a.tickN%3 == 0 {
				a.autosaveSession()
			}
		}
	}
}

func (a *App) updateTitle() {
	t := filepath.Base(a.root)
	if a.root == "" {
		t = "ted"
	}
	if b := a.buf(); b != nil {
		d := ""
		if b.dirty() {
			d = " ●"
		}
		t = b.name() + d + " — " + t
	}
	if t != a.title && a.w != nil {
		a.title = t
		if !a.setNativeTitle(t) {
			a.w.Option(app.Title(t))
		}
	}
}

// ---- the frame ----

func (a *App) frame(gtx layout.Context) {
	a.drainPending()
	for _, b := range a.bufs {
		if b.preview && b.dirty() {
			b.preview = false // editing a preview keeps it
		}
	}
	if a.msg != "" && !a.msgErr && time.Since(a.msgTime) > 6*time.Second {
		a.msg = ""
	}
	if a.msg != "" && a.msgErr && time.Since(a.msgTime) > 12*time.Second {
		a.msg = ""
	}
	if a.find != nil {
		if b := a.buf(); b != a.findBuf || (b != nil && b.version != a.findVer) {
			a.findBuf = b
			if b != nil {
				a.findVer = b.version
			}
			a.findUpdate()
		}
	}
	before := a.stateSig()
	a.layout(gtx)
	// Widgets drawn early in the frame (tabs, editor) can be stale if a
	// later one (tree, overlay) changed state; redraw right away.
	if a.stateSig() != before {
		gtx.Execute(op.InvalidateCmd{})
	}
	title := a.title
	a.updateTitle()
	if a.focused {
		a.syncProcessDir()
	}
	// AppKit re-lays out the title bar on resize and title changes, which
	// resets the traffic lights; put them back.
	if sz := [2]int{gtx.Constraints.Max.X, gtx.Constraints.Max.Y}; sz != a.lastSize || title != a.title {
		a.lastSize = sz
		a.styleWindow()
	}
}

// titleBarDp is the height of the empty title strip on macOS.
const titleBarDp = 38

// lightsInset is the space kept free for the macOS window buttons.
func (a *App) lightsInset(gtx layout.Context) int {
	if !hiddenTitlebar || a.nativeTitlebar {
		return 0
	}
	return gtx.Dp(trafficLightsDp)
}

// rect helper
func rect(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

type frameSig struct {
	active, nbufs, sel, ver int
	buf                     *Buffer
	cur, anchor             Pos
	sel2, preview           bool
	focus                   focusArea
	overlay                 *Overlay
	find                    *FindBar
	sidebar                 bool
}

func (a *App) stateSig() frameSig {
	s := frameSig{active: a.active, nbufs: len(a.bufs), sel: a.tree.sel, buf: a.buf(), focus: a.focus,
		overlay: a.overlay, find: a.find, sidebar: a.showSidebar}
	if b := s.buf; b != nil {
		s.ver, s.cur, s.anchor, s.sel2, s.preview = b.version, b.cur, b.anchor, b.selecting, b.preview
	}
	return s
}

// Reload a mapped document without materializing either version.
func (a *App) reloadMapped(b *Buffer) {
	if b.reloading {
		return
	}
	b.reloading = true
	path, version := b.path, b.version
	go func() {
		fresh, err := loadBuffer(path)
		a.post(func() {
			b.reloading = false
			if err != nil || fresh.modTime.IsZero() || b.version != version || b.dirty() || b.path != path || !slices.Contains(a.bufs, b) {
				return
			}
			b.applyDocument(fresh)
			a.refreshGutter(b)
			if b == a.buf() {
				a.setMsg("%s changed on disk and was reloaded (undo restores the previous text)", b.name())
			}
		})
	}()
}
