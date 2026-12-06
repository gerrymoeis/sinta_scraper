package garuda

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sinta-scraper/internal/metrics"
	"sinta-scraper/internal/sinta"
	"strings"
	"sync"
	"time"
)

// Client HTTP skeleton Garuda (doc 30 §13.5 — dipakai Q3 utk harvest &
// probe; Q4/E1–E6 TINGKAT MENAMBAH, bukan menulis ulang): limiter jeda
// acak PER-HOST (T3 — 5 Des 2026), retry backoff, UA hibrida, referer
// setara kebiasaan project.
// Q4-integrasi hybrid (doc 35, approve 4 Okt): jalur std (UA riset D2)
// tetap primer; balasan 403 di-fallback ke Hybrid (tls-client + solver
// on-demand) — lihat Get.
const DefaultReferer = "https://garuda.kemdiktisaintek.go.id/journal"

type Client struct {
	http     *http.Client
	ua       string
	stage    string          // nama stage metrics (jalur hibrida dicatat manual)
	backoffs []time.Duration // jeda antar percobaan (pola Session sinta)
	hyb      *Hybrid         // fallback anti-WAF (dipakai hanya saat 403)

	// T3 — limiter PER HOST (bukan global per client): tiap host tetap
	// jeda [minDelay, maxDelay] antar request-nya sendiri (kesopanan per
	// server identik dgn limiter global), tetapi worker berbeda boleh
	// menutupi latensi ke host berbeda secara paralel. Diisi lazy oleh
	// limiterFor (Client literal di test juga sah — delay 0,0 default).
	mu       sync.Mutex
	limiters map[string]*sinta.Limiter
	minDelay time.Duration
	maxDelay time.Duration
}

// T5 — delay KHUSUS per-host (approve user 6 Des 2026 — X1 crossref +
// G1 garuda): dua host ini boleh dilayani lebih cepat dari jeda global
// [1..3]s karena pagu izin resmi mereka lebih longgar — Crossref polite
// pool = 3 req/s dgn mailto (kita ≈1,3 req/s, 44% pagu), Garuda = satu-satunya
// jalur harvest kita (B1: 474/474 200, nol 429 pada [1..3]s).
// Nilai [0,5..1,0]s dipilih jauh di bawah pagu; host LAIN tak tersentuh.
// Exception: client -no-delay (min=max=0) → override IKUT MATI supaya
// mode uji beban tetap benar-benar tanpa jeda.
var hostDelayOverride = map[string][2]time.Duration{
	"api.crossref.org":             {500 * time.Millisecond, time.Second},
	"garuda.kemdiktisaintek.go.id": {500 * time.Millisecond, time.Second},
}

// NewClient membuat client dgn stage metrics, delay acak [minDelay, maxDelay]
// PER HOST, dan backoff retry {2s, 5s, 15s}.
func NewClient(stage, userAgent string, minDelay, maxDelay time.Duration) *Client {
	return &Client{
		http:     sinta.NewHTTPClient(stage),
		ua:       userAgent,
		stage:    stage,
		backoffs: []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second},
		hyb:      NewHybrid(),
		minDelay: minDelay,
		maxDelay: maxDelay,
	}
}

// limiterFor = limiter milik host pada rawURL (T3). Host di-lowercase agar
// key stabil; URL rusak / tanpa host → key "" (limiter fallback — Wait tetap
// dihormati, tak pernah panic). Map dibuat lazy supaya Client literal test
// (tanpa NewClient) tetap sah. T5: host dalam hostDelayOverride memakai jeda
// khususnya — kecuali client -no-delay (0,0) yang mematikan override.
func (c *Client) limiterFor(rawURL string) *sinta.Limiter {
	host := ""
	if u, err := url.Parse(rawURL); err == nil {
		host = strings.ToLower(u.Host)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limiters == nil {
		c.limiters = make(map[string]*sinta.Limiter)
	}
	l, ok := c.limiters[host]
	if !ok {
		minD, maxD := c.minDelay, c.maxDelay
		ov, hit := hostDelayOverride[host]
		if hit && (minD > 0 || maxD > 0) { // -no-delay (0,0) → override mati
			minD, maxD = ov[0], ov[1]
		}
		l = sinta.NewLimiter(minD, maxD)
		c.limiters[host] = l
	}
	return l
}

// stdGet = satu GET jalur riset (UA proyek; metrics dicatat MetricsTransport
// di dalam sinta.NewHTTPClient). Mengembalikan body, status (0 = gagal
// jaringan), URL final setelah redirect, dan error jaringan/baca-body saja —
// klasifikasi status ada di get.
func (c *Client) stdGet(rawURL, referer string) ([]byte, int, string, error) {
	req, err := sinta.NewGET(rawURL, c.ua, referer)
	if err != nil {
		return nil, 0, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, "", err
	}
	defer resp.Body.Close()
	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	body, rerr := io.ReadAll(resp.Body)
	if rerr != nil {
		return nil, resp.StatusCode, final, fmt.Errorf("baca body: %w", rerr)
	}
	return body, resp.StatusCode, final, nil
}

// hybridGet = fallback anti-WAF (tls-client + solver). Metrics dicatat di
// sini karena jalur ini tidak lewat MetricsTransport. final = URL tujuan
// akhir rantai redirect (kunci perbaikan G-f — doc 44 §5).
func (c *Client) hybridGet(rawURL, referer string) (int, []byte, string, error) {
	start := time.Now()
	status, body, final, err := c.hyb.Fetch(rawURL, referer)
	metrics.Default.Record(c.stage, time.Since(start), status, len(body))
	return status, body, final, err
}

// Get = GET penuh (lihat get) — tanda tangan lama dipertahankan utk 15+
// pemanggil (harvest/stage/licfix/e4–e8); final URL dibuang di sini.
func (c *Client) Get(rawURL, referer string) ([]byte, int, error) {
	b, st, _, err := c.get(rawURL, referer)
	return b, st, err
}

// GetFinal = GET penuh dgn URL FINAL setelah redirect. Dipakai oaprobe:
// badan respons diambil dari host tujuan, jadi pointer relatif wajib
// di-resolve terhadap host final — bukan URL mentah (doi.org) — supaya tes
// PDF tak salah sasaran (#1 Validitas).
func (c *Client) GetFinal(rawURL, referer string) ([]byte, int, string, error) {
	return c.get(rawURL, referer)
}

// get = inti GET penuh: limiter → std GET → retry bila jaringan/429/5xx.
// Balasan 403 ATAU 468 (SafeLine — statusWAF468) dicoba sekali lewat jalur
// hybrid (doc 35; 468 = fase-2b approve 28 Nov); gagal solve/challenge =
// terminal (tidak di-backoff — bukan gangguan jaringan).
// Status non-200 selain 403/468/429/5xx TIDAK diretry (langsung dilaporkan —
// jujur utk probe/E1).
func (c *Client) get(rawURL, referer string) ([]byte, int, string, error) {
	var lastErr error
	var status int
	final := ""
	for attempt := 0; ; attempt++ {
		c.limiterFor(rawURL).Wait()
		body, st, sf, err := c.stdGet(rawURL, referer)
		status = st
		final = sf

		if err == nil && (st == http.StatusForbidden || st == statusWAF468) {
			// Fallback anti-WAF (approve user 4 Okt 2026 — doc 35; 468 28 Nov).
			hs, hb, hf, herr := c.hybridGet(rawURL, referer)
			status = hs
			final = hf
			switch {
			case herr != nil && (hs == http.StatusForbidden || hs == statusWAF468):
				return nil, hs, final, herr // solver gagal / masih challenge → terminal
			case herr != nil:
				err = herr // jaringan → jatuh ke backoff di bawah
			case hs == http.StatusOK:
				return hb, hs, final, nil
			case hs == http.StatusTooManyRequests || hs >= 500:
				err = fmt.Errorf("GET %s (hybrid): status %d", rawURL, hs)
			default:
				return nil, hs, final, fmt.Errorf("GET %s (hybrid): status %d", rawURL, hs)
			}
		}

		switch {
		case err != nil:
			lastErr = err
		case st == http.StatusOK:
			return body, st, final, nil
		case st == http.StatusTooManyRequests || st >= 500:
			lastErr = fmt.Errorf("GET %s: status %d", rawURL, st)
		default: // 404/dll. — bukan kandidat retry
			return nil, st, final, fmt.Errorf("GET %s: status %d", rawURL, st)
		}
		if attempt >= len(c.backoffs) {
			return nil, status, final, fmt.Errorf("GET %s: habis retry: %w", rawURL, lastErr)
		}
		time.Sleep(c.backoffs[attempt])
	}
}

// Solves = jumlah eksekusi solver utk client ini (observability -wafsmoke).
func (c *Client) Solves() int { return c.hyb.Solves() }

// maxBodyPlain = batas baca body GetPlain (4 MB) — cukup utk keputusan
// hidup/matot tanpa menampung halaman raksasa.
const maxBodyPlain = 4 << 20

// GetPlain = GET tunggal TANPA retry & TANPA fallback hybrid (E7g — approve
// user 7 Okt 2026): status apa pun (termasuk 403/429 WAF) dilaporkan apa
// adanya — 403/429 BUKAN mati dan tak memicu solve browser; strategi retry
// (1× transien) dipegang driver supaya pagu GET terkontrol per percobaan.
// Mengembalikan final URL setelah redirect otomatis http.Client (untuk
// kolom journal_urls.final_url). Limiter jeda per-host (T3) tetap dihormati.
func (c *Client) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	c.limiterFor(rawURL).Wait()
	req, err := sinta.NewGET(rawURL, c.ua, referer)
	if err != nil {
		return nil, 0, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, "", err // jaringan/redirect-loop → status 0
	}
	defer resp.Body.Close()
	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBodyPlain))
	if rerr != nil {
		// status tetap dikembalikan: server sudah menjawab (keputusan hidup
		// tetap bisa dibuat dari status)
		return nil, resp.StatusCode, final, fmt.Errorf("baca body: %w", rerr)
	}
	return body, resp.StatusCode, final, nil
}

// SearchURL membangun URL /journal?q=… (+page bila >1).
func SearchURL(q string, page int) string {
	u := "https://garuda.kemdiktisaintek.go.id/journal?q=" + url.QueryEscape(q)
	if page > 1 {
		u += fmt.Sprintf("&page=%d", page)
	}
	return u
}

// AreaURL = halaman taxonomi /area (1 GET utk 40 label).
const AreaURL = "https://garuda.kemdiktisaintek.go.id/area"

// ViewURL = halaman detail jurnal Garuda /journal/view/{N} (E3/Q4).
func ViewURL(garudaID int) string {
	return fmt.Sprintf("https://garuda.kemdiktisaintek.go.id/journal/view/%d", garudaID)
}
