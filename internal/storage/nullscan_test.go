package storage

import (
	"path/filepath"
	"testing"
)

// ==== nullscan_test.go — baca kolom TEXT nullable tanpa gagal Scan ====
//
// Fakta run v2.1 15 Des 2026 (salinan frozen-v1): 88 baris source=toc dgn
// keywords_json NULL — SUDAH ADA di file frozen (raw = 0; ditulis proses
// freeze, bukan scraper) → AllArticles (pass2 TF-IDF) GAGAL Scan:
// "converting NULL to string is unsupported" → exit=1. Representasi jujur
// keywords NULL = "[]" (tak ada keyword — kandidat tag pass 2).

// TestArticlesTahanKeywordsNULL — baris keywords_json NULL tetap terbaca
// sebagai "[]" (bukan error) oleh Articles → AllArticles → RunTFIDF.
func TestArticlesTahanKeywordsNULL(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "nullscan.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.UpsertArticle(ArticleRow{JournalID: 1, RecordID: "r1", Title: "A1",
		ArticleURL: "https://x/1", Language: "id", LicenseStatus: "unknown",
		Source: "toc", IsComplete: true}); err != nil {
		t.Fatalf("UpsertArticle: %v", err)
	}
	// Paksa NULL persis kondisi frozen (Upsert menulis "" — bukan NULL).
	if _, err := st.db.Exec(`UPDATE articles SET keywords_json = NULL`); err != nil {
		t.Fatalf("set NULL: %v", err)
	}

	rows, err := st.Articles(1)
	if err != nil {
		t.Fatalf("Articles: %v (keywords NULL harus terbaca, bukan gagal Scan)", err)
	}
	if len(rows) != 1 {
		t.Fatalf("baris = %d — mau 1", len(rows))
	}
	if rows[0].KeywordsJSON != "[]" {
		t.Errorf("KeywordsJSON = %q — mau \"[]\" (representasi jujur tanpa keyword)", rows[0].KeywordsJSON)
	}

	all, err := st.AllArticles()
	if err != nil || len(all) != 1 {
		t.Fatalf("AllArticles = %d, %v — mau 1, nil (jalur pass2 TF-IDF)", len(all), err)
	}
}
