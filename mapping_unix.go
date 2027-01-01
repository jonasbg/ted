//go:build linux || darwin

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

const canMap = true

// MAP_PRIVATE alone does not isolate a mapping from in-place truncation
// (SIGBUS). Map an unlinked, immutable snapshot instead. Reflink where
// available to share the original disk extents until either file changes.
func snapshot(path string, st os.FileInfo) (*mappedSource, error) {
	src, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	// Reject binaries before allocating space for a potentially huge snapshot.
	var head [8000]byte
	n, err := src.ReadAt(head[:], 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if bytes.IndexByte(head[:n], 0) >= 0 {
		return nil, errBinary
	}
	dir := cacheDir()
	if os.MkdirAll(dir, 0700) != nil {
		dir = ""
	}
	tmp, err := os.CreateTemp(dir, ".ted-map-*")
	if err != nil && dir != "" {
		tmp, err = os.CreateTemp("", ".ted-map-*")
	}
	if err != nil {
		return nil, err
	}
	defer tmp.Close()
	if err = os.Remove(tmp.Name()); err != nil {
		return nil, err
	}
	if !cloneFile(tmp, src) {
		if _, err = io.CopyN(tmp, src, st.Size()); err != nil {
			return nil, err
		}
	}
	now, err := src.Stat()
	if err != nil {
		return nil, err
	}
	info, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(st, now) || !now.ModTime().Equal(st.ModTime()) || info.Size() != st.Size() || now.Size() != st.Size() {
		return nil, fmt.Errorf("%s changed while opening", path)
	}
	data, err := unix.Mmap(int(tmp.Fd()), 0, int(st.Size()), unix.PROT_READ, unix.MAP_PRIVATE)
	if err != nil {
		return nil, err
	}
	m := &mappedSource{data: data}
	runtime.AddCleanup(m, func(data []byte) { _ = unix.Munmap(data) }, data)
	return m, nil
}

func forgetPages(data []byte) {
	if len(data) > 0 {
		_ = unix.Madvise(data, unix.MADV_DONTNEED)
	}
}
