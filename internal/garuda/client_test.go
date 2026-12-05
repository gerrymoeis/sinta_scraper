package garuda

// ==== client_test.go — T3 limiter PER HOST (5 Des 2026) ====
//
// 2 kasus: (1) keying deterministik — host sama berbagi limiter, host beda
// terpisah, URL rusak jatuh ke fallback, aman konkuren; (2) bukti overlap —
// 2 host paralel masing-masing 3 GET selesai jauh lebih cepat daripada
// 6 slot serial (limiter global lama), sambil tetap menghormati jeda per
// host. Jalankan dgn `go test -race` utk membuktikan aman-konkuren.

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
