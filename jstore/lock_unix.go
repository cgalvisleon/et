//go:build unix

package jstore

import (
	"errors"
	"os"
	"syscall"
)

// errWouldBlock: otro proceso, o el mismo con otra apertura, tiene el candado.
var errWouldBlock = errors.New("jstore: candado tomado")

// lockTry toma un flock compartido o exclusivo sin esperar; errWouldBlock si otro lo tiene.
func lockTry(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errWouldBlock
	}
	return err
}

// lockWait toma un flock compartido o exclusivo, esperando si otro lo tiene.
func lockWait(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	return syscall.Flock(int(f.Fd()), how)
}

// unlockFile suelta el flock de f.
func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// syncDir hace fsync de un directorio: el fsync de un archivo no cubre su entrada en el directorio.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	err = d.Sync()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP) {
		return nil
	}
	return err
}
