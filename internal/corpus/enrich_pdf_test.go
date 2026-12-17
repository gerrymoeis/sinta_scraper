package corpus

import (
	"path/filepath"
	"testing"
	"time"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ==== enrich_pdf_test.go — E2 (spec enrichment §E2 — 17 Des 2026): parser
// pdf_url (Crossref link[] content-type application/pdf → OAI URL .pdf) +
// stage offline RunEnrichPDFStage.
//
// RED: parsePDFCrossref / parsePDFOAI / RunEnrichPDFStage belum ada →
// compile-fail = RED sah (TDD rules.md). Test & commit TERPISAH dari E1.
//
// Aturan (spek §E2 + fakta probe 17 Des 2026):
//   - Crossref: link[] dgn content-type = application/pdf SAJA (URL HTML
//     dgn kata pdf tetap ditolak — filter konten, bukan substring).
//   - OAI: dc:identifier / dc:relation yg BENAR-BENAR URL http(s) + host +
//     mengandung ".pdf" (bukan substring buta: <dc:format>application/pdf</
//     dc:format> TIDAK dihitung — fakta probe: pola "87% pdf" = format field).
//   - prioritas Crossref → fallback OAI; article_url TAK disentuh.

// TestParsePDFCrossref — parser link[] route lengkap: PDF vs HTML vs
// content-type salah vs URL rusak.
func TestParsePDFCrossref(t *testing.T) {
	cas := []struct{ nama, body, mau string }{
		{"link PDF dgn content-type benar", `{"DOI":"10.1/a","link":[
			{"URL":"https://example.org/a","content-type":"text/html"},
			{"URL":"https://cdn.example.org/a.pdf","content-type":"application/pdf"}]}`,
			"https://cdn.example.org/a.pdf"},
		{"hanya HTML → kosong", `{"DOI":"10.1/b","link":[
			{"URL":"https://example.org/b","content-type":"text/html"}]}`, ""},
		{"URL .pdf tapi content-type text/html → TOLAK", `{"DOI":"10.1/c","link":[
			{"URL":"https://example.org/fake.pdf","content-type":"text/html"}]}`, ""},
		{"content-type PDF tapi URL bukan http(s) → tolak", `{"DOI":"10.1/d","link":[
			{"URL":"nota-url","content-type":"application/pdf"}]}`, ""},
		{"tanpa link → kosong", `{"DOI":"10.1/e"}`, ""},
		{"bukan JSON → kosong", `{"DOI":`, ""},
		{"content-type kapital (case-insensitive)", `{"link":[
			{"URL":"https://x.test/f.pdf","content-type":"Application/PDF"}]}`,
			"https://x.test/f.pdf"},
		{"URL dgn %0A (newline ter-escape) → cacat, tolak", `{"link":[
			{"URL":"https://j.test/view/1%0Ahttps:/j.test/x","content-type":"application/pdf"}]}`,
			""},
	}
	for _, c := range cas {
		if got := parsePDFCrossref([]byte(c.body)); got != c.mau {
			t.Errorf("%s: = %q — mau %q", c.nama, got, c.mau)
		}
	}
}

// TestParsePDFOAI — parser dc:identifier/dc:relation: URL .pdf asli vs
// DOI non-URL vs landing page vs <dc:format> (bukan URL).
func TestParsePDFOAI(t *testing.T) {
	cas := []struct{ nama, body, mau string }{
		{"relation dgn URL .pdf", `<record><dc:identifier>https://j.test/oai/9</dc:identifier>
			<dc:relation>https://j.test/download/123.pdf</dc:relation></record>`,
			"https://j.test/download/123.pdf"},
		{"hanya landing page (tanpa .pdf) → kosong", `<record>
			<dc:identifier>https://j.test/article/view/9</dc:identifier></record>`, ""},
		{"DOI non-URL → kosong", `<record>
			<dc:identifier>10.1234/xyz.9</dc:identifier></record>`, ""},
		{"<dc:format>application/pdf</dc:format> + URL tanpa .pdf → kosong (fakta probe)",
			`<record><dc:format>application/pdf</dc:format>
			<dc:identifier>https://j.test/article/view/9</dc:identifier></record>`, ""},
		{"ftp URL .pdf → tolak (bukan http(s))", `<record>
			<dc:relation>ftp://files.test/x.pdf</dc:relation></record>`, ""},
		{"bukan XML berdc → kosong", `<OAI-PMH><error>badVerb</error></OAI-PMH>`, ""},
		{"trailing titik dipangkas", `<record>
			<dc:relation>https://j.test/x.pdf.</dc:relation></record>`,
			"https://j.test/x.pdf"},
	}
	for _, c := range cas {
		if got := parsePDFOAI([]byte(c.body)); got != c.mau {
			t.Errorf("%s: = %q — mau %q", c.nama, got, c.mau)
		}
	}
}

// seedPDFStage = 1 jurnal + 5 artikel uji:
// a1 DOI dgn riwayat 2 fetch (terbaru ADA link) · a2 fallback OAI ·
// a3 OAI landing saja (NULL) · a4 tanpa raw · a5 DOI riwayat terbaru
// TANPA link (terlama ada) → strict "riwayat terbaru menang" = NULL.
func seedPDFStage(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "pdfstage.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Stage PDF", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, a := range []storage.ArticleRow{
		{JournalID: 1, RecordID: "a1", Title: "DOI + link terbaru", DOI: "10.1/a",
			ArticleURL: "http://j.test/view/a1", Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a2", Title: "Fallback OAI .pdf",
			ArticleURL: "http://j.test/view/a2", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "a3", Title: "OAI landing saja",
			ArticleURL: "http://j.test/view/a3", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "a4", Title: "Tanpa raw",
			ArticleURL: "http://j.test/view/a4", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "a5", Title: "DOI link terbaru hilang", DOI: "10.1/c",
			ArticleURL: "http://j.test/view/a5", Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
	} {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %q: %v", a.RecordID, err)
		}
	}
	return st
}

// TestRunEnrichPDFStage — integrasi: prioritas Crossref → OAI · riwayat
// terbaru menang · NULL jujur · article_url tak tersentuh · idempoten.
func TestRunEnrichPDFStage(t *testing.T) {
	st := seedPDFStage(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)

	// a1: fetch lama TANPA link → fetch baru DGN link PDF (terbaru menang)
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/a",
		Body:     []byte(`{"DOI":"10.1/a"}`),
	}}, t0); err != nil {
		t.Fatalf("SaveRawCrossref lama: %v", err)
	}
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/a",
		Body: []byte(`{"DOI":"10.1/a","link":[
			{"URL":"https://cdn.test/a.pdf","content-type":"application/pdf"}]}`),
	}}, t1); err != nil {
		t.Fatalf("SaveRawCrossref baru: %v", err)
	}
	// a5: kebalikannya — terlama ADA link, terbaru TIDAK → strict = NULL
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/c",
		Body: []byte(`{"DOI":"10.1/c","link":[
			{"URL":"https://cdn.test/c.pdf","content-type":"application/pdf"}]}`),
	}}, t0); err != nil {
		t.Fatalf("SaveRawCrossref c lama: %v", err)
	}
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/c",
		Body:     []byte(`{"DOI":"10.1/c","link":[{"URL":"https://cdn.test/c","content-type":"text/html"}]}`),
	}}, t1); err != nil {
		t.Fatalf("SaveRawCrossref c baru: %v", err)
	}
	// a4: sengaja ISI dulu dgn nilai basi (simulasi parser lama salah baca)
	// → run stage wajib MENBERSIHKAN (tulis-penuh self-healing, bukan
	// skip-kosong yang menyisakan nilai basi)
	if _, err := st.UpdateArticlePDFs([]storage.ArticlePDFUpdate{
		{JournalID: 1, RecordID: "a4", PDFURL: "https://stale.test/basi.pdf"},
	}); err != nil {
		t.Fatalf("stale seed: %v", err)
	}
	// OAI: a2 dgn relation .pdf · a3 landing saja
	if _, err := st.SaveRawOAI(1, []storage.RawEntry{
		{RecordID: "a2", Body: []byte(`<record><dc:relation>https://j.test/dl/a2.pdf</dc:relation></record>`)},
		{RecordID: "a3", Body: []byte(`<record><dc:identifier>https://j.test/view/a3</dc:identifier></record>`)},
	}, t1); err != nil {
		t.Fatalf("SaveRawOAI: %v", err)
	}

	rep, err := RunEnrichPDFStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunEnrichPDFStage: %v", err)
	}
	// raw_crossref=4 (2 DOI × 2 riwayat) · raw_oai=2 · target=5
	// update=2 (a1 crossref + a2 oai) · crossref=1 · oai=1
	if rep.RawCrossref != 4 || rep.RawOAI != 2 || rep.Target != 5 ||
		rep.Updated != 2 || rep.CrossrefSet != 1 || rep.OaiSet != 1 {
		t.Errorf("report = %+v — mau rawCR=4 rawOAI=2 target=5 update=2 crossref=1 oai=1", rep)
	}

	must := func(rid, mau string) {
		t.Helper()
		arts, err := st.Articles(1)
		if err != nil {
			t.Fatalf("Articles: %v", err)
		}
		ketemu := false
		for _, a := range arts {
			if a.RecordID != rid {
				continue
			}
			ketemu = true
			got, err := st.ArticlePdfURL(1, rid)
			if err != nil {
				t.Fatalf("baca pdf_url %s: %v", rid, err)
			}
			if got != mau {
				t.Errorf("%s pdf_url = %q — mau %q", rid, got, mau)
			}
			// article_url TAK tersentuh
			if a.ArticleURL != "http://j.test/view/"+rid {
				t.Errorf("%s article_url = %q — TAK boleh disentuh", rid, a.ArticleURL)
			}
		}
		if !ketemu {
			t.Fatalf("artikel %s tak ditemukan", rid)
		}
	}
	must("a1", "https://cdn.test/a.pdf") // riwayat terbaru menang
	must("a2", "https://j.test/dl/a2.pdf")
	must("a3", "") // landing saja → NULL jujur
	must("a4", "") // tanpa raw → NULL jujur
	must("a5", "") // link terbaru hilang → NULL jujur

	// idempoten: run ulang → report identik
	rep2, err := RunEnrichPDFStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunEnrichPDFStage ulang: %v", err)
	}
	if rep2 != rep {
		t.Errorf("run ulang berubah: %+v vs %+v", rep2, rep)
	}
	must("a1", "https://cdn.test/a.pdf")
}
