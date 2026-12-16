package corpus

// ==== hostmap_test.go — Tahap B1 (approve user 16 Des 2026) ============
//
// Skema hostmap: deteksi host mati → perbaiki article_url dgn rantai tier
//   substitusi host → openalex-doi → oai-map → browse-toc → site-search → wayback
// (riset Tahap A 16 Des: search engine CAPTCHA · registry basi · mirror
// path-identik & OAI/Wayback teruji). RED = fungsi belum ada → compile-fail.

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ── Mock PlainGetter dgn kemampuan SIMULASI HOST MATI ─────────────────
//
// mockGetter bawaan hanya bisa 404/200 — host mati = ERROR jaringan
// (DNS/refused), jadi hostmap butuh mock yang bisa mengembalikan error.

type hostMapMock struct {
	mu    sync.Mutex
	hits  map[string]int
	resps map[string]struct {
		body   string
		status int
	}
	dead map[string]bool
}

func (m *hostMapMock) GetPlain(u, _ string) ([]byte, int, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hits == nil {
		m.hits = map[string]int{}
	}
	m.hits[u]++
	if m.dead[u] {
		return nil, 0, "", errors.New(`dial tcp: lookup ` + u + `: no such host`)
	}
	r, ok := m.resps[u]
	if !ok {
		return nil, 404, u, nil
	}
	return []byte(r.body), r.status, u, nil
}

func (m *hostMapMock) set(u, body string, status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resps == nil {
		m.resps = map[string]struct {
			body   string
			status int
		}{}
	}
	m.resps[u] = struct {
		body   string
		status int
	}{body, status}
}

func (m *hostMapMock) kill(u string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dead == nil {
		m.dead = map[string]bool{}
	}
	m.dead[u] = true
}

func (m *hostMapMock) hit(u string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[u]
}

// ── Test murni: gantiOrigin ────────────────────────────────────────────

func TestGantiOrigin(t *testing.T) {
	cases := []struct {
		nama  string
		lama  string
		baru  string
		mau   string
		gagal bool
	}{
		{
			nama: "swap origin — path+query utuh",
			lama: "http://mati.test/index.php/j/article/view/9?x=1",
			baru: "https://baru.test",
			mau:  "https://baru.test/index.php/j/article/view/9?x=1",
		},
		{
			nama: "kandidat dgn path — hanya origin-nya dipakai",
			lama: "http://mati.test/index.php/j/article/view/9",
			baru: "https://baru.test/base/path",
			mau:  "https://baru.test/index.php/j/article/view/9",
		},
		{
			nama:  "origin sama — ditolak (host sudah terbukti mati, buang GET sia-sia)",
			lama:  "http://mati.test/x",
			baru:  "http://mati.test",
			gagal: true,
		},
		{
			nama:  "URL lama rusak — ditolak",
			lama:  "bukan-url",
			baru:  "https://baru.test",
			gagal: true,
		},
		{
			nama:  "kandidat tanpa scheme — ditolak",
			lama:  "http://mati.test/x",
			baru:  "baru.test",
			gagal: true,
		},
	}
	for _, c := range cases {
		t.Run(c.nama, func(t *testing.T) {
			got, err := gantiOrigin(c.lama, c.baru)
			if c.gagal {
				if err == nil {
					t.Errorf("hasil = %q — mau error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if got != c.mau {
				t.Errorf("hasil = %q — mau %q", got, c.mau)
			}
		})
	}
}

// ── Test murni: resolver registry (Tier cadangan sebelum Wayback) ──────

func TestCrossrefResourceURL(t *testing.T) {
	ok := `{"message":{"resource":{"primary":{"URL":"http://old.test/index.php/j/article/view/9"}}}}`
	if got := crossrefResourceURL([]byte(ok)); got != "http://old.test/index.php/j/article/view/9" {
		t.Errorf("resource = %q — mau URL resource lama", got)
	}
	// URL message = doi.org (tak berguna — redirect ke host mati) → kosong.
	only := `{"message":{"URL":"https://doi.org/10.1234/x"}}`
	if got := crossrefResourceURL([]byte(only)); got != "" {
		t.Errorf("resource = %q — mau kosong (hanya doi.org)", got)
	}
	if got := crossrefResourceURL([]byte(`{rusak`)); got != "" {
		t.Errorf("JSON rusak = %q — mau kosong (jujur)", got)
	}
	if got := crossrefResourceURL(nil); got != "" {
		t.Errorf("body kosong = %q — mau kosong", got)
	}
}

func TestOpenAlexWorkURLs(t *testing.T) {
	// Kasus nyata ijog (Tahap A): landing=doi.org (buang) + pdf mirror
	// geologi dgn id lama → derive URL view.
	ijog := `{"results":[{"primary_location":{"landing_page_url":"https://doi.org/10.17014/ijog.3.3.151-159"},
		"best_oa_location":{"pdf_url":"https://ijog.geologi.esdm.go.id/index.php/IJOG/article/download/56/56"}}]}`
	got := openAlexWorkURLs([]byte(ijog))
	if len(got) != 1 || got[0] != "https://ijog.geologi.esdm.go.id/index.php/IJOG/article/view/56" {
		t.Errorf("urls = %v — mau [mirror …/article/view/56]", got)
	}

	// Landing http biasa (bukan doi.org) ikut; pdf download→view, dedupe bila sama.
	biasa := `{"results":[{"primary_location":{"landing_page_url":"https://h.test/index.php/j/article/view/99"},
		"best_oa_location":{"pdf_url":"https://h.test/index.php/j/article/download/99/12"}}]}`
	got = openAlexWorkURLs([]byte(biasa))
	if len(got) != 1 || got[0] != "https://h.test/index.php/j/article/view/99" {
		t.Errorf("urls = %v — mau [view/99] (dedupe download→view)", got)
	}

	// Landing beda dari pdf-derived →2 kandidat (landing dulu).
	dua := `{"results":[{"primary_location":{"landing_page_url":"https://h.test/index.php/j/article/view/7"},
		"best_oa_location":{"pdf_url":"https://mirror.test/index.php/j/article/download/8/8"}}]}`
	got = openAlexWorkURLs([]byte(dua))
	if len(got) != 2 || got[0] != "https://h.test/index.php/j/article/view/7" ||
		got[1] != "https://mirror.test/index.php/j/article/view/8" {
		t.Errorf("urls = %v — mau [view/7 mirror/view/8]", got)
	}

	if got := openAlexWorkURLs([]byte(`{"results":[]}`)); len(got) != 0 {
		t.Errorf("results kosong = %v — mau nol", got)
	}
	if got := openAlexWorkURLs([]byte(`{rusak`)); len(got) != 0 {
		t.Errorf("JSON rusak = %v — mau nol", got)
	}
}

func TestParseWaybackAvailable(t *testing.T) {
	ok := `{"url":"old.test/x","archived_snapshots":{"closest":{"status":"200",
		"available":true,"url":"http://web.archive.org/web/20240415114439/http://old.test/x"}}}`
	got, ada := parseWaybackAvailable([]byte(ok))
	if !ada || got != "https://web.archive.org/web/20240415114439/http://old.test/x" {
		t.Errorf("snapshot = %q/%v — mau https://…20240415114439/…", got, ada)
	}
	// Snapshot bukan 200 → tolak (halaman error arsip bukan padanan).
	bukan := `{"archived_snapshots":{"closest":{"status":"302","available":true,"url":"http://web.archive.org/web/1/x"}}}`
	if _, ada := parseWaybackAvailable([]byte(bukan)); ada {
		t.Error("status 302 harusnya ditolak")
	}
	tak := `{"archived_snapshots":{}}`
	if _, ada := parseWaybackAvailable([]byte(tak)); ada {
		t.Error("archived_snapshots kosong harusnya false")
	}
	if _, ada := parseWaybackAvailable([]byte(`{rusak`)); ada {
		t.Error("JSON rusak harusnya false")
	}
}

// ── Test murni: file mapping manual (Tier 4 — pengganti Google) ───────

func TestMuatHostMapManual(t *testing.T) {
	dir := t.TempDir()

	// File valid.
	p := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(p, []byte(`{"_doc":"uji","journals":{"896":["https://a.test","https://b.test/x"],"666":["https://c.test"]}}`), 0o644); err != nil {
		t.Fatalf("tulis file: %v", err)
	}
	got, err := muatHostMapManual(p)
	if err != nil {
		t.Fatalf("muat valid: %v", err)
	}
	if len(got) != 2 || len(got[896]) != 2 || got[666][0] != "https://c.test" {
		t.Errorf("map = %v — mau 896:[a,b] 666:[c]", got)
	}

	// File tak ada → kosong TANPA error (stage jalan tanpa kandidat manual).
	got, err = muatHostMapManual(filepath.Join(dir, "tak-ada.json"))
	if err != nil || len(got) != 0 {
		t.Errorf("file hilang = %v/%v — mau map kosong,nil", got, err)
	}

	// JSON rusak → error (file kurasi wajib valid — teliti).
	pRusak := filepath.Join(dir, "rusak.json")
	if err := os.WriteFile(pRusak, []byte(`{"journals":`), 0o644); err != nil {
		t.Fatalf("tulis rusak: %v", err)
	}
	if _, err := muatHostMapManual(pRusak); err == nil {
		t.Error("JSON rusak harusnya error")
	}

	// URL kandidat bukan http(s) → error (typo kurasi tak boleh diam).
	pURL := filepath.Join(dir, "url.json")
	if err := os.WriteFile(pURL, []byte(`{"journals":{"1":["ftp://salah.test"]}}`), 0o644); err != nil {
		t.Fatalf("tulis url: %v", err)
	}
	if _, err := muatHostMapManual(pURL); err == nil {
		t.Error("kandidat ftp harusnya error")
	}

	// Key bukan angka → error.
	pKey := filepath.Join(dir, "key.json")
	if err := os.WriteFile(pKey, []byte(`{"journals":{"abc":["https://x.test"]}}`), 0o644); err != nil {
		t.Fatalf("tulis key: %v", err)
	}
	if _, err := muatHostMapManual(pKey); err == nil {
		t.Error("key non-numerik harusnya error")
	}
}

// ── Test murni: verifikasi ISSN kandidat manual ────────────────────────

func TestVerifikasiISSN(t *testing.T) {
	g := &hostMapMock{}
	g.set("https://baru.test", `<html><head><title>Jurnal</title></head><body>
		<p>E-ISSN : 1234-5678 · P-ISSN 8765-4321</p></body></html>`, 200)
	g.set("https://salah.test", `<html><body>ISSN jurnal lain 1111-2222</body></html>`, 200)
	cfg := StageConfig{Client: g, RetryDelay: 0}

	ok, err := verifikasiISSN(cfg, "https://baru.test", []string{"12345678", "87654321"})
	if err != nil || !ok {
		t.Errorf("ISSN cocok = %v/%v — mau true,nil", ok, err)
	}
	if ok, err := verifikasiISSN(cfg, "https://salah.test", []string{"12345678"}); err != nil || ok {
		t.Errorf("ISSN beda = %v/%v — mau false (kandidat salah jurnal)", ok, err)
	}
	// Jurnal tanpa ISSN di DB → verifikasi dilewati (tak bisa dicek — jujur).
	if ok, err := verifikasiISSN(cfg, "https://salah.test", nil); err != nil || !ok {
		t.Errorf("tanpa ISSN = %v/%v — mau true (tak bisa diverifikasi)", ok, err)
	}
	// GET gagal → false+error (tak pernah pakai kandidat tak terverifikasi).
	g.kill("https://mati.test")
	if ok, err := verifikasiISSN(cfg, "https://mati.test", []string{"12345678"}); err == nil || ok {
		t.Errorf("GET gagal = %v/%v — mau false,err", ok, err)
	}
}

// ── Test murni: penemuan endpoint OAI (Tier 3) ─────────────────────────

func TestCariEndpointOAI(t *testing.T) {
	validOAI := `<?xml version="1.0"?><OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
		<Identify><repositoryName>Uji</repositoryName></Identify></OAI-PMH>`

	// Kasus bepress (fakta Tahap A): {base}/oai & {origin}/oai 404 →
	// {origin}/do/oai/ HIDUP.
	g := &hostMapMock{}
	g.set("https://s.test/j/oai?verb=Identify", "", 404)
	g.set("https://s.test/oai?verb=Identify", "", 404)
	g.set("https://s.test/do/oai/?verb=Identify", validOAI, 200)
	cfg := StageConfig{Client: g, RetryDelay: 0}
	got, ok := cariEndpointOAI(cfg, "https://s.test/j")
	if !ok || got != "https://s.test/do/oai/" {
		t.Errorf("endpoint = %q/%v — mau https://s.test/do/oai/,true", got, ok)
	}

	// Kasus OJS: {base}/oai langsung hidup.
	g2 := &hostMapMock{}
	g2.set("https://o.test/ijog/oai?verb=Identify", validOAI, 200)
	if got, ok := cariEndpointOAI(StageConfig{Client: g2, RetryDelay: 0}, "https://o.test/ijog"); !ok || got != "https://o.test/ijog/oai" {
		t.Errorf("endpoint OJS = %q/%v — mau …/ijog/oai,true", got, ok)
	}

	// Semua mati → false.
	g3 := &hostMapMock{}
	if _, ok := cariEndpointOAI(StageConfig{Client: g3, RetryDelay: 0}, "https://z.test/j"); ok {
		t.Error("semua probe 404 harusnya false")
	}

	// Body OAI tapi ber-<error> (noRecordsMatch dsb) → tolak.
	g4 := &hostMapMock{}
	g4.set("https://s.test/j/oai?verb=Identify",
		`<OAI-PMH><error code="badArgument">no</error></OAI-PMH>`, 200)
	if _, ok := cariEndpointOAI(StageConfig{Client: g4, RetryDelay: 0}, "https://s.test/j"); ok {
		t.Error("OAI ber-error harusnya ditolak")
	}
}

// ── Test murni: index OAI → peta DOI→landing (Tier 3) ─────────────────

const oaiPage1Uji = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <ListRecords>
    <record>
      <header><identifier>oai:s.test:j-9</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:identifier>info:doi/10.1234/target</dc:identifier>
        <dc:identifier>https://s.test/j/article/view/9</dc:identifier>
        <dc:title>Judul Target Sehat</dc:title>
      </oai_dc:dc></metadata>
    </record>
    <record>
      <header><identifier>oai:s.test:j-10</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:identifier>info:doi/10.1234/tanpa-landing</dc:identifier>
        <dc:identifier>https://s.test/j/context/article/10/viewcontent/x.pdf</dc:identifier>
        <dc:title>Tanpa Landing</dc:title>
      </oai_dc:dc></metadata>
    </record>
    <resumptionToken>tok1</resumptionToken>
  </ListRecords>
</OAI-PMH>`

const oaiPage2Uji = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <ListRecords>
    <record>
      <header><identifier>oai:s.test:j-11</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:identifier>info:doi/10.1234/halaman2</dc:identifier>
        <dc:identifier>https://s.test/j/article/view/11</dc:identifier>
        <dc:title>Artikel Halaman Dua</dc:title>
      </oai_dc:dc></metadata>
    </record>
  </ListRecords>
</OAI-PMH>`

func TestIndexOAI(t *testing.T) {
	// URL per halaman — dibangun persis dgn url.Values.Encode (urut alfabet).
	p1 := "https://s.test/do/oai/?" + url.Values{
		"verb": {"ListRecords"}, "metadataPrefix": {"oai_dc"}, "set": {"publication:j"},
	}.Encode()
	p2 := "https://s.test/do/oai/?" + url.Values{
		"verb": {"ListRecords"}, "resumptionToken": {"tok1"},
	}.Encode()

	g := &hostMapMock{}
	g.set(p1, oaiPage1Uji, 200)
	g.set(p2, oaiPage2Uji, 200)
	cfg := StageConfig{Client: g, RetryDelay: 0, MaxPages: 10}

	// Need lengkap (2 DOI) → traversal2 halaman; DOI tanpa landing TAK
	// masuk peta (jujur — record bepress hanya punya doi+pdf).
	need := map[string]bool{"10.1234/target": true, "10.1234/tanpa-landing": true}
	idx, err := indexOAI(cfg, "https://s.test/do/oai/", "publication:j", need, nil)
	if err != nil {
		t.Fatalf("indexOAI: %v", err)
	}
	if idx["10.1234/target"] != "https://s.test/j/article/view/9" {
		t.Errorf("peta target = %q — mau landing view/9", idx["10.1234/target"])
	}
	if _, ada := idx["10.1234/tanpa-landing"]; ada {
		t.Errorf("doi tanpa landing ikut masuk — mau absen: %v", idx)
	}
	if g.hit(p1) != 1 || g.hit(p2) != 1 {
		t.Errorf("hit p1/p2 = %d/%d — mau 1/1", g.hit(p1), g.hit(p2))
	}
	// Param set terkirim (bepress ListRecords lintas-jurnal wajib scoped —
	// setSpec pola "publication:{jurnal}"; ":" ter-escape %3A oleh Encode).
	if !strings.Contains(p1, "set=publication%3Aj") {
		t.Fatalf("fixture p1 tanpa set ter-escape — periksa: %s", p1)
	}

	// Early-stop: need sudah lengkap di halaman 1 → halaman 2 TAK diambil.
	g2 := &hostMapMock{}
	g2.set(p1, oaiPage1Uji, 200)
	g2.set(p2, oaiPage2Uji, 200)
	needKecil := map[string]bool{"10.1234/target": true}
	idx2, err := indexOAI(StageConfig{Client: g2, RetryDelay: 0, MaxPages: 10},
		"https://s.test/do/oai/", "publication:j", needKecil, nil)
	if err != nil || idx2["10.1234/target"] == "" {
		t.Fatalf("early-stop: idx=%v err=%v", idx2, err)
	}
	if g2.hit(p2) != 0 {
		t.Errorf("halaman 2 diambil (%d) — mau0 (need lengkap di p1)", g2.hit(p2))
	}

	// Tanpa set (OJS journal-scoped) → URL tanpa param set.
	pTanpaSet := "https://o.test/ijog/oai?" + url.Values{
		"verb": {"ListRecords"}, "metadataPrefix": {"oai_dc"},
	}.Encode()
	g3 := &hostMapMock{}
	g3.set(pTanpaSet, oaiPage2Uji, 200)
	if _, err := indexOAI(StageConfig{Client: g3, RetryDelay: 0, MaxPages: 10},
		"https://o.test/ijog/oai", "", map[string]bool{"10.1234/halaman2": true}, nil); err != nil {
		t.Fatalf("tanpa set: %v", err)
	}
	if g3.hit(pTanpaSet) != 1 {
		t.Errorf("hit URL tanpa-set = %d — mau 1", g3.hit(pTanpaSet))
	}
}

// ── Test murni: browse TOC isu (Tier 4 — pola bepress vol/iss/seq) ─────

func TestFetchTOCDanCocok(t *testing.T) {
	tocURL := "https://s.test/j/vol24/iss3/"
	body := `<html><head><title>Vol 24 Iss 3</title></head><body><ul>
		<li><a href="/j/vol24/iss3/1">Judul Pertama yang Panjang Sekali</a></li>
		<li><a href="https://s.test/j/vol24/iss3/2">Judul Lain Sama Sekali</a></li>
		<li><a href="/j/about.html">Tautan Asing</a></li>
	</ul></body></html>`
	g := &hostMapMock{}
	g.set(tocURL, body, 200)
	cfg := StageConfig{Client: g, RetryDelay: 0}

	arts, err := fetchTOC(cfg, tocURL)
	if err != nil {
		t.Fatalf("fetchTOC: %v", err)
	}
	if len(arts) != 2 {
		t.Fatalf("entri = %d — mau 2 (tautan asing dibuang)", len(arts))
	}
	if arts[0].URL != "https://s.test/j/vol24/iss3/1" || arts[1].URL != "https://s.test/j/vol24/iss3/2" {
		t.Errorf("url = %q/%q — mau absolut resolve terhadap TOC", arts[0].URL, arts[1].URL)
	}
	if got, ok := cocokTOC(arts, "Judul Pertama yang Panjang Sekali"); !ok || got != arts[0].URL {
		t.Errorf("cocok = %q/%v — mau URL entri 1", got, ok)
	}
	// Gerbang identitas dua arah: judul DB lebih pendek dari anchor.
	if got, ok := cocokTOC(arts, "Judul Pertama yang Panjang"); !ok || got != arts[0].URL {
		t.Errorf("cocok (substring) = %q/%v — mau URL entri 1", got, ok)
	}
	if _, ok := cocokTOC(arts, "Judul Asing Tidak Pernah Ada"); ok {
		t.Error("judul asing harusnya tak cocok")
	}

	// TOC 404 → error bersih (bukan jaringan — caller bedakan).
	g2 := &hostMapMock{}
	if _, err := fetchTOC(StageConfig{Client: g2, RetryDelay: 0}, tocURL); err == nil {
		t.Error("TOC 404 harusnya error")
	}
}

// ── Test murni: site-search OJS (Tier 5 — pengganti search engine) ─────

func TestSiteSearchOJS(t *testing.T) {
	q := "10.1234/target"
	searchURL := "https://s.test/j/search/search?" + url.Values{"query": {q}}.Encode()
	body := `<html><head><title>Pencarian</title></head><body>
		<a href="https://s.test/j/article/view/9">Judul Target Sehat - Jurnal Uji</a>
		<a href="https://s.test/j/article/view/11">Hasil Lain Yang Berbeda</a>
	</body></html>`
	g := &hostMapMock{}
	g.set(searchURL, body, 200)
	cfg := StageConfig{Client: g, RetryDelay: 0}

	got, ok := siteSearchOJS(cfg, "https://s.test/j", q, "Judul Target Sehat")
	if !ok || got != "https://s.test/j/article/view/9" {
		t.Errorf("hasil = %q/%v — mau view/9,true", got, ok)
	}
	if _, ok := siteSearchOJS(cfg, "https://s.test/j", q, "Judul Yang Tak Ada"); ok {
		t.Error("judul asing harusnya tak cocok (gerbang identitas)")
	}
	// Tanpa hasil (halaman kosong) → false.
	g2 := &hostMapMock{}
	g2.set(searchURL, `<html><body>No results</body></html>`, 200)
	if _, ok := siteSearchOJS(StageConfig{Client: g2, RetryDelay: 0}, "https://s.test/j", q, "Judul Target Sehat"); ok {
		t.Error("halaman tanpa hasil harusnya false")
	}
}

// ── e2e: RunHostMap ────────────────────────────────────────────────────

// seedHostMapE2E = j1 (ISSN terisi) + 6 artikel kandidat + 1 dikecualikan.
func seedHostMapE2E(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "hostmap-e2e.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Hostmap", SintaRank: 1, SourcePage: 1,
		PrintISSN: "12345678", ElectronicISSN: "87654321",
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	arts := []storage.ArticleRow{
		// hm1: host mati → substitusi via kandidat manual (ISSN-verified).
		{JournalID: 1, RecordID: "hm1", Title: "Judul Target Sehat",
			ArticleURL: "http://mati.test/index.php/j/article/view/9",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// hm2: host mati → semua tier bersih miss → TanpaPadanan.
		{JournalID: 1, RecordID: "hm2", Title: "Tanpa Padanan Juga",
			DOI: "10.1234/tanpa", VolumeNo: 2, IssueNo: 1,
			ArticleURL: "http://mati.test/h2",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// hm3: host HIDUP → dilewati (stage abstract yang isi).
		{JournalID: 1, RecordID: "hm3", Title: "Host Masih Hidup",
			ArticleURL: "http://mati.test/h3",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// hm4: 404 terminal → NotFound.
		{JournalID: 1, RecordID: "hm4", Title: "URL 404",
			ArticleURL: "http://mati.test/h4",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// hm5: 500 habis retry → Gagal (rerun wajib).
		{JournalID: 1, RecordID: "hm5", Title: "Server Error",
			ArticleURL: "http://mati.test/h5",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// hm6: source=oai → dikecualikan dari target.
		{JournalID: 1, RecordID: "hm6", Title: "Sumber OAI",
			ArticleURL: "http://mati.test/h6",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		// hm7: probe 403 (CF block) → tetap diperbaiki, bukan ditolak.
		{JournalID: 1, RecordID: "hm7", Title: "Kena Blokir 403",
			ArticleURL: "http://mati.test/h7",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
	}
	for _, a := range arts {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %s: %v", a.RecordID, err)
		}
	}
	return st
}

func TestRunHostMap(t *testing.T) {
	st := seedHostMapE2E(t)

	// File mapping manual utk j1 (Tier 4).
	manual := filepath.Join(t.TempDir(), "hostmap-manual.json")
	if err := os.WriteFile(manual,
		[]byte(`{"_doc":"uji","journals":{"1":["https://baru.test"]}}`), 0o644); err != nil {
		t.Fatalf("tulis manual: %v", err)
	}

	g := &hostMapMock{}
	// Verifikasi ISSN kandidat manual (sekali per jurnal).
	g.set("https://baru.test", `<html><body>E-ISSN : 1234-5678</body></html>`, 200)
	// hm1 & hm7: host mati/403 → substitusi sukses dgn judul cocok.
	g.kill("http://mati.test/index.php/j/article/view/9")
	g.set("https://baru.test/index.php/j/article/view/9",
		page("Judul Target Sehat - Jurnal Uji", `<p>isi</p>`), 200)
	g.set("http://mati.test/h7", "", 403)
	g.set("https://baru.test/h7", page("Kena Blokir 403 - Jurnal Uji", `<p>isi</p>`), 200)
	// hm3: host hidup.
	g.set("http://mati.test/h3", page("Host Masih Hidup - Jurnal Uji", `<p>isi</p>`), 200)
	// hm5: 500.
	g.set("http://mati.test/h5", "err", 500)
	// hm2: host mati; tier openalex/crossref/wayback diarahkan ke mock base
	// → 404 bersih (bukan error jaringan) → TanpaPadanan.
	g.kill("http://mati.test/h2")

	cfg := StageConfig{
		Client: g, RetryDelay: 0, Workers: 2, MaxPages: 5,
		CrossrefBase: "https://crossref.test", OpenAlexBase: "https://openalex.test",
		WaybackBase: "https://wayback.test",
	}
	rep, err := RunHostMap(st, cfg, manual)
	if err != nil {
		t.Fatalf("RunHostMap: %v", err)
	}
	if rep.Target != 6 {
		t.Errorf("target = %d — mau 6 (hm6 oai dikecualikan)", rep.Target)
	}
	if rep.Substitusi != 2 || rep.Hidup != 1 || rep.NotFound != 1 ||
		rep.Gagal != 1 || rep.TanpaPadanan != 1 {
		t.Errorf("substitusi/hidup/notfound/gagal/padanan = %d/%d/%d/%d/%d — mau 2/1/1/1/1",
			rep.Substitusi, rep.Hidup, rep.NotFound, rep.Gagal, rep.TanpaPadanan)
	}
	// Gagal>0 → belum lengkap (rerun wajib, pola abstract).
	if rep.Verified {
		t.Errorf("Verified = true (%s) — mau false (gagal>0)", rep.VerifyMsg)
	}

	// hm1: article_url rewrite + provenance hostfix tercatat.
	// (baca lewat Articles() — pola test korpus; Store.db tak diekspos lintas paket)
	arts, err := st.Articles(1)
	if err != nil {
		t.Fatalf("Articles: %v", err)
	}
	byRec := map[string]storage.ArticleRow{}
	for _, a := range arts {
		byRec[a.RecordID] = a
	}
	if url1 := byRec["hm1"].ArticleURL; url1 != "https://baru.test/index.php/j/article/view/9" {
		t.Errorf("hm1 url = %q — mau URL baru hasil substitusi", url1)
	}
	var p struct {
		Hostfix []map[string]string `json:"hostfix"`
	}
	if err := json.Unmarshal([]byte(byRec["hm1"].Provenance), &p); err != nil || len(p.Hostfix) != 1 ||
		p.Hostfix[0]["method"] != "host-substitusi" {
		t.Errorf("hm1 hostfix = %s err=%v — mau 1 entri host-substitusi", byRec["hm1"].Provenance, err)
	}
	// hm2: URL TAK berubah (jujur — memang belum ada padanan).
	if url2 := byRec["hm2"].ArticleURL; url2 != "http://mati.test/h2" {
		t.Errorf("hm2 url = %q — mau tak berubah", url2)
	}

	// Rerun idempoten: hm1/hm7 kini di host baru (probe 200 → Hidup),
	// substitusi nol, hostfix hm1 tetap 1 entri.
	rep2, err := RunHostMap(st, cfg, manual)
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if rep2.Substitusi != 0 || rep2.Hidup != 3 {
		t.Errorf("rerun substitusi/hidup = %d/%d — mau 0/3 (idempoten)", rep2.Substitusi, rep2.Hidup)
	}
	arts2, err := st.Articles(1)
	if err != nil {
		t.Fatalf("Articles rerun: %v", err)
	}
	for _, a := range arts2 {
		if a.RecordID != "hm1" {
			continue
		}
		if err := json.Unmarshal([]byte(a.Provenance), &p); err != nil || len(p.Hostfix) != 1 {
			t.Errorf("rerun hostfix = %s — mau tetap 1 entri (idempoten)", a.Provenance)
		}
	}
}
