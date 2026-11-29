//go:build !unix

package jstore

import "os"

// Fuera de unix no hay flock: los candados no bloquean (un solo proceso por store) y no hay fsync de directorios.

var errWouldBlock error

func lockTry(f *os.File, exclusive bool) error  { return nil }
func lockWait(f *os.File, exclusive bool) error { return nil }
func unlockFile(f *os.File) error               { return nil }
func syncDir(dir string) error                  { return nil }
