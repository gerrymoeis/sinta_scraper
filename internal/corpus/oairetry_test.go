package corpus

// ==== oairetry_test.go — R4 (doc 46 §6): retry lebih gigih HANYA halaman OAI ====
//
// Kontrak yang diuji:
//  1. Halaman SEHAT = tepat 1 GET (nol retry → nol tidur) — biaya identik R3.
//  2. Gagal transien → retry dgn backoff (inject 0 dtk via cfg.OAIBackoffs)
//     → halaman PULIH, harvest lanjut (bukan buang seluruh jurnal).
//  3. Habis backoff → jujur: status + error TERAKHIR diserahkan apa adanya
//     (F1: error transport asli tak boleh ditelan — pesan GAGAL jujur).
//  4. Status non-transien (404) = TANPA retry (1 GET) — pola getRetry lama.
//  5. fetchWindow: halaman resumption gagal sementara lalu pulih → rantai
//     selesai; OAIGet menghitung SETIAP percobaan GET (biaya jujur — retry
//     menambah request HANYA setelah kegagalan).

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// flakyGetter = mock per-URL: URL target gagal sebanyak failSisa× dgn status
// transien lalu sukses; URL lain ikut responses (default 404). Mutex pola
// syncGetter (hits map aman walau test sequential — siap -race).
type flakyGetter struct {
	mu        sync.Mutex
	hits      map[string]int
	responses map[string]string
	failURL   string
	failSisa  int
	failST    int
}

func (f *flakyGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hits == nil {
		f.hits = map[string]int{}
	}
	f.hits[rawURL]++
	if rawURL == f.failURL && f.failSisa > 0 {
		f.failSisa--
		return nil, f.failST, "", nil
	}
	if b, ok := f.responses[rawURL]; ok {
		return []byte(b), 200, rawURL, nil
	}
	return nil, 404, rawURL, nil
}

// TestGetRetryOAISehatSatuAttempt — halaman sehat: 1 GET, nol iterasi
// backoff (nol tidur). Biaya R4 = identik tanpa kegagalan.
func TestGetRetryOAISehatSatuAttempt(t *testing.T) {
	m := &mockGetter{}
	m.set(oaiJ1, oaiPage1J1, 200)
	cfg := corpusCfg(m)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	b, st, _, n, err := getRetryOAI(cfg, oaiJ1, "", oaiBackoffs(cfg))
	if err != nil || st != 200 || string(b) != oaiPage1J1 {
		t.Fatalf("sehat: st=%d err=%v n=%d — mau 200/nil/1", st, err, n)
	}
	if n != 1 || m.hits[oaiJ1] != 1 {
		t.Errorf("percobaan/hits = %d/%d — mau 1/1 (sehat tanpa retry)", n, m.hits[oaiJ1])
	}
}

// TestGetRetryOAIPulihTransien — 2× gagal 500 lalu sukses → pulih pada
// percobaan ke-3 (backoff 0 dtk utk test). Retry menambah GET hanya setelah
// kegagalan.
func TestGetRetryOAIPulihTransien(t *testing.T) {
	const u = "https://x.test/index.php/x/oai?verb=ListRecords&metadataPrefix=oai_dc"
	f := &flakyGetter{
		responses: map[string]string{u: "OK-BODY"},
		failURL:   u, failSisa: 2, failST: 500,
	}
	cfg := corpusCfg(f)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	b, st, _, n, err := getRetryOAI(cfg, u, "", oaiBackoffs(cfg))
	if err != nil || st != 200 || string(b) != "OK-BODY" {
		t.Fatalf("pulih: st=%d err=%v body=%q — mau 200/nil/OK-BODY", st, err, b)
	}
	if n != 3 || f.hits[u] != 3 {
		t.Errorf("percobaan/hits = %d/%d — mau 3/3 (2 gagal + 1 sukses)", n, f.hits[u])
	}
}

// TestGetRetryOAIHabisBackoffJujur — gagal terus → habis backoff, jawaban
// terakhir diserahkan apa adanya (st=500, err=nil — caller menilai st!=200).
func TestGetRetryOAIHabisBackoffJujur(t *testing.T) {
	const u = "https://x.test/index.php/x/oai?verb=ListRecords&metadataPrefix=oai_dc"
	f := &flakyGetter{failURL: u, failSisa: 99, failST: 500}
	cfg := corpusCfg(f)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	_, st, _, n, err := getRetryOAI(cfg, u, "", oaiBackoffs(cfg))
	if st != 500 || err != nil {
		t.Fatalf("habis: st=%d err=%v — mau 500/nil (jujur apa adanya)", st, err)
	}
	if n != 3 || f.hits[u] != 3 {
		t.Errorf("percobaan/hits = %d/%d — mau 3/3 (1 + 2 backoff)", n, f.hits[u])
	}
}

// TestGetRetryOAINonTransienTanpaRetry — 404 = keputusan final server:
// TANPA retry (1 GET). Identik getRetry lama (jangan bakar backoff utk
// "jurnal memang tak punya OAI").
func TestGetRetryOAINonTransienTanpaRetry(t *testing.T) {
	m := &mockGetter{} // tak di-set → 404 default
	cfg := corpusCfg(m)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	_, st, _, n, err := getRetryOAI(cfg, oaiJ1, "", oaiBackoffs(cfg))
	if st != 404 || err != nil {
		t.Fatalf("404: st=%d err=%v — mau 404/nil", st, err)
	}
	if n != 1 || m.hits[oaiJ1] != 1 {
		t.Errorf("percobaan/hits = %d/%d — mau 1/1 (non-transien tanpa retry)", n, m.hits[oaiJ1])
	}
}

// TestFetchWindowTokenPulihRetry — integrasi R4: halaman-2 resumption gagal
// transien 2× lalu pulih → rantai selesai penuh (5 record) TANPA menjatuhkan
// jurnal; OAIGet = 1 (p1) + 3 (p2: 2 gagal + 1 sukses) = 4 — hitungan
// PERCUOBAAN (biaya jujur), bukan per halaman.
func TestFetchWindowTokenPulihRetry(t *testing.T) {
	f := &flakyGetter{
		responses: map[string]string{oaiJ1: oaiPage1J1, oaiJ1p2: oaiPage2J1},
		failURL:   oaiJ1p2, failSisa: 2, failST: 500,
	}
	cfg := corpusCfg(f)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	rep := &StageReport{}
	recs, _, _, err := fetchWindow(cfg, rep, "https://j1.test/index.php/j1/oai", "", "")
	if err != nil {
		t.Fatalf("fetchWindow (p2 pulih retry) harus sukses: %v", err)
	}
	if len(recs) != 5 { // 4 (p1) + 1 (p2)
		t.Errorf("record = %d — mau 5 (rantai tak terputus)", len(recs))
	}
	if rep.OAIGet != 4 {
		t.Errorf("OAIGet = %d — mau 4 (1 p1 + 3 p2 percobaan) — hitungan percuobaan", rep.OAIGet)
	}
}

// errGetter = mock gagal TRANSPORT selamanya (st=0 + err non-nil) — utk
// membuktikan getRetryOAI mempertahankan error ASLI setelah backoff habis (F1).
type errGetter struct{ hits int }

func (g *errGetter) GetPlain(_, _ string) ([]byte, int, string, error) {
	g.hits++
	return nil, 0, "", errors.New("connection refused (mock transport)")
}

// TestGetRetryOAIHabisBackoffErrTransportDipertahankan — F1: transport gagal
// terus → habis backoff → error asli (bukan nil) diserahkan ke caller →
// pesan "GET ... status=0 err=<connection refused...>" jujur (C2: 3 GAGAL
// berbunyi err=<nil> karena error ditelan).
func TestGetRetryOAIHabisBackoffErrTransportDipertahankan(t *testing.T) {
	g := &errGetter{}
	cfg := corpusCfg(g)
	cfg.OAIBackoffs = []time.Duration{0, 0}

	_, st, _, n, err := getRetryOAI(cfg, oaiJ1, "", oaiBackoffs(cfg))
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("habis backoff harus PERTAHANKAN error transport asli, dapat: %v", err)
	}
	if st != 0 || n != 3 {
		t.Errorf("st/n = %d/%d — mau 0/3 (transport gagal terus, 1 + 2 backoff)", st, n)
	}
}
