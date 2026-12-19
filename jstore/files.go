package jstore

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Carpetas y nombres de los archivos de un store: /<model>/data, /<model>/wal, /<model>/refs y /<model>/index.
const (
	dataDir    = "data"
	walDir     = "wal"
	refsDir    = "refs"
	indexDir   = "index"
	extSegment = ".segment"
	extRecycle = ".recycle"
	extWal     = ".wal"
	extRef     = ".ref"
	extState   = ".state"
	extOps     = ".ops"
	extIndex   = ".index"
	extBtree   = ".btree"
	extBitmap  = ".bitmap"
	extRaw     = ".raw"
)

// paths arma las rutas del store de un modelo.
type paths struct {
	root, model string
}

// dir es una de las cuatro carpetas.
func (p paths) dir(name string) string {
	return filepath.Join(p.root, p.model, name)
}

// segment es <model>-<n>.segment.
func (p paths) segment(n uint32) string {
	return filepath.Join(p.dir(dataDir), fmt.Sprintf("%s-%d%s", p.model, n, extSegment))
}

// recycle es <model>-<n>.recycle.
func (p paths) recycle(n uint32) string {
	return filepath.Join(p.dir(dataDir), fmt.Sprintf("%s-%d%s", p.model, n, extRecycle))
}

// wal es <model>-<lote>.wal.
func (p paths) wal(batch uint64) string {
	return filepath.Join(p.dir(walDir), fmt.Sprintf("%s-%d%s", p.model, batch, extWal))
}

// ref es <model>.ref.
func (p paths) ref() string {
	return filepath.Join(p.dir(refsDir), p.model+extRef)
}

// state es <model>.state.
func (p paths) state() string {
	return filepath.Join(p.dir(refsDir), p.model+extState)
}

// ops es <model>.ops: el índice disperso Op → posición de ReadOps.
func (p paths) ops() string {
	return filepath.Join(p.dir(refsDir), p.model+extOps)
}

// indexDefs es <model>.index: las definiciones de los índices.
func (p paths) indexDefs() string {
	return filepath.Join(p.dir(indexDir), p.model+extIndex)
}

// indexFile es <model>-<name>.btree o .bitmap.
func (p paths) indexFile(name, ext string) string {
	return filepath.Join(p.dir(indexDir), p.model+"-"+name+ext)
}

// dirOf es la carpeta de un archivo.
func dirOf(path string) string {
	return filepath.Dir(path)
}

// numbers da, en orden, los números n de los archivos <model>-<n><ext> de una carpeta.
func (p paths) numbers(dir, ext string) ([]uint64, error) {
	return numbersIn(p.dir(dir), p.model+"-", ext)
}

// numbersIn da, en orden, los números n de los archivos <prefix><n><ext> de una carpeta.
func numbersIn(dir, prefix, ext string) ([]uint64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []uint64{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ext) {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ext), 10, 64)
		if err == nil {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// openFile abre (o crea) un archivo para leer y escribir.
func openFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
}

// sizeOf da el tamaño de un archivo abierto.
func sizeOf(f *os.File) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
