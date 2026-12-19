//go:build unix

package jstore

import (
	"os"
	"syscall"
)

// diskSize es lo que un archivo ocupa de verdad en disco (sin sus huecos); -1 si no se puede saber.
func diskSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1
	}
	return st.Blocks * 512
}
