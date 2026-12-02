package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenFolderAndExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := expandHome("~/projects"); got != filepath.Join(home, "projects") {
			t.Fatalf("expandHome = %q, want %q", got, filepath.Join(home, "projects"))
		}
		if got := shortHome(filepath.Join(home, "projects")); got != "~/projects" {
			t.Fatalf("shortHome = %q, want ~/projects", got)
		}
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(file, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{
		th:        newTheme("catppuccin-mocha"),
		tree:      newTree(""),
		noSession: true,
	}
	// Passing a folder to openFile should switch the project root via openFolder.
	if !a.openFile(dir, 0, 0) {
		t.Fatal("openFile(dir) returned false")
	}
	if a.root != dir || !a.showSidebar || a.sideView != sideFiles {
		t.Fatalf("root=%q showSidebar=%v sideView=%d", a.root, a.showSidebar, a.sideView)
	}
}

func TestLoadRecentsFromSessions(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("HOME", cache)

	proj1 := filepath.Join(t.TempDir(), "proj1")
	proj2 := filepath.Join(t.TempDir(), "proj2")
	if err := os.MkdirAll(proj1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj2, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(proj1, "a.go")
	f2 := filepath.Join(proj2, "b.go")
	if err := os.WriteFile(f1, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a1 := &App{th: newTheme("catppuccin-mocha"), root: proj1, tree: newTree(proj1)}
	a1.openFile(f1, 0, 0)
	a1.saveSession()
	// Make proj1's session slightly older so proj2 sorts first.
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(sessionPath(proj1), old, old)

	a2 := &App{th: newTheme("catppuccin-mocha"), root: proj2, tree: newTree(proj2)}
	a2.openFile(f2, 0, 0)
	a2.saveSession()

	folders, files := loadRecents(6, 6)
	if len(folders) != 2 || folders[0] != proj2 || folders[1] != proj1 {
		t.Fatalf("recent folders = %v, want [%s %s]", folders, proj2, proj1)
	}
	if len(files) != 2 || files[0] != f2 || files[1] != f1 {
		t.Fatalf("recent files = %v, want [%s %s]", files, f2, f1)
	}
}

func TestWorkDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{th: newTheme("catppuccin-mocha"), tree: newTree(""), noSession: true}
	if got := a.workDir(); got != "" {
		t.Fatalf("empty workDir = %q, want empty", got)
	}

	a.openFile(file, 0, 0)
	if got := a.workDir(); got != dir {
		t.Fatalf("file-only workDir = %q, want %q", got, dir)
	}

	root := t.TempDir()
	a.root = root
	if got := a.workDir(); got != root {
		t.Fatalf("project workDir = %q, want %q", got, root)
	}
}
