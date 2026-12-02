package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParseDecorations(t *testing.T) {
	refs := parseDecorations("HEAD -> main, origin/main, origin/HEAD, feat/ui, tag: v0.3.11")
	if len(refs) != 4 {
		t.Fatalf("got %+v, want 4 refs (skipping origin/HEAD)", refs)
	}
	if refs[0] != (gitRef{name: "main", kind: 'H'}) ||
		refs[1] != (gitRef{name: "origin/main", kind: 'R'}) ||
		refs[2] != (gitRef{name: "feat/ui", kind: 'B'}) ||
		refs[3] != (gitRef{name: "v0.3.11", kind: 'T'}) {
		t.Fatalf("unexpected refs: %+v", refs)
	}
}

func TestLayoutBranchGraphWithMerge(t *testing.T) {
	// Diamond merge history:
	//   m (parents: a, b)
	//   b (parent: root)
	//   a (parent: root)
	//   root (no parents)
	commits := []gitCommit{
		{hash: "m", short: "m", parents: []string{"a", "b"}, subject: "Merge feat"},
		{hash: "b", short: "b", parents: []string{"root"}, subject: "Feature commit"},
		{hash: "a", short: "a", parents: []string{"root"}, subject: "Main commit"},
		{hash: "root", short: "r", parents: nil, subject: "Root"},
	}
	nodes := layoutBranchGraph(commits)
	if len(nodes) != 4 {
		t.Fatalf("len = %d, want 4", len(nodes))
	}
	if !nodes[0].merge || len(nodes[0].outEdges) != 2 {
		t.Fatalf("merge node = %+v, want merge=true with 2 outEdges", nodes[0])
	}
	// Feature commit b should be on lane 1, main commit a on lane 0.
	if nodes[1].col != 1 || nodes[2].col != 0 {
		t.Fatalf("cols = b:%d a:%d, want b:1 a:0", nodes[1].col, nodes[2].col)
	}
	// Root commit should receive a converging edge or be on lane 0 with no outgoing edges.
	if len(nodes[3].outEdges) != 0 {
		t.Fatalf("root should have 0 outEdges, got %+v", nodes[3].outEdges)
	}
}

func TestGitGraphLogRealMerge(t *testing.T) {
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
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-b", "main")
	write("a.txt", "base\n")
	run("add", ".")
	run("commit", "-m", "Base")

	run("checkout", "-b", "feat/x")
	write("x.txt", "feature\n")
	run("add", ".")
	run("commit", "-m", "Add feature X")

	run("checkout", "main")
	write("m.txt", "main\n")
	run("add", ".")
	run("commit", "-m", "Main change")

	run("merge", "--no-ff", "feat/x", "-m", "Merge feat/x")

	cs := gitGraphLog(dir, 50)
	if len(cs) != 4 {
		t.Fatalf("gitGraphLog returned %d commits, want 4", len(cs))
	}
	nodes := layoutBranchGraph(cs)
	if !nodes[0].merge || len(nodes[0].outEdges) != 2 {
		t.Fatalf("expected merge commit at top with 2 edges, got %+v", nodes[0])
	}
	if len(nodes[0].commit.refs) == 0 || nodes[0].commit.refs[0].name != "main" {
		t.Fatalf("expected main ref pill on HEAD commit, got %+v", nodes[0].commit.refs)
	}
}
