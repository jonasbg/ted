package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Persist the immutable original only once per dirty document. Subsequent
// autosaves contain just the piece list and edited lines, even if the
// original path was replaced or deleted behind Ted's back.
type sessionPiece struct {
	First int      `json:"first,omitempty"`
	Count int      `json:"count"`
	Lines []string `json:"lines,omitempty"`
}

func (t *sessionTab) captureMapped(b *Buffer) {
	// Line and piece contents are immutable. Use independent read caches
	// and re-encode decoded spans only on the private view.
	copy := newBuffer("")
	copy.large = b.large.copyTable()
	copy.b64 = slices.Clone(b.b64)
	copy.encodeAllSpans()
	t.source = copy.large.src
	for _, p := range copy.large.pieces {
		sp := sessionPiece{First: p.first, Count: p.count}
		for _, l := range p.added {
			sp.Lines = append(sp.Lines, string(l))
		}
		t.Pieces = append(t.Pieces, sp)
	}
}

func backingPath(root, name string) string {
	if name == "" || filepath.Base(name) != name || !strings.HasPrefix(name, hashString(root)+".base-") {
		return ""
	}
	return filepath.Join(filepath.Dir(sessionPath(root)), name)
}

// Called under sessionMu. No references to edited pieces enter the backing file.
func (t *sessionTab) writeBacking(root string) error {
	m := t.source
	if m == nil {
		return nil
	}
	defer runtime.KeepAlive(m)
	if path := backingPath(root, m.backing); path != "" {
		if info, err := os.Stat(path); err == nil && info.Size() == int64(len(m.data)) {
			t.Backing = m.backing
			return nil
		}
	}
	f, err := os.CreateTemp(filepath.Dir(sessionPath(root)), hashString(root)+".base-*")
	if err != nil {
		return err
	}
	for i := 0; i < len(m.data); i += pageWindow {
		part := m.data[i:min(i+pageWindow, len(m.data))]
		_, err = f.Write(part)
		forgetPages(part)
		if err != nil {
			break
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	m.backing = filepath.Base(f.Name())
	t.Backing = m.backing
	return nil
}

func (t sessionTab) recoverMapped(root string) (*Buffer, error) {
	path := backingPath(root, t.Backing)
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !canMap || !st.Mode().IsRegular() || st.Size() <= 0 || len(t.Pieces) == 0 {
		return nil, fmt.Errorf("invalid recovery file")
	}
	b, err := loadMapped(path, st)
	if err != nil {
		return nil, err
	}
	tab := b.large
	tab.src.backing = t.Backing
	tab.pieces = nil
	tab.count = 0
	for _, sp := range t.Pieces {
		if sp.Count <= 0 || sp.First < 0 || (len(sp.Lines) > 0 && len(sp.Lines) != sp.Count) || (len(sp.Lines) == 0 && sp.First > tab.src.count-sp.Count) {
			return nil, fmt.Errorf("invalid recovery piece")
		}
		p := linePiece{start: tab.count, first: sp.First, count: sp.Count}
		for _, l := range sp.Lines {
			p.added = append(p.added, []rune(l))
		}
		tab.pieces = append(tab.pieces, p)
		tab.count += p.count
	}
	b.crlf = t.CRLF
	return b, nil
}
