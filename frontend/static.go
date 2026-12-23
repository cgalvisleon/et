package frontend

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// entryFiles: the files that say which version is loaded, revalidated on every load (the same list as the static
// routes of ettp/v2)
var entryFiles = map[string]bool{
	"index.html":       true,
	"mf-manifest.json": true,
	"mf-stats.json":    true,
	"remoteEntry.js":   true,
}

// hashedRx: a file with a content hash in its name (index-BqzK3a1x.js), the same bytes forever (as ettp/v2)
var hashedRx = regexp.MustCompile(`[-.][A-Za-z0-9_-]{8,}\.[A-Za-z0-9]+$`)

// compressible: the extensions served gzipped when the browser accepts it
var compressible = map[string]bool{
	".html": true, ".js": true, ".mjs": true, ".css": true, ".json": true, ".map": true, ".svg": true, ".txt": true,
	".xml": true, ".webmanifest": true, ".wasm": true,
}

const (
	CacheNoCache   = "no-cache"
	CacheImmutable = "public, max-age=31536000, immutable"
)

func init() {
	// The types the Go table lacks (a scratch image has no /etc/mime.types); with nosniff a wrong type breaks the file
	for ext, kind := range map[string]string{
		".woff2":       "font/woff2",
		".woff":        "font/woff",
		".ttf":         "font/ttf",
		".otf":         "font/otf",
		".ico":         "image/x-icon",
		".map":         "application/json",
		".webmanifest": "application/manifest+json",
		".txt":         "text/plain; charset=utf-8",
	} {
		_ = mime.AddExtensionType(ext, kind)
	}
}

/**
* asset: A file of the build with its validator, its cache policy and, if it pays, its gzipped bytes
**/
type asset struct {
	etag  string
	cache string
	gz    []byte
}

/**
* cacheOf: The Cache-Control of a file: no-cache for an entry (or any .html), immutable for a hashed one and no-cache
* for the rest (public/ files keep their name across builds: they are revalidated with their ETag)
* @param name string
* @return string
**/
func cacheOf(name string) string {
	base := path.Base(name)
	if entryFiles[base] || strings.HasSuffix(base, ".html") {
		return CacheNoCache
	}

	if hashedRx.MatchString(base) {
		return CacheImmutable
	}

	return CacheNoCache
}

/**
* hidden: A path with a segment that starts with a dot (.gitkeep, .env): never served
* @param name string
* @return bool
**/
func hidden(name string) bool {
	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, ".") {
			return true
		}
	}

	return false
}

/**
* indexAssets: Every file of the build with its ETag (sha256 of its bytes) and the gzip of the compressible ones
* @param dist fs.FS
* @return map[string]*asset, error
**/
func indexAssets(dist fs.FS) (map[string]*asset, error) {
	result := map[string]*asset{}
	err := fs.WalkDir(dist, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || hidden(name) {
			return nil
		}

		data, err := fs.ReadFile(dist, name)
		if err != nil {
			return err
		}

		sum := sha256.Sum256(data)
		item := &asset{
			etag:  `"` + hex.EncodeToString(sum[:12]) + `"`,
			cache: cacheOf(name),
		}
		if compressible[path.Ext(name)] && len(data) > 1024 {
			item.gz = gzipOf(data)
		}
		result[name] = item
		return nil
	})

	return result, err
}

/**
* gzipOf: The gzipped bytes, or nil when they do not save a tenth
* @param data []byte
* @return []byte
**/
func gzipOf(data []byte) []byte {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	if _, err := zw.Write(data); err != nil {
		return nil
	}
	if err := zw.Close(); err != nil {
		return nil
	}

	if buf.Len() > len(data)*9/10 {
		return nil
	}

	return buf.Bytes()
}

/**
* acceptsGzip: The browser accepts gzip (gzip or * with a q above 0)
* @param r *http.Request
* @return bool
**/
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		name = strings.TrimSpace(name)
		if !strings.EqualFold(name, "gzip") && name != "*" {
			continue
		}

		q := 1.0
		if _, value, ok := strings.Cut(strings.ReplaceAll(params, " ", ""), "q="); ok {
			parsed, err := strconv.ParseFloat(value, 64)
			if err != nil {
				continue
			}
			q = parsed
		}
		if q > 0 {
			return true
		}
	}

	return false
}

/**
* wantsPage: A page of the SPA: a path without an extension (the browser asks for html, or it is the app itself)
* @param name string
* @return bool
**/
func wantsPage(name string) bool {
	return path.Ext(name) == ""
}

/**
* serveStatic: Serves a file of the build under the base path, the page of the SPA (Fallback) for a route without an
* extension, 404 for a missing file (never the page in place of a script) and 405 for anything but GET and HEAD
* @param w http.ResponseWriter, r *http.Request
**/
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpError(w, r, http.StatusMethodNotAllowed, MSG_METHOD_NOT_ALLOW)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, s.cfg.Path)
	name := strings.TrimPrefix(path.Clean("/"+rest), "/")
	if name == "" {
		name = s.cfg.Fallback
	}

	item, ok := s.assets[name]
	if !ok {
		if hidden(name) || !wantsPage(name) {
			httpError(w, r, http.StatusNotFound, MSG_NOT_FOUND)
			return
		}
		name = s.cfg.Fallback
		item = s.assets[name]
	}

	s.serveAsset(w, r, name, item)
}

/**
* serveAsset: Writes a file with its Cache-Control and ETag (If-None-Match answers 304), gzipped if it pays
* @param w http.ResponseWriter, r *http.Request, name string, item *asset
**/
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string, item *asset) {
	h := w.Header()
	h.Set("Cache-Control", item.cache)
	if kind := mime.TypeByExtension(path.Ext(name)); kind != "" {
		h.Set("Content-Type", kind)
	}

	if item.gz != nil {
		h.Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			h.Set("Content-Encoding", "gzip")
			h.Set("ETag", strings.TrimSuffix(item.etag, `"`)+`-gz"`)
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(item.gz))
			return
		}
	}

	f, err := s.cfg.Dist.Open(name)
	if err != nil {
		httpError(w, r, http.StatusNotFound, MSG_NOT_FOUND)
		return
	}
	defer f.Close()

	h.Set("ETag", item.etag)
	if seeker, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, time.Time{}, seeker)
		return
	}

	data, err := io.ReadAll(f)
	if err != nil {
		httpError(w, r, http.StatusInternalServerError, MSG_UNAVAILABLE)
		return
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
