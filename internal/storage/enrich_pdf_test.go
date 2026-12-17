package storage

import (
	"path/filepath"
	"testing"

	"sinta-scraper/internal/sinta"
)

// ==== enrich_pdf_test.go — E2 (spec enrichment §E2 — 17 Des 2026): kolom
// articles.pdf_url (prioritas Crossref link[] PDF → OAI URL .pdf) + writer
// batch UpdateArticlePDFs. OFFLINE — tanpa GET baru.
//
// RED: kolom pdf_url & fungsi belum ada → compile-fail = RED sah (TDD
// rules.md). Test & commit E2 TERPISAH dari E1 (kontrak 1-per-1).

// seedPDFDB = 1 jurnal + 2 artikel uji (p1 crossref · p2 oai).
func seedPDFDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "pdf.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji PDF", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, a := range []ArticleRow{
		{JournalID: 1, RecordID: "p1", Title: "Artikel Crossref", DOI: "10.1/a",
			ArticleURL: "http://j.test/landing/1", Language: LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "p2", Title: "Artikel OAI",
			ArticleURL: "http://j.test/landing/2", Language: LanguageID,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceOAI, IsComplete: true},
	} {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %q: %v", a.RecordID, err)
		}
	}
	return st
}

// TestKolomPdfURLAda — Open() wajib menambah kolom pdf_url (ALTER idempoten
// utk db lama + ikut CREATE TABLE utk db baru) — pola addIncColumns.
func TestKolomPdfURLAda(t *testing.T) {
	st := seedPDFDB(t)
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('articles')
		WHERE name = 'pdf_url'`).Scan(&n); err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	if n != 1 {
		t.Errorf("kolom pdf_url ada = %d — mau 1", n)
	}
}

// TestUpdateArticlePDFsIsiNullIdempoten — writer E2: isi → "bukti" jujur;
// "" = NULL (jujur — sumber tak punya, bukan string kosong); rerun nilai
// sama (idempoten); record tak ada → 0 baris tanpa error; article_url TAK
// disentuh (spek §E2.2).
func TestUpdateArticlePDFsIsiNullIdempoten(t *testing.T) {
	st := seedPDFDB(t)

	n, err := st.UpdateArticlePDFs([]ArticlePDFUpdate{
		{JournalID: 1, RecordID: "p1", PDFURL: "https://cdn.test/full.pdf"},
		{JournalID: 1, RecordID: "p2", PDFURL: "https://j.test/dl/2.pdf"},
	})
	if err != nil || n != 2 {
		t.Fatalf("UpdateArticlePDFs = %d, %v — mau 2, nil", n, err)
	}
	pdf1, err := st.ArticlePdfURL(1, "p1")
	if err != nil {
		t.Fatalf("baca pdf_url p1: %v", err)
	}
	if pdf1 != "https://cdn.test/full.pdf" {
		t.Errorf("p1 pdf_url = %q — mau https://cdn.test/full.pdf", pdf1)
	}

	// idempoten: run ulang dgn nilai sama → tetap, tak error
	if n, err := st.UpdateArticlePDFs([]ArticlePDFUpdate{
		{JournalID: 1, RecordID: "p1", PDFURL: "https://cdn.test/full.pdf"},
	}); err != nil || n != 1 {
		t.Fatalf("run ulang = %d, %v — mau 1, nil", n, err)
	}
	if got, err := st.ArticlePdfURL(1, "p1"); err != nil || got != "https://cdn.test/full.pdf" {
		t.Errorf("setelah run ulang = %q, %v — tak boleh berubah", got, err)
	}

	// "" → NULL (jujur)
	if _, err := st.UpdateArticlePDFs([]ArticlePDFUpdate{
		{JournalID: 1, RecordID: "p1"},
	}); err != nil {
		t.Fatalf("update NULL: %v", err)
	}
	if got, err := st.ArticlePdfURL(1, "p1"); err != nil || got != "" {
		t.Errorf("p1 setelah \"\" = %q, %v — mau NULL (\"\")", got, err)
	}

	// record tak ada → 0 baris, tanpa error
	if n, err := st.UpdateArticlePDFs([]ArticlePDFUpdate{
		{JournalID: 999, RecordID: "tak-ada"},
	}); err != nil || n != 0 {
		t.Errorf("record tak ada = %d, %v — mau 0, nil", n, err)
	}

	// article_url TAK tersentuh (spek §E2.2 — 100% terisi, jalur lain)
	var url string
	if err := st.db.QueryRow(`SELECT article_url FROM articles
		WHERE journal_id=1 AND record_id='p1'`).Scan(&url); err != nil {
		t.Fatalf("baca article_url: %v", err)
	}
	if url != "http://j.test/landing/1" {
		t.Errorf("article_url = %q — TAK boleh disentuh enrich", url)
	}
}
