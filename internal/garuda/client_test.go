package garuda

// ==== client_test.go — T3 limiter PER HOST (5 Des 2026) · T5 delay
// khusus per-host (6 Des 2026) ====
//
// 3 kasus: (1) keying deterministik — host sama berbagi limiter, host beda
// terpisah, URL rusak jatuh ke fallback, aman konkuren; (2) bukti overlap —
// 2 host paralel masing-masing 3 GET selesai jauh lebih cepat daripada
// 6 slot serial (limiter global lama), sambil tetap menghormati jeda per
// host; (3) override T5 — host khusus (crossref/garuda) memakai jeda
// [0,5..1,0]s, host lain tak tersentuh, -no-delay mematikan override.
// Jalankan dgn `go test -race` utk membuktikan aman-konkuren.

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestLimiterPerHostKeying — unit deterministik tanpa jaringan & tanpa
// timing: memastikan kebijakan kunci per-host benar sebelum uji laju.
func TestLimiterPerHostKeying(t *testing.T) {
	c := NewClient("t3-key", "ua-test", time.Millisecond, time.Millisecond)

	a1 := c.limiterFor("https://A.test/x")
	a2 := c.limiterFor("https://a.test/y?z=1") // host beda case + path/query beda
	b1 := c.limiterFor("https://b.test/z")
	if a1 != a2 {
		t.Error("host sama (case-insensitive) wajib berbagi SATU limiter")
	}
	if a1 == b1 {
		t.Error("host beda wajib limiter TERPISAH")
	}

	// URL rusak / tanpa host → key fallback "", tak panic, tak bocor ke host valid.
	bad := c.limiterFor("://rusak")
	if bad == nil {
		t.Fatal("limiter fallback wajib non-nil")
	}
	if bad == a1 {
		t.Error("URL rusak tak boleh berbagi limiter dgn host valid")
	}

	// Konkurensi: 8 goroutine berebut limiter host sama — aman -race dan
	// hasilnya stabil (pointer identik) setelah semua selesai.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.limiterFor("https://a.test/x")
		}()
	}
	wg.Wait()
	if got := c.limiterFor("https://a.test/x"); got != a1 {
		t.Error("limiter host harus stabil (pointer sama) lintas goroutine")
	}
}

// TestLimiterPerHostParalel — bukti overlap dgn jaringan loopback
// (httptest — tanpa internet): 2 host paralel × 3 GET. Per-host: tiap
// chain menempuh 2 jeda (slot pertama langsung) ≈ 2×delay. Limiter global
// LAMA: 6 slot serial ≈ 5×delay. delay=50ms → per-host ≈100ms, global
// ≈250ms; ambang 175ms memisahkan keduanya dgn slack dua arah.
func TestLimiterPerHostParalel(t *testing.T) {
	newSrv := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
	}
	s1, s2 := newSrv(), newSrv()
	defer s1.Close()
	defer s2.Close()

	const delay = 50 * time.Millisecond
	c := NewClient("t3-par", "ua-test", delay, delay)

	var wg sync.WaitGroup
	grab := func(base string) {
		defer wg.Done()
		for _, p := range []string{"/a", "/b", "/c"} {
			_, st, _, err := c.GetPlain(base+p, "")
			if err != nil || st != http.StatusOK {
				t.Errorf("GET %s%s: status=%d err=%v — mau 200", base, p, st, err)
			}
		}
	}
	start := time.Now()
	wg.Add(2)
	go grab(s1.URL)
	go grab(s2.URL)
	wg.Wait()
	elapsed := time.Since(start)

	if elapsed < 95*time.Millisecond {
		t.Errorf("elapsed = %v — chain 3 GET per host pasti menempuh ≥2 jeda (%v)", elapsed, 2*delay)
	}
	if elapsed >= 175*time.Millisecond {
		t.Errorf("elapsed = %v — per-host harus menutupi latensi lintas host (limiter global lama ≥250ms)", elapsed)
	}
}

// TestHostDelayOverride — T5 (approve user 6 Des 2026): unit deterministik
// tanpa jaringan & tanpa timing — DelayRange membaca konfigurasi limiter
// (min/max di-set saat pembuatan, tak pernah berubah). Kebijakan:
//   - api.crossref.org (X1) & garuda.kemdiktisaintek.go.id (G1) → [0,5..1,0]s
//   - host lain TIDAK tersentuh → jeda client [1..3]s
//   - client -no-delay (0,0) → override ikut mati (uji bebas jeda)
func TestHostDelayOverride(t *testing.T) {
	c := NewClient("t5-ovr", "ua-test", time.Second, 3*time.Second)

	want := func(rawURL string, min, max time.Duration) {
		t.Helper()
		gotMin, gotMax := c.limiterFor(rawURL).DelayRange()
		if gotMin != min || gotMax != max {
			t.Errorf("limiter %s: jeda = [%v..%v], mau [%v..%v]", rawURL, gotMin, gotMax, min, max)
		}
	}
	// X1: crossref → override (host case-insensitive — key sudah lowercase).
	want("https://API.crossref.org/journals/x", 500*time.Millisecond, time.Second)
	// G1: garuda → override.
	want("https://garuda.kemdiktisaintek.go.id/journal", 500*time.Millisecond, time.Second)
	// Host lain tetap jeda client — tak ada efek samping.
	want("https://ojs.example.test/index", time.Second, 3*time.Second)

	// Override tak menyatukan keying: limiter crossref tetap terpisah dgn
	// host lain (pointer beda) — laju per-host independen.
	if c.limiterFor("https://api.crossref.org/y") == c.limiterFor("https://ojs.example.test/z") {
		t.Error("host beda wajib limiter terpisah (override tak boleh menyatukan)")
	}

	// -no-delay (min=max=0): override ikut mati utk SEMUA host.
	nd := NewClient("t5-nd", "ua-test", 0, 0)
	gotMin, gotMax := nd.limiterFor("https://api.crossref.org/x").DelayRange()
	if gotMin != 0 || gotMax != 0 {
		t.Errorf("-no-delay: jeda crossref = [%v..%v], mau [0..0] (override ikut mati)", gotMin, gotMax)
	}
	gotMin, gotMax = nd.limiterFor("https://garuda.kemdiktisaintek.go.id/journal").DelayRange()
	if gotMin != 0 || gotMax != 0 {
		t.Errorf("-no-delay: jeda garuda = [%v..%v], mau [0..0] (override ikut mati)", gotMin, gotMax)
	}
}
