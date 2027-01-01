//go:build !linux && !darwin

package main

import "os"

const canMap = false

func snapshot(string, os.FileInfo) (*mappedSource, error) { return nil, os.ErrInvalid }
func forgetPages([]byte)                                  {}
