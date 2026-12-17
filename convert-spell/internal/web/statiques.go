// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The interface's style sheets and scripts (static/) are in the binary, the same for the life of
// the process. Each has an ETag, its content's digest, and the browser asks again at each page
// (no-cache): an unchanged file comes back as a 304, without its body, and a package upgrade is
// seen at once. Those that gain by it are also kept gzipped, made once, with their own ETag, for
// the browsers that accept it. The pages are never compressed: they carry the CSRF token, which a
// compressed answer would leak to whoever can measure its size (BREACH).

type staticFile struct {
	kind           string // Content-Type
	plain, gz      []byte // gz nil: not worth it
	etag, etagGzip string
}

type staticFiles map[string]staticFile

// staticSet reads static/ once per process: every Server serves the same files.
var staticSet = sync.OnceValues(func() (staticFiles, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	return loadStatic(sub)
})

func loadStatic(fsys fs.FS) (staticFiles, error) {
	files := staticFiles{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		plain, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(plain)
		tag := hex.EncodeToString(digest[:12])
		f := staticFile{kind: mime.TypeByExtension(path.Ext(name)), plain: plain, etag: `"` + tag + `"`}
		if f.kind == "" {
			f.kind = http.DetectContentType(plain)
		}
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		if _, err := z.Write(plain); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		// A tenth less at least, or the plain file: unpacking costs too.
		if b.Len() < len(plain)-len(plain)/10 {
			f.gz, f.etagGzip = b.Bytes(), `"`+tag+`-gz"`
		}
		files[name] = f
		return nil
	})
	return files, err
}

// ServeHTTP serves one file, its path without the prefix; nothing else, no directory's list.
func (files staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := files[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.kind)
	h.Set("Cache-Control", "no-cache")
	h.Add("Vary", "Accept-Encoding")
	body, etag := f.plain, f.etag
	if f.gz != nil && acceptsGzip(r.Header.Values("Accept-Encoding")) {
		body, etag = f.gz, f.etagGzip
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("ETag", etag)
	// If-None-Match, HEAD and ranges; no date: the ETag says it all.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

// acceptsGzip reads Accept-Encoding: gzip (or x-gzip) named decides, with a weight above zero;
// otherwise « * » does.
func acceptsGzip(values []string) bool {
	star := false
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			name, params, _ := strings.Cut(part, ";")
			q := 1.0
			if k, w, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				var err error
				if q, err = strconv.ParseFloat(strings.TrimSpace(w), 64); err != nil {
					q = 0
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip", "x-gzip":
				return q > 0
			case "*":
				star = q > 0
			}
		}
	}
	return star
}
