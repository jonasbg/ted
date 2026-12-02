package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// expandHome replaces a leading "~" or "~/" with the user's home directory.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// shortHome replaces a leading $HOME prefix with "~" for display.
func shortHome(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

// pickPathNative opens the platform's native file or folder chooser dialog.
// It returns (path, ok, supported). When supported is false, no native dialog
// binary is available and callers should fall back to the built-in prompt.
func pickPathNative(folder bool, startDir string) (path string, ok bool, supported bool) {
	if startDir == "" {
		startDir, _ = os.UserHomeDir()
	}
	ctx := context.Background()
	if runtime.GOOS == "darwin" {
		script := `POSIX path of (choose file)`
		if folder {
			script = `POSIX path of (choose folder)`
		}
		cmd := exec.CommandContext(ctx, "osascript", "-e", script)
		out, err := cmd.Output()
		if err != nil {
			return "", false, true
		}
		p := strings.TrimRight(string(out), "\r\n")
		p = strings.TrimRight(p, "/")
		if p == "" {
			return "", false, true
		}
		return p, true, true
	}

	// Linux / BSD: try zenity, kdialog, then yad.
	if _, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection"}
		if folder {
			args = append(args, "--directory", "--title=Open Folder")
		} else {
			args = append(args, "--title=Open File")
		}
		if startDir != "" {
			args = append(args, "--filename="+startDir+string(filepath.Separator))
		}
		out, err := exec.CommandContext(ctx, "zenity", args...).Output()
		if err != nil {
			return "", false, true
		}
		p := strings.TrimSpace(string(out))
		return p, p != "", true
	}
	if _, err := exec.LookPath("kdialog"); err == nil {
		var args []string
		if folder {
			args = []string{"--getexistingdirectory", startDir}
		} else {
			args = []string{"--getopenfilename", startDir}
		}
		out, err := exec.CommandContext(ctx, "kdialog", args...).Output()
		if err != nil {
			return "", false, true
		}
		p := strings.TrimSpace(string(out))
		return p, p != "", true
	}
	if _, err := exec.LookPath("yad"); err == nil {
		args := []string{"--file"}
		if folder {
			args = append(args, "--directory", "--title=Open Folder")
		} else {
			args = append(args, "--title=Open File")
		}
		if startDir != "" {
			args = append(args, "--filename="+startDir+string(filepath.Separator))
		}
		out, err := exec.CommandContext(ctx, "yad", args...).Output()
		if err != nil {
			return "", false, true
		}
		p := strings.TrimSpace(string(out))
		return p, p != "", true
	}
	return "", false, false
}

// openFolder switches the window's project root to dir, showing the file tree
// and loading git/search state for it.
func (a *App) openFolder(dir string) bool {
	dir = expandHome(strings.TrimSpace(dir))
	if dir == "" {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		a.setErr("Can't open %s: %v", dir, err)
		return false
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		a.setErr("Not a folder: %s", shortHome(abs))
		return false
	}
	if abs == a.root && a.tree != nil {
		a.showSidebar = true
		a.sideView = sideFiles
		a.focus = focusTree
		return true
	}
	a.saveSession()
	showHidden := a.tree != nil && a.tree.showHidden
	a.root = abs
	a.tree = newTree(abs)
	a.tree.showHidden = showHidden
	a.tree.gitRoot = gitToplevel(abs)
	a.showSidebar = true
	a.sideView = sideFiles
	a.focus = focusTree
	a.branch = ""
	a.scm = scmState{hover: -1, tabHover: -1}
	a.files = nil
	a.filesLoading = false
	a.loadFiles()
	a.refreshGit()
	if len(a.bufs) == 0 {
		a.restoreSession(abs, false)
		if len(a.bufs) > 0 {
			a.focus = focusEditor
		}
	}
	a.saveSession()
	a.refreshRecents()
	a.setMsg("Opened %s", shortHome(abs))
	return true
}

// refreshRecents reloads recent folders and files from saved sessions off the
// UI goroutine.
func (a *App) refreshRecents() {
	if a.recentsBusy {
		return
	}
	a.recentsBusy = true
	go func() {
		folders, files := loadRecents(6, 6)
		a.post(func() {
			a.recentsBusy = false
			a.recentsLoaded = true
			a.recentFolders = folders
			a.recentFiles = files
		})
	}()
}

// openFileDialog opens the native file chooser, falling back to the built-in
// path prompt if no desktop dialog binary is installed.
func (a *App) openFileDialog() {
	startDir := a.root
	if b := a.buf(); b != nil && b.path != "" {
		startDir = filepath.Dir(b.path)
	}
	go func() {
		p, ok, supported := pickPathNative(false, startDir)
		a.post(func() {
			if !supported {
				a.prompt("Open file or folder", "", true, func(s string) {
					if s = strings.TrimSpace(s); s != "" {
						p, line, col := splitLineSuffix(expandHome(s))
						a.openFile(p, line, col)
					}
				})
				return
			}
			if ok && p != "" {
				a.openFile(p, 0, 0)
			}
		})
	}()
}

// openFolderDialog opens the native folder chooser, falling back to the
// built-in path prompt if no desktop dialog binary is installed.
func (a *App) openFolderDialog() {
	startDir := a.root
	go func() {
		p, ok, supported := pickPathNative(true, startDir)
		a.post(func() {
			if !supported {
				a.prompt("Open folder", shortHome(startDir), true, func(s string) {
					if s = strings.TrimSpace(s); s != "" {
						a.openFolder(s)
					}
				})
				return
			}
			if ok && p != "" {
				a.openFolder(p)
			}
		})
	}()
}
