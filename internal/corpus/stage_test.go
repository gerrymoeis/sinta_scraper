package corpus

import (
	"fmt"
	"path/filepath"
	"reflect"
	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// mockGetter = PlainGetter tiruan: URL → body/status (pola ojs stage_test).
type mockGetter struct {
	hits  map[string]int
	resps map[string]struct {
		body   string
		status int
	}
}

func (m *mockGetter) GetPlain(u, _ string) ([]byte, int, string, error) {
	if m.hits == nil {
		m.hits = map[string]int{}
	}
	m.hits[u]++
	r, ok := m.resps[u]
	if !ok {
		return nil, 404, u, nil
	}
	return []byte(r.body), r.status, u, nil
}

func (m *mockGetter) set(url, body string, status int) {
	if m.resps == nil {
		m.resps = map[string]struct {
			body   string
			status int
		}{}
	}
	m.resps[url] = struct {
		body   string
		status int
	}{body, status}
}

// syncGetter = mockGetter + mutex: hits map non-thread-safe → wajib
// dibungkus saat mock dipakai pool paralel (Tahap 1) — hitungan GET tetap
// utuh, urutan kebebasan worker tak mengubahnya.
type syncGetter struct {
	mu sync.Mutex
	g  *mockGetter
}

func (s *syncGetter) GetPlain(u, ref string) ([]byte, int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g.GetPlain(u, ref)
}

const oaiPage1J1 = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <ListRecords>
    <record>
      <header><identifier>oai:j1.test:123</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Analisis Stunting</dc:title>
        <dc:subject>stunting</dc:subject>
        <dc:subject>gizi balita</dc:subject>
        <dc:description>Abstrak: Penelitian ini menganalisis stunting di kabupaten X.</dc:description>
        <dc:date>2025-03-15</dc:date>
        <dc:identifier>https://j1.test/index.php/j1/article/view/123</dc:identifier>
        <dc:identifier>doi:10.1/x</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(12), Iss(1)</dc:source>
        <dc:language>id</dc:language>
        <dc:rights>https://creativecommons.org/licenses/by/4.0/</dc:rights>
      </oai_dc:dc></metadata>
    </record>
    <record>
      <header><identifier>oai:j1.test:125</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Studi Terbaru Ekologi</dc:title>
        <dc:description>Abstrak: Data lapangan tahun 2025 tentang ekologi dan hasilnya.</dc:description>
        <dc:date>2025-06-01</dc:date>
        <dc:identifier>https://j1.test/index.php/j1/article/view/125</dc:identifier>
        <dc:identifier>doi:10.1/z</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(12), Iss(1)</dc:source>
        <dc:rights>Copyright (c) 2025 Penerbit</dc:rights>
      </oai_dc:dc></metadata>
    </record>
    <record>
      <header><identifier>oai:j1.test:118</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Artikel Volume Lama</dc:title>
        <dc:date>2024-09-01</dc:date>
        <dc:identifier>https://j1.test/index.php/j1/article/view/118</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(11), Iss(2)</dc:source>
      </oai_dc:dc></metadata>
    </record>
    <record><header status="deleted"><identifier>oai:j1.test:90</identifier></header></record>
    <resumptionToken cursor="0">hal2</resumptionToken>
  </ListRecords>
</OAI-PMH>`

const oaiPage2J1 = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <ListRecords>
    <record>
      <header><identifier>oai:j1.test:124</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Stunting Analysis</dc:title>
        <dc:subject>ekologi</dc:subject>
        <dc:description>Abstract: This study analyzes stunting data from the field.</dc:description>
        <dc:date>2025-05-10</dc:date>
        <dc:identifier>https://j1.test/index.php/j1/article/view/124</dc:identifier>
        <dc:identifier>doi:10.1/y</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(12), Iss(1)</dc:source>
        <dc:language>en</dc:language>
      </oai_dc:dc></metadata>
    </record>
  </ListRecords>
</OAI-PMH>`

// S1+S2 (spec v2.1 — 14 Des 2026): item z diperkaya page + author
// (affiliasi/ORCID; penulis kosong ke-3 = uji alignment crAuthorMeta) —
// field lama (license/subject) identik → asersi test lama tak berubah.
const crossrefJ1 = `{"status":"ok","message":{"total-results":2,"items":[
	{"DOI":"10.1/y","license":[{"URL":"https://creativecommons.org/licenses/by/4.0/","start":{"date-time":"2020-01-01T00:00:00Z"}}],"subject":["Public Health"]},
	{"DOI":"10.1/z","license":[{"URL":"https://example.org/lic","start":{"date-time":"2027-01-01T00:00:00Z"}}],"page":"101-113",
	 "author":[
		{"given":"Budi","family":"Santoso","ORCID":"https://orcid.org/0000-0002-1825-0097","affiliation":[{"name":"Universitas Airlangga"}]},
		{"given":"","family":"Siti","affiliation":[{"name":"Institut Teknologi Bandung"}]},
		{"given":"","family":""}]}
]}}`

const (
	oaiJ1   = "https://j1.test/index.php/j1/oai?verb=ListRecords&metadataPrefix=oai_dc"
	oaiJ1p2 = "https://j1.test/index.php/j1/oai?verb=ListRecords&resumptionToken=hal2"
	crossJ1 = "https://api.crossref.org/journals/12345678/works?rows=1000"
	oaiJ3   = "https://j3.test/index.php/j3/oai?verb=ListRecords&metadataPrefix=oai_dc"
	oaiJ4   = "https://j4.test/index.php/j4/oai?verb=ListRecords&metadataPrefix=oai_dc"
)

// seedCorpusDB = seed DB korpus utk test — pilih jurnal mana yg dibuat:
// j1 OAI OK (2 halaman+crossref) · j2 tanpa kanonik · j3 OAI 404 ·
// j4 noRecordsMatch.
func seedCorpusDB(t *testing.T, withJ2, withJ3 bool) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "corpus.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	js := []sinta.Journal{
		{ID: 1, Name: "Jurnal Gizi", SintaRank: 1, SourcePage: 1, PrintISSN: "1234-5678"},
		{ID: 4, Name: "OAI Kosong", SintaRank: 1, SourcePage: 1},
	}
	profs := []storage.SourceProfile{
		{JournalID: 1, Platform: "ojs", Evidence: "marker", CanonicalURL: "https://j1.test/index.php/j1"},
		{JournalID: 4, Platform: "ojs", Evidence: "marker", CanonicalURL: "https://j4.test/index.php/j4"},
	}
	if withJ2 {
		js = append(js, sinta.Journal{ID: 2, Name: "Tanpa Kanonik", SintaRank: 1, SourcePage: 1})
	}
	if withJ3 {
		js = append(js, sinta.Journal{ID: 3, Name: "OAI Mati", SintaRank: 1, SourcePage: 1})
		profs = append(profs, storage.SourceProfile{JournalID: 3, Platform: "ojs", Evidence: "marker",
			CanonicalURL: "https://j3.test/index.php/j3"})
	}
	if _, err := st.UpsertJournals(js); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, p := range profs {
		if err := st.UpsertSourceProfile(p); err != nil {
			t.Fatalf("UpsertSourceProfile: %v", err)
		}
	}
	return st
}

func corpusMock() *mockGetter {
	m := &mockGetter{}
	m.set(oaiJ1, oaiPage1J1, 200)
	m.set(oaiJ1p2, oaiPage2J1, 200)
	m.set(crossJ1, crossrefJ1, 200)
	m.set(oaiJ4, noRecordsXML, 200)
	// oaiJ3 tak di-set → 404 default
	return m
}

func corpusCfg(m PlainGetter) StageConfig {
	return StageConfig{
		Client: m,
		VolN:   1,
		Now:    time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC),
	}
}

// TestSanitizeOAIBody — O-C4: body bersih = utuh tanpa alokasi; body dgn
// control-char illegal (U+0000/U+0002) bersih, \t\n\r dipertahankan.
func TestSanitizeOAIBody(t *testing.T) {
	bersih := []byte("<r>teks\taman\nbaris\r</r>")
	if got := sanitizeOAIBody(bersih); string(got) != string(bersih) {
		t.Errorf("body bersih berubah: %q → %q", bersih, got)
	}
	kotor := []byte("<r>liar\x00karakter\x02akhir\x1f</r>")
	want := "<r>liarkarakterakhir</r>"
	if got := string(sanitizeOAIBody(kotor)); got != want {
		t.Errorf("sanitize = %q — mau %q", got, want)
	}
	// Putaran ke-2: U+FFFE/U+FFFF (noncharacter) dibuang — U+FFFD TETAP (legal).
	nonChar := "<r>sisa\uFFFEhingga\uFFFFakhir\uFFFD</r>"
	got := string(sanitizeOAIBody([]byte(nonChar)))
	if got != "<r>sisahinggaakhir\uFFFD</r>" {
		t.Errorf("U+FFFE/FFFF = %q — mau buang keduanya, U+FFFD dipertahankan", got)
	}
	if got := string(sanitizeOAIBody([]byte("tanpa ilegal \uFFFD"))); got != "tanpa ilegal \uFFFD" {
		t.Errorf("U+FFFD legal ikut terbuang: %q", got)
	}
}

// TestFetchListRecordsHTTPSUpgrade — C6-D: halaman-1 http gagal (404) →
// basis di-upgrade ke https sekali → token lanjut https. http TANPA GET
// tambahan bila langsung sukses (dicek di test cap dgn URL https).
func TestFetchListRecordsHTTPSUpgrade(t *testing.T) {
	const httpBase = "http://j1.test/index.php/j1/oai"
	httpP1 := httpBase + "?verb=ListRecords&metadataPrefix=oai_dc"
	httpsP1 := "https://j1.test/index.php/j1/oai?verb=ListRecords&metadataPrefix=oai_dc"

	m := &mockGetter{}              // httpP1 tak di-set → 404 default → trigger upgrade
	m.set(httpsP1, oaiPage1J1, 200) // token hal2
	m.set(oaiJ1p2, oaiPage2J1, 200) // halaman 2 (sudah https) tanpa token → selesai

	rep := &StageReport{}
	recs, _, err := fetchListRecords(corpusCfg(m), rep, httpBase)
	if err != nil {
		t.Fatalf("upgrade http→https harus sukses: %v", err)
	}
	if len(recs) != 5 { // 4 (page1) + 1 (page2)
		t.Errorf("record = %d — mau 5", len(recs))
	}
	if m.hits[httpP1] != 1 {
		t.Errorf("GET http = %d× — mau 1 (404 non-transien: tanpa retry, lalu upgrade)", m.hits[httpP1])
	}
	if m.hits[httpsP1] != 1 || m.hits[oaiJ1p2] != 1 {
		t.Errorf("GET https p1/p2 = %d/%d — mau 1/1 (token lanjut di scheme baru)", m.hits[httpsP1], m.hits[oaiJ1p2])
	}
	if rep.OAIGet != 3 {
		t.Errorf("OAIGet = %d — mau 3 (1 http gagal + 2 https sukses)", rep.OAIGet)
	}
}

// TestFetchListRecordsCap — O-C4: cap dr cfg.MaxPages (bukan const) + body
// NUL tetap parse sukses (integrasi sanitasi dlm loop).
func TestFetchListRecordsCap(t *testing.T) {
	m := &mockGetter{}
	// Page awal + token-URL: SELALU balik halaman ber-token → loop tak
	// berujung → kena cap.
	m.set(oaiJ1, oaiPage1J1, 200) // token hal2
	m.set(oaiJ1p2, oaiPage1J1, 200)
	cfg := corpusCfg(m)
	cfg.MaxPages = 2

	rep := &StageReport{}
	_, _, err := fetchListRecords(cfg, rep, "https://j1.test/index.php/j1/oai")
	if err == nil || !strings.Contains(err.Error(), "resumption > 2 halaman") {
		t.Fatalf("cap MaxPages=2 → err = %v — mau error cap '2'", err)
	}
	if rep.OAIGet != 2 {
		t.Errorf("OAIGet = %d — mau 2 (cap berhenti di halaman ke-2)", rep.OAIGet)
	}

	// Integrasi sanitasi: XML valid dgn NUL di tengah → parse sukses.
	m2 := &mockGetter{}
	kotor := strings.Replace(oaiPage1J1, "Analisis Stunting", "Anali\x00sis Stunting", 1)
	m2.set(oaiJ1, kotor, 200)
	m2.set(oaiJ1p2, oaiPage2J1, 200) // halaman 2 tanpa token → selesai
	rep2 := &StageReport{}
	recs, _, err := fetchListRecords(corpusCfg(m2), rep2, "https://j1.test/index.php/j1/oai")
	if err != nil {
		t.Fatalf("body dgn NUL harus sukses setelah sanitasi: %v", err)
	}
	if len(recs) != 5 { // 4 (page1: 3 + 1 deleted) + 1 (page2)
		t.Errorf("record = %d — mau 5 (NUL tak membuang record)", len(recs))
	}
}

// TestFetchListRecordsDedupeStats — R1 (doc 46 §A.3): halaman saling
// tindih (bug resumption server) → identifier sama DIBUANG (bukan tulis
// ganda); completeListSize terbaca; defisit → Partial=true. Halaman sehat
// tanpa duplikat = keluaran identik versi lama (nol dampak).
func TestFetchListRecordsDedupeStats(t *testing.T) {
	rec := func(id, judul string) string {
		return `<record><header><identifier>` + id + `</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>` + judul + `</dc:title><dc:date>2025-01-01</dc:date>
        <dc:identifier>https://j1.test/a/` + id + `</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(12), Iss(1)</dc:source>
      </oai_dc:dc></metadata></record>`
	}
	wrap := func(inner string) string {
		return `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/"><ListRecords>` + inner + `</ListRecords></OAI-PMH>`
	}
	// Halaman 1: 2 record + token + total server 5.
	p1 := wrap(rec("oai:j1.test:1", "Satu") + rec("oai:j1.test:2", "Dua") +
		`<resumptionToken cursor="0" completeListSize="5">hal2</resumptionToken>`)
	// Halaman 2: record :2 ULANG (tumpang-tindih) + :3 baru, tanpa token.
	p2 := wrap(rec("oai:j1.test:2", "Dua") + rec("oai:j1.test:3", "Tiga"))

	m := &mockGetter{}
	m.set(oaiJ1, p1, 200)
	m.set(oaiJ1p2, p2, 200)

	rep := &StageReport{}
	recs, stats, err := fetchListRecords(corpusCfg(m), rep, "https://j1.test/index.php/j1/oai")
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if len(recs) != 3 {
		t.Errorf("record = %d — mau 3 (dup :2 dibuang)", len(recs))
	}
	if stats.Total != 5 || stats.Unique != 3 || stats.Dup != 1 || !stats.Partial {
		t.Errorf("stats = %+v — mau Total=5 Unique=3 Dup=1 Partial=true", stats)
	}
	// R3: defisit (3<5) memicu partisi → +1 GET window root (mock tanpa
	// respons → abort jujur, stats utuh). Dedupe R1 sendiri tetap 0 GET
	// tambahan (2 halaman identik tanpa R3).
	if rep.OAIGet != 3 {
		t.Errorf("OAIGet = %d — mau 3 (2 dedupe + 1 window root R3)", rep.OAIGet)
	}
}

// TestStageCorpusOAIKelengkapan — R1+R2 integrasi (doc 46 §6): total server
// vs unik → counter + log LOUD; defisit TETAP VERIFIED=true (kontrak R2:
// sinyal jujur, bukan kegagalan run — resume tak bisa memperbaiki server).
func TestStageCorpusOAIKelengkapan(t *testing.T) {
	// Halaman-1 dgn total server disuntik ke fixture sehat (unik 4+1=5).
	sehat := strings.Replace(oaiPage1J1,
		`<resumptionToken cursor="0">hal2</resumptionToken>`,
		`<resumptionToken cursor="0" completeListSize="5">hal2</resumptionToken>`, 1)
	// Varian defisit: server bilang 9, kenyataan unik 5 (pola probe j690).
	defisit := strings.Replace(sehat, `completeListSize="5"`, `completeListSize="9"`, 1)

	run := func(page1 string) (*StageReport, []string, *storage.Store) {
		t.Helper()
		st := seedCorpusDB(t, false, false) // j1 + j4
		m := corpusMock()
		m.set(oaiJ1, page1, 200)
		cfg := corpusCfg(m)
		var logs []string
		cfg.Logf = func(format string, args ...any) {
			logs = append(logs, fmt.Sprintf(format, args...))
		}
		rep, err := RunCorpusStage(st, cfg)
		if err != nil {
			t.Fatalf("RunCorpusStage: %v", err)
		}
		return rep, logs, st
	}

	rep, logs, stSehat := run(sehat)
	if rep.OAITotal != 5 || rep.OAIUnique != 5 || rep.OAIDup != 0 || rep.OAIPartial != 0 {
		t.Errorf("sehat total/uniq/dup/partial = %d/%d/%d/%d — mau 5/5/0/0",
			rep.OAITotal, rep.OAIUnique, rep.OAIDup, rep.OAIPartial)
	}
	if !rep.Verified || strings.Contains(rep.VerifyMsg, "oai_partial") {
		t.Errorf("sehat Verified/msg = %v/%q — mau true tanpa catatan partial", rep.Verified, rep.VerifyMsg)
	}

	rep2, logs2, stDef := run(defisit)
	if rep2.OAITotal != 9 || rep2.OAIUnique != 5 || rep2.OAIPartial != 1 {
		t.Errorf("defisit total/uniq/partial = %d/%d/%d — mau 9/5/1",
			rep2.OAITotal, rep2.OAIUnique, rep2.OAIPartial)
	}
	if !rep2.Verified {
		t.Errorf("defisit Verified = false (%q) — mau TRUE (R2: sinyal jujur, bukan kegagalan run)", rep2.VerifyMsg)
	}
	if !strings.Contains(rep2.VerifyMsg, "oai_partial 1") {
		t.Errorf("VerifyMsg = %q — mau memuat 'oai_partial 1'", rep2.VerifyMsg)
	}
	joined := strings.Join(logs2, "\n")
	if !strings.Contains(joined, "OAI PARTIAL") || !strings.Contains(joined, "server total=9") {
		t.Errorf("log defisit harus LOUD 'OAI PARTIAL' + total=9:\n%s", joined)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "OAI kelengkapan OK") {
		t.Error("log sehat harus mencatat 'OAI kelengkapan OK' (bukti sinyal terbaca)")
	}

	// ── Kolom DB journals.oai_partial (doc 46, approve user): tulis saat
	// OAI sukses — sehat/j4 (noRecordsMatch Total=0) = 0 terukur; defisit = 1.
	cek := func(st *storage.Store, want map[int64][2]bool, label string) {
		t.Helper()
		ts, err := st.CorpusTargets([]int{1})
		if err != nil {
			t.Fatalf("CorpusTargets(%s): %v", label, err)
		}
		for _, x := range ts {
			w, ok := want[x.ID]
			if !ok {
				continue
			}
			if x.OAIMeasured != w[0] || x.OAIPartial != w[1] {
				t.Errorf("%s j%d (measured,partial) = %v/%v — mau %v/%v",
					label, x.ID, x.OAIMeasured, x.OAIPartial, w[0], w[1])
			}
		}
	}
	cek(stSehat, map[int64][2]bool{1: {true, false}, 4: {true, false}}, "sehat")
	cek(stDef, map[int64][2]bool{1: {true, true}, 4: {true, false}}, "defisit")
}

// TestStageCorpusHappyPath — j1 OAI resumable 2 halaman + merge crossref ·
// j4 noRecordsMatch jujur → VERIFIED=true (OAIEmpty bukan masalah).
// TestStageCorpusStopGraceful — Tahap 2e: (a) stop saat awal stage → gate
// loop di unit ke-0 → STOPPED tanpa GET; (b) stop dipicu di log target →
// unit ke-0 tak diproses → STOPPED "setelah 0/N".
func TestStageCorpusStopGraceful(t *testing.T) {
	totalHits := func(m *mockGetter) int {
		n := 0
		for _, c := range m.hits {
			n += c
		}
		return n
	}

	t.Run("sebelum mulai", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		stopflag.Request()
		st := seedCorpusDB(t, false, false)

		g := corpusMock()
		rep, err := RunCorpusStage(st, StageConfig{Client: g})
		if err != nil {
			t.Fatalf("RunCorpusStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if rep.Processed != 0 {
			t.Errorf("Processed = %d — unit ke-0 tak boleh diproses", rep.Processed)
		}
		if n := totalHits(g); n != 0 {
			t.Errorf("GET = %d — mau 0", n)
		}
	})

	t.Run("di tengah", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		st := seedCorpusDB(t, false, false)

		g := corpusMock()
		logf := func(format string, args ...any) {
			if strings.Contains(format, "[corpus] target =") {
				stopflag.Request()
			}
		}
		rep, err := RunCorpusStage(st, StageConfig{Client: g, Logf: logf})
		if err != nil {
			t.Fatalf("RunCorpusStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.Contains(rep.VerifyMsg, "setelah 0/") {
			t.Errorf("VerifyMsg = %q — mau menyebut 0 unit diproses", rep.VerifyMsg)
		}
		if n := totalHits(g); n != 0 {
			t.Errorf("GET = %d — mau 0", n)
		}
	})

	t.Run("paralel sebelum mulai", func(t *testing.T) {
		// Tahap 1 (5 Des 2026): dgn pool N worker, gate stop di dispatcher
		// wajib mengunci antrian di cek PERTAMANYA — 0 GET, identik serial.
		stopflag.Reset()
		defer stopflag.Reset()
		stopflag.Request()
		st := seedCorpusDB(t, false, false)

		g := corpusMock()
		rep, err := RunCorpusStage(st, StageConfig{Client: g, Workers: 4})
		if err != nil {
			t.Fatalf("RunCorpusStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop (paralel)")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if rep.Processed != 0 {
			t.Errorf("Processed = %d — tak boleh ada unit diproses", rep.Processed)
		}
		if n := totalHits(g); n != 0 {
			t.Errorf("GET = %d — mau 0", n)
		}
	})
}

// TestStageCorpusParalel — Tahap 1 (5 Des 2026): pool N worker per jurnal
// wajib IDENTIK dgn serial — seluruh counter report, pola GET (hits), dan
// tulis DB sama persis. Bukti paralelisme tak mengubah hasil (skala #1);
// jalankan dgn `go test -race` utk membuktikan aman-konkuren.
func TestStageCorpusParalel(t *testing.T) {
	stSerial := seedCorpusDB(t, true, true) // 4 jurnal campur: j1 OK · j2 nocanon · j3 mati · j4 kosong
	stPar := seedCorpusDB(t, true, true)
	mS := corpusMock()
	mP := corpusMock()

	cfgS := corpusCfg(mS) // Workers=0 → serial (default ≤0 → 1)
	cfgP := corpusCfg(&syncGetter{g: mP})
	cfgP.Workers = 4

	repS, err := RunCorpusStage(stSerial, cfgS)
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	repP, err := RunCorpusStage(stPar, cfgP)
	if err != nil {
		t.Fatalf("paralel: %v", err)
	}
	if !reflect.DeepEqual(repS, repP) {
		t.Errorf("report paralel ≠ serial:\n serial  =%+v\n paralel =%+v", *repS, *repP)
	}
	if !reflect.DeepEqual(mS.hits, mP.hits) {
		t.Errorf("pola GET paralel ≠ serial:\n serial  =%v\n paralel =%v", mS.hits, mP.hits)
	}
	// Tulis DB identik: j1 = 3 baris (vol lama + deleted di-skip); j2/j3/j4 = 0.
	for _, id := range []int64{2, 3, 4} {
		if rows, err := stPar.Articles(id); err != nil || len(rows) != 0 {
			t.Errorf("paralel Articles j%d = %d err=%v — mau 0", id, len(rows), err)
		}
	}
	rowsS, err1 := stSerial.Articles(1)
	rowsP, err2 := stPar.Articles(1)
	if err1 != nil || err2 != nil || len(rowsS) != 3 || len(rowsP) != 3 {
		t.Fatalf("Articles j1 serial/paralel = %d/%d err=%v/%v — mau 3/3", len(rowsS), len(rowsP), err1, err2)
	}
	recIDs := func(rows []storage.ArticleRow) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.RecordID)
		}
		sort.Strings(out)
		return out
	}
	if !reflect.DeepEqual(recIDs(rowsS), recIDs(rowsP)) {
		t.Errorf("RecordID j1 serial/paralel = %v/%v — mau identik", recIDs(rowsS), recIDs(rowsP))
	}
}

func TestStageCorpusHappyPath(t *testing.T) {
	st := seedCorpusDB(t, false, false) // j1 + j4 saja (j2/j3 = test kategori jujur)
	m := corpusMock()

	rep, err := RunCorpusStage(st, corpusCfg(m))
	if err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s) — mau true", rep.VerifyMsg)
	}
	if rep.Processed != 1 || rep.OAIEmpty != 1 || rep.ArticlesWritten != 3 {
		t.Errorf("processed/oaiEmpty/articles = %d/%d/%d — mau 1/1/3",
			rep.Processed, rep.OAIEmpty, rep.ArticlesWritten)
	}
	if rep.OAIGet != 3 || rep.CrossrefGET != 1 {
		t.Errorf("oai_get/crossref_get = %d/%d — mau 3/1", rep.OAIGet, rep.CrossrefGET)
	}
	if rep.EmbargoFound != 1 {
		t.Errorf("embargo = %d — mau 1 (r125 start 2027)", rep.EmbargoFound)
	}

	rows, err := st.Articles(1)
	if err != nil || len(rows) != 3 {
		t.Fatalf("Articles j1 = %d err=%v — mau 3 (vol11 & deleted di-skip)", len(rows), err)
	}
	byID := map[string]storage.ArticleRow{}
	for _, r := range rows {
		byID[r.RecordID] = r
	}
	// r123: license OAI CC (DOI tak ada di crossref) + keywords author id.
	r := byID["oai:j1.test:123"]
	if r.LicenseStatus != LicenseOpen || !strings.Contains(r.LicenseURL, "creativecommons") {
		t.Errorf("r123 license = %q/%q — mau open CC via OAI", r.LicenseStatus, r.LicenseURL)
	}
	if r.Language != LanguageID || r.AbstractID == "" || r.AbstractEN != "" {
		t.Errorf("r123 lang/abs = %q / id=%q en=%q — mau id dgn abstrak id", r.Language, r.AbstractID, r.AbstractEN)
	}
	if r.VolumeNo != 12 || r.IssueNo != 1 || r.Year != 2025 {
		t.Errorf("r123 vol/no/year = %d/%d/%d — mau 12/1/2025", r.VolumeNo, r.IssueNo, r.Year)
	}
	if !strings.Contains(r.KeywordsJSON, `"src":"author"`) || !strings.Contains(r.KeywordsJSON, "stunting") {
		t.Errorf("r123 keywords = %q — mau author (stunting, gizi balita)", r.KeywordsJSON)
	}
	// r125: embargo Crossref menang atas OAI copyright.
	r = byID["oai:j1.test:125"]
	if r.LicenseStatus != LicenseFreeNotOA || !strings.Contains(r.Provenance, "embargo") {
		t.Errorf("r125 license = %q prov=%s — mau free_not_open + catatan embargo", r.LicenseStatus, r.Provenance)
	}
	// r124: crossref open + language en + abstract en.
	r = byID["oai:j1.test:124"]
	if r.LicenseStatus != LicenseOpen || r.Language != LanguageEN || r.AbstractEN == "" {
		t.Errorf("r124 = lang%q lic%q en=%q — mau en + open crossref", r.Language, r.LicenseStatus, r.AbstractEN)
	}
	// ── C7 D1 (§6.x.8): 2 atribut TERPISAH dari 4 kelas legacy ──
	// r125: embargo (start 2027) → oa=restricted; URL license non-CC + rights
	// tanpa pernyataan CC/ARR → license_type=unknown (jujur, bukan ARR).
	r = byID["oai:j1.test:125"]
	if r.OAStatus != OARestricted || r.LicenseType != LicenseTypeUnknown {
		t.Errorf("r125 atribut = %q/%q — mau restricted/unknown", r.OAStatus, r.LicenseType)
	}
	// r123: URL CC via OAI → license_type=CC BY 4.0; turunan Q6 (review
	// data C3 — approve 10 Des 2026): CC + TANPA sinyal akses lain →
	// oa=free + jejak derived_license (MENGGANTIKAN aturan lama "CC-saja
	// bukan bukti gratis" utk kasus unknown-saja).
	r = byID["oai:j1.test:123"]
	if r.LicenseType != "CC BY 4.0" || r.OAStatus != OAFree {
		t.Errorf("r123 atribut = %q/%q — mau CC BY 4.0/free (turunan Q6)", r.LicenseType, r.OAStatus)
	}
	if !strings.Contains(r.Provenance, `"oa_src":"derived_license"`) {
		t.Errorf("r123 provenance = %s — mau oa_src=derived_license (Q6)", r.Provenance)
	}
	// r124: crossref license aktif (CC) tanpa sinyal akses → Q6 turunan
	// free + derived_license.
	r = byID["oai:j1.test:124"]
	if r.LicenseType != "CC BY 4.0" || r.OAStatus != OAFree {
		t.Errorf("r124 atribut = %q/%q — mau CC BY 4.0/free (turunan Q6)", r.LicenseType, r.OAStatus)
	}
	if !strings.Contains(r.Provenance, `"oa_src":"derived_license"`) {
		t.Errorf("r124 provenance = %s — mau jejak oa_src=derived_license (Q6)", r.Provenance)
	}

	// ── Resume: j1 complete → Skip; j4 tanpa baris → re-GET (jujur) ──
	j4Hits := m.hits[oaiJ4]
	rep2, err := RunCorpusStage(st, corpusCfg(m))
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if rep2.Skip != 1 || rep2.ArticlesWritten != 0 {
		t.Errorf("rerun skip/articles = %d/%d — mau 1/0", rep2.Skip, rep2.ArticlesWritten)
	}
	if m.hits[oaiJ4] != j4Hits+1 {
		t.Errorf("j4 re-GET = %d (mau +%d — noRecordsMatch bukan complete)", m.hits[oaiJ4], j4Hits)
	}
}

// TestStageCorpusKategoriJujur — j2 tanpa kanonik + j3 OAI 404 → report
// jujur, VERIFIED=false dgn sinyal C3b.
func TestStageCorpusKategoriJujur(t *testing.T) {
	st := seedCorpusDB(t, true, true) // semua 4 jurnal
	m := corpusMock()

	rep, err := RunCorpusStage(st, corpusCfg(m))
	if err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}
	if rep.Target != 4 || rep.NoCanonical != 1 || rep.OAIMatik != 1 || rep.Processed != 1 {
		t.Errorf("target/nocanon/oaimatik/processed = %d/%d/%d/%d — mau 4/1/1/1",
			rep.Target, rep.NoCanonical, rep.OAIMatik, rep.Processed)
	}
	if rep.Verified {
		t.Error("Verified=true dgn 1 OAI mati — mau false (sinyal C3b)")
	}
	if !strings.Contains(rep.VerifyMsg, "OAI mati") {
		t.Errorf("VerifyMsg = %q — mau memuat sinyal OAI mati", rep.VerifyMsg)
	}
	// j3 0 GET artikel (mati total) + tanpa baris.
	if rows, _ := st.Articles(3); len(rows) != 0 {
		t.Errorf("j3 baris = %d — mau 0 (OAI mati, antrean C3b)", len(rows))
	}
}

// TestStageCorpusScopeJournal — flag -journal (smoke C6): hanya jurnal
// scope yg diproses; jurnal lain 0 GET & tanpa baris.
func TestStageCorpusScopeJournal(t *testing.T) {
	st := seedCorpusDB(t, false, false) // j1 (OAI OK) + j4 (noRecordsMatch)
	m := corpusMock()
	cfg := corpusCfg(m)
	cfg.JournalIDs = []int64{4} // scope j4 saja

	rep, err := RunCorpusStage(st, cfg)
	if err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}
	if rep.Target != 1 || rep.OAIEmpty != 1 || rep.Processed != 0 {
		t.Errorf("target/oaiEmpty/processed = %d/%d/%d — mau 1/1/0",
			rep.Target, rep.OAIEmpty, rep.Processed)
	}
	// j1 TIDAK tersentuh: 0 GET & 0 baris.
	if m.hits[oaiJ1] != 0 || m.hits[oaiJ1p2] != 0 || m.hits[crossJ1] != 0 {
		t.Errorf("j1 di luar scope kena GET: %v", m.hits)
	}
	if rows, _ := st.Articles(1); len(rows) != 0 {
		t.Errorf("j1 baris = %d — mau 0 (di luar scope -journal)", len(rows))
	}
	// Dedupe: ID dobel tak menggandakan target.
	cfg2 := corpusCfg(m)
	cfg2.JournalIDs = []int64{4, 4}
	if _, err := RunCorpusStage(st, cfg2); err != nil {
		t.Fatalf("rerun dgn ID dobel: %v", err)
	}
}

// TestStageCorpusScopeJournalTakDikenal — typo/ID bukan target = error
// hening-harus-nyala (0 GET; bukan scope sunyi).
func TestStageCorpusScopeJournalTakDikenal(t *testing.T) {
	st := seedCorpusDB(t, false, false)
	m := corpusMock()
	cfg := corpusCfg(m)
	cfg.JournalIDs = []int64{999}

	_, err := RunCorpusStage(st, cfg)
	if err == nil || !strings.Contains(err.Error(), "tak ditemukan") {
		t.Errorf("err = %v — mau 'tak ditemukan'", err)
	}
	if len(m.hits) != 0 {
		t.Errorf("GET terlanjur sebelum error: %v", m.hits)
	}
}

// TestStageCorpusPrioritasOAIResmi — fix G1: link resmi garuda_oai_url
// diutamakan atas canonical+"/oai"; jurnal TANPA canonical tp PUNYA link
// resmi tetap diproses (bukan NoCanonical).
func TestStageCorpusPrioritasOAIResmi(t *testing.T) {
	st := seedCorpusDB(t, true, false) // j1 (canonical) + j2 (tanpa canonical) + j4
	const resmi1 = "https://j1.test/index.php/j1/oai-resmi"
	const resmi2 = "https://j2.test/oai-resmi"
	const qList = "?verb=ListRecords&metadataPrefix=oai_dc" // pola fetchListRecords
	for _, id := range []int64{1, 2} {
		// Siapkan baris journal_enrichment (fixture — UpdateViewLinks error bila
		// baris belum ada; canonical subjeknya "" = netral utk test ini).
		if err := st.SetSubjectCanonical(id, ""); err != nil {
			t.Fatalf("siap enrichment j%d: %v", id, err)
		}
	}
	if err := st.UpdateViewLinks(1, "", resmi1); err != nil {
		t.Fatalf("UpdateViewLinks j1: %v", err)
	}
	if err := st.UpdateViewLinks(2, "", resmi2); err != nil {
		t.Fatalf("UpdateViewLinks j2: %v", err)
	}
	m := &mockGetter{}
	m.set(resmi1+qList, noRecordsXML, 200) // OAI valid 0 record (jalur resmi)
	m.set(resmi2+qList, noRecordsXML, 200)

	cfg := corpusCfg(m)
	cfg.JournalIDs = []int64{1, 2}
	rep, err := RunCorpusStage(st, cfg)
	if err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}
	// Prioritas: GET ke URL resmi — canonical+"/oai" TIDAK disentuh.
	if m.hits[resmi1+qList] != 1 || m.hits[resmi2+qList] != 1 {
		t.Errorf("hits resmi j1/j2 = %d/%d — mau 1/1 (pakai garuda_oai_url); rep=%+v hits=%v",
			m.hits[resmi1+qList], m.hits[resmi2+qList], rep, m.hits)
	}
	if m.hits[oaiJ1] != 0 {
		t.Errorf("canonical+/oai j1 kena GET %d× — mau 0 (resmi menang)", m.hits[oaiJ1])
	}
	// j2 tanpa canonical tapi ber-link resmi → proses (OAIEmpty), bukan NoCanonical.
	if rep.OAIEmpty != 2 || rep.NoCanonical != 0 {
		t.Errorf("oaiEmpty/noCanonical = %d/%d — mau 2/0 (resmi diprioritaskan; j4 di luar scope)", rep.OAIEmpty, rep.NoCanonical)
	}
	// NoCanonical hanya bila KEDUANYA kosong — tercakup test KategoriJujur (j2 tanpa profile).
}

const oaiJ6TanpaVol = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <ListRecords>
    <record>
      <header><identifier>oai:j6.test:1</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Tanpa Vol Satu</dc:title>
        <dc:description>Abstrak record tanpa volume dan tanpa tahun rilis.</dc:description>
        <dc:identifier>https://j6.test/index.php/j6/article/view/1</dc:identifier>
      </oai_dc:dc></metadata>
    </record>
    <record>
      <header><identifier>oai:j6.test:2</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Tanpa Vol Dua</dc:title>
        <dc:description>Abstrak record kedua tanpa volume dan tanpa tahun rilis.</dc:description>
        <dc:identifier>https://j6.test/index.php/j6/article/view/2</dc:identifier>
      </oai_dc:dc></metadata>
    </record>
  </ListRecords>
</OAI-PMH>`

// crossrefG17b = 3 artikel vol-5 (2026, lengkap: judul+URL+DOI) + 1 vol-4
// lawas — scope vol-1 harus memilih vol-5 (3 baris tulis; vol-4 dibuang).
const crossrefG17b = `{"status":"ok","message":{"total-results":4,"items":[
	{"DOI":"10.9/g1","title":["Artikel G17b Satu"],"issued":{"date-parts":[[2026,3,1]]},
	 "volume":"5","issue":"1","URL":"https://j5.test/index.php/j5/article/view/1",
	 "container-title":["Jurnal Gizi"],
	 "license":[{"URL":"https://creativecommons.org/licenses/by/4.0/","start":{"date-time":"2020-01-01T00:00:00Z"}}]},
	{"DOI":"10.9/g2","title":["Artikel G17b Dua"],"issued":{"date-parts":[[2026,3,2]]},
	 "volume":"5","issue":"1","URL":"https://j5.test/index.php/j5/article/view/2",
	 "container-title":["Jurnal Gizi"]},
	{"DOI":"10.9/g3","title":["Artikel G17b Tiga"],"issued":{"date-parts":[[2026,3,3]]},
	 "volume":"5","issue":"2","URL":"https://j5.test/index.php/j5/article/view/3",
	 "container-title":["Jurnal Gizi"]},
	{"DOI":"10.9/g0","title":["Artikel Lawas"],"issued":{"date-parts":[[2025,1,1]]},
	 "volume":"4","issue":"1","URL":"https://j5.test/index.php/j5/article/view/0",
	 "container-title":["Jurnal Gizi"]}
]}}`

// TestStageCorpusG17b — 28 Okt: 3 fix penyelamat sisa jurnal.
// Kasus A (j5, pola j688 IJEEI): TANPA kanonik + TANPA link resmi TAPI ISSN
// ada → OAI dilewati sengaja (0 GET), API-merge Crossref by ISSN jadi primer.
// Kasus B (j6, pola j9155 Ulumuna): OAI hidup tapi SEMUA record tanpa vol
// DAN tanpa tahun (vol_unparsed) → fallback API-merge sekali sebelum nyerah.
func TestStageCorpusG17b(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "g17b.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	js := []sinta.Journal{
		// Kasus A: TANPA profile/oai_resmi/ojs_url → Canonical "" — ISSN print ada.
		{ID: 5, Name: "Jurnal Gizi", SintaRank: 1, SourcePage: 1, PrintISSN: "2087-5886"},
		// Kasus B: profile canonical ada (OAI dipakai) — ISSN utk fallback API.
		{ID: 6, Name: "Jurnal Gizi", SintaRank: 1, SourcePage: 1, PrintISSN: "1111-2222"},
	}
	if _, err := st.UpsertJournals(js); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertSourceProfile(storage.SourceProfile{JournalID: 6, Platform: "ojs",
		Evidence: "marker", CanonicalURL: "https://j6.test/index.php/j6"}); err != nil {
		t.Fatalf("UpsertSourceProfile j6: %v", err)
	}

	const qList = "?verb=ListRecords&metadataPrefix=oai_dc" // pola fetchListRecords
	const (
		oaiJ6 = "https://j6.test/index.php/j6/oai" + qList
		crJ5  = "https://api.crossref.org/journals/20875886/works?rows=1000&sort=published&order=desc"
		crJ6  = "https://api.crossref.org/journals/11112222/works?rows=1000&sort=published&order=desc"
	)
	m := &mockGetter{}
	m.set(crJ5, crossrefG17b, 200)
	m.set(oaiJ6, oaiJ6TanpaVol, 200)
	m.set(crJ6, crossrefG17b, 200)

	rep, err := RunCorpusStage(st, corpusCfg(m))
	if err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}

	// Kasus A: Crossref by ISSN 1 GET; URL OAI j5 TIDAK PERNAH disentuh.
	if m.hits[crJ5] != 1 {
		t.Errorf("crossref j5 hits = %d — mau 1 (API-merge by ISSN, G17b)", m.hits[crJ5])
	}
	for u := range m.hits {
		if strings.HasPrefix(u, "https://j5.test/") {
			t.Errorf("j5 tanpa kanonik tapi kena GET OAI liar %q — mau 0 GET (lompat OAI, G17b)", u)
		}
	}

	// Kasus B: OAI 1 GET (vol_unparsed) → fallback Crossref 1 GET.
	if m.hits[oaiJ6] != 1 || m.hits[crJ6] != 1 {
		t.Errorf("hits oai/crossref j6 = %d/%d — mau 1/1 (OAI vol_unparsed → fallback API); rep=%+v hits=%v",
			m.hits[oaiJ6], m.hits[crJ6], rep, m.hits)
	}

	// Report: 2 jurnal proses penuh — 0 NoCanonical/NoArticles/OAIMatik.
	if rep.Target != 2 || rep.Processed != 2 || rep.NoCanonical != 0 ||
		rep.NoArticles != 0 || rep.OAIMatik != 0 || rep.OAIEmpty != 0 {
		t.Errorf("target/processed/nocanon/noArticles/oaiMatik/oaiEmpty = %d/%d/%d/%d/%d/%d — mau 2/2/0/0/0/0; rep=%+v",
			rep.Target, rep.Processed, rep.NoCanonical, rep.NoArticles, rep.OAIMatik, rep.OAIEmpty, rep)
	}
	if rep.OAIGet != 1 || rep.CrossrefGET != 2 || rep.APIFallback != 1 {
		t.Errorf("oai/crossref/apiFallback GET = %d/%d/%d — mau 1/2/1; rep=%+v",
			rep.OAIGet, rep.CrossrefGET, rep.APIFallback, rep)
	}
	if rep.Partial != 0 {
		t.Errorf("Partial = %d — mau 0 (fixture lengkap, derive semua sukses)", rep.Partial)
	}
	if !rep.Verified {
		t.Errorf("Verified=false (VerifyMsg=%q) — mau true (kedua jurnal berisi)", rep.VerifyMsg)
	}

	// Kedua jurnal: 3 baris vol-5 dari crossref (vol-4 lawas dibuang scope vol-1).
	for _, jid := range []int64{5, 6} {
		rows, aerr := st.Articles(jid)
		if aerr != nil {
			t.Fatalf("Articles j%d: %v", jid, aerr)
		}
		if len(rows) != 3 {
			t.Errorf("j%d baris = %d — mau 3 (vol-5 dari API-merge)", jid, len(rows))
			continue
		}
		for _, r := range rows {
			if r.Source != storage.ArticleSourceCrossref {
				t.Errorf("j%d source = %q — mau crossref", jid, r.Source)
			}
			if r.VolumeNo != 5 {
				t.Errorf("j%d vol = %d — mau 5 (scope vol terakhir)", jid, r.VolumeNo)
			}
			if !r.IsComplete {
				t.Errorf("j%d record %s incomplete — mau complete", jid, r.RecordID)
			}
		}
	}
}
