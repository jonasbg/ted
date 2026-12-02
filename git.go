package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Read-only git data for the Changes and History sidebar views.

type gitChange struct {
	path string // relative to the repo root
	orig string // original path for renames
	x, y byte   // porcelain index / worktree status
}

type gitCommit struct {
	hash, short, author, subject string
	when                         time.Time
	parents                      []string
	refs                         []gitRef
}

type gitRef struct {
	name string
	kind byte // 'H'=HEAD/current branch, 'B'=local branch, 'R'=remote branch, 'T'=tag
}

type gitSnapshot struct {
	status        map[string]byte
	changes       []gitChange
	branch        string
	head          string
	ahead, behind int
	upstream      bool
	commits       []gitCommit // only filled when head changed
	logLoaded     bool
	baseBranch    string
	branchChanges []gitChange
	branchGraph   []gitCommit // --all --topo-order graph with parents & refs
	branchLoaded  bool
}

const maxGitOutput = 8 << 20

func gitOut(root string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "-c", "core.quotepath=off", "--no-pager"}, args...)...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Cap read size while streaming so a giant diff/commit cannot OOM the editor.
	out, rerr := io.ReadAll(io.LimitReader(pipe, maxGitOutput+1))
	truncated := len(out) > maxGitOutput
	if truncated {
		out = append(out[:maxGitOutput], []byte("\n… output truncated …\n")...)
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	}
	werr := cmd.Wait()
	if truncated {
		return out, nil
	}
	if rerr != nil {
		return out, rerr
	}
	return out, werr
}

// Read status once for both views. Only the Changes panel caps its row count.
func readGitStatus(root string) (map[string]byte, []gitChange) {
	s := readGitStatusV2(root)
	return s.status, s.changes
}

// readGitStatusV2 reads branch, HEAD, upstream ahead/behind and working-tree
// status in a single `git status --porcelain=v2 --branch -z` invocation.
func readGitStatusV2(root string) gitSnapshot {
	var s gitSnapshot
	// Optional locks stay on: GIT_OPTIONAL_LOCKS=0 would stop git saving its
	// refreshed index, and every poll would re-check the stale entries (2x
	// slower in BenchmarkGitStatus10k).
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain=v2", "--branch", "-z", "-uall", "--ignore-submodules").Output()
	if err != nil {
		return s
	}
	status := make(map[string]byte)
	var changes []gitChange
	dotToSpace := func(b byte) byte {
		if b == '.' {
			return ' '
		}
		return b
	}
	for len(data) > 0 {
		var rec []byte
		rec, data, _ = bytes.Cut(data, []byte{0})
		if len(rec) < 2 {
			continue
		}
		switch rec[0] {
		case '#':
			line := string(rec)
			switch {
			case strings.HasPrefix(line, "# branch.oid "):
				oid := strings.TrimPrefix(line, "# branch.oid ")
				if oid != "(initial)" {
					s.head = oid
				}
			case strings.HasPrefix(line, "# branch.head "):
				head := strings.TrimPrefix(line, "# branch.head ")
				if head != "(detached)" {
					s.branch = head
				}
			case strings.HasPrefix(line, "# branch.upstream "):
				s.upstream = true
			case strings.HasPrefix(line, "# branch.ab "):
				f := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
				if len(f) == 2 {
					s.ahead, _ = strconv.Atoi(strings.TrimPrefix(f[0], "+"))
					s.behind, _ = strconv.Atoi(strings.TrimPrefix(f[1], "-"))
					s.upstream = true
				}
			}
		case '1':
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			fields := strings.SplitN(string(rec), " ", 9)
			if len(fields) < 9 || len(fields[1]) < 2 {
				continue
			}
			c := gitChange{x: dotToSpace(fields[1][0]), y: dotToSpace(fields[1][1]), path: fields[8]}
			recordTreeStatus(status, root, c)
			if len(changes) < 5000 {
				changes = append(changes, c)
			}
		case '2':
			// 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>\0<origPath>
			var orig []byte
			orig, data, _ = bytes.Cut(data, []byte{0})
			fields := strings.SplitN(string(rec), " ", 10)
			if len(fields) < 10 || len(fields[1]) < 2 {
				continue
			}
			c := gitChange{x: dotToSpace(fields[1][0]), y: dotToSpace(fields[1][1]), path: fields[9], orig: string(orig)}
			recordTreeStatus(status, root, c)
			if len(changes) < 5000 {
				changes = append(changes, c)
			}
		case 'u':
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			fields := strings.SplitN(string(rec), " ", 11)
			if len(fields) < 11 || len(fields[1]) < 2 {
				continue
			}
			c := gitChange{x: dotToSpace(fields[1][0]), y: dotToSpace(fields[1][1]), path: fields[10]}
			recordTreeStatus(status, root, c)
			if len(changes) < 5000 {
				changes = append(changes, c)
			}
		case '?':
			if len(rec) < 3 {
				continue
			}
			c := gitChange{x: '?', y: '?', path: string(rec[2:])}
			recordTreeStatus(status, root, c)
			if len(changes) < 5000 {
				changes = append(changes, c)
			}
		}
	}
	if s.branch == "" && len(s.head) >= 7 {
		s.branch = s.head[:7] // detached HEAD
	}
	s.status, s.changes = status, changes
	return s
}

func gitLog(root string, n int) []gitCommit {
	out, err := gitOut(root, "log", "-n", strconv.Itoa(n), "--format=%H%x1f%h%x1f%an%x1f%at%x1f%s%x1e")
	if err != nil {
		return nil
	}
	var cs []gitCommit
	for _, rec := range strings.Split(string(out), "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) < 5 {
			continue
		}
		sec, _ := strconv.ParseInt(f[3], 10, 64)
		cs = append(cs, gitCommit{hash: f[0], short: f[1], author: f[2], when: time.Unix(sec, 0), subject: f[4]})
	}
	return cs
}

// parseDecorations parses `git log --format=%D` ref decorations into typed pills.
func parseDecorations(d string) []gitRef {
	d = strings.TrimSpace(d)
	if d == "" {
		return nil
	}
	var out []gitRef
	for _, raw := range strings.Split(d, ",") {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		switch {
		case strings.HasPrefix(part, "HEAD -> "):
			name := strings.TrimPrefix(strings.TrimPrefix(part, "HEAD -> "), "refs/heads/")
			out = append(out, gitRef{name: name, kind: 'H'})
		case part == "HEAD":
			out = append(out, gitRef{name: "HEAD", kind: 'H'})
		case strings.HasPrefix(part, "tag: "):
			name := strings.TrimPrefix(strings.TrimPrefix(part, "tag: "), "refs/tags/")
			out = append(out, gitRef{name: name, kind: 'T'})
		case strings.HasSuffix(part, "/HEAD"):
			continue // skip origin/HEAD noise
		case strings.HasPrefix(part, "refs/remotes/"):
			out = append(out, gitRef{name: strings.TrimPrefix(part, "refs/remotes/"), kind: 'R'})
		case strings.HasPrefix(part, "refs/heads/"):
			out = append(out, gitRef{name: strings.TrimPrefix(part, "refs/heads/"), kind: 'B'})
		case strings.HasPrefix(part, "origin/") || strings.HasPrefix(part, "upstream/"):
			out = append(out, gitRef{name: part, kind: 'R'})
		default:
			out = append(out, gitRef{name: part, kind: 'B'})
		}
	}
	return out
}

func gitGraphLog(root string, n int) []gitCommit {
	out, err := gitOut(root, "log", "--branches", "--remotes", "--tags", "HEAD", "--topo-order", "--decorate=full", "-n", strconv.Itoa(n), "--format=%H%x1f%h%x1f%P%x1f%D%x1f%an%x1f%at%x1f%s%x1e")
	if err != nil {
		return nil
	}
	var cs []gitCommit
	for _, rec := range strings.Split(string(out), "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) < 7 {
			continue
		}
		sec, _ := strconv.ParseInt(f[5], 10, 64)
		var parents []string
		if p := strings.TrimSpace(f[2]); p != "" {
			parents = strings.Fields(p)
		}
		cs = append(cs, gitCommit{
			hash:    f[0],
			short:   f[1],
			parents: parents,
			refs:    parseDecorations(f[3]),
			author:  f[4],
			when:    time.Unix(sec, 0),
			subject: f[6],
		})
	}
	return cs
}

// gitSnapshotFor gathers everything the views need in one background pass.
func gitSnapshotFor(root, prevHead string, wantLog bool) gitSnapshot {
	s := readGitStatusV2(root)
	if wantLog || s.head != prevHead {
		s.commits = gitLog(root, 500)
		s.logLoaded = true
		s.baseBranch = gitDefaultBase(root, s.branch)
		if s.baseBranch != "" {
			s.branchChanges = gitBranchChanges(root, s.baseBranch)
		}
		s.branchGraph = gitGraphLog(root, 300)
		s.branchLoaded = true
	}
	return s
}

// gitDefaultBase returns the base ref to compare the current branch against
// (e.g. "main" or "origin/main"), or "" if HEAD is already on that base or
// no suitable base ref exists.
func gitDefaultBase(root, branch string) string {
	candidates := []string{}
	if out, err := gitOut(root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out)); ref != "" {
			short := strings.TrimPrefix(ref, "origin/")
			if short != "" && short != branch {
				candidates = append(candidates, short)
			}
			candidates = append(candidates, ref)
		}
	}
	for _, c := range []string{"main", "master", "origin/main", "origin/master"} {
		if c != branch {
			candidates = append(candidates, c)
		}
	}
	seen := map[string]bool{}
	for _, c := range candidates {
		if seen[c] || c == "" {
			continue
		}
		seen[c] = true
		if out, err := gitOut(root, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err == nil && len(bytes.TrimSpace(out)) > 0 {
			// Skip if the base points to the exact same commit as HEAD and has the same short name.
			if strings.TrimPrefix(c, "origin/") == branch {
				headOut, _ := gitOut(root, "rev-parse", "--verify", "--quiet", "HEAD")
				if bytes.Equal(bytes.TrimSpace(out), bytes.TrimSpace(headOut)) {
					continue
				}
			}
			return c
		}
	}
	return ""
}

// parseNameStatusZ parses `git diff --name-status -z` or `git diff-tree --name-status -r -z` output.
func parseNameStatusZ(data []byte) []gitChange {
	var out []gitChange
	for len(data) > 0 {
		var rec []byte
		rec, data, _ = bytes.Cut(data, []byte{0})
		if len(rec) == 0 {
			continue
		}
		st := rec[0]
		switch st {
		case 'R', 'C':
			var orig, path []byte
			orig, data, _ = bytes.Cut(data, []byte{0})
			path, data, _ = bytes.Cut(data, []byte{0})
			if len(path) > 0 {
				out = append(out, gitChange{x: st, y: ' ', path: string(path), orig: string(orig)})
			}
		default:
			var path []byte
			path, data, _ = bytes.Cut(data, []byte{0})
			if len(path) > 0 {
				out = append(out, gitChange{x: st, y: ' ', path: string(path)})
			}
		}
		if len(out) >= 5000 {
			break
		}
	}
	return out
}

func gitBranchChanges(root, base string) []gitChange {
	if base == "" {
		return nil
	}
	out, err := gitOut(root, "diff", "--name-status", "-z", base+"...HEAD")
	if err != nil {
		return nil
	}
	return parseNameStatusZ(out)
}

func gitBranchDiff(root, base, path string) string {
	out, _ := gitOut(root, "diff", "--no-color", base+"...HEAD", "--", path)
	if len(out) == 0 {
		return "No branch changes in " + path + " (vs " + base + ").\n"
	}
	return string(out)
}

func gitCommitFiles(root, hash string) []gitChange {
	out, err := gitOut(root, "diff-tree", "--no-commit-id", "--name-status", "-r", "-z", "--root", hash)
	if err != nil {
		return nil
	}
	return parseNameStatusZ(out)
}

func gitCommitFileDiff(root, hash, path string) string {
	out, err := gitOut(root, "show", "--no-color", "--format=", hash, "--", path)
	if err != nil && len(out) == 0 {
		return fmt.Sprintf("Can't show %s in %s: %v\n", path, hash, err)
	}
	if len(out) == 0 {
		return "No changes in " + path + ".\n"
	}
	return string(out)
}

// gitFileLineChanges returns per-line change markers (0-based line index ->
// 'A' added, 'M' modified, 'D' deletion marker) and hunk start lines for
// absPath relative to HEAD.
func gitFileLineChanges(root, absPath string) (map[int]byte, []int) {
	if root == "" || absPath == "" {
		return nil, nil
	}
	rel, err := filepath.Rel(root, absPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, nil
	}
	out, err := gitOut(root, "diff", "--no-color", "-U0", "HEAD", "--", rel)
	if err != nil || len(out) == 0 {
		return nil, nil
	}
	return parseUnifiedZeroHunks(string(out))
}

// parseUnifiedZeroHunks parses `git diff -U0` hunk headers into per-line
// markers (0-based line -> 'A'/'M'/'D') and 0-based hunk start line indices.
func parseUnifiedZeroHunks(diff string) (map[int]byte, []int) {
	marks := map[int]byte{}
	var hunks []int
	for _, line := range strings.Split(diff, "\n") {
		if !strings.HasPrefix(line, "@@ ") {
			continue
		}
		_, oldCount, newStart, newCount, ok := parseHunkHeader(line)
		if !ok {
			continue
		}
		if newCount == 0 {
			// Pure deletion: mark the line right after (or line 0 if deleted at top).
			at := max(0, newStart-1)
			if _, exists := marks[at]; !exists {
				marks[at] = 'D'
			}
			hunks = append(hunks, at)
			continue
		}
		kind := byte('A')
		if oldCount > 0 {
			kind = 'M'
		}
		start0 := max(0, newStart-1)
		hunks = append(hunks, start0)
		for i := 0; i < newCount; i++ {
			marks[start0+i] = kind
		}
	}
	if len(marks) == 0 {
		return nil, nil
	}
	return marks, hunks
}

// scmSection groups a change for the Changes view. A file can appear in
// both the staged and the unstaged section.
func (c gitChange) sections() []string {
	switch {
	case c.x == '?' && c.y == '?':
		return []string{"Untracked"}
	case c.x == 'U' || c.y == 'U' || (c.x == c.y && (c.x == 'A' || c.x == 'D')):
		return []string{"Merge Conflicts"}
	}
	var s []string
	if c.x != ' ' {
		s = append(s, "Staged Changes")
	}
	if c.y != ' ' {
		s = append(s, "Changes")
	}
	return s
}

// letter is the status shown for the change in a section.
func (c gitChange) letter(section string) byte {
	switch section {
	case "Untracked":
		return 'U'
	case "Merge Conflicts":
		return '!'
	case "Staged Changes":
		return c.x
	}
	return c.y
}

// diffFor returns the diff shown when a change is clicked.
func diffFor(root, section string, c gitChange) string {
	var out []byte
	switch section {
	case "Staged Changes":
		out, _ = gitOut(root, "diff", "--cached", "--no-color", "--", c.path)
	case "Untracked":
		// exits 1 when there are differences, which is the point here
		out, _ = gitOut(root, "diff", "--no-color", "--no-index", "--", "/dev/null", c.path)
	default:
		out, _ = gitOut(root, "diff", "--no-color", "--", c.path)
	}
	if len(out) == 0 {
		return "No changes in " + c.path + " (" + strings.ToLower(section) + ").\n"
	}
	return string(out)
}

func commitText(root, hash string) string {
	out, err := gitOut(root, "show", "--stat", "--patch", "--format=fuller", "--no-color", hash)
	if err != nil && len(out) == 0 {
		return fmt.Sprintf("Can't show commit %s: %v\n", hash, err)
	}
	return string(out)
}

func relTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	}
	return t.Format("2006-01-02")
}

func splitDir(p string) (name, dir string) {
	return filepath.Base(p), filepath.Dir(p)
}
