package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"onionos-filetransfer/internal/storage"
)

// handleUpload receives one file as the raw request body.
//
// A reply sent before the body has been read rarely reaches a browser: Go
// drains only a little of the unread body and then closes the connection, and
// the page sees a network error instead of the status. The page therefore
// settles skip/overwrite, names and space through /api/check first; the early
// rejections below are a safety net for anything that changed in between.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	overwrite := q.Get("overwrite") == "1"

	if r.ContentLength < 0 {
		writeError(w, http.StatusLengthRequired, "length-required", "Content-Length is required.")
		return
	}
	if r.ContentLength > storage.MaxFileSize {
		writeStoreError(w, storage.ErrTooBig)
		return
	}

	if !s.beginUpload() {
		writeError(w, http.StatusServiceUnavailable, "stopping", "The app is closing.")
		return
	}
	defer s.wg.Done()

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-r.Context().Done():
		return
	}

	up, err := s.cfg.Store.Create(path, r.ContentLength, overwrite)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer up.Abort()

	rc := http.NewResponseController(w)
	bufp := s.bufs.Get().(*[]byte)
	defer s.bufs.Put(bufp)
	buf := *bufp

	// io.Copy would not let the deadline move, so the loop is spelled out:
	// each read gets a fresh idle allowance.
	for {
		rc.SetReadDeadline(time.Now().Add(s.cfg.UploadIdle))
		n, rerr := r.Body.Read(buf)
		if n > 0 {
			if _, werr := up.Write(buf[:n]); werr != nil {
				s.cfg.Logf("upload %s: write: %v", path, werr)
				rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
				writeStoreError(w, werr)
				return
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			// The client went away or stalled. Answer anyway: returning
			// without a status would send an implicit 200.
			s.cfg.Logf("upload %s: read: %v", path, rerr)
			w.Header().Set("Connection", "close")
			rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			writeError(w, http.StatusRequestTimeout, "interrupted", "The upload was interrupted.")
			return
		}
	}

	rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
	if err := up.Commit(mtimeFrom(r)); err != nil {
		s.cfg.Logf("upload %s: commit: %v", path, err)
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// mtimeFrom reads the file's modification time, sent as Unix milliseconds
// (what a browser's File.lastModified holds).
func mtimeFrom(r *http.Request) time.Time {
	ms, err := strconv.ParseInt(r.Header.Get("X-Mtime"), 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
