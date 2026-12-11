package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"onionos-filetransfer/internal/auth"
	"onionos-filetransfer/internal/storage"
)

const testPIN = "424242"

type env struct {
	t      *testing.T
	root   string
	base   string // http://127.0.0.1:port
	srv    *Server
	client *http.Client
	synced int
}

func newEnv(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, root: root}
	cfg := Config{
		Store: store,
		Auth:  auth.New(testPIN),
		Web:   fstest.MapFS{"index.html": {Data: []byte("<title>File Transfer</title>")}},
		Sync:  func() { e.synced++ },
		Logf:  t.Logf,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	e.srv = New(cfg)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.base = "http://" + l.Addr().String()
	go e.srv.Serve(l)
	t.Cleanup(func() {
		e.srv.Shutdown()
		store.Close()
	})

	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar, Timeout: 20 * time.Second}
	return e
}

// do sends a same-origin request, as the page would.
func (e *env) do(method, path string, body io.Reader, hdr map[string]string) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.base+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Origin", e.base)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func (e *env) json(method, path string, v any) *http.Response {
	e.t.Helper()
	b, _ := json.Marshal(v)
	return e.do(method, path, bytes.NewReader(b), map[string]string{"Content-Type": "application/json"})
}

func (e *env) login() {
	e.t.Helper()
	resp := e.json("POST", "/api/login", map[string]string{"pin": testPIN})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		e.t.Fatalf("login status = %d", resp.StatusCode)
	}
}

func (e *env) put(path, body string, overwrite bool) *http.Response {
	e.t.Helper()
	q := url.Values{"path": {path}}
	if overwrite {
		q.Set("overwrite", "1")
	}
	return e.do("PUT", "/api/files?"+q.Encode(), strings.NewReader(body), nil)
}

func status(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want %d (body: %s)", resp.StatusCode, want, b)
	}
}

func tmpParts(root string) []string {
	var found []string
	filepath.WalkDir(filepath.Join(root, storage.TmpDirName), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = append(found, p)
		}
		return nil
	})
	return found
}

func waitNoParts(t *testing.T, root string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(tmpParts(root)) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("temporary files left behind: %v", tmpParts(root))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGuard(t *testing.T) {
	e := newEnv(t, nil)

	// A page reached through a DNS-rebinding hostname.
	req, _ := http.NewRequest("GET", e.base+"/", nil)
	req.Host = "evil.example:8686"
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	status(t, resp, http.StatusForbidden)

	// State-changing requests from another origin, or with none.
	for _, origin := range []string{"", "http://evil.example", "https://" + strings.TrimPrefix(e.base, "http://"), "null"} {
		req, _ := http.NewRequest("POST", e.base+"/api/login", strings.NewReader(`{"pin":"`+testPIN+`"}`))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Origin %q: status = %d, want 403", origin, resp.StatusCode)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("Origin %q: CORS header present", origin)
		}
		resp.Body.Close()
	}

	// The page itself loads without a session, under an IP or localhost.
	resp = e.do("GET", "/", nil, nil)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "File Transfer") {
		t.Errorf("GET / = %d %q", resp.StatusCode, body)
	}
	for _, h := range []string{"localhost:8686", "192.168.1.20:8686", "[::1]:8686", "10.0.0.5"} {
		if !hostAllowed(h) {
			t.Errorf("hostAllowed(%q) = false", h)
		}
	}
	for _, h := range []string{"evil.example", "evil.example:8686", "192.168.1.20.evil.example", ""} {
		if hostAllowed(h) {
			t.Errorf("hostAllowed(%q) = true", h)
		}
	}
}

func TestLogin(t *testing.T) {
	e := newEnv(t, nil)

	status(t, e.do("GET", "/api/session", nil, nil), http.StatusUnauthorized)
	status(t, e.do("GET", "/api/dirs?path=/", nil, nil), http.StatusUnauthorized)
	status(t, e.put("/x.txt", "x", false), http.StatusUnauthorized)

	// A cross-site HTML form cannot send JSON.
	status(t, e.do("POST", "/api/login", strings.NewReader("pin="+testPIN),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}), http.StatusUnsupportedMediaType)

	status(t, e.json("POST", "/api/login", map[string]string{"pin": "000000"}), http.StatusUnauthorized)

	resp := e.json("POST", "/api/login", map[string]string{"pin": testPIN})
	status(t, resp, http.StatusNoContent)
	var c *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == cookieName {
			c = ck
		}
	}
	if c == nil {
		t.Fatal("no session cookie set")
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Secure {
		t.Errorf("cookie attributes: HttpOnly=%v SameSite=%v Path=%q Secure=%v", c.HttpOnly, c.SameSite, c.Path, c.Secure)
	}
	status(t, e.do("GET", "/api/session", nil, nil), http.StatusNoContent)
}

func TestLockout(t *testing.T) {
	e := newEnv(t, nil)
	var last *http.Response
	for range 6 {
		last = e.json("POST", "/api/login", map[string]string{"pin": "000000"})
		last.Body.Close()
	}
	if last.StatusCode != http.StatusTooManyRequests || last.Header.Get("Retry-After") == "" {
		t.Fatalf("after repeated wrong PINs: status = %d, Retry-After = %q", last.StatusCode, last.Header.Get("Retry-After"))
	}
	// Even the right PIN is refused while locked.
	status(t, e.json("POST", "/api/login", map[string]string{"pin": testPIN}), http.StatusTooManyRequests)
}

func TestFolderRoundTrip(t *testing.T) {
	e := newEnv(t, nil)
	e.login()

	status(t, e.do("POST", "/api/dirs?path="+url.QueryEscape("/Roms/GBA"), nil, nil), http.StatusNoContent)

	files := map[string]string{
		"MyGames/a.gba":                  "aaa",
		"MyGames/sub/b.gba":              "bbbb",
		"MyGames/sub/deeper/Pokémon.sav": "save-data",
		"MyGames/empty.txt":              "",
	}
	var entries []storage.CheckEntry
	for p, body := range files {
		entries = append(entries, storage.CheckEntry{Path: p, Size: int64(len(body))})
	}
	entries = append(entries, storage.CheckEntry{Path: "MyGames/emptydir", Dir: true})

	var check struct {
		Results   []string
		FreeBytes *uint64
	}
	resp := e.json("POST", "/api/check", map[string]any{"dest": "/Roms/GBA", "entries": entries})
	if err := json.NewDecoder(resp.Body).Decode(&check); err != nil {
		t.Fatal(err)
	}
	status(t, resp, http.StatusOK)
	for i, r := range check.Results {
		if r != storage.StatusOK {
			t.Errorf("check %s = %s, want ok", entries[i].Path, r)
		}
	}
	if check.FreeBytes == nil || *check.FreeBytes == 0 {
		t.Error("free space not reported")
	}

	mtime := time.Date(2021, 3, 4, 5, 6, 8, 0, time.UTC)
	for p, body := range files {
		q := url.Values{"path": {"/Roms/GBA/" + p}}
		status(t, e.do("PUT", "/api/files?"+q.Encode(), strings.NewReader(body),
			map[string]string{"X-Mtime": fmt.Sprint(mtime.UnixMilli())}), http.StatusCreated)
	}
	status(t, e.do("POST", "/api/dirs?path="+url.QueryEscape("/Roms/GBA/MyGames/emptydir"), nil, nil), http.StatusNoContent)

	for p, body := range files {
		full := filepath.Join(e.root, "Roms", "GBA", filepath.FromSlash(p))
		got, err := os.ReadFile(full)
		if err != nil || string(got) != body {
			t.Errorf("%s = %q, %v; want %q", p, got, err, body)
		}
		if fi, err := os.Stat(full); err == nil && !fi.ModTime().Equal(mtime) {
			t.Errorf("%s mtime = %v, want %v", p, fi.ModTime(), mtime)
		}
	}
	if fi, err := os.Stat(filepath.Join(e.root, "Roms", "GBA", "MyGames", "emptydir")); err != nil || !fi.IsDir() {
		t.Error("empty folder was not created")
	}

	// Listing shows what arrived, folders first.
	var list struct {
		Path, Parent string
		Entries      []storage.Entry
		MaxFileSize  int64
	}
	resp = e.do("GET", "/api/dirs?path="+url.QueryEscape("/Roms/GBA/MyGames"), nil, nil)
	json.NewDecoder(resp.Body).Decode(&list)
	status(t, resp, http.StatusOK)
	var names []string
	for _, en := range list.Entries {
		names = append(names, en.Name)
	}
	if got := strings.Join(names, ","); got != "emptydir,sub,a.gba,empty.txt" {
		t.Errorf("listing = %s", got)
	}
	if list.Parent != "/Roms/GBA" || list.MaxFileSize != storage.MaxFileSize {
		t.Errorf("parent = %q, maxFileSize = %d", list.Parent, list.MaxFileSize)
	}

	// Existing files: refused, then replaced on request.
	status(t, e.put("/Roms/GBA/MyGames/a.gba", "new", false), http.StatusConflict)
	status(t, e.put("/Roms/GBA/MyGames/a.gba", "new", true), http.StatusCreated)
	if got, _ := os.ReadFile(filepath.Join(e.root, "Roms", "GBA", "MyGames", "a.gba")); string(got) != "new" {
		t.Errorf("after overwrite: %q", got)
	}

	status(t, e.put("/Roms/bad:name.gba", "x", false), http.StatusBadRequest)
	status(t, e.put("/../outside.txt", "x", false), http.StatusBadRequest)
	status(t, e.put("/Roms", "x", true), http.StatusConflict)
	status(t, e.do("GET", "/api/dirs?path=/missing", nil, nil), http.StatusNotFound)

	status(t, e.do("POST", "/api/sync", nil, nil), http.StatusNoContent)
	if e.synced != 1 {
		t.Errorf("sync called %d times, want 1", e.synced)
	}
	waitNoParts(t, e.root)
}

func TestCheckLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.login()
	entries := make([]storage.CheckEntry, MaxCheckEntries+1)
	for i := range entries {
		entries[i].Path = fmt.Sprintf("f%d", i)
	}
	status(t, e.json("POST", "/api/check", map[string]any{"dest": "/", "entries": entries}), http.StatusRequestEntityTooLarge)
}

// rawPut speaks HTTP by hand so the test controls exactly what is sent.
func (e *env) rawPut(path string, headers string) (net.Conn, *bufio.Reader) {
	e.t.Helper()
	u, _ := url.Parse(e.base)
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		e.t.Fatal(err)
	}
	var cookie string
	for _, c := range e.client.Jar.Cookies(u) {
		cookie = c.Name + "=" + c.Value
	}
	fmt.Fprintf(conn, "PUT /api/files?path=%s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\n%s\r\n",
		url.QueryEscape(path), u.Host, e.base, cookie, headers)
	return conn, bufio.NewReader(conn)
}

func TestUploadRejectsBadLengths(t *testing.T) {
	e := newEnv(t, nil)
	e.login()

	conn, br := e.rawPut("/nolen.bin", "Transfer-Encoding: chunked\r\n")
	defer conn.Close()
	conn.Write([]byte("5\r\nhello\r\n0\r\n\r\n"))
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, resp, http.StatusLengthRequired)

	conn2, br2 := e.rawPut("/huge.iso", fmt.Sprintf("Content-Length: %d\r\n", int64(storage.MaxFileSize)+1))
	defer conn2.Close()
	resp, err = http.ReadResponse(br2, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, resp, http.StatusRequestEntityTooLarge)
}

func TestSlowUploadOutlivesIdleLimit(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.UploadIdle = 400 * time.Millisecond })
	e.login()

	const chunks = 6
	conn, br := e.rawPut("/slow.bin", fmt.Sprintf("Content-Length: %d\r\n", chunks*4))
	defer conn.Close()
	start := time.Now()
	for range chunks {
		time.Sleep(200 * time.Millisecond)
		conn.Write([]byte("data"))
	}
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, resp, http.StatusCreated)
	if took := time.Since(start); took < 3*400*time.Millisecond/2 {
		t.Fatalf("upload took %v; too fast to prove the idle limit is not a total limit", took)
	}
	got, _ := os.ReadFile(filepath.Join(e.root, "slow.bin"))
	if string(got) != strings.Repeat("data", chunks) {
		t.Errorf("content = %q", got)
	}
}

func TestStalledUploadIsCutAndCleaned(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.UploadIdle = 300 * time.Millisecond })
	e.login()

	conn, br := e.rawPut("/stalled.bin", "Content-Length: 1000\r\n")
	defer conn.Close()
	conn.Write([]byte("partial"))

	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(br, nil)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
			t.Fatalf("stalled upload answered %d", resp.StatusCode)
		}
	}
	waitNoParts(t, e.root)
	if _, err := os.Stat(filepath.Join(e.root, "stalled.bin")); err == nil {
		t.Error("stalled upload left a file at its destination")
	}
}

func TestAbortedUploadIsCleaned(t *testing.T) {
	e := newEnv(t, nil)
	e.login()

	conn, _ := e.rawPut("/aborted.bin", "Content-Length: 1000\r\n")
	conn.Write([]byte("partial"))
	time.Sleep(100 * time.Millisecond)
	conn.Close()

	waitNoParts(t, e.root)
	if _, err := os.Stat(filepath.Join(e.root, "aborted.bin")); err == nil {
		t.Error("aborted upload left a file at its destination")
	}
}

func TestShutdownAbortsUploads(t *testing.T) {
	e := newEnv(t, nil)
	e.login()

	conn, _ := e.rawPut("/inflight.bin", "Content-Length: 1000\r\n")
	defer conn.Close()
	conn.Write([]byte("partial"))
	time.Sleep(100 * time.Millisecond)
	if len(tmpParts(e.root)) != 1 {
		t.Fatalf("expected one upload in progress, found %v", tmpParts(e.root))
	}

	done := make(chan struct{})
	go func() { e.srv.Shutdown(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown did not return while an upload was in flight")
	}
	if left := tmpParts(e.root); len(left) != 0 {
		t.Errorf("temporary files left after Shutdown: %v", left)
	}
	if _, err := os.Stat(filepath.Join(e.root, "inflight.bin")); err == nil {
		t.Error("interrupted upload left a file at its destination")
	}
}
