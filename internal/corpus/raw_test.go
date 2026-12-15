package corpus

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== raw_test.go — S5 (spec v2.1 §S5): staging raw_* di korpus ====
// OAI (fetchWindow) · TOC (harvestTOCJournal) · Crossref works (jalur penuh
// RunCorpusStage) + primera (fetchAPIFallback).

// jumlahRecordBerIdentifier = ekspektasi baris raw_oai: SEMUA record
// ber-identifier dari halaman (capture per halaman SEBELUM dedup — append).
func jumlahRecordBerIdentifier(t *testing.T, pages ...string) int {
	t.Helper()
	n := 0
	for _, p := range pages {
		rec, err := ParseListRecords(p)
		if err != nil {
			t.Fatalf("fixture halaman rusak: %v", err)
		}
		for _, r := range rec.Records {
			if r.Identifier != "" {
				n++
			}
		}
	}
	return n
}

// TestFetchWindowSimpanRawOAI — fetchWindow sukses → raw_oai terisi per
// record: byte-identik subset halaman asli (bukan re-serialize XML), kunci =
// identifier header, fetched_at terisi. Verifikasi spek §S5: re-parse span →
// deriveArticle IDENTIK dgn derive dari record asli (re-parse tanpa re-scrape).
func TestFetchWindowSimpanRawOAI(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "raw.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	m := corpusMock()
	cfg := corpusCfg(m)
	cfg.Store = st
	cfg.JournalID = 42

	recs, _, _, err := fetchWindow(cfg, &StageReport{}, "https://j1.test/index.php/j1/oai", "", "")
	if err != nil {
		t.Fatalf("fetchWindow: %v", err)
	}

	// 1) baris = jumlah record ber-identifier di semua halaman (pre-dedup)
	want := jumlahRecordBerIdentifier(t, oaiPage1J1, oaiPage2J1)
	rows, err := st.RawOAI(42)
	if err != nil || len(rows) != want {
		t.Fatalf("raw_oai = %d baris err=%v — mau %d (per record, pre-dedup)",
			len(rows), err, want)
	}
	asal := []byte(oaiPage1J1 + oaiPage2J1)
	for _, r := range rows {
		if r.FetchedAt == "" {
			t.Errorf("%s: fetched_at kosong", r.RecordID)
		}
		if !bytes.Contains(asal, r.Body) {
			t.Errorf("%s: body BUKAN byte asli halaman (re-serialize terjadi)", r.RecordID)
		}
	}

	// 2+3) re-parse tiap span → identifier sama; derive identik dgn asli
	target := &storage.CorpusTarget{ID: 42, Name: "Jurnal Uji",
		Canonical: "https://j.test/index.php/j"}
	for _, r := range rows {
		p, err := ParseListRecords("<span><ListRecords>" + string(r.Body) + "</ListRecords></span>")
		if err != nil || len(p.Records) != 1 || p.Records[0].Identifier != r.RecordID {
			n := 0
			if err == nil {
				n = len(p.Records)
			}
			t.Errorf("re-parse %s: err=%v n=%d — mau tepat 1 record dgn identifier sama",
				r.RecordID, err, n)
			continue
		}
		var recAsli *OAIRecord
		for i := range recs {
			if recs[i].Identifier == r.RecordID {
				recAsli = &recs[i]
				break
			}
		}
		if recAsli == nil {
			t.Fatalf("record %s tak ada di hasil fetch — fixture/klaim rusak", r.RecordID)
		}
		rowA, okA, _ := deriveArticle(target, *recAsli, CrossrefWorks{}, VolFilter{}, 0,
			storage.ArticleSourceOAI)
		rowB, okB, _ := deriveArticle(target, p.Records[0], CrossrefWorks{}, VolFilter{}, 0,
			storage.ArticleSourceOAI)
		if okA != okB {
			t.Errorf("%s: layak-tulis asli=%v raw=%v — harus sama", r.RecordID, okA, okB)
			continue
		}
		if okA && !reflect.DeepEqual(rowA, rowB) {
			t.Errorf("%s: derive dari raw != derive dari record asli:\n  raw =%+v\n  asli=%+v",
				r.RecordID, rowB, rowA)
		}
	}
}

// TestHarvestTOCSimpanRaw — raw_toc tersimpan SEBELUM parse: halaman 200
// yang TAK ter-parse (rusak) pun tetap masuk raw (itu inti jaring pengaman
// D97 — bug parse → re-parse dari raw, tanpa re-scrape).
func TestHarvestTOCSimpanRaw(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "toc.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	const rusakURL = "https://j.test/index.php/j/issue/view/77"
	const sahURL = "https://j.test/index.php/j/issue/view/78"
	const badanRusak = "<html><body>halaman rusak — bukan TOC</body></html>"

	m := &mockGetter{}
	m.set(rusakURL, badanRusak, 200)
	m.set(sahURL, tocIssuePage, 200)

	tj := &storage.TOCJournal{JournalID: 9, Issues: []storage.TOCIssue{
		{Vol: 12, No: 1, Year: 2025, IssueURL: rusakURL},
		{Vol: 11, No: 2, Year: 2024, IssueURL: sahURL},
	}}
	if _, err := harvestTOCJournal(st, corpusCfg(m), tj, t.Logf); err != nil {
		t.Fatalf("harvestTOCJournal: %v", err)
	}

	rows, err := st.RawTOC(9)
	if err != nil || len(rows) != 2 {
		t.Fatalf("raw_toc = %d baris err=%v — mau 2 (1 halaman rusak + 1 sah)",
			len(rows), err)
	}
	byURL := map[string][]byte{}
	for _, r := range rows {
		if r.FetchedAt == "" {
			t.Errorf("%s: fetched_at kosong", r.RecordID)
		}
		byURL[r.RecordID] = r.Body
	}
	if string(byURL[rusakURL]) != badanRusak {
		t.Errorf("raw_toc halaman rusak = %q — harus utuh (TERSIMPAN SEBELUM parse)",
			string(byURL[rusakURL]))
	}
	if string(byURL[sahURL]) != tocIssuePage {
		t.Errorf("raw_toc halaman sah != fixture (byte hilang/berubah)")
	}
}

// TestStageCorpusSimpanRaw — wiring penuh RunCorpusStage: OAI → raw_oai per
// record + route works Crossref → raw_crossref per item (origin=OAI).
func TestStageCorpusSimpanRaw(t *testing.T) {
	st := seedCorpusDB(t, false, false) // j1 + j4 (pola TestStageCorpusHappyPath)
	m := corpusMock()

	if _, err := RunCorpusStage(st, corpusCfg(m)); err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}

	wantOAI := jumlahRecordBerIdentifier(t, oaiPage1J1, oaiPage2J1)
	raws, err := st.RawOAI(1)
	if err != nil || len(raws) != wantOAI {
		t.Errorf("raw_oai j1 = %d baris err=%v — mau %d", len(raws), err, wantOAI)
	}

	crs, err := st.RawCrossref(1)
	if err != nil || len(crs) == 0 {
		t.Fatalf("raw_crossref j1 = %d baris err=%v — route works (jalur OAI) wajib menyimpan",
			len(crs), err)
	}
	for _, r := range crs {
		if !bytes.Contains([]byte(crossrefJ1), r.Body) {
			t.Errorf("raw_crossref %q: body bukan byte asli respons works", r.RecordID)
		}
	}
}

// TestFetchAPIFallbackSimpanRaw — route Crossref-primera (API-merge) juga
// menyimpan per item; route DOAJ TIDAK (keputusan user A, 15 Des 2026: hanya
// 3 tabel spek — dicatat jujur sebagai batas cakupan S5).
func TestFetchAPIFallbackSimpanRaw(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "primera.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	m := &mockGetter{}
	crURL := crossrefPrimeraURL("12345678", "")
	m.set(crURL, crossrefPrimeraSample, 200)

	cfg := corpusCfg(m)
	cfg.Store = st
	cfg.JournalID = 5
	tgt := &storage.CorpusTarget{ID: 5, Name: "Jurnal Gizi", ISSN: "1234-5678"}

	recs, _, src, err := fetchAPIFallback(cfg, &StageReport{}, tgt, cfg.Now)
	if err != nil || len(recs) != 2 || src != "crossref" {
		t.Fatalf("fetchAPIFallback = %d/%q/%v — mau 2/crossref/nil", len(recs), src, err)
	}

	// sample = 4 item: 3 ber-DOI + 1 tanpa identitas → reqURL#3 (append, jujur)
	rows, err := st.RawCrossref(5)
	if err != nil || len(rows) != 4 {
		t.Fatalf("raw_crossref = %d baris err=%v — mau 4 (3 doi + 1 #idx)", len(rows), err)
	}
	want := map[string]bool{"10.1/a": true, "10.1/b": true, "10.1/c": true, crURL + "#3": true}
	for _, r := range rows {
		if !want[r.RecordID] {
			t.Errorf("kunci tak terduga %q", r.RecordID)
		}
		if !bytes.Contains([]byte(crossrefPrimeraSample), r.Body) {
			t.Errorf("%q: body bukan byte asli respons primera", r.RecordID)
		}
	}
}
