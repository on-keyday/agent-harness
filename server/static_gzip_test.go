package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

func TestServeGzipStatic(t *testing.T) {
	big := bytes.Repeat([]byte("wasm-ish "), gzipStaticMinSize/4)
	mod := time.Unix(1_700_000_000, 0)
	fsys := fstest.MapFS{
		"main.wasm": {Data: big, ModTime: mod},
		"small.js":  {Data: []byte("x"), ModTime: mod},
	}
	c := &gzipStaticFiles{}
	get := func(name string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/static/"+name, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		if !serveGzipStatic(rec, req, fsys, c) {
			return nil
		}
		return rec
	}

	rec := get("main.wasm", nil)
	if rec == nil || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Content-Length") == "" {
		t.Fatalf("big file not served gzipped with a length: %v", rec)
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(zr)
	if !bytes.Equal(got, big) {
		t.Fatal("body does not decompress to the file")
	}

	first := c.m["main.wasm"]
	get("main.wasm", nil)
	if c.m["main.wasm"] != first {
		t.Fatal("an unchanged file was compressed again")
	}
	if r := get("main.wasm", map[string]string{"Range": "bytes=0-9"}); r.Code != http.StatusOK {
		t.Fatalf("Range must be ignored on the gzipped entity, got %d", r.Code)
	}
	if r := get("main.wasm", map[string]string{"If-Modified-Since": mod.UTC().Format(http.TimeFormat)}); r.Code != http.StatusNotModified {
		t.Fatalf("revalidation want 304, got %d", r.Code)
	}

	fsys["main.wasm"].ModTime = mod.Add(time.Hour)
	get("main.wasm", nil)
	if c.m["main.wasm"] == first {
		t.Fatal("a changed file kept its stale compressed copy")
	}
	if get("small.js", nil) != nil {
		t.Fatal("a small file must go through the ordinary path")
	}
}
