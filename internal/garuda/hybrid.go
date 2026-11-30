package garuda

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// Jalur anti-WAF hybrid (approve user 4 Okt 2026 — doc 35, doktrin doc 34 §6c):
// jalur std (UA riset D2) menangani host normal; balasan 403 di-fallback ke
// tls-client (profil Chrome_152 — menyelesaikan kelas WAF TLS) + solver
// ON-DEMAND MURNI-GO (BrowserSolve: chromedp + browser bawaan-OS — fakta
// doc 35 §7 r3: Edge LIVE SOLVED 11,3 dtk + confirm 200; fallback legacy
// python/nodriver via env SINTA_SOLVER_IMPL=python) bila body = challenge
// Cloudflare → cf_clearance+UA dipakai ulang per-host utk request berikutnya.
const (
	// chromeUA konsisten dgn profil Chrome_152 (paket terbukti E5-eksp:
	// tls-client 200 utk kelas TLS & 200 dgn cookie utk kelas challenge).
	// Host TANPA WAF tak pernah melihat UA ini — jalur std tetap uaDefault.
	chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36"

	solverScript = "scripts/solve_cf.py"
	solverWait   = 120 * time.Second
)

// challengeFetcher = satu GET via transport anti-WAF. Implementasi produksi:
// tlsFetcher (tls-client). Dlm test: fake bertingkat.
//
// final = URL FINAL setelah rantai redirect otomatis transport ("" bila tak
// diketahui). Kunci perbaikan G-f (approve user 29 Nov 2026 — doc 44 §5):
// balasan 403 challenge datang dari HOST TUJUAN, bukan dari URL mentah — jadi
// host, kunci cache, target solve, dan retry semuanya harus memakai final.
type challengeFetcher interface {
	get(rawURL, referer, ua, cookie string) (status int, body []byte, final string, err error)
}

// bodyFetcher = baca isi halaman LANGSUNG dari browser (chromedp) — dipakai
// sbg langkah terakhir bila HTTP+cookie tetap challenge (kelas SafeLine 468:
// cookie solve tak diterima server, fakta 29 Nov). Implementasi: BrowserBody;
// dlm test: fake.
type bodyFetcher func(rawURL string) (status int, body []byte, final string, err error)

// solverFunc = solve challenge Cloudflare sekali-jalan → kredensial per-host.
// Implementasi: BrowserSolve (Go, default) / runSolver (python, env legacy);
// dlm test: fake.
type solverFunc func(rawURL string) (cookie, ua string, err error)

// hostCred = cf_clearance + UA persis yg dipegang cookie (ikat IP+UA).
type hostCred struct {
	cookie string
	ua     string
}

// Hybrid = lapis fallback 403 pada Client. Aman dipakai berbarengan:
// seluruh Fetch diserialisasi mutex (fallback langka — hanya host ber-WAF;
// juga mencegah >1 instance Chrome solver hidup bersamaan).
type Hybrid struct {
	mu     sync.Mutex
	fetch  challengeFetcher // lazy — tlsFetcher saat pertama dipakai
	solve  solverFunc       // lazy — runSolver saat pertama dipakai
	body   bodyFetcher      // lazy — BrowserBody (fallback bila HTTP tetap challenge)
	cache  map[string]hostCred
	dead   map[string]bool // host terbukti TAK tembus via HTTP → baca via browser
	solves int             // observability utk laporan/test
}

// NewHybrid membuat lapis hybrid kosong (transport/solver diinisialisasi lazy).
func NewHybrid() *Hybrid {
	return &Hybrid{cache: map[string]hostCred{}, dead: map[string]bool{}}
}

// Fetch = GET penuh jalur anti-WAF, DENGAN rantai redirect dijadikan subjek
// (perbaikan G-f — approve user 29 Nov 2026, doc 44 §5):
//
//  1. GET awal dgn kredensial cache host MENTAH bila ada (cookie mati →
//     kebaca sbg challenge → lanjut) ; tanpa cookie → chromeUA. Transport
//     mengikuti redirect otomatis dan mengembalikan URL FINAL.
//  2. Bila balasan challenge → TARGET dialihkan ke URL final bila hostnya
//     berbeda. Alasan struktural (bukan optimitas): header Cookie TIDAK
//     diteruskan lintas-domain (fhttp makeHeadersCopier →
//     shouldCopyHeaderOnRedirect — Cookie hanya disalin bila dest subdomain
//     dari origin) → cf_clearance utk joiv.org tak akan pernah sampai bila
//     kita tetap GET doi.org; solver juga harus navigasi ke host final agar
//     joinCookies menyaring dgn host yg benar.
//  3. Bila kredensial host final sudah ada di cache → pakai (efisiensi:
//     1 solve / HOST, bukan 1 solve / artikel — itulah biaya 5,6 jam fase-2b).
//  4. Belum ada → solver(target) → cache per host final → retry target.
//  5. Retry MASIH challenge → host ini terbukti tak tembus via HTTP (kelas
//     SafeLine 468: cookie solve ditolak server) → tandai dead + baca isi
//     halaman langsung dari browser (bodyFetcher/BrowserBody).
//
// Status non-403 non-200 (404 dsb.) TIDAK memicu solve — solver hanya utk
// challenge (body "Just a moment"/cdn-cgi/cf_chl — fakta fixture §6c).
func (h *Hybrid) Fetch(rawURL, referer string) (int, []byte, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.fetch == nil {
		f, err := newTLSFetcher()
		if err != nil {
			return 0, nil, "", fmt.Errorf("init tls-client: %w", err)
		}
		h.fetch = f
	}
	if h.solve == nil {
		h.solve = pickSolver()
	}
	if h.body == nil {
		h.body = BrowserBody
	}

	host := hostOf(rawURL)
	// Host terbukti hanya bisa dibaca browser → langsung jalur browser
	// (hemat 1 GET + 1 solve per artikel pada host kelas SafeLine).
	if h.dead[host] {
		return h.body(rawURL)
	}

	cred := h.cache[host]
	ua, cookie := chromeUA, cred.cookie
	if cookie != "" {
		ua = cred.ua
	}

	st, body, final, err := h.fetch.get(rawURL, referer, ua, cookie)
	if err != nil || !isChallenge(st, body) {
		return st, body, final, err
	}

	// Challenge: pastikan bekerja di HOST FINAL (lihat langkah 2 docstring).
	target := rawURL
	if final != "" && hostOf(final) != host {
		target = final
	}
	th := hostOf(target)

	if target != rawURL {
		if h.dead[th] {
			return h.body(target)
		}
		// Kredensial host final (mungkin sudah di-cache artikel lain) — cookie
		// asli tak mungkin terkirim lewat redirect lintas domain, jadi ulangi
		// langsung ke target.
		if c := h.cache[th]; c.cookie != "" {
			var tf string
			st, body, tf, err = h.fetch.get(target, referer, c.ua, c.cookie)
			final = tf
			if err != nil {
				return st, body, final, err
			}
			if !isChallenge(st, body) {
				return st, body, final, nil
			}
		}
	}

	// Challenge: cookie lama (bila dipakai) sudah mati / belum ada → solve
	// di HOST FINAL supaya joinCookies menyaring cookie milik host tsb.
	newCookie, newUA, serr := h.solve(target)
	if serr != nil {
		return st, body, final, fmt.Errorf("challenge %s: solver gagal: %w", th, serr)
	}
	h.solves++
	if newUA == "" {
		newUA = chromeUA
	}
	if newCookie != "" {
		h.cache[th] = hostCred{cookie: newCookie, ua: newUA}
	}
	st2, body2, f2, err2 := h.fetch.get(target, referer, newUA, newCookie)
	if err2 != nil {
		return st2, body2, f2, err2
	}
	if isChallenge(st2, body2) {
		// HTTP+cookie terbukti tak menembus → sekali ini tandai host sbg
		// "butuh browser"; artikel berikutnya langsung ke jalur browser.
		h.dead[th] = true
		return h.body(target)
	}
	return st2, body2, f2, nil
}

// Solves = berapa kali solver dijalankan (observability).
func (h *Hybrid) Solves() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.solves
}

// statusWAF468 = kode challenge SafeLine (Tencent WAF) — fakta live 28 Nov:
// jme/jpm.ejournal.unsri.ac.id balas 468 + Set-Cookie sl-session (status
// nonstandar IANA → praktis selalu challenge WAF, bukan jawaban sah).
const statusWAF468 = 468

// isChallenge = deteksi balasan challenge WAF. Dua kelas (fakta):
//   - 468 = SafeLine (lihat statusWAF468) — langsung true, tanpa marker.
//   - 403 = Cloudflare: body memuat "Just a moment" (judul), jejak skrip
//     /cdn-cgi/challenge-platform/, atau variabel cf_chl_opt. Status WAJIB
//     403 — halaman 200 normal juga memuat beacon cdn-cgi (fakta e5waf-tls-
//     j911home) jadi status jadi penjaga utama.
func isChallenge(status int, body []byte) bool {
	if status == statusWAF468 {
		return true
	}
	if status != http.StatusForbidden {
		return false
	}
	s := string(body)
	return strings.Contains(s, "Just a moment") ||
		strings.Contains(s, "/cdn-cgi/challenge-platform/") ||
		strings.Contains(s, "cf_chl_opt") ||
		strings.Contains(s, "cf-chl-")
}

// hostOf = kunci cache per-host (port diabaikan — cookie discope host).
func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// tlsFetcher = challengeFetcher via bogdanfinn/tls-client profil Chrome_152:
// TLS/H2 fingerprint Chrome (ClientHello), header set = setiap proyek (doc 14
// Bagian 3) + UA profil — identitas browser utuh hanya di jalur WAF.
type tlsFetcher struct {
	cli tls_client.HttpClient
}

func newTLSFetcher() (*tlsFetcher, error) {
	cli, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(),
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(profiles.Chrome_152),
		tls_client.WithCookieJar(tls_client.NewCookieJar()),
	)
	if err != nil {
		return nil, err
	}
	return &tlsFetcher{cli: cli}, nil
}

func (t *tlsFetcher) get(rawURL, referer, ua, cookie string) (int, []byte, string, error) {
	// Scheme http:// → tls-client (fhttp + profil TLS Chrome_152) MENOLAK
	// cleartext dgn "http2: unsupported scheme" — fakta run E7gh 7 Okt 2026:
	// 11 host http:// gagal total walau std GET jelas 403 (bug: jalur hybrid
	// tak berguna utk plain http). TLS fingerprint memang tak relevan tanpa
	// TLS → net/http std dgn header Chrome identik (WAF cleartext umumnya
	// membandingkan header/UA, bukan ClientHello).
	if u, err := url.Parse(rawURL); err == nil && u.Scheme == "http" {
		return t.getCleartext(rawURL, referer, ua, cookie)
	}
	req, err := fhttp.NewRequest("GET", rawURL, nil)
	if err != nil {
		return 0, nil, "", err
	}
	if ua == "" {
		ua = chromeUA
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "id-ID,id;q=0.9,en;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := t.cli.Do(req)
	if err != nil {
		return 0, nil, "", fmt.Errorf("GET %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	// final = URL hop terakhir (transport menaruh request asli tiap hop di
	// resp.Request — fakta fhttp transport.go:599). "" bila tak diketahui.
	final := finalURL(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, final, fmt.Errorf("baca body: %w", err)
	}
	return resp.StatusCode, body, final, nil
}

// finalURL = URL setelah rantai redirect (dipakai sbg subjek Fetch — doc 44
// §5). Ambil dari resp.Request bila transport menyediakannya.
func finalURL(resp *fhttp.Response) string {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil {
		return ""
	}
	return resp.Request.URL.String()
}

// getCleartext = jalur hybrid utk scheme http:// via net/http std (lihat catatan
// di get). Header disamakan persis dgn jalur fhttp.
func (t *tlsFetcher) getCleartext(rawURL, referer, ua, cookie string) (int, []byte, string, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, "", err
	}
	if ua == "" {
		ua = chromeUA
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "id-ID,id;q=0.9,en;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, "", fmt.Errorf("GET %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, final, fmt.Errorf("baca body: %w", err)
	}
	return resp.StatusCode, body, final, nil
}

// pickSolver = pemilih solver: default = BrowserSolve (murni-Go, browser
// Chromium ADAPTIF bawaan-OS — Chrome→Edge→Chromium, tanpa Python; fakta r3
// doc 35 §7). Env SINTA_SOLVER_IMPL=python → runSolver (fallback legacy
// scripts/solve_cf.py, dipertahankan utk diagnosa/regresi — jangan dihapus
// tanpa approve).
func pickSolver() solverFunc {
	if os.Getenv("SINTA_SOLVER_IMPL") == "python" {
		return runSolver
	}
	return BrowserSolve
}

// solverResult = kontrak JSON stdout scripts/solve_cf.py (satu baris).
type solverResult struct {
	OK     bool   `json:"ok"`
	Cookie string `json:"cookie"`
	UA     string `json:"ua"`
	Status int    `json:"status"`
	MS     int64  `json:"ms"`
	Err    string `json:"err"`
}

// runSolver = eksekusi subproses solver LEGACY (headed Chrome via nodriver,
// ±8 s bila challenge; timeout 120 s) — aktif hanya bila
// SINTA_SOLVER_IMPL=python (default kini BrowserSolve, Go murni).
// Env: SINTA_PYTHON (default "python"), SINTA_SOLVER (default scripts/solve_cf.py).
func runSolver(rawURL string) (string, string, error) {
	python := os.Getenv("SINTA_PYTHON")
	if python == "" {
		python = "python"
	}
	script := os.Getenv("SINTA_SOLVER")
	if script == "" {
		script = solverScript
	}
	ctx, cancel := context.WithTimeout(context.Background(), solverWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, script, rawURL)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("solver jalan: %w (stderr: %s)", err, trunc(errb.String(), 300))
	}
	return parseSolverOut(out.String())
}

// parseSolverOut = ambil objek JSON terakhir dari stdout (tahan noise).
func parseSolverOut(s string) (cookie, ua string, err error) {
	line := strings.TrimSpace(s)
	if i := strings.LastIndex(line, "{"); i >= 0 {
		if j := strings.LastIndex(line, "}"); j > i {
			line = line[i : j+1]
		}
	}
	var r solverResult
	if jerr := json.Unmarshal([]byte(line), &r); jerr != nil {
		return "", "", fmt.Errorf("parse output solver: %w (stdout: %s)", jerr, trunc(s, 300))
	}
	if !r.OK {
		msg := strings.TrimSpace(r.Err)
		if msg == "" {
			msg = "ok=false tanpa keterangan"
		}
		return "", "", fmt.Errorf("solver: %s", msg)
	}
	return r.Cookie, r.UA, nil
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
