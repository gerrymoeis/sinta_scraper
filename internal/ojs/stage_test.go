package ojs

import (
	"path/filepath"
	"reflect"
	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
	"strings"
	"sync"
	"testing"
)

// ==== stage_test.go — driver F3.3 (fake PlainGetter — tanpa jaringan) ====
//
// 5 kasus: happy path (canonical+fees+provenance+flag) · resume skip ·
// NO_FEE_PAGE · tanpa kandidat · semua network-fail (Err, tanpa terminal).

// fakeGetter = PlainGetter tiruan: map URL → (body, status, final, err).
// GetCount memantau panggilan GET (assert resume = 0 GET, pagu kandidat).
type fakeGetter struct {
	responses map[string]fakeResp
	gets      int
	hits      map[string]int // jumlah GET per URL (assert A3: 0 GET API saat skip)
}

type fakeResp struct {
	body   []byte
	status int
	final  string
	err    error
}

func (f *fakeGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	f.gets++
	if f.hits == nil {
		f.hits = map[string]int{}
	}
	f.hits[rawURL]++
	r, ok := f.responses[rawURL]
	if !ok {
		return nil, 404, rawURL, nil // URL tak dikenal = 404 jujur
	}
	return r.body, r.status, r.final, r.err
}

// syncGetter = fakeGetter + mutex: gets/hits non-thread-safe → wajib dibungkus
// saat mock dipakai pool paralel (Tahap T4 — pola syncGetter volume); hitungan
// GET tetap utuh, urutan kebebasan worker tak mengubahnya.
type syncGetter struct {
	mu sync.Mutex
	g  *fakeGetter
}

func (s *syncGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g.GetPlain(rawURL, referer)
}

// homeOJS = halaman home OJS dgn link fee (≥1KB utk ambang canonical).
func homeOJS(withFeeLink bool) []byte {
	links := `<a href="/index.php/about/fees">Author Fees</a><a href="/index.php/about">About</a>`
	if !withFeeLink {
		links = `<a href="/index.php/about">About</a>`
	}
	body := `<html><head><title>Jurnal</title></head><body>
<meta name="citation_journal_title" content="Jurnal Contoh"/>
<p>Open Journal Systems — PKP. Portal jurnal contoh dgn cukup banyak teks
supaya body melewati ambang 1 KB canonical resolve. ` + strings.Repeat("isi halaman yang cukup panjang untuk ambang. ", 40) + `
</p>` + links + `</body></html>`
	return []byte(body)
}

const feePageMillah = `<html><body><h2>Author Fees</h2><p>
This journal charges only article processing charge of Rp9,000,000.00.
</p></body></html>`

// seedJournal = buat jurnal + kandidat URL (pola test storage existing).
func seedJournal(t *testing.T, st *storage.Store, id int64, urls map[string]string, homeURL string) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: int(id), Name: "Jurnal Test", SintaRank: 1, SourcePage: 1}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for u, src := range urls {
		if _, err := st.UpsertJournalURL(id, u, "ojs", src, nil, "", ""); err != nil {
			t.Fatalf("UpsertJournalURL %s: %v", u, err)
		}
	}
	if homeURL != "" {
		if err := st.UpdateViewLinks(id, homeURL, ""); err != nil {
			t.Fatalf("UpdateViewLinks: %v", err)
		}
	}
}

// TestStageHappyPath — canonical ketemu (2 kandidat: sinta kalah, garuda menang)
// + Detect ojs + policy fee page + ExtractFees Millah → author_fees terisi,
// provenance source "ojs", SOURCE_RESOLVED terminal, Verified=true.
func TestStageHappyPath(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "stage.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	// 2 kandidat: sinta http (stub kecil — kalah) + garuda https (OJS penuh).
	seedJournal(t, st, 1, map[string]string{
		"http://j1.sinta.test/":   "sinta",
		"https://j1.garuda.test/": "garuda",
	}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"http://j1.sinta.test/": {body: []byte("stub"), status: 200, final: "http://j1.sinta.test/"},
		"https://j1.garuda.test/": {
			body:   homeOJS(true),
			status: 200,
			final:  "https://j1.garuda.test/",
		},
		"https://j1.garuda.test/index.php/about/fees": {
			body:   []byte(feePageMillah),
			status: 200,
			final:  "https://j1.garuda.test/index.php/about/fees",
		},
	}}

	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s), want true", rep.VerifyMsg)
	}
	if rep.Resolved != 1 || rep.FeesFound != 1 || rep.Target != 1 {
		t.Errorf("resolved=%d fees=%d target=%d (want 1/1/1)", rep.Resolved, rep.FeesFound, rep.Target)
	}

	// author_fees terisi + provenance source "ojs" + SOURCE_RESOLVED flag.
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fees, "9000000") {
		t.Errorf("author_fees = %q, want memuat 9000000", fees)
	}
	prov, err := st.Provenance(1)
	if err != nil {
		t.Fatal(err)
	}
	pf, ok := prov["journals_author_fees"]
	if !ok || pf.Source != "ojs" {
		t.Errorf("provenance journals_author_fees = %+v (want source ojs)", pf)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q, want SOURCE_RESOLVED", flags)
	}
}

// TestStageResumeSkip — SOURCE_RESOLVED lama → skip, 0 GET.
func TestStageResumeSkip(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "resume.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	// Terminal dulu.
	if err := st.SetPhase2(1, "", []string{FlagSourceResolved}, nil, ""); err != nil {
		t.Fatal(err)
	}
	g := &fakeGetter{responses: map[string]fakeResp{}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Skip != 1 || rep.Resolved != 0 {
		t.Errorf("skip=%d resolved=%d (want 1/0)", rep.Skip, rep.Resolved)
	}
	if g.gets != 0 {
		t.Errorf("GET = %d, want 0 (resume)", g.gets)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s)", rep.VerifyMsg)
	}
}

// TestStageNoFeePage — canonical ketemu tapi tanpa link fee → NO_FEE_PAGE
// jujur + SOURCE_RESOLVED terminal, author_fees tetap NULL.
func TestStageNoFeePage(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "nofee.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: homeOJS(false), status: 200, final: "https://j1.test/"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Resolved != 1 || rep.NoFeePage != 1 || rep.FeesFound != 0 {
		t.Errorf("resolved=%d noFeePage=%d fees=%d (want 1/1/0)", rep.Resolved, rep.NoFeePage, rep.FeesFound)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flags, FlagNoFeePage) || !strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q, want NO_FEE_PAGE + SOURCE_RESOLVED", flags)
	}
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if fees != "" {
		t.Errorf("author_fees = %q, want kosong", fees)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s)", rep.VerifyMsg)
	}
}

// TestStageQ2NestedFeePage (Q2 — approve user 2 Des 2026) — home TANPA link
// fee (kasus 93 raw-only: tarif ada di sub-halaman) → level-1 about memuat
// kata kunci tapi tanpa nominal → penelusuran depth-2 menemukan halaman fee
// → nominal terisi, TANPA NO_FEE_PAGE.
func TestStageQ2NestedFeePage(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "q2nested.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	aboutPage := []byte(`<html><body>
<nav><a href="/index.php/about">About</a> <a href="/index.php/about/fees">Author Fees</a></nav>
<h1>About</h1><p>Halaman about tanpa nominal — hanya menu ke halaman tarif.
` + strings.Repeat("teks pengisi agar halaman wajar. ", 30) + `</p></body></html>`)
	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/":                {body: homeOJS(false), status: 200, final: "https://j1.test/"},
		"https://j1.test/index.php/about": {body: aboutPage, status: 200, final: "https://j1.test/index.php/about"},
		"https://j1.test/index.php/about/fees": {
			body: []byte(feePageMillah), status: 200, final: "https://j1.test/index.php/about/fees",
		},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Resolved != 1 || rep.FeesFound != 1 {
		t.Errorf("resolved=%d fees=%d (want 1/1) — nested search gagal menemukan tarif", rep.Resolved, rep.FeesFound)
	}
	if rep.NoFeePage != 0 {
		t.Errorf("noFeePage=%d, want 0 (tarif DITEMUKAN di level-2)", rep.NoFeePage)
	}
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fees, "9000000") {
		t.Errorf("author_fees = %q, want memuat 9000000 (dari halaman level-2)", fees)
	}
	if strings.Contains(fees, "nested_searched") {
		t.Errorf("author_fees = %q — TANPA marker: tarif ketemu = HasFee final (skip by feeUnexplored)", fees)
	}
	// GET: kandidat home (1) + about level-1 (1) + fee level-2 (1) +
	// probe OAI S6 (1 — j1 resolved tanpa oai_url) = 4.
	if g.gets != 4 {
		t.Errorf("GET = %d, want 4 (home + about + fee + probe OAI S6)", g.gets)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s)", rep.VerifyMsg)
	}
}

// TestStageQ2MarkerIdempoten — penelusuran depth-2 selesai tapi tetap tanpa
// tarif → marker nested_searched ditulis pada entry raw-only lama → run
// ke-2 SKIP dgn 0 GET (tanpa marker: raw-only diproses ulang terus).
func TestStageQ2MarkerIdempoten(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "q2marker.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	// Entry raw-only lama (kasus 93: keyword ada, nominal tak ada).
	if _, err := st.SetAuthorFees(1, `{"raw":"Author Fees","source_url":"https://j1.test/"}`); err != nil {
		t.Fatal(err)
	}
	// about: memuat kata kunci tapi TANPA link fee sama sekali (nested 0).
	aboutPage := []byte(`<html><body><h2>Author Fees</h2><p>Belum ada rincian.
` + strings.Repeat("isi. ", 60) + `</p></body></html>`)
	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/":                {body: homeOJS(false), status: 200, final: "https://j1.test/"},
		"https://j1.test/index.php/about": {body: aboutPage, status: 200, final: "https://j1.test/index.php/about"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	if rep.Resolved != 1 {
		t.Errorf("run1 resolved=%d, want 1", rep.Resolved)
	}
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fees, `"nested_searched":true`) {
		t.Errorf("author_fees = %q, want marker nested_searched:true", fees)
	}
	if !strings.Contains(fees, "Author Fees") {
		t.Errorf("author_fees = %q — Raw lama HARUS dipertahankan (audit)", fees)
	}
	// Run ke-2: terminal + marker → skip, 0 GET.
	g2 := &fakeGetter{responses: map[string]fakeResp{}}
	rep2, err := RunOJSStage(st, StageConfig{Client: g2, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if rep2.Skip != 1 || g2.gets != 0 {
		t.Errorf("run2 skip=%d GET=%d (want 1/0 — marker idempoten)", rep2.Skip, g2.gets)
	}
	if !rep2.Verified {
		t.Errorf("run2 Verified = false (%s)", rep2.VerifyMsg)
	}
}

// TestStageQ2ScopeJournal (Q2 — pola K1): scope -journal → target tersaring,
// ID luar scope TAK dihitung & TAK disentuh 0 GET, verify tetap akurat
// (CountSourceResolved ikut scope — tanpa itu: DB 211 vs report 1 = drift).
func TestStageQ2ScopeJournal(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "q2scope.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	// Dua jurnal terminal; j2 punya raw-only (akan diproses BILA tak di-scope).
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	seedJournal(t, st, 2, map[string]string{"https://j2.test/": "sinta"}, "")
	for _, id := range []int64{1, 2} {
		if err := st.SetPhase2(id, "", []string{FlagSourceResolved}, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SetAuthorFees(2, `{"raw":"Author Fees"}`); err != nil {
		t.Fatal(err)
	}
	// Scope j1 saja → j2 (raw-only) tak boleh disentuh.
	g := &fakeGetter{responses: map[string]fakeResp{}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0, JournalIDs: []int64{1}})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Target != 1 || rep.Skip != 1 || g.gets != 0 {
		t.Errorf("target=%d skip=%d GET=%d (want 1/1/0)", rep.Target, rep.Skip, g.gets)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s) — count DB harus ikut scope", rep.VerifyMsg)
	}
	// j2 TAK disentuh: raw-only tetap tanpa marker.
	f2, err := st.AuthorFees(2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f2, "nested_searched") {
		t.Errorf("j2 = %q — di luar scope, tak boleh diproses", f2)
	}
}

// TestStageQ2FlagTerminalDihapus (Q2 fix) — jurnal terminal LAMA
// (SOURCE_RESOLVED + raw-only) diproses ulang Q2, canonical GAGAL → flag
// terminal lama HARUS dihapus (bukti j681: add-only → drift verify db=93 vs
// report=92). Verify hijau + run ke-2 tetap mencoba (bukan skip).
func TestStageQ2FlagTerminalDihapus(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "q2flag.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	// State LAMA: terminal + raw-only (persis j681 sebelum run Q2).
	if err := st.SetPhase2(1, "", []string{FlagSourceResolved}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetAuthorFees(1, `{"raw":"Author Fees","source_url":"https://j1.test/"}`); err != nil {
		t.Fatal(err)
	}
	// Kandidat: 404 final (bukan network → NoCanonical, bukan Unreachable).
	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: nil, status: 404, final: "https://j1.test/"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	if rep.NoCanonical != 1 || rep.Resolved != 0 {
		t.Errorf("run1 noCanonical=%d resolved=%d (want 1/0)", rep.NoCanonical, rep.Resolved)
	}
	if !rep.Verified {
		t.Errorf("run1 Verified = false (%s) — SOURCE_RESOLVED lama harus ikut terhapus (db=report)", rep.VerifyMsg)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q — terminal lama harus dihapus (jalur tanpa terminal)", flags)
	}
	// Run ke-2: TANPA terminal lama → diproses lagi (bukan skip) = pemulihan.
	g2 := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: nil, status: 404, final: "https://j1.test/"},
	}}
	rep2, err := RunOJSStage(st, StageConfig{Client: g2, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if rep2.Skip != 0 || g2.gets == 0 {
		t.Errorf("run2 skip=%d GET=%d (want 0/≥1 — harus mencoba ulang, bukan skip)", rep2.Skip, g2.gets)
	}
}

// TestStageTanpaKandidat — jurnal tanpa journal_urls & tanpa home → 0 GET,
// NoCandidate jujur, Verified=true (tak ada yg bisa diproses).
func TestStageTanpaKandidat(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "nocand.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, nil, "")

	g := &fakeGetter{responses: map[string]fakeResp{}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.NoCandidate != 1 || rep.Resolved != 0 {
		t.Errorf("noCandidate=%d resolved=%d (want 1/0)", rep.NoCandidate, rep.Resolved)
	}
	if g.gets != 0 {
		t.Errorf("GET = %d, want 0", g.gets)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s)", rep.VerifyMsg)
	}
}

// TestStageStopGraceful — Tahap 2e: (a) stop SEBELUM/saat awal stage →
// gate loop di unit ke-0 → STOPPED tanpa GET; (b) stop DI TENGAH loop →
// unit berjalan (j1) SELESAI dulu, j2 tak disentuh → STOPPED "setelah 1/2".
func TestStageStopGraceful(t *testing.T) {
	t.Run("sebelum mulai", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		stopflag.Request()
		st, err := storage.Open(filepath.Join(t.TempDir(), "stop.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		seedJournal(t, st, 1, nil, "")
		seedJournal(t, st, 2, nil, "")

		g := &fakeGetter{responses: map[string]fakeResp{}}
		rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
		if err != nil {
			t.Fatalf("RunOJSStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if rep.NoCandidate != 0 {
			t.Errorf("NoCandidate = %d — unit ke-0 tak boleh diproses", rep.NoCandidate)
		}
		if g.gets != 0 {
			t.Errorf("GET = %d — mau 0", g.gets)
		}
	})

	t.Run("di tengah loop", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		st, err := storage.Open(filepath.Join(t.TempDir(), "stop2.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		seedJournal(t, st, 1, nil, "")
		seedJournal(t, st, 2, nil, "")

		g := &fakeGetter{responses: map[string]fakeResp{}}
		// Stop dipicu saat j1 SEDANG diproses (logf "TANPA KANDIDAT") →
		// unit j1 tuntas, loop berhenti sebelum j2.
		logf := func(format string, args ...any) {
			if strings.Contains(format, "TANPA KANDIDAT") {
				stopflag.Request()
			}
		}
		rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0, Logf: logf})
		if err != nil {
			t.Fatalf("RunOJSStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if !strings.Contains(rep.VerifyMsg, "setelah 1/") {
			t.Errorf("VerifyMsg = %q — mau menyebut unit ke-1 selesai (setelah 1/)", rep.VerifyMsg)
		}
		if rep.NoCandidate != 1 {
			t.Errorf("NoCandidate = %d — mau 1 (j1 selesai, j2 tak disentuh)", rep.NoCandidate)
		}
		if g.gets != 0 {
			t.Errorf("GET = %d — mau 0", g.gets)
		}
	})
}

// TestStageSemuaNetworkFail — semua kandidat err (status 0) → Err (murni
// network, transient), TANPA SOURCE_RESOLVED, Verified=false (rerun wajib).
func TestStageSemuaNetworkFail(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "netfail.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{
		"https://j1.test/":        "sinta",
		"https://j1-garuda.test/": "garuda",
	}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/":        {err: errNet{}},
		"https://j1-garuda.test/": {err: errNet{}},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Err != 1 || rep.Resolved != 0 || rep.NoCanonical != 0 {
		t.Errorf("err=%d resolved=%d noCanonical=%d (want 1/0/0)", rep.Err, rep.Resolved, rep.NoCanonical)
	}
	if rep.Verified {
		t.Error("Verified = true, want false (murni network — rerun wajib)")
	}
	// Retry 1× per kandidat = 4 GET (2 kandidat × 2 percobaan).
	if g.gets != 4 {
		t.Errorf("GET = %d, want 4 (retry 1× per kandidat)", g.gets)
	}
	// TANPA SOURCE_RESOLVED (tanpa terminal).
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q — SOURCE_RESOLVED tidak boleh tertulis (network fail)", flags)
	}
}

// errNet = error jaringan tiruan (GetPlain network gagal → status 0).
type errNet struct{}

func (errNet) Error() string { return "network down" }

// TestStageUnreachablePersisten — bukti kategori opsi B (approve 13 Okt):
// run-1 semua kandidat status 0 & belum pernah di-GET → Err (transien,
// Verified=false). Run-2: journal_urls kini checked_at terisi + http_status
// NULL (tulis run-1 — konvensi urls.go) & masih gagal → Unreachable persisten
// (kategori FINAL jujur) → Verified=true, TETAP tanpa SOURCE_RESOLVED (run
// depan tetap mencoba ulang — pemulihan otomatis bila host bangkit).
func TestStageUnreachablePersisten(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "unreach.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {err: errNet{}},
	}}

	// Run-1: kandidat belum pernah di-GET (checked_at "") → Err transien.
	rep1, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run-1: %v", err)
	}
	if rep1.Err != 1 || rep1.Unreachable != 0 || rep1.Verified {
		t.Errorf("run-1: err=%d unreachable=%d verified=%v (want 1/0/false)", rep1.Err, rep1.Unreachable, rep1.Verified)
	}

	// Run-2: checked_at terisi + http_status NULL dari run-1 → persisten.
	getsBefore := g.gets
	rep2, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run-2: %v", err)
	}
	if rep2.Unreachable != 1 || rep2.Err != 0 {
		t.Errorf("run-2: unreachable=%d err=%d (want 1/0)", rep2.Unreachable, rep2.Err)
	}
	if !rep2.Verified {
		t.Errorf("Verified = false (%s), want true (Unreachable = kategori final jujur)", rep2.VerifyMsg)
	}
	// TETAP di-GET ulang (pemulihan) — bukan terminal; TANPA SOURCE_RESOLVED.
	if g.gets == getsBefore {
		t.Error("GET run-2 = 0, want >0 (Unreachable tetap dicoba ulang tiap run)")
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q — SOURCE_RESOLVED tidak boleh tertulis (Unreachable bukan terminal)", flags)
	}
	if !strings.Contains(flags, FlagUnreachable) {
		t.Errorf("flags = %q, want memuat UNREACHABLE", flags)
	}
}

// TestStagePrevRunAllZero — guard deteksi persistensi: kandidat baru (belum
// pernah di-GET) / ada respons final / daftar kosong → belum persisten.
func TestStagePrevRunAllZero(t *testing.T) {
	st200 := 200
	cases := []struct {
		name  string
		cands []storage.OjsCand
		want  bool
	}{
		{"semua status-0 pernah di-GET", []storage.OjsCand{
			{URL: "https://a.test/", CheckedAt: "2026-10-13T00:00:00Z"},
			{URL: "https://b.test/", CheckedAt: "2026-10-13T00:00:00Z"},
		}, true},
		{"kandidat baru belum pernah di-GET", []storage.OjsCand{
			{URL: "https://a.test/", CheckedAt: "2026-10-13T00:00:00Z"},
			{URL: "https://b.test/"},
		}, false},
		{"ada respons final (bukan network)", []storage.OjsCand{
			{URL: "https://a.test/", CheckedAt: "2026-10-13T00:00:00Z", HTTPStatus: &st200},
		}, false},
		{"daftar kosong", nil, false},
	}
	for _, tc := range cases {
		if got := prevRunAllZero(tc.cands); got != tc.want {
			t.Errorf("%s: prevRunAllZero = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestStagePolicyPartialPersisten — bukti Opsi 2 (approve 13 Okt): canonical
// ketemu + 1 link policy network + 1 link 200. Run-1: link network BELUM
// pernah di-GET → PolicyErr (belum terminal, Verified=false). Run-2: link
// itu http_status 0 + checked_at terisi dari run-1 (journal_policy) →
// POLICY_PARTIAL persisten → terminal jujur: SOURCE_RESOLVED + POLICY_PARTIAL,
// fees nil → TANPA NO_FEE_PAGE (sebagian halaman belum terevaluasi),
// Verified=true.
func TestStagePolicyPartialPersisten(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "partial.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: homeOJS(true), status: 200, final: "https://j1.test/"},
		// fee page: selalu network (dgn retry = 2 GET/run).
		"https://j1.test/index.php/about/fees": {err: errNet{}},
		// about: 200 tapi tanpa frasa fee → fees nil dari link sukses.
		"https://j1.test/index.php/about": {
			body:   []byte("<html><body><h2>About</h2><p>Tentang jurnal.</p></body></html>"),
			status: 200,
			final:  "https://j1.test/index.php/about",
		},
	}}
	cfg := StageConfig{Client: g, RetryDelay: 0}

	// Run-1: link fee belum pernah di-GET → persisten=false → PolicyErr.
	rep1, err := RunOJSStage(st, cfg)
	if err != nil {
		t.Fatalf("run-1: %v", err)
	}
	if rep1.PolicyErr != 1 || rep1.Resolved != 0 || rep1.Verified {
		t.Errorf("run-1: policyErr=%d resolved=%d verified=%v (want 1/0/false)",
			rep1.PolicyErr, rep1.Resolved, rep1.Verified)
	}

	// Run-2: journal_policy utk fee = status 0 + checked_at (tulis run-1).
	rep2, err := RunOJSStage(st, cfg)
	if err != nil {
		t.Fatalf("run-2: %v", err)
	}
	if rep2.PolicyPartial != 1 || rep2.PolicyErr != 0 || rep2.Resolved != 1 {
		t.Errorf("run-2: partial=%d policyErr=%d resolved=%d (want 1/0/1)",
			rep2.PolicyPartial, rep2.PolicyErr, rep2.Resolved)
	}
	if !rep2.Verified {
		t.Errorf("Verified = false (%s), want true (POLICY_PARTIAL = terminal jujur)", rep2.VerifyMsg)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flags, FlagPolicyPartial) || !strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q, want POLICY_PARTIAL + SOURCE_RESOLVED", flags)
	}
	if strings.Contains(flags, FlagNoFeePage) {
		t.Errorf("flags = %q — NO_FEE_PAGE tidak boleh tertulis (sebagian halaman belum terevaluasi)", flags)
	}
	if rep2.NoFeePage != 0 || rep2.FeesFound != 0 {
		t.Errorf("noFeePage=%d fees=%d (want 0/0)", rep2.NoFeePage, rep2.FeesFound)
	}
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if fees != "" {
		t.Errorf("author_fees = %q, want kosong", fees)
	}
}

// ==== A1 (approve user 3 Des 2026) — kandidat "sinta" dari journals.ojs_url ====
//
// Akar 53 no_candidate run fresh: journals.ojs_url terisi 263/263 tapi tak
// pernah dipakai sbg kandidat (di produksi E7g yg menulisnya sbg source
// "sinta"). A1 = dedupeCandidates ikutkan ojs_url — posisi TERAKHIR (urutan
// kandidat existing tak bergeser → canonical lama stabil), cap maxCand tetap.

// TestDedupeSintaKandidatA1 — unit dedupe: (a) hanya ojs_url → 1 kandidat
// sinta; (b) ojs_url == home → 1 baris (dedupe); (c) 4 kandidat db + ojs_url
// → cap maxCand memotong ekor (kandidat existing tak tergeser).
func TestDedupeSintaKandidatA1(t *testing.T) {
	t.Run("hanya-ojs-url", func(t *testing.T) {
		out := dedupeCandidates(&storage.OjsTarget{ID: 1, OjsURL: "https://s.test/"}, 4)
		if len(out) != 1 || out[0].URL != "https://s.test/" || out[0].Source != "sinta" {
			t.Fatalf("out = %+v, want 1 kandidat sinta https://s.test/", out)
		}
	})
	t.Run("ojs-url-sama-dengan-home", func(t *testing.T) {
		out := dedupeCandidates(&storage.OjsTarget{ID: 2,
			OjsURL: "https://h.test/", HomeURL: "https://h.test/"}, 4)
		if len(out) != 1 {
			t.Fatalf("out = %+v, want 1 (dedupe URL sama)", out)
		}
	})
	t.Run("cap-maxcand-potong-ekor", func(t *testing.T) {
		cands := []storage.OjsCand{
			{URL: "https://a.test/", Source: "garuda"},
			{URL: "https://b.test/", Source: "garuda"},
			{URL: "https://c.test/", Source: "sinta"},
			{URL: "https://d.test/", Source: "sinta"},
		}
		out := dedupeCandidates(&storage.OjsTarget{ID: 3,
			Candidates: cands, OjsURL: "https://s.test/"}, 4)
		if len(out) != 4 {
			t.Fatalf("out = %d kandidat, want 4 (cap maxCand)", len(out))
		}
		for _, c := range out {
			if c.URL == "https://s.test/" {
				t.Fatalf("ojs_url ikut terpilih walau cap penuh: %+v", out)
			}
		}
	})
}

// TestStageSintaKandidatA1 — integrasi end-to-end: jurnal HANYA ber-ojs_url
// (kasus 53 no_candidate run fresh) → kandidat sinta ikut stage → GET →
// resolve terminal. Membuktikan A1 terintegrasi dgn pipeline (-stages all),
// bukan tool manual terpisah.
func TestStageSintaKandidatA1(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sintacand.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: 1, Name: "Jurnal Test",
		SintaRank: 1, SourcePage: 1, OJSURL: "https://j1.test/"}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: homeOJS(true), status: 200, final: "https://j1.test/"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.NoCandidate != 0 || rep.Resolved != 1 {
		t.Errorf("noCandidate=%d resolved=%d (want 0/1 — ojs_url = kandidat sinta)",
			rep.NoCandidate, rep.Resolved)
	}
	if g.gets < 1 {
		t.Errorf("GET = %d, want >=1 (kandidat sinta di-GET)", g.gets)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q, want SOURCE_RESOLVED", flags)
	}
}

// ==== Tahap T4 (6 Des 2026): pool worker PER JURNAL ====

// ojsParMock = mock GET utk TestStageOjsParalel (pola campuran 5 jurnal):
// j1 happy path (stub sinta kalah + OJS garuda menang + halaman fee Millah) ·
// j3 404 final · j5 home tanpa link fee (NO_FEE_PAGE). j2 tanpa kandidat dan
// j4 skip resume = TANPA GET (tak ada entri mock — URL tak dikenal = 404 jujur
// bila ke-GET, tapi keduanya memang 0 GET).
func ojsParMock() map[string]fakeResp {
	return map[string]fakeResp{
		"http://j1.sinta.test/": {body: []byte("stub"), status: 200, final: "http://j1.sinta.test/"},
		"https://j1.garuda.test/": {
			body: homeOJS(true), status: 200, final: "https://j1.garuda.test/",
		},
		"https://j1.garuda.test/index.php/about/fees": {
			body: []byte(feePageMillah), status: 200, final: "https://j1.garuda.test/index.php/about/fees",
		},
		"https://j3.test/": {status: 404, final: "https://j3.test/"},
		"https://j5.test/": {body: homeOJS(false), status: 200, final: "https://j5.test/"},
	}
}

// seedOjsParalel = seed identik utk pasangan serial/paralel: 5 jurnal campuran
// pola (happy / tanpa kandidat / 404 / skip-resume / home tanpa fee page).
func seedOjsParalel(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "par.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedJournal(t, st, 1, map[string]string{
		"http://j1.sinta.test/":   "sinta",
		"https://j1.garuda.test/": "garuda",
	}, "")
	seedJournal(t, st, 2, nil, "") // tanpa kandidat → NoCandidate, 0 GET
	seedJournal(t, st, 3, map[string]string{"https://j3.test/": "sinta"}, "")
	seedJournal(t, st, 4, map[string]string{"https://j4.test/": "sinta"}, "")
	// j4: terminal LAMA + fee final (HasFee → feeUnexplored=false) → skip 0 GET.
	if err := st.SetPhase2(4, "", []string{FlagSourceResolved}, nil, ""); err != nil {
		t.Fatalf("SetPhase2 j4: %v", err)
	}
	if _, err := st.SetAuthorFees(4, `{"publish":[{"amount":100000,"currency":"IDR"}]}`); err != nil {
		t.Fatalf("SetAuthorFees j4: %v", err)
	}
	seedJournal(t, st, 5, map[string]string{"https://j5.test/": "sinta"}, "")
	return st
}

// ojsParState = snapshot state DB SATU jurnal utk perbandingan serial vs
// paralel. Timestamp (checked_at / retrieved_at) DIBUANG — nilai wall-clock
// run pasti beda; sisanya (flags, fees, provenance, kandidat+status, policy)
// wajib identik (skala #1 validitas — pola Tahap 1/2).
type ojsParState struct {
	FlagsErr string // "" bila Phase2Flags sukses (baris phase2 absen = jurnal tanpa tulis flag — identik dua run)
	Flags    string
	Fees     string
	ProvErr  string // "" bila Provenance sukses (baris enrichment absen = err identik dua run)
	Prov     map[string]storage.ProvEntry
	Cands    []storage.OjsCand
	Policy   map[string]storage.PolicyPrev
}

// ojsParSnap = baca state semua jurnal dgn timestamp dinormalkan.
func ojsParSnap(t *testing.T, st *storage.Store) map[int64]ojsParState {
	t.Helper()
	targets, err := st.OjsTargets(nil)
	if err != nil {
		t.Fatalf("OjsTargets: %v", err)
	}
	out := map[int64]ojsParState{}
	for _, tg := range targets {
		flags, ferr := st.Phase2Flags(tg.ID)
		if ferr != nil {
			flags = "" // baris phase2 absen (j2 tanpa kandidat — tanpa tulis flag)
		}
		fees, err := st.AuthorFees(tg.ID)
		if err != nil {
			t.Fatalf("AuthorFees j%d: %v", tg.ID, err)
		}
		prov, perr := st.Provenance(tg.ID)
		if perr == nil {
			for k, v := range prov {
				v.RetrievedAt = "" // wall-clock — dibuang
				prov[k] = v
			}
		}
		pol, err := st.PolicyPrevMap(tg.ID)
		if err != nil {
			t.Fatalf("PolicyPrevMap j%d: %v", tg.ID, err)
		}
		for k, v := range pol {
			v.CheckedAt = "" // wall-clock — dibuang
			pol[k] = v
		}
		cands := tg.Candidates
		for i := range cands {
			cands[i].CheckedAt = "" // wall-clock — dibuang
		}
		ps := ojsParState{Flags: flags, Fees: fees, Prov: prov, Cands: cands, Policy: pol}
		if ferr != nil {
			ps.FlagsErr = ferr.Error() // deterministik (baris absen) — dua run sama
		}
		if perr != nil {
			ps.ProvErr = perr.Error() // deterministik (baris absen) — dua run sama
		}
		out[tg.ID] = ps
	}
	return out
}

// TestStageOjsParalel — Tahap T4: pool worker per jurnal menghasilkan report ·
// pola GET · dan tulis DB IDENTIK dgn serial (skala #1 validitas). Bukti
// paralelisme tak mengubah hasil; jalankan dgn `go test -race` utk membuktikan
// aman-konkuren (pola TestStageVolumeParalel).
func TestStageOjsParalel(t *testing.T) {
	stSerial := seedOjsParalel(t)
	stPar := seedOjsParalel(t)
	gS := &fakeGetter{responses: ojsParMock(), hits: map[string]int{}}
	gP := &fakeGetter{responses: ojsParMock(), hits: map[string]int{}}

	repS, err := RunOJSStage(stSerial, StageConfig{Client: gS, RetryDelay: 0}) // Workers=0 → 1 (pool serial)
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	repP, err := RunOJSStage(stPar, StageConfig{Client: &syncGetter{g: gP}, RetryDelay: 0, Workers: 4})
	if err != nil {
		t.Fatalf("paralel: %v", err)
	}
	if !reflect.DeepEqual(repS, repP) {
		t.Errorf("report paralel ≠ serial:\n serial  =%+v\n paralel =%+v", *repS, *repP)
	}
	// Nilai absolut serial (paralel = serial via DeepEqual di atas):
	// 5 jurnal → skip 1 (j4) + nocand 1 (j2) + resolved 2 (j1 fee + j5
	// no-fee-page) + nocanon 1 (j3 404); drift 0 (Σ kategori = target).
	// GET: j1 = 2 kandidat + 2 policy (fees + about lolos filter — score 0
	// tetap sah §7.3) + 1 probe OAI S6 · j3 = 1 · j5 = 1 home + 1 policy
	// about + 1 probe OAI S6 = 9 total, PolicyGET = 3, OAIGET = 2.
	// VERIFIED hijau (db 3 = skip 1 + resolved 2).
	if repS.Target != 5 || repS.Skip != 1 || repS.NoCandidate != 1 ||
		repS.Resolved != 2 || repS.NoCanonical != 1 || repS.Err != 0 ||
		repS.Unreachable != 0 || repS.FeesFound != 1 || repS.NoFeePage != 1 ||
		repS.PolicyGET != 3 || repS.PolicyErr != 0 || repS.PolicyPartial != 0 ||
		repS.Repaired != 0 || repS.FixtureCand != 0 || repS.OAIGET != 2 || !repS.Verified {
		t.Errorf("serial report = %+v — mau target=5 skip=1 nocand=1 resolved=2 nocanon=1 fees=1 nofeepage=1 policyGET=3 oaiGET=2 verified=true",
			*repS)
	}
	if !reflect.DeepEqual(gS.hits, gP.hits) {
		t.Errorf("pola GET paralel ≠ serial:\n serial  =%v\n paralel =%v", gS.hits, gP.hits)
	}
	if gS.gets != 9 || gP.gets != 9 {
		t.Errorf("GET serial/paralel = %d/%d — mau 9/9 (7 + 2 probe OAI S6)", gS.gets, gP.gets)
	}
	// Tulis DB identik: flags · author_fees · provenance (tanpa timestamp) ·
	// kandidat journal_urls (tanpa checked_at) · baris policy (tanpa checked_at).
	snapS := ojsParSnap(t, stSerial)
	snapP := ojsParSnap(t, stPar)
	if !reflect.DeepEqual(snapS, snapP) {
		for id := range snapS {
			if !reflect.DeepEqual(snapS[id], snapP[id]) {
				t.Errorf("j%d DB serial ≠ paralel:\n serial  =%+v\n paralel =%+v",
					id, snapS[id], snapP[id])
			}
		}
		for id := range snapP {
			if _, ok := snapS[id]; !ok {
				t.Errorf("j%d hanya ada di paralel", id)
			}
		}
	}
}

// bacaStatus = baca journals.ojs_status + ojs_scraped_at (getter S6).
func bacaStatus(t *testing.T, st *storage.Store, id int64) (string, string) {
	t.Helper()
	got, at, err := st.OjsStatus(id)
	if err != nil {
		t.Fatalf("OjsStatus j%d: %v", id, err)
	}
	return got, at
}

// TestStageOjsStatusTulis — S6 (keputusan user 15 Des 2026): penulis
// journals.ojs_status dari driver stage OJS: terminal sukses → 'done' +
// ojs_scraped_at · 404-410 permanen (semua kandidat final) → 'dead' ·
// network PERTAMA → tetap 'pending' (transien, rerun wajib) · gagal LAGI
// (pernah di-GET sebelumnya) → 'dead'. D4 utuh: status = cermin hasil
// stage nyata, bukan tebakan.
func TestStageOjsStatusTulis(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "status.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	seedJournal(t, st, 2, map[string]string{"https://j2.test/": "sinta"}, "")
	seedJournal(t, st, 3, map[string]string{"https://j3.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: homeOJS(false), status: 200, final: "https://j1.test/"},
		"https://j2.test/": {status: 404, final: "https://j2.test/"},
		"https://j3.test/": {err: errNet{}},
	}}

	// Run-1: j1 terminal (canonical + policy 404 jujur) → done; j2 404
	// permanen → dead; j3 network pertama → tetap pending (rerun).
	rep1, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run-1: %v", err)
	}
	if rep1.Resolved != 1 || rep1.NoCanonical != 1 || rep1.Err != 1 {
		t.Errorf("run-1 resolved=%d noCanonical=%d err=%d — mau 1/1/1",
			rep1.Resolved, rep1.NoCanonical, rep1.Err)
	}
	if s, at := bacaStatus(t, st, 1); s != "done" || at == "" {
		t.Errorf("j1: status=%q scraped=%q — mau done + ojs_scraped_at", s, at)
	}
	if s, at := bacaStatus(t, st, 2); s != "dead" || at == "" {
		t.Errorf("j2: status=%q scraped=%q — mau dead (404 permanen) + ojs_scraped_at", s, at)
	}
	if s, at := bacaStatus(t, st, 3); s != "pending" || at != "" {
		t.Errorf("j3: status=%q scraped=%q — mau pending (transien pertama)", s, at)
	}

	// Run-2: j3 di-GET lagi & gagal lagi = PERSISTEN → 'dead' (tetap tanpa
	// terminal — pemulihan bila host bangkit menulis ulang status).
	if _, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0}); err != nil {
		t.Fatalf("run-2: %v", err)
	}
	if s, at := bacaStatus(t, st, 3); s != "dead" || at == "" {
		t.Errorf("j3 run-2: status=%q scraped=%q — mau dead (gagal ≥2 run berturut)", s, at)
	}
}

// TestStageOjsOAI — S6 (keputusan user 15 Des 2026): penulis
// journal_source_profile.oai_url — (1) copy garuda_oai_url bila terisi
// (TANPA GET /oai); (2) GET verifikasi {canonical}/oai?verb=Identify saat
// stage OJS (delay T5 via client) → 200 + XML OAI-PMH → isi; gagal →
// biarkan kosong (jujur). nol GET di luar run.
func TestStageOjsOAI(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "oai.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	seedJournal(t, st, 2, map[string]string{"https://j2.test/": "sinta"}, "")
	seedJournal(t, st, 3, map[string]string{"https://j3.test/": "sinta"}, "")
	// j1: garuda_oai_url terisi — baris enrichment disiapkan dulu (pola
	// SetSubjectCanonical: ON CONFLICT DO NOTHING).
	if err := st.SetSubjectCanonical(1, ""); err != nil {
		t.Fatalf("siap enrichment: %v", err)
	}
	if err := st.UpdateViewLinks(1, "", "https://j1.test/oai"); err != nil {
		t.Fatalf("UpdateViewLinks: %v", err)
	}

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: homeOJS(false), status: 200, final: "https://j1.test/"},
		"https://j2.test/": {body: homeOJS(false), status: 200, final: "https://j2.test/"},
		"https://j3.test/": {body: homeOJS(false), status: 200, final: "https://j3.test/"},
		"https://j2.test/oai?verb=Identify": {
			body: []byte(`<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <responseDate>2026-12-15T00:00:00Z</responseDate>
  <Identify><repositoryName>Jurnal</repositoryName></Identify>
</OAI-PMH>`),
			status: 200, final: "https://j2.test/oai?verb=Identify",
		},
		// j3: /oai tak ada di mock → 404 jujur (default fakeGetter)
	}}

	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	// (1) copy persis garuda_oai_url — TANPA GET /oai.
	if oai, _ := st.GetSourceOAI(1); oai != "https://j1.test/oai" {
		t.Errorf("j1 oai_url=%q — mau salinan persis garuda_oai_url", oai)
	}
	if n := g.hits["https://j1.test/oai?verb=Identify"]; n != 0 {
		t.Errorf("j1 GET /oai = %d — mau 0 (copy, tanpa probe)", n)
	}
	// (2) probe sukses → isi {canonical}/oai (tanpa query).
	if oai, _ := st.GetSourceOAI(2); oai != "https://j2.test/oai" {
		t.Errorf("j2 oai_url=%q — mau https://j2.test/oai (hasil probe)", oai)
	}
	// gagal → kosong jujur (tapi GET tetap tercatat di report).
	if oai, _ := st.GetSourceOAI(3); oai != "" {
		t.Errorf("j3 oai_url=%q — mau kosong (probe 404)", oai)
	}
	if rep.OAIGET != 2 {
		t.Errorf("OAIGET=%d — mau 2 (probe j2+j3; j1 copy tanpa GET)", rep.OAIGET)
	}
	if g.hits["https://j2.test/oai?verb=Identify"] != 1 || g.hits["https://j3.test/oai?verb=Identify"] != 1 {
		t.Errorf("hits probe j2/j3 = %d/%d — mau 1/1",
			g.hits["https://j2.test/oai?verb=Identify"], g.hits["https://j3.test/oai?verb=Identify"])
	}
}
