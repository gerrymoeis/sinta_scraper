package storage

import (
	"database/sql"
	"path/filepath"
	"testing"

	"sinta-scraper/internal/sinta"
)

// ==== enrich_test.go — E1 (spec enrichment §E1 — 17 Des 2026): kolom
// articles.published_date + deposited_date (re-parse raw_crossref, offline)
// + writer batch UpdateArticleDates.
//
// RED: kolom & fungsi belum ada → compile-fail = RED sah (TDD rules.md).

// seedEnrichDB = 1 jurnal + 2 artikel uji (e1 ber-DOI · e2 tanpa DOI).
func seedEnrichDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "enrich.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Enrich", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, a := range []ArticleRow{
		{JournalID: 1, RecordID: "e1", Title: "Artikel Satu", DOI: "10.1/a",
			ArticleURL: "http://j.test/1", Language: LanguageEN, KeywordsJSON: "[]",
			LicenseStatus: LicenseUnknown, Source: ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "e2", Title: "Artikel Dua",
			ArticleURL: "http://j.test/2", Language: LanguageID, KeywordsJSON: "[]",
			LicenseStatus: LicenseUnknown, Source: ArticleSourceOAI, IsComplete: true},
	} {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %q: %v", a.RecordID, err)
		}
	}
	return st
}

// bacaTanggal = SELECT 2 kolom enrich (NULL jujur = sql.NullString).
func bacaTanggal(t *testing.T, st *Store, jid int64, rid string) (pub, dep sql.NullString) {
	t.Helper()
	if err := st.db.QueryRow(
		`SELECT published_date, deposited_date FROM articles
		 WHERE journal_id = ? AND record_id = ?`, jid, rid,
	).Scan(&pub, &dep); err != nil {
		t.Fatalf("baca published/deposited j%d %s: %v", jid, rid, err)
	}
	return
}

// TestKolomTanggalEnrichAda — Open() wajib menambah 2 kolom (ALTER idempoten
// utk db lama; CREATE TABLE utk db baru) — pola addIncColumns.
func TestKolomTanggalEnrichAda(t *testing.T) {
	st := seedEnrichDB(t)
	rows, err := st.db.Query(`SELECT name FROM pragma_table_info('articles')
		WHERE name IN ('published_date','deposited_date')`)
	if err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	defer rows.Close()
	ketemu := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ketemu[n] = true
	}
	if !ketemu["published_date"] || !ketemu["deposited_date"] {
		t.Errorf("kolom enrich belum ada: %v — mau published_date + deposited_date", ketemu)
	}
}

// TestUpdateArticleDatesIsiNullIdempoten — writer: isi → "" = NULL (jujur);
// rerun nilai sama (idempoten); record tak ada → 0 baris tanpa error.
func TestUpdateArticleDatesIsiNullIdempoten(t *testing.T) {
	st := seedEnrichDB(t)

	n, err := st.UpdateArticleDates([]ArticleDateUpdate{
		{JournalID: 1, RecordID: "e1", Published: "2024-05-01", Deposited: "2024-03-02"},
		{JournalID: 1, RecordID: "e2", Published: "2025-12-31"},
	})
	if err != nil || n != 2 {
		t.Fatalf("UpdateArticleDates = %d, %v — mau 2, nil", n, err)
	}
	pub, dep := bacaTanggal(t, st, 1, "e1")
	if !pub.Valid || pub.String != "2024-05-01" || !dep.Valid || dep.String != "2024-03-02" {
		t.Errorf("e1 = (%q,%q) — mau (2024-05-01, 2024-03-02)", pub.String, dep.String)
	}
	pub2, dep2 := bacaTanggal(t, st, 1, "e2")
	if !pub2.Valid || pub2.String != "2025-12-31" || dep2.Valid {
		t.Errorf("e2 = (%q valid=%v, deposited valid=%v) — mau (2025-12-31, NULL)",
			pub2.String, pub2.Valid, dep2.Valid)
	}

	// idempoten: run ulang dgn nilai sama → tak berubah, jumlah baris tetap
	if n, err := st.UpdateArticleDates([]ArticleDateUpdate{
		{JournalID: 1, RecordID: "e1", Published: "2024-05-01", Deposited: "2024-03-02"},
	}); err != nil || n != 1 {
		t.Fatalf("run ulang = %d, %v — mau 1, nil", n, err)
	}
	pub, dep = bacaTanggal(t, st, 1, "e1")
	if pub.String != "2024-05-01" || dep.String != "2024-03-02" {
		t.Errorf("setelah run ulang = (%q,%q) — tak boleh berubah", pub.String, dep.String)
	}

	// "" → NULL (jujur — sumber tak punya, bukan string kosong)
	if _, err := st.UpdateArticleDates([]ArticleDateUpdate{
		{JournalID: 1, RecordID: "e1"},
	}); err != nil {
		t.Fatalf("update NULL: %v", err)
	}
	pub, dep = bacaTanggal(t, st, 1, "e1")
	if pub.Valid || dep.Valid {
		t.Errorf("e1 setelah \"\" = (%q,%q) — mau NULL,NULL", pub.String, dep.String)
	}

	// record tak ada → 0 baris, tanpa error
	if n, err := st.UpdateArticleDates([]ArticleDateUpdate{
		{JournalID: 999, RecordID: "tak-ada"},
	}); err != nil || n != 0 {
		t.Errorf("record tak ada = %d, %v — mau 0, nil", n, err)
	}
}
