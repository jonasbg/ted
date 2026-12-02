package main

import (
	"bytes"
	"image"
	"strings"
)

// Frontmatter is the YAML (---) or TOML (+++) block some Markdown files
// start with. The preview shows it as a table of keys and values above the
// document instead of a rule and a heading made of its lines.

// fmEntry is one top-level key of the frontmatter.
type fmEntry struct {
	key   string
	value string   // a plain value
	list  []string // a list value, shown as tags
	raw   []string // anything nested, shown as source lines
}

// splitFrontmatter finds a frontmatter block at the start of src. It
// returns the block's lines (without the fences) and src with the block
// blanked out, so byte offsets and line numbers still match the file.
func splitFrontmatter(src []byte) ([]string, []byte, bool) {
	var fence string
	switch {
	case bytes.HasPrefix(src, []byte("---\n")), bytes.HasPrefix(src, []byte("---\r\n")):
		fence = "---"
	case bytes.HasPrefix(src, []byte("+++\n")), bytes.HasPrefix(src, []byte("+++\r\n")):
		fence = "+++"
	default:
		return nil, src, false
	}
	lines := strings.Split(string(src), "\n")
	end := -1
	for i := 1; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], " \r")
		if l == fence || fence == "---" && l == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, src, false
	}
	body := make([]string, 0, end-1)
	for _, l := range lines[1:end] {
		body = append(body, strings.TrimRight(l, "\r"))
	}
	out := bytes.Clone(src)
	n := 0
	for i := 0; i <= end; i++ {
		n += len(lines[i]) + 1
	}
	for i := 0; i < min(n, len(out)); i++ {
		if out[i] != '\n' {
			out[i] = ' '
		}
	}
	return body, out, true
}

// parseFrontmatter reads top-level keys; it is lenient on purpose and
// shows what it does not understand as it is written.
func parseFrontmatter(lines []string, toml bool) []fmEntry {
	sep := ":"
	if toml {
		sep = "="
	}
	var out []fmEntry
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		indented := l[0] == ' ' || l[0] == '\t'
		if !indented && !strings.HasPrefix(t, "- ") {
			if k, v, ok := strings.Cut(l, sep); ok && !strings.ContainsAny(strings.TrimSpace(k), " \t") || ok && toml {
				out = append(out, fmEntry{key: strings.TrimSpace(k)})
				e := &out[len(out)-1]
				v = strings.TrimSpace(v)
				if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
					for _, it := range strings.Split(v[1:len(v)-1], ",") {
						if it = unquote(strings.TrimSpace(it)); it != "" {
							e.list = append(e.list, it)
						}
					}
				} else if v != "|" && v != ">" && v != "|-" && v != ">-" {
					e.value = unquote(v)
				}
				continue
			}
		}
		if len(out) == 0 {
			out = append(out, fmEntry{})
		}
		e := &out[len(out)-1]
		if it, ok := strings.CutPrefix(t, "- "); ok && len(e.raw) == 0 && e.value == "" && !strings.Contains(it, ": ") {
			e.list = append(e.list, unquote(it))
			continue
		}
		e.raw = append(e.raw, l)
	}
	for i := range out {
		e := &out[i]
		if len(e.raw) > 0 && len(e.list) > 0 {
			// a list of maps or the like: show all of it as written
			for j, it := range e.list {
				e.raw = append(e.raw[:j:j], append([]string{"  - " + it}, e.raw[j:]...)...)
			}
			e.list = nil
		}
		if len(e.raw) > 0 && e.value == "" && allFolded(e.raw) {
			// a block scalar (| or >): the text itself
			parts := make([]string, len(e.raw))
			for j, r := range e.raw {
				parts[j] = strings.TrimSpace(r)
			}
			e.value, e.raw = strings.Join(parts, " "), nil
		}
	}
	return out
}

// allFolded reports lines that are all plain text, as in a block scalar.
func allFolded(lines []string) bool {
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "- ") || strings.Contains(t, ": ") || strings.HasSuffix(t, ":") {
			return false
		}
	}
	return true
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// frontmatter lays the entries out as a two-column table in a panel.
func (l *mdLayout) frontmatter(entries []fmEntry, x, w int) {
	if len(entries) == 0 {
		return
	}
	th := l.th
	tc := l.a.tc
	l.doc.blocks = append(l.doc.blocks, mdBlock{l.y, 0})
	padX, padY := l.dp(16), l.dp(12)
	keyPx := l.px * 90 / 100
	keyW := 0
	for _, e := range entries {
		keyW = max(keyW, tc.width(fUIBold, keyPx, e.key))
	}
	keyW = min(keyW, (w-2*padX)/3)
	gapX := l.dp(20)
	vx := x + padX + keyW + gapX
	vw := max(l.dp(60), x+w-padX-vx)
	lh := l.lineH(l.px) * 90 / 100
	y0 := l.y
	bg := len(l.doc.items)
	l.add(mdItem{kind: miFill}) // the panel, sized once the rows are known
	l.y += padY
	for i, e := range entries {
		if i > 0 {
			l.add(mdItem{kind: miFill, r: image.Rect(x+padX, l.y, x+w-padX, l.y+1), col: mixC(th.bg, th.border, 0.7)})
			l.y += l.dp(6)
		}
		top := l.y
		asc, desc := tc.metrics(fUI, l.px)
		kb := top + (lh-(asc+desc))/2 + asc // the value's first baseline
		_, desc = tc.metrics(fUIBold, keyPx)
		l.add(mdItem{kind: miText, r: textAt(x+padX, kb, kb+desc), s: tc.truncate(fUIBold, keyPx, keyW, e.key), f: fUIBold, px: keyPx, col: th.dim})
		var runs []mdRun
		switch {
		case len(e.list) > 0:
			for j, it := range e.list {
				if j > 0 {
					runs = append(runs, mdRun{s: "  ", st: mdStyle{col: th.fg}})
				}
				runs = append(runs, mdRun{s: it, st: mdStyle{code: true, col: th.fg}})
			}
		case len(e.raw) > 0:
			if e.value != "" {
				runs = append(runs, mdRun{s: e.value, st: mdStyle{col: th.fg}}, mdRun{br: true})
			}
			for j, r := range e.raw {
				if j > 0 {
					runs = append(runs, mdRun{br: true})
				}
				runs = append(runs, mdRun{s: strings.ReplaceAll(r, "\t", "    "), st: mdStyle{col: mixC(th.fg, th.bg, 0.15)}})
			}
		case e.value == "":
			runs = []mdRun{{s: "—", st: mdStyle{col: th.faint}}}
		default:
			st := mdStyle{col: th.fg}
			if isWebURL(e.value) {
				st.link = e.value
			}
			runs = []mdRun{{s: e.value, st: st}}
		}
		h := l.flow(runs, vx, vw, l.px, lh, 0)
		l.y = top + max(h, lh) + l.dp(6)
	}
	l.y += padY - l.dp(6)
	l.doc.items[bg] = mdItem{kind: miFill, r: image.Rect(x, y0, x+w, l.y), col: mixC(th.bg, th.fg, 0.04), rad: l.dp(8)}
	l.add(mdItem{kind: miStroke, r: image.Rect(x, y0, x+w, l.y), col: th.border, rad: l.dp(8)})
	l.first = false
	l.after(l.dp(4)) // the next block adds its own gap
}
