package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// gzipStaticMinSize: below this a file is not worth a cache entry; it goes
// through the per-request gzip writer as before.
const gzipStaticMinSize = 256 << 10

type gzipStaticEntry struct {
	size    int64
	modTime int64
	body    []byte
}

// gzipStaticFiles holds the gzip of each large static file, keyed by name and
// replaced when the file's size or modtime changes (a --webui-dir rebuild).
type gzipStaticFiles struct {
	mu sync.Mutex
	m  map[string]*gzipStaticEntry
}

func (c *gzipStaticFiles) get(fsys fs.FS, name string) (*gzipStaticEntry, fs.FileInfo, bool) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, nil, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || fi.Size() < gzipStaticMinSize {
		return nil, nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.m[name]; e != nil && e.size == fi.Size() && e.modTime == fi.ModTime().UnixNano() {
		return e, fi, true
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if _, err := io.Copy(gz, f); err != nil {
		return nil, nil, false
	}
	if err := gz.Close(); err != nil {
		return nil, nil, false
	}
	if c.m == nil {
		c.m = map[string]*gzipStaticEntry{}
	}
	e := &gzipStaticEntry{size: fi.Size(), modTime: fi.ModTime().UnixNano(), body: buf.Bytes()}
	c.m[name] = e
	return e, fi, true
}

// serveGzipStatic answers a GET of a large static file from the cache and
// reports whether it did. Small files, directories and misses return false
// and are served by the caller's ordinary path. ServeContent gives the
// Content-Length (so the browser can show progress) and the 304 handling.
func serveGzipStatic(w http.ResponseWriter, r *http.Request, fsys fs.FS, c *gzipStaticFiles) bool {
	if r.Method != http.MethodGet {
		return false
	}
	name := path.Clean(strings.TrimPrefix(r.URL.Path, "/static/"))
	if name == "." || strings.HasPrefix(name, "..") {
		return false
	}
	e, fi, ok := c.get(fsys, name)
	if !ok {
		return false
	}
	r.Header.Del("Range") // ranges are meaningless on the gzipped entity
	h := w.Header()
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		h.Set("Content-Type", ct)
	}
	h.Set("Content-Encoding", "gzip")
	// ServeContent leaves the length out whenever Content-Encoding is set.
	h.Set("Content-Length", strconv.Itoa(len(e.body)))
	h.Add("Vary", "Accept-Encoding")
	http.ServeContent(w, r, name, fi.ModTime(), bytes.NewReader(e.body))
	return true
}
