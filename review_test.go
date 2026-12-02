package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyzeDiffAndIntraLine(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/main.go b/main.go",
		"index 1111111..2222222 100644",
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -10,3 +10,3 @@ func main() {",
		" \tx := 1",
		"-\tprintln(\"hello\")",
		"+\tprintln(\"hello, world\")",
		" }",
	}, "\n")
	lines := splitLines(raw)
	m := analyzeDiff(lines, "")

	if len(m.hunks) != 1 || m.hunks[0] != 4 {
		t.Fatalf("hunks = %v, want [4]", m.hunks)
	}
	if m.lines[5].file != "main.go" || m.lines[5].newLine != 10 || m.lines[5].kind != ' ' {
		t.Fatalf("context line meta = %+v", m.lines[5])
	}
	if m.lines[6].kind != '-' || m.lines[7].kind != '+' || m.lines[7].newLine != 11 {
		t.Fatalf("del/add meta = %+v / %+v", m.lines[6], m.lines[7])
	}
	// Intra-line emphasis should highlight ", world" on the added line.
	add := m.lines[7]
	if add.emphEnd <= add.emphStart {
		t.Fatalf("expected intra-line emphasis on added line, got %+v", add)
	}
	got := string(lines[7][add.emphStart:add.emphEnd])
	if got != ", world" {
		t.Fatalf("intra-line emphasis = %q, want %q", got, ", world")
	}

	// Syntax highlighting should produce multiple distinct token spans on Go code lines.
	th := newTheme("catppuccin-mocha")
	spans := computeDiffSpans(th, lines, m)
	if len(spans[7]) < 3 {
		t.Fatalf("expected real Go syntax spans inside diff line, got %d spans", len(spans[7]))
	}
}

func TestParseUnifiedZeroHunks(t *testing.T) {
	diff := strings.Join([]string{
		"@@ -2,0 +3,2 @@",
		"+added1",
		"+added2",
		"@@ -10,2 +12,2 @@",
		"-old1",
		"-old2",
		"+mod1",
		"+mod2",
		"@@ -20,3 +22,0 @@",
		"-del1",
	}, "\n")
	marks, hunks := parseUnifiedZeroHunks(diff)
	if marks[2] != 'A' || marks[3] != 'A' {
		t.Fatalf("added marks = %c,%c, want A,A", marks[2], marks[3])
	}
	if marks[11] != 'M' || marks[12] != 'M' {
		t.Fatalf("modified marks = %c,%c, want M,M", marks[11], marks[12])
	}
	if marks[21] != 'D' {
		t.Fatalf("deleted mark = %c, want D", marks[21])
	}
	if len(hunks) != 3 || hunks[0] != 2 || hunks[1] != 11 || hunks[2] != 21 {
		t.Fatalf("hunks = %v, want [2 11 21]", hunks)
	}
}

func TestReviewBranchCommitExpandAndJumpToFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-b", "main")
	write("main.go", "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n")
	run("add", ".")
	run("commit", "-m", "Initial commit")

	// Create a feature branch with a commit and a working-tree edit.
	run("checkout", "-b", "feat/review")
	write("main.go", "package main\n\nfunc main() {\n\tprintln(\"hello branch\")\n}\n")
	write("util.go", "package main\n\nfunc Helper() int { return 42 }\n")
	run("add", ".")
	run("commit", "-m", "Add helper and update greeting")

	a := &App{
		th:   newTheme("catppuccin-mocha"),
		tree: newTree(dir),
		root: dir,
	}
	a.tree.gitRoot = dir
	a.branch = "feat/review"
	a.openFile(filepath.Join(dir, "main.go"), 0, 0)
	a.applyGit(gitSnapshotFor(dir, "", true))

	// Base branch should be detected as "main" with 2 changed files.
	if a.scm.baseBranch != "main" {
		t.Fatalf("baseBranch = %q, want main", a.scm.baseBranch)
	}
	if len(a.scm.branchChanges) != 2 {
		t.Fatalf("branchChanges = %+v, want 2 files", a.scm.branchChanges)
	}

	// Open the branch diff for main.go and test copyReference + jumpFromDiff.
	a.openBranchChange(a.scm.branchChanges[0], true)
	diffBuf := a.buf()
	if !diffBuf.diffView || diffBuf.diffMeta == nil {
		t.Fatalf("expected diffView with diffMeta")
	}
	addLine := -1
	for i, lm := range diffBuf.diffMeta.lines {
		if lm.kind == '+' {
			addLine = i
			break
		}
	}
	if addLine < 0 {
		t.Fatalf("no added line in branch diff:\n%s", diffBuf.text())
	}
	diffBuf.cur = Pos{L: addLine, C: 0}
	if ref, ok := a.copyReference(diffBuf); !ok || ref != "main.go:L4" {
		t.Fatalf("copyReference(diff) = %q, %v, want main.go:L4", ref, ok)
	}
	if !a.jumpFromDiff(diffBuf, addLine) {
		t.Fatal("jumpFromDiff returned false")
	}
	if got := a.buf(); got.path != filepath.Join(dir, "main.go") || got.cur.L != 3 {
		t.Fatalf("jumpFromDiff opened path=%q line=%d, want main.go line 3 (0-based)", got.path, got.cur.L)
	}

	// Test commit file expansion and per-file commit diff.
	files := gitCommitFiles(dir, a.scm.commits[0].hash)
	if len(files) != 2 {
		t.Fatalf("gitCommitFiles = %+v, want 2 files", files)
	}
	a.scm.commitFiles = map[string][]gitChange{a.scm.commits[0].hash: files}
	a.scm.expandedCommit = a.scm.commits[0].hash
	a.scm.rebuildCommits()
	if len(a.scm.commitRows) != 4 { // 2 commits + 2 expanded files
		t.Fatalf("commitRows = %d, want 4", len(a.scm.commitRows))
	}
	a.openCommitFile(a.scm.commits[0], files[0], true)
	if !strings.Contains(a.buf().text(), "+") {
		t.Fatalf("expected diff content in commit file tab:\n%s", a.buf().text())
	}

	// Test working-tree gutter line changes on main.go.
	write("main.go", "package main\n\nfunc main() {\n\tprintln(\"hello working\")\n\tprintln(\"extra\")\n}\n")
	marks, hunks := gitFileLineChanges(dir, filepath.Join(dir, "main.go"))
	if marks[3] != 'M' || marks[4] != 'M' || len(hunks) != 1 || hunks[0] != 3 {
		t.Fatalf("gitFileLineChanges = marks:%v hunks:%v", marks, hunks)
	}
}
