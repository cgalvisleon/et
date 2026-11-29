package jstore

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// fileKey nombra un archivo de segmento o de backup: segment-<node>-<num> o backup-<node>-<num>.
type fileKey struct {
	backup bool
	node   uint16
	num    uint32
}

// name da el nombre del archivo.
func (k fileKey) name() string {
	prefix := "segment"
	if k.backup {
		prefix = "backup"
	}
	return fmt.Sprintf("%s-%02d-%06d", prefix, k.node, k.num)
}

// parseFileKey lee un nombre segment-NN-NNNNNN o backup-NN-NNNNNN; false si no es uno.
func parseFileKey(name string, backup bool) (fileKey, bool) {
	prefix := "segment-"
	if backup {
		prefix = "backup-"
	}
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return fileKey{}, false
	}
	parts := strings.Split(rest, "-")
	if len(parts) != 2 {
		return fileKey{}, false
	}
	node, err1 := strconv.ParseUint(parts[0], 10, 16)
	num, err2 := strconv.ParseUint(parts[1], 10, 32)
	if err1 != nil || err2 != nil {
		return fileKey{}, false
	}
	return fileKey{backup: backup, node: uint16(node), num: uint32(num)}, true
}

// listFiles da los archivos de segmento o de backup de dir, ordenados por nodo y número.
func listFiles(dir string, backup bool) ([]fileKey, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	keys := []fileKey{}
	for _, e := range entries {
		if k, ok := parseFileKey(e.Name(), backup); ok && !e.IsDir() {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].node != keys[j].node {
			return keys[i].node < keys[j].node
		}
		return keys[i].num < keys[j].num
	})
	return keys, nil
}

// filesOf filtra los archivos de un nodo.
func filesOf(keys []fileKey, node uint16) []fileKey {
	out := []fileKey{}
	for _, k := range keys {
		if k.node == node {
			out = append(out, k)
		}
	}
	return out
}

// scanFile recorre los registros válidos de f desde from y devuelve dónde terminan: se detiene en el primero que no
// es un registro, está cortado o no pasa su CRC (la cola rota de un archivo).
func scanFile(f *os.File, from int64, fn func(off int64, rec record, data []byte) error) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return from, err
	}
	size := info.Size()
	if from >= size {
		return from, nil
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, from, size-from), 1<<20)
	head := make([]byte, recordHeader)
	off := from
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return off, endOf(err)
		}
		rec, ok := decodeRecord(head)
		if !ok || int64(rec.Length) > size-off-recordHeader {
			return off, nil
		}
		data := make([]byte, rec.Length)
		if _, err := io.ReadFull(r, data); err != nil {
			return off, endOf(err)
		}
		if checksum(data) != rec.DataCRC {
			return off, nil
		}
		if err := fn(off, rec, data); err != nil {
			return off, err
		}
		off += recordHeader + int64(rec.Length)
	}
}

// endOf convierte el fin de lectura en nil: un archivo que termina a mitad de registro es una cola rota.
func endOf(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}

// fileCache guarda un *os.File abierto por archivo de segmento o de backup (lectura y escritura).
type fileCache struct {
	mu    sync.Mutex
	files map[fileKey]*os.File
}

// dirOf da el directorio de un archivo.
func (s *Store) dirOf(k fileKey) string {
	if k.backup {
		return s.opts.BackupDir
	}
	return s.opts.SegmentDir
}

// file da el archivo abierto de k, abriéndolo y verificando su encabezado la primera vez.
func (s *Store) file(k fileKey) (*os.File, error) {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if f, ok := s.cache.files[k]; ok {
		return f, nil
	}
	f, err := os.OpenFile(filepath.Join(s.dirOf(k), k.name()), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	head := make([]byte, fileHeader)
	if _, err := f.ReadAt(head, 0); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, k.name(), err)
	}
	if err := checkFileHead(head, k, s.states.storeID); err != nil {
		f.Close()
		return nil, err
	}
	s.cache.files[k] = f
	return f, nil
}

// createFile crea el archivo k con su encabezado, con fsync del archivo y de su directorio.
func (s *Store) createFile(k fileKey) (*os.File, error) {
	dir := s.dirOf(k)
	f, err := os.OpenFile(filepath.Join(dir, k.name()), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	head := fileHead{Key: k, StoreID: s.states.storeID, Created: time.Now().UnixMilli()}
	if _, err := f.WriteAt(head.encode(), 0); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err := syncDir(dir); err != nil {
		f.Close()
		return nil, err
	}
	s.cache.mu.Lock()
	s.cache.files[k] = f
	s.cache.mu.Unlock()
	return f, nil
}

// removeFile cierra y borra el archivo k, con fsync de su directorio.
func (s *Store) removeFile(k fileKey) error {
	s.cache.mu.Lock()
	if f, ok := s.cache.files[k]; ok {
		f.Close()
		delete(s.cache.files, k)
	}
	s.cache.mu.Unlock()
	if err := os.Remove(filepath.Join(s.dirOf(k), k.name())); err != nil {
		return err
	}
	return syncDir(s.dirOf(k))
}

// closeFiles cierra todos los archivos abiertos.
func (s *Store) closeFiles() {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	for k, f := range s.cache.files {
		f.Close()
		delete(s.cache.files, k)
	}
}
