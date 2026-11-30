package garuda

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"

	"sinta-scraper/internal/sinta"
)

// fakeFetch = challengeFetcher bertingkat: jawaban diambil berurutan dari
// steps (bila habis, ulangi terakhir) + mencatat tiap panggilan.
type fakeFetch struct {
	mu    sync.Mutex
	steps []fetchStep
	calls []string // "ua|cookie" tiap panggilan
	urls  []string // URL target tiap panggilan (bukti kita GET ke host final)
}

type fetchStep struct {
	st    int
	body  string
	final string // URL final hasil redirect; "" = tanpa redirect (final = rawURL)
	err   error
}

func (f *fakeFetch) get(rawURL, referer, ua, cookie string) (int, []byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ua+"|"+cookie)
	f.urls = append(f.urls, rawURL)
	i := len(f.calls) - 1
	if i >= len(f.steps) {
		i = len(f.steps) - 1
	}
	s := f.steps[i]
	final := s.final
	if final == "" {
		final = rawURL
	}
	return s.st, []byte(s.body), final, s.err
}

// fakeBody = bodyFetcher buatan (TANPA browser di test) — mencatat URL yg dibaca.
type fakeBody struct {
	mu    sync.Mutex
	calls []string
	st    int
	body  string
	final string
	err   error
}

func (b *fakeBody) run(rawURL string) (int, []byte, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, rawURL)
	final := b.final
	if final == "" {
		final = rawURL
	}
	return b.st, []byte(b.body), final, b.err
}

type fakeSolver struct {
	mu      sync.Mutex
	calls   int
	cookie  string
	ua      string
	err     error
	lastURL string
}

func (s *fakeSolver) run(rawURL string) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.lastURL = rawURL
	return s.cookie, s.ua, s.err
}

func newTestHybrid(f *fakeFetch, s *fakeSolver) *Hybrid {
	h := NewHybrid()
	h.fetch = f
	h.solve = s.run
	h.body = (&fakeBody{}).run // TANPA browser di test
	return h
}

func TestIsChallenge(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"403 just-a-moment", 403, "<title>Just a moment...</title>", true},
		{"403 cdn-cgi", 403, `<script src="/cdn-cgi/challenge-platform/x"></script>`, true},
		{"403 cf_chl_opt", 403, `var cf_chl_opt = {cType: 'managed'}`, true},
		{"403 cf-chl-", 403, `id="cf-chl-widget"`, true},
		{"403 polos", 403, "Forbidden", false},
		{"468 SafeLine tanpa body", 468, "", true},
		{"468 SafeLine body polos", 468, "Forbidden", true},
		{"200 dgn beacon cdn-cgi", 200, "/cdn-cgi/challenge-platform/", false},
		{"200 dgn teks just a moment", 200, "Just a moment", false},
		{"404 challenge-ish", 404, "Just a moment", false},
	}
	for _, c := range cases {
		if got := isChallenge(c.status, []byte(c.body)); got != c.want {
			t.Errorf("%s: isChallenge = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://joiv.org/index.php/joiv/oai?verb=Identify": "joiv.org",
		"http://jtrolis.ub.ac.id:8080/x":                    "jtrolis.ub.ac.id",
		"bukan-url":                                         "",
	}
	for in, want := range cases {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSolverOut(t *testing.T) {
	// kasus sukses
	ck, ua, err := parseSolverOut(`{"ok":true,"cookie":"cf_clearance=abc","ua":"Chrome/154","status":200,"ms":7500,"err":""}`)
	if err != nil || ck != "cf_clearance=abc" || ua != "Chrome/154" {
		t.Fatalf("sukses: ck=%q ua=%q err=%v", ck, ua, err)
	}
	// sukses dgn noise sebelum JSON (stdout boleh kotor)
	ck, _, err = parseSolverOut("warning: blah\n{\"ok\":true,\"cookie\":\"c=1\",\"ua\":\"u\"}")
	if err != nil || ck != "c=1" {
		t.Fatalf("noise: ck=%q err=%v", ck, err)
	}
	// solver melapor gagal
	_, _, err = parseSolverOut(`{"ok":false,"cookie":"","ua":"","status":0,"ms":1000,"err":"challenge tak lolos"}`)
	if err == nil || !strings.Contains(err.Error(), "challenge tak lolos") {
		t.Fatalf("ok=false: err=%v", err)
	}
	// ok=false tanpa keterangan → pesan default
	_, _, err = parseSolverOut(`{"ok":false}`)
	if err == nil || !strings.Contains(err.Error(), "ok=false") {
		t.Fatalf("ok=false kosong: err=%v", err)
	}
	// output bukan JSON
	_, _, err = parseSolverOut("Traceback: something exploded")
	if err == nil || !strings.Contains(err.Error(), "parse output solver") {
		t.Fatalf("bukan JSON: err=%v", err)
	}
}

// Kelas TLS: 403 challenge tanpa cookie → solve → retry dgn cookie+UA solver → 200.
func TestFetchSolveRetry(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{
		{st: 403, body: "<title>Just a moment...</title>"},
		{st: 200, body: "HALAMAN-ASLI"},
	}}
	s := &fakeSolver{cookie: "cf_clearance=z", ua: "Chrome/154-ua"}
	h := newTestHybrid(f, s)

	st, body, _, err := h.Fetch("https://joiv.org/index.php/joiv", DefaultReferer)
	if err != nil {
		t.Fatal(err)
	}
	if st != 200 || string(body) != "HALAMAN-ASLI" {
		t.Fatalf("st=%d body=%q", st, string(body))
	}
	if s.calls != 1 || h.Solves() != 1 {
		t.Fatalf("solve calls=%d solves=%d, want 1", s.calls, h.Solves())
	}
	if len(f.calls) != 2 {
		t.Fatalf("fetch calls=%d, want 2", len(f.calls))
	}
	if !strings.HasSuffix(f.calls[0], "|") {
		t.Errorf("panggilan-1 tanpa cookie: %q", f.calls[0])
	}
	if f.calls[1] != "Chrome/154-ua|cf_clearance=z" {
		t.Errorf("panggilan-2 = %q, want cookie+UA solver", f.calls[1])
	}
	// kredensial ter-cache utk host → request berikutnya langsung bawa cookie
	if got := h.cache["joiv.org"]; got.cookie != "cf_clearance=z" || got.ua != "Chrome/154-ua" {
		t.Errorf("cache = %+v", got)
	}
}

// Cache terisi tapi cookie sudah mati → tetap challenge → re-solve.
func TestFetchCookieMatiResolve(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{
		{st: 403, body: "Just a moment..."},
		{st: 200, body: "OK"},
	}}
	s := &fakeSolver{cookie: "cf_clearance=baru", ua: "Chrome/154-ua"}
	h := newTestHybrid(f, s)
	h.cache["joiv.org"] = hostCred{cookie: "cf_clearance=mati", ua: "Chrome/154-ua"}

	st, _, _, err := h.Fetch("https://joiv.org/x", "")
	if err != nil || st != 200 {
		t.Fatalf("st=%d err=%v", st, err)
	}
	if f.calls[0] != "Chrome/154-ua|cf_clearance=mati" {
		t.Errorf("panggilan-1 harus bawa cookie lama: %q", f.calls[0])
	}
	if s.calls != 1 {
		t.Errorf("solve calls=%d, want 1 (re-solve)", s.calls)
	}
	if got := h.cache["joiv.org"]; got.cookie != "cf_clearance=baru" {
		t.Errorf("cache belum diperbarui: %+v", got)
	}
}

// 403 TANPA penanda challenge → jangan panggil solver.
func TestFetch403TanpaMarkerTanpaSolve(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{{st: 403, body: "Forbidden by policy"}}}
	s := &fakeSolver{}
	h := newTestHybrid(f, s)

	st, _, _, err := h.Fetch("https://x.org/a", "")
	if err != nil || st != 403 {
		t.Fatalf("st=%d err=%v", st, err)
	}
	if s.calls != 0 || h.Solves() != 0 {
		t.Errorf("solve calls=%d, want 0", s.calls)
	}
	if len(f.calls) != 1 {
		t.Errorf("fetch calls=%d, want 1 (tanpa retry)", len(f.calls))
	}
}

// 200 (kelas TLS selesai di lapis tls-client) → tanpa solve, satu panggilan.
func TestFetchLangsung200(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{{st: 200, body: "halo"}}}
	s := &fakeSolver{}
	h := newTestHybrid(f, s)

	st, body, _, err := h.Fetch("https://jtrolis.ub.ac.id/x", "ref")
	if err != nil || st != 200 || string(body) != "halo" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if s.calls != 0 {
		t.Errorf("solve calls=%d, want 0", s.calls)
	}
	if f.calls[0] != chromeUA+"|" {
		t.Errorf("panggilan-1 = %q, want chromeUA tanpa cookie", f.calls[0])
	}
}

// Solver gagal → error berstatus 403 (terminal di Client.Get), tanpa retry fetch.
func TestFetchSolverGagal(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{{st: 403, body: "Just a moment..."}}}
	s := &fakeSolver{err: errors.New("nodriver tak terpasang")}
	h := newTestHybrid(f, s)

	st, _, _, err := h.Fetch("https://joiv.org/x", "")
	if st != 403 {
		t.Fatalf("st=%d, want 403", st)
	}
	if err == nil || !strings.Contains(err.Error(), "solver gagal") ||
		!strings.Contains(err.Error(), "nodriver") {
		t.Fatalf("err=%v", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("fetch calls=%d, want 1 (tanpa retry)", len(f.calls))
	}
}

// Transport error langsung diteruskan (tanpa solve).
func TestFetchTransportError(t *testing.T) {
	f := &fakeFetch{steps: []fetchStep{{st: 0, err: errors.New("connection reset")}}}
	s := &fakeSolver{}
	h := newTestHybrid(f, s)

	_, _, _, err := h.Fetch("https://x.org/", "")
	if err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("err=%v", err)
	}
	if s.calls != 0 {
		t.Errorf("solve calls=%d, want 0", s.calls)
	}
}

// ---------- perbaikan G-f (doc 44 §5): subjek = HOST FINAL ----------

// Challenge datang dari host TUJUAN hasil redirect → solve & retry HARUS ke
// URL final (joinCookies menyaring dgn host final), cache di bawah host final.
func TestFetchSolveDiHostFinal(t *testing.T) {
	const doi = "https://doi.org/10.62527/joiv.10.5.4482"
	const tujuan = "https://joiv.org/index.php/joiv/article/view/4482"
	f := &fakeFetch{steps: []fetchStep{
		{st: 403, body: "<title>Just a moment...</title>", final: tujuan},
		{st: 200, body: "HALAMAN-JOIV"},
	}}
	s := &fakeSolver{cookie: "cf_clearance=z", ua: "Chrome/154-ua"}
	h := newTestHybrid(f, s)

	st, body, _, err := h.Fetch(doi, DefaultReferer)
	if err != nil || st != 200 || string(body) != "HALAMAN-JOIV" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if s.lastURL != tujuan {
		t.Errorf("solve dilakukan di %q, want URL TUJUAN %q", s.lastURL, tujuan)
	}
	if len(f.urls) != 2 || f.urls[1] != tujuan {
		t.Errorf("retry target = %v, want kedua-keduanya ke %q", f.urls, tujuan)
	}
	if got := h.cache["joiv.org"]; got.cookie != "cf_clearance=z" {
		t.Errorf("cache[ joiv.org ] = %+v, want cookie solver", got)
	}
	if _, ok := h.cache["doi.org"]; ok {
		t.Errorf("doi.org TIDAK boleh jadi kunci cache (host bukan pemilik cookie)")
	}
}

// Kredensial host final sudah di-cache (oleh artikel lain) → dipakai langsung
// tanpa solve — inilah efisiensi "1 solve / host, bukan 1 / artikel".
func TestFetchPakaiCacheHostFinal(t *testing.T) {
	const doi = "https://doi.org/10.18517/ijaseit.14.3.1"
	const tujuan = "https://ijaseit.insightsociety.org/index.php/ijaseit/article/view/14338"
	f := &fakeFetch{steps: []fetchStep{
		{st: 403, body: "Just a moment...", final: tujuan},
		{st: 200, body: "OK-FINAL"},
	}}
	s := &fakeSolver{}
	h := newTestHybrid(f, s)
	h.cache["ijaseit.insightsociety.org"] = hostCred{cookie: "cf_clearance=ada", ua: "Chrome/154-ua"}

	st, body, _, err := h.Fetch(doi, "")
	if err != nil || st != 200 || string(body) != "OK-FINAL" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if s.calls != 0 || h.Solves() != 0 {
		t.Errorf("solve calls=%d, want 0 (kredensial host final sudah ada)", s.calls)
	}
	if f.calls[1] != "Chrome/154-ua|cf_clearance=ada" {
		t.Errorf("retry = %q, want cookie+UA host final", f.calls[1])
	}
	if f.urls[1] != tujuan {
		t.Errorf("retry ke %q, want %q", f.urls[1], tujuan)
	}
}

// Retry SETELAH solve masih challenge (kelas SafeLine 468) → host ditandai
// dead + isi halaman dibaca langsung dari browser.
func TestFetchConfirmMasihChallengeKeBrowser(t *testing.T) {
	const tujuan = "https://jpm.ejournal.unsri.ac.id/index.php/jpm/article/view/2005"
	f := &fakeFetch{steps: []fetchStep{
		{st: statusWAF468, body: "SafeLine challenge"},
		{st: statusWAF468, body: "SafeLine challenge"},
	}}
	s := &fakeSolver{cookie: "sl-session=x", ua: "Chrome/154-ua"}
	b := &fakeBody{st: 200, body: "HALAMAN-ASLI-DARI-BROWSER"}
	h := NewHybrid()
	h.fetch, h.solve, h.body = f, s.run, b.run

	st, body, _, err := h.Fetch(tujuan, "")
	if err != nil || st != 200 || string(body) != "HALAMAN-ASLI-DARI-BROWSER" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if len(b.calls) != 1 || b.calls[0] != tujuan {
		t.Errorf("browser membaca %v, want [%s]", b.calls, tujuan)
	}
	if !h.dead["jpm.ejournal.unsri.ac.id"] {
		t.Errorf("host belum ditandai dead")
	}
	if len(f.calls) != 2 {
		t.Errorf("fetch calls=%d, want 2 (tak ada GET ke-3 setelah browser)", len(f.calls))
	}
}

// Host sudah dead → artikel berikutnya LANGSUNG jalur browser (tanpa GET +
// tanpa solve) — hemat utk kelas yg HTTP-nya memang tak menembus.
func TestFetchHostDeadLangsungBrowser(t *testing.T) {
	const tujuan = "https://jpm.ejournal.unsri.ac.id/index.php/jpm/article/view/2006"
	f := &fakeFetch{}
	s := &fakeSolver{}
	b := &fakeBody{st: 200, body: "BROWSER-LANGSUNG"}
	h := NewHybrid()
	h.fetch, h.solve, h.body = f, s.run, b.run
	h.dead["jpm.ejournal.unsri.ac.id"] = true

	st, body, _, err := h.Fetch(tujuan, "")
	if err != nil || st != 200 || string(body) != "BROWSER-LANGSUNG" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if len(f.calls) != 0 {
		t.Errorf("fetch calls=%d, want 0 (host dead — tanpa HTTP)", len(f.calls))
	}
	if s.calls != 0 {
		t.Errorf("solve calls=%d, want 0", s.calls)
	}
	if len(b.calls) != 1 {
		t.Errorf("browser calls=%d, want 1", len(b.calls))
	}
}

// finalURL = pembaca URL hop terakhir dari resp.Request (bukti mekanisme yg
// dipakai tlsFetcher — bila transport tak menyediakan → "" = perilaku lama).
func TestFinalURLHelper(t *testing.T) {
	if got := finalURL(nil); got != "" {
		t.Errorf("finalURL(nil) = %q, want \"\"", got)
	}
	req, err := fhttp.NewRequest("GET", "https://joiv.org/index.php/joiv", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := &fhttp.Response{Request: req}
	if got := finalURL(resp); got != "https://joiv.org/index.php/joiv" {
		t.Errorf("finalURL = %q", got)
	}
}

// ---------- level Client (httptest) ----------

func newTestClient(hyb *Hybrid, tr http.RoundTripper) *Client {
	return &Client{
		http:     &http.Client{Transport: tr},
		ua:       "ua-riset-test",
		stage:    "test-hybrid",
		limiter:  sinta.NewLimiter(0, 0),
		backoffs: []time.Duration{time.Millisecond},
		hyb:      hyb,
	}
}

// std 403 → fallback hybrid sukses → body hybrid dikembalikan; std hanya 1×.
func TestGetFallbackHybrid(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	defer srv.Close()

	f := &fakeFetch{steps: []fetchStep{{st: 200, body: "LEWAT-HYBRID"}}}
	h := newTestHybrid(f, &fakeSolver{})
	c := newTestClient(h, http.DefaultTransport)

	body, st, err := c.Get(srv.URL+"/jurnal", "https://ref.example/")
	if err != nil || st != 200 || string(body) != "LEWAT-HYBRID" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if n != 1 {
		t.Errorf("std GET = %d, want 1 (fallback tidak mengulang std)", n)
	}
	if f.calls[0] != chromeUA+"|" {
		t.Errorf("hybrid call = %q", f.calls[0])
	}
}

// std 468 (SafeLine) → fallback hybrid juga dipanggil (fase-2b 28 Nov);
// hybrid sukses → body dikembalikan; std hanya 1×.
func TestGetFallback468(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(468)
	}))
	defer srv.Close()

	f := &fakeFetch{steps: []fetchStep{{st: 200, body: "LEWAT-HYBRID-468"}}}
	h := newTestHybrid(f, &fakeSolver{})
	c := newTestClient(h, http.DefaultTransport)

	body, st, err := c.Get(srv.URL+"/jurnal", "")
	if err != nil || st != 200 || string(body) != "LEWAT-HYBRID-468" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if n != 1 {
		t.Errorf("std GET = %d, want 1 (fallback tidak mengulang std)", n)
	}
	if len(f.calls) != 1 {
		t.Errorf("hybrid calls=%d, want 1", len(f.calls))
	}
}

// std 200 → jalur hybrid TIDAK dipanggil sama sekali.
func TestGet200TanpaHybrid(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "langsung-ok")
	}))
	defer srv.Close()

	f := &fakeFetch{}
	h := newTestHybrid(f, &fakeSolver{})
	c := newTestClient(h, http.DefaultTransport)

	body, st, err := c.Get(srv.URL, "")
	if err != nil || st != 200 || string(body) != "langsung-ok" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if len(f.calls) != 0 {
		t.Errorf("hybrid calls=%d, want 0", len(f.calls))
	}
}

// Gagal solve = terminal: tidak di-backoff (std tetap 1×), error menyebut solver.
func TestGetSolverGagalTerminal(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.Error(w, "Forbidden", http.StatusForbidden)
	}))
	defer srv.Close()

	f := &fakeFetch{steps: []fetchStep{{st: 403, body: "Just a moment..."}}}
	h := newTestHybrid(f, &fakeSolver{err: errors.New("python tak ada")})
	c := newTestClient(h, http.DefaultTransport)

	_, st, err := c.Get(srv.URL, "")
	if st != 403 {
		t.Fatalf("st=%d, want 403", st)
	}
	if err == nil || !strings.Contains(err.Error(), "python tak ada") {
		t.Fatalf("err=%v", err)
	}
	if n != 1 {
		t.Errorf("std GET = %d, want 1 (terminal — tanpa backoff)", n)
	}
}

// 404 → tidak menyentuh hybrid, tidak di-retry.
func TestGet404TanpaHybrid(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.NotFound(w, r)
	}))
	defer srv.Close()

	f := &fakeFetch{}
	c := newTestClient(newTestHybrid(f, &fakeSolver{}), http.DefaultTransport)

	_, st, err := c.Get(srv.URL, "")
	if st != 404 || err == nil || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("st=%d err=%v", st, err)
	}
	if n != 1 {
		t.Errorf("std GET = %d, want 1", n)
	}
	if len(f.calls) != 0 {
		t.Errorf("hybrid calls=%d, want 0", len(f.calls))
	}
}

// pickSolver: default = BrowserSolve (Go murni, tanpa Python — approve r3);
// SINTA_SOLVER_IMPL=python → runSolver (fallback legacy).
func TestPickSolver(t *testing.T) {
	t.Setenv("SINTA_SOLVER_IMPL", "")
	if got := reflect.ValueOf(pickSolver()).Pointer(); got != reflect.ValueOf(BrowserSolve).Pointer() {
		t.Errorf("default solver bukan BrowserSolve (ptr=%x)", got)
	}
	t.Setenv("SINTA_SOLVER_IMPL", "python")
	if got := reflect.ValueOf(pickSolver()).Pointer(); got != reflect.ValueOf(runSolver).Pointer() {
		t.Errorf("SINTA_SOLVER_IMPL=python bukan runSolver (ptr=%x)", got)
	}
}

// tlsFetcher: scheme http:// (cleartext) wajib lewat getCleartext - tls-client
// (fhttp + profil TLS) menolak cleartext dgn "http2: unsupported scheme"
// (fakta run E7gh 7 Okt 2026: 11 host http:// gagal total walau std 403).
func TestTLSFetcherCleartextHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("tanpa User-Agent")
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("Forbidden"))
	}))
	defer srv.Close()

	f, err := newTLSFetcher()
	if err != nil {
		t.Fatalf("newTLSFetcher: %v", err)
	}
	st, body, _, err := f.get(srv.URL, "", chromeUA, "")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if st != http.StatusForbidden || string(body) != "Forbidden" {
		t.Errorf("st=%d body=%q, want 403 Forbidden", st, body)
	}
}

// tlsFetcher wajib melaporkan URL FINAL hasil redirect — inilah bahan baku
// perbaikan G-f (Fetch menetapkan host tujuan sbg subjek). Tanpa request
// tambahan: transport sudah mengikuti redirect & menaruh hop terakhir di
// resp.Request.
func TestTLSFetcherFinalURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/doi" {
			http.Redirect(w, r, "/tujuan", http.StatusFound)
			return
		}
		fmt.Fprint(w, "TUJUAN")
	}))
	defer srv.Close()

	f, err := newTLSFetcher()
	if err != nil {
		t.Fatalf("newTLSFetcher: %v", err)
	}
	st, body, final, err := f.get(srv.URL+"/doi", "", chromeUA, "")
	if err != nil || st != 200 || string(body) != "TUJUAN" {
		t.Fatalf("st=%d body=%q err=%v", st, body, err)
	}
	if want := srv.URL + "/tujuan"; final != want {
		t.Errorf("final=%q, want %q", final, want)
	}
}

// GetFinal (dipakai oaprobe) harus mengembalikan URL final utk resolve pointer
// relatif — Get lama tetap membuangnya (tanda tangan 15+ pemanggil tak berubah).
func TestGetFinalIkutiRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/doi" {
			http.Redirect(w, r, "/artikel", http.StatusFound)
			return
		}
		fmt.Fprint(w, "isi")
	}))
	defer srv.Close()

	c := newTestClient(newTestHybrid(&fakeFetch{}, &fakeSolver{}), http.DefaultTransport)
	_, st, final, err := c.GetFinal(srv.URL+"/doi", "")
	if err != nil || st != 200 {
		t.Fatalf("st=%d err=%v", st, err)
	}
	if want := srv.URL + "/artikel"; final != want {
		t.Errorf("final=%q, want %q", final, want)
	}
	// Get lama: tanda tangan 3 nilai tetap, final dibuang.
	if _, _, err := c.Get(srv.URL+"/doi", ""); err != nil {
		t.Errorf("Get: %v", err)
	}
}
