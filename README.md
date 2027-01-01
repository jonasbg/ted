# ted

A fast, native code editor you open from the terminal. `ted path` opens a
window with the requested file or folder, then returns your prompt
immediately. It's one Go binary with GPU rendering through Gio. There is no
Electron, no webview and no extension host.

```
ted                 # restore unsaved tabs, or show the welcome screen
ted .               # current folder
ted src/            # a folder
ted main.go         # a file without a folder tree
ted main.go:42      # jump to a line (paste file:line straight from tool output)
ted a.go b.go       # several files as tabs
git config core.editor "ted -w"   # block until the window closes
```

If a window for the same project is already open, `ted file` opens the file
there instead of starting another window.

## What you get

- Preview tabs, as in VS Code: a single click shows a file in an italic
  preview tab that the next click replaces. Double-click the file or tab, or
  edit the file, to keep it open.
- Review (read-only, Cmd/Ctrl+Shift+G): merges **Working**, **Branch** and
  **Commits** (Cmd/Ctrl+Shift+H) into one sidebar. Working lists staged,
  unstaged, conflicted and untracked files; Branch shows files changed against
  the default branch above an interactive multi-lane **Branch Tree** of
  branches, commits, merges and ref pills; clicking any commit expands its
  changed files inline. Diffs use the target file's syntax highlighting,
  highlight exact changed words within a line, show target line numbers and
  refresh as files change. Double-click or press Enter on any diff line to
  jump straight to that line in the file, press F7 / Shift+F7 to move between
  hunks, and press Cmd/Ctrl+Shift+C to copy a `path:Lstart-Lend` reference.
- In-file change indicators: open files show git gutter bars (added, modified,
  deleted) and full-width green/red change blocks in the minimap, with a
  clickable `Changes (N)` item in the status bar to open the file's diff.
- Welcome screen and folder opening: started without arguments, ted shows
  **Open Folder** and **Open File** buttons alongside your recent folders and
  files. Press Cmd/Ctrl+Shift+O for the system folder picker, or Cmd/Ctrl+O
  to open any file or folder by path (with `~` expansion).
- File tree with git status colours. You can create, rename and delete files,
  and toggle dotfiles.
- Syntax highlighting for about 250 languages. Large files are highlighted
  around the viewport, so a 10 MB file still edits instantly.
- Editing: undo/redo, mouse selection, double and triple click, auto-indent,
  bracket and quote pairing, bracket matching, indent guides, comment toggle,
  moving and duplicating lines, and selecting the next occurrence. Input
  methods and dead keys work through the platform text-input system.
- Markdown and text files (`.txt`, `.rst`, `.adoc`, `.org`) wrap long lines
  at the window edge, with list items and quotes continuing under their
  text. Up and Down move by screen row. Code never wraps, and Settings
  turns wrapping off.
- CSV and TSV files get rainbow columns, with the delimiter sniffed from the
  file (`,` `;` tab `|`). Alt+drag selects a block of cells, Alt+click on a
  header selects the whole column, and clicking line numbers selects rows.
  The status bar shows count, sum and average of the selected cells (click
  it for min and max). Cmd/Ctrl+C copies a cell block as tab-separated rows,
  ready to paste into a spreadsheet.
- Markdown preview (Cmd/Ctrl+Shift+V, or "Preview" in the status bar),
  drawn natively: headings, emphasis, tables with column alignment, task
  lists, quotes, highlighted code blocks and local images. YAML (`---`) or
  TOML (`+++`) frontmatter shows as a table of keys above the document, with
  lists as tags. Drag to select text in the preview, Shift+click to extend,
  Cmd/Ctrl+A for all, and Cmd/Ctrl+C to copy it. Existing Markdown files open
  in the preview by default (Settings can turn this off, and `file.md:line` or
  new empty files open in source). Links open in the
  browser, `#anchors` scroll, and relative `.md` links open in ted. Double-click
  the preview to jump to that place in the source; Esc goes back. Mermaid
  blocks are shown as source. A web link on a line of its own becomes a card
  with the page's title, description and image (Open Graph), and remote
  images load too; Settings turns both off, since they contact those sites.
- JSON formatting: Alt+Shift+F, or "Format" in the status bar, re-indents
  the file with its indentation setting as one undoable edit. Key order and
  the spelling of strings and numbers are kept. Invalid JSON is left alone
  and the caret jumps to the error. Minified JSON opens formatted, also after
  it changes on disk. That is only how it is shown: the tab stays clean and
  the file stays minified unless you edit and save. Click "Formatted view" in
  the status bar to see the file as it is on disk. JSON is also recognised
  by its content: in a scratch buffer (pasted JSON is formatted as one
  undoable edit) and in files whose name says nothing, such as `response` or
  `dump.txt`. Picking JSON as the language formats the file. Large files that
  change on disk are read and formatted in the background, so the window
  keeps responding.
- Base64 in any file: Cmd/Ctrl+click a base64 string to decode it in place
  (JSON comes out formatted, and a JWT decodes one segment at a time). The
  decoded text is shaded; Cmd/Ctrl+click it again to encode it back. Unedited
  text gets the original string back, and edits are encoded with the same
  alphabet and padding. Saving encodes decoded text back first, so the file
  never holds it. Images and other binary data stay encoded, and the status
  bar names what they are.
- Images (PNG, JPEG, GIF, WebP) open in a tab, fitted to the window over a
  checkerboard, with size and dimensions in the status bar. They reload when
  the file changes, so you can watch images an agent or script writes.
- Search: find and replace, and Cmd/Ctrl+K, one box that fuzzy-matches file
  names (accepts path:line) and lists text matches below them. Tab switches
  it between the open folder (ripgrep when available) and the open tabs,
  unsaved edits included.
- Files changed on disk, for example by an AI agent, git or a formatter,
  reload automatically if you have no unsaved edits. Only the changed region
  is replaced and briefly highlighted so you see what moved, the cursor stays
  put, and **undo restores your previous text**. If you do have unsaved edits,
  ted warns you and asks before overwriting.
- Hot exit: close the window any time. Open tabs and unsaved edits come back
  the next time you open the project.
- On macOS, the title bar is hidden in the Ghostty style: the traffic lights
  float over a top bar that uses the theme's background colour. Drag the
  window by empty space in that bar.

Press **Cmd/Ctrl+,** or click the sliders at the bottom of the activity bar to
open Settings. It shows the version and sets the font size and dotfiles, and
the default app: **Make default** opens text and code files in Ted (on macOS
**Show types** lists every ending it covers), and on macOS a switch says
whether HTML files open in Ted.

Press **F1** for all shortcuts.

## Large files

On Linux and macOS, Ted automatically uses a memory-mapped snapshot for
regular files larger than 64 MiB. It indexes every 128th line on open and
decodes UTF-8 lines as needed. A line-based piece table keeps edits separate
from the snapshot. Saves stream the pieces to a temporary file before
renaming it. Large deletions and the most recent external reload can be
undone without copying all the text into the undo history.

Find searches mapped files in parallel. The first match appears as soon as
its position is known, while counting continues in the background. Typing
more characters cancels stale work and skips blocks with no matches for
the previous prefix. Next and Previous reuse the counts until the text or
query changes. Lowercase queries ignore case. An uppercase letter switches
to exact case.

Ted takes a private snapshot so other programs can safely replace or truncate
the original. Linux tries a filesystem reflink first. Otherwise, allow space
for a copy in Ted's cache or the temporary directory. If that directory is
memory-backed, the copy uses system memory outside Ted's resident set.
Snapshots are unmapped when no longer referenced and collected. Hot exit
also stores a recovery copy in the session cache while edits are unsaved.
Keep that cache until your changes are saved. Use `ted -w` to skip sessions.

Mapped files open in source view without soft wrapping. The first open
still scans the file. A single very long line can be expensive to display
or edit. Copying large selections, explicitly formatting JSON or opening a
Markdown preview can still materialize the selected text or entire document.

## Omarchy

On [Omarchy](https://omarchy.org), ted follows the desktop. It reads the
current theme's `colors.toml`, so the editor matches your terminal, bar and
launcher (Tokyo Night out of the box). It switches live when you change
theme. It also uses the font set with `omarchy-font-set`, and opens without
a title bar under Hyprland. `make install` adds a desktop entry, so ted shows
up in Walker. Copy and paste use Ctrl+C/V; Omarchy's universal Super+C/V
send Ctrl/Shift+Insert, which Gio does not support yet. Super+X (Shift+Delete)
cuts.

## Install
With Homebrew, on macOS or Linux:

```sh
brew install jonasbg/tap/ted
```

On macOS, add the app to `~/Applications` once to get it in Spotlight, the
Dock and *Open With*. It follows every `brew upgrade` (Spotlight skips a plain
symlink to the bundle, hence the folder):

```sh
mkdir -p ~/Applications/ted.app
ln -sfn "$(brew --prefix)/opt/ted/ted.app/Contents" ~/Applications/ted.app/Contents
```

Signed Omarchy
(pacman) packages are in the
[jonasbg distribution repository](https://github.com/jonasbg/omarchy).


Requires Go 1.27 or newer and a C compiler (cgo).

```
make install                  # ~/.local/bin/ted, plus ted.app (macOS) or a desktop entry (Linux)
make install PREFIX=/usr/local
```

On macOS, `ted.app` goes into `~/Applications`, so ted is in Spotlight,
Launchpad and Raycast. On Linux, the desktop entry and icon make it show up
in your app launcher. Started from a launcher without a file, ted restores unsaved work without opening a folder.

Linux also needs the Wayland/X11 development packages. On Debian or Ubuntu:

```
sudo apt install gcc pkg-config libwayland-dev libx11-dev libx11-xcb-dev \
  libxkbcommon-x11-dev libgles2-mesa-dev libegl1-mesa-dev libffi-dev \
  libxcursor-dev libvulkan-dev
```

Optional: `ripgrep` for faster, .gitignore-aware search.

### Profile-guided build

Run `make pgo` to train Go's compiler on synthetic file loading, sparse indexing, editing,
display width, text serialization and CSV benchmarks. Run the result with
`./build/ted-pgo path`. On Linux without Vulkan headers, use
`GOFLAGS=-tags=novulkan make pgo`, as in the Linux release builds.

This target writes the CPU profile and test binary under `build/` and
leaves the regular build and installed editor alone. Training takes extra
time and gains vary by workload. To measure line loading separately, run
`go test -run '^$' -bench BenchmarkSplitLines -benchmem` with the same
build tags.

### Default app (macOS)

`ted.app` registers as the handler for plain text, CSV and most source
file types, so double-clicking them opens ted. It also declares types for
endings macOS doesn't know (`.go`, `.rs`, `.toml`, `.dockerfile`, `.csproj`
and more) and appears in *Open With* for files with no ending, such as
`Dockerfile`, `LICENSE` and `.gitignore`. HTML is deliberately left to
your browser: ted appears in *Open With* for `.html` without claiming the
default.

Another editor installed earlier may still be the default for some of
these. **Make default** in Settings makes ted the default for all of them,
including files with no ending, and leaves HTML alone. After an upgrade,
the first launch tells macOS to re-read the app, so new file types take
effect even through the `~/Applications/ted.app` link.

Files opened from Finder, the Dock or *Open With* go to an open project
window that contains them, else to the window without a project folder,
which is created if needed. Folders dropped on the Dock icon open as
projects. To make `.html` open in ted on this machine:

```sh
ted --set-html-default      # .html opens in ted
ted --unset-html-default    # back to Safari
```

## Options

```
--theme NAME        colour theme (or TED_THEME); --themes lists them.
                    Without it, ted follows Omarchy's theme when present.
--native-titlebar   keep the standard macOS title bar
-w, --wait          block until the window closes
-n, --new           always open a new window
```

The default theme is `catppuccin-mocha`. Light themes such as `github` and
`catppuccin-latte` work too.
