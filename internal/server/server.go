// Package server is the HTTP side of the app: the web page, the JSON API the
// page talks to, and the upload endpoint.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"onionos-filetransfer/internal/auth"
	"onionos-filetransfer/internal/storage"
)

const (
	cookieName = "ft_session"
	// MaxCheckEntries bounds one /api/check call so its JSON stays small on a
	// device with very little RAM.
	MaxCheckEntries = 500
	maxJSONBody     = 1 << 20
	copyBufSize     = 256 << 10
)

type Config struct {
	Store *storage.Store
	Auth  *auth.Auth
	Web   fs.FS  // index.html and its assets
	Sync  func() // flushes writes to the storage medium

	// MaxUploads caps uploads handled at once. Default 4.
	MaxUploads int
	// UploadIdle is how long an upload may go without receiving a byte.
	// Default 60s. It is an idle limit, not a total: a large file over slow
	// Wi-Fi may take many minutes.
	UploadIdle time.Duration
	Logf       func(format string, args ...any)
}

type Server struct {
	cfg  Config
	http *http.Server
	sem  chan struct{}
	bufs sync.Pool

	mu      sync.Mutex
	closing bool
	wg      sync.WaitGroup // uploads that may touch the store
}

func New(cfg Config) *Server {
	if cfg.MaxUploads <= 0 {
		cfg.MaxUploads = 4
	}
	if cfg.UploadIdle <= 0 {
		cfg.UploadIdle = 60 * time.Second
	}
	if cfg.Sync == nil {
		cfg.Sync = func() {}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	s := &Server{cfg: cfg, sem: make(chan struct{}, cfg.MaxUploads)}
	s.bufs.New = func() any { b := make([]byte, copyBufSize); return &b }

	// These limits cover headers and the small JSON requests. The upload
	// handler replaces the read and write deadlines for its own connection,
	// because WriteTimeout is armed when the request header is read and would
	// otherwise cut off the reply to any upload longer than itself.
	s.http = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	return s
}

func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/session", s.handleSession)
	api.HandleFunc("GET /api/dirs", s.handleList)
	api.HandleFunc("POST /api/dirs", s.handleMkdir)
	api.HandleFunc("POST /api/check", s.handleCheck)
	api.HandleFunc("PUT /api/files", s.handleUpload)
	api.HandleFunc("POST /api/sync", s.handleSync)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.Handle("/api/", s.requireSession(api))
	mux.Handle("/", s.static())
	return guard(mux)
}

// static serves the web page. It is registered for every method because a
// method-specific "/" pattern would conflict with the "/api/" subtree.
func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.cfg.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "bad-request", "Method not allowed.")
			return
		}
		files.ServeHTTP(w, r)
	})
}

// Serve accepts connections on l until Shutdown.
func (s *Server) Serve(l net.Listener) error {
	err := s.http.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown stops accepting, gives idle requests a moment to finish, then
// closes the remaining connections so uploads in flight fail and clean up
// after themselves. It returns once no upload is touching the store.
func (s *Server) Shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.http.Shutdown(ctx); err != nil {
		s.http.Close()
	}
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.wg.Wait()
}

// beginUpload registers an upload unless the server is shutting down, so
// Shutdown can wait for every upload that might still touch the store.
func (s *Server) beginUpload() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.wg.Add(1)
	return true
}

func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil || !s.cfg.Auth.Valid(c.Value) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Enter the PIN shown on the device.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	token, err := s.cfg.Auth.Login(req.PIN)
	var locked *auth.LockedError
	switch {
	case errors.As(err, &locked):
		secs := int(locked.RetryAfter.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":      "locked",
			"message":    "Too many wrong PINs.",
			"retryAfter": secs,
		})
		return
	case errors.Is(err, auth.ErrWrongPIN):
		writeError(w, http.StatusUnauthorized, "wrong-pin", "Wrong PIN.")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// No Secure attribute: the page is served over plain HTTP on the LAN.
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	l, err := s.cfg.Store.List(r.URL.Query().Get("path"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	resp := struct {
		*storage.Listing
		FreeBytes   *uint64 `json:"freeBytes"`
		MaxFileSize int64   `json:"maxFileSize"`
	}{Listing: l, MaxFileSize: storage.MaxFileSize}
	if free, ok := s.cfg.Store.Free(); ok {
		resp.FreeBytes = &free
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	if err := s.cfg.Store.MkdirAll(r.URL.Query().Get("path")); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dest    string               `json:"dest"`
		Entries []storage.CheckEntry `json:"entries"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Entries) > MaxCheckEntries {
		writeError(w, http.StatusRequestEntityTooLarge, "too-many", "Too many entries in one check.")
		return
	}
	results, err := s.cfg.Store.Check(req.Dest, req.Entries)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	resp := struct {
		Results   []string `json:"results"`
		FreeBytes *uint64  `json:"freeBytes"`
	}{Results: results}
	if free, ok := s.cfg.Store.Free(); ok {
		resp.FreeBytes = &free
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	s.cfg.Sync()
	w.WriteHeader(http.StatusNoContent)
}

// readJSON decodes a small JSON body. Requiring the JSON content type keeps
// plain HTML forms on other sites from posting here.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "bad-request", "Content-Type must be application/json.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad-request", "Malformed request.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}

func writeStoreError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.Is(err, storage.ErrBadName):
		status, code = http.StatusBadRequest, storage.StatusBadName
	case errors.Is(err, storage.ErrExists):
		status, code = http.StatusConflict, storage.StatusExists
	case errors.Is(err, storage.ErrConflict):
		status, code = http.StatusConflict, storage.StatusConflict
	case errors.Is(err, storage.ErrTooBig):
		status, code = http.StatusRequestEntityTooLarge, storage.StatusTooBig
	case errors.Is(err, storage.ErrNotFound):
		status, code = http.StatusNotFound, "not-found"
	case errors.Is(err, storage.ErrNoSpace):
		status, code = http.StatusInsufficientStorage, "no-space"
	case errors.Is(err, storage.ErrShort):
		status, code = http.StatusBadRequest, "short"
	}
	writeError(w, status, code, err.Error())
}
