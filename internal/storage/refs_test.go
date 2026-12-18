package storage

import (
	"path/filepath"
	"testing"

	"sinta-scraper/internal/sinta"
)

// ==== refs_test.go — E4 (spec enrichment §E4 — 17 Des 2026): tabel baru
// article_references (kolom sesuai spek + source = provenance wajib per
// baris: crossref|openalex) + writer tutup-ulis ReplaceArticleRefs.
//
// RED: tabel/fungsi belum ada → compile-fail = RED sah (TDD rules.md).

// seedRefsDB = 1 jurnal + 2 artikel uji (r1 · r2).
func seedRefsDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "refs.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Refs", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, rid := range []string{"r1", "r2"} {
		if err := st.UpsertArticle(ArticleRow{
			JournalID: 1, RecordID: rid, Title: "Artikel " + rid,
			ArticleURL: "http://j.test/" + rid, Language: LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceOAI, IsComplete: true,
		}); err != nil {
			t.Fatalf("UpsertArticle: %v", err)
		}
	}
	return st
}

// TestTabelArticleReferencesAda — Open() wajib membuat tabel
// article_references (DDL baru, spek E4).
func TestTabelArticleReferencesAda(t *testing.T) {
	st := seedRefsDB(t)
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='table' AND name='article_references'`).Scan(&n); err != nil {
		t.Fatalf("sqlite_master: %v", err)
	}
	if n != 1 {
		t.Errorf("tabel article_references ada = %d — mau 1", n)
	}
	// kolom spek: journal_id, record_id, ref_index, unstructured, doi,
	// author, year, title + source (provenance)
	var kolom []string
	rows, err := st.db.Query(`SELECT name FROM pragma_table_info('article_references')`)
	if err != nil {
		t.Fatalf("pragma: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatalf("scan: %v", err)
		}
		kolom = append(kolom, k)
	}
	ada := map[string]bool{}
	for _, k := range kolom {
		ada[k] = true
	}
	for _, w := range []string{"journal_id", "record_id", "ref_index",
		"unstructured", "doi", "author", "year", "title", "source"} {
		if !ada[w] {
			t.Errorf("kolom %q belum ada — kolom kini: %v", w, kolom)
		}
	}
}

// TestReplaceArticleRefsTutupUlis — writer idempoten: tulis → tutup lama →
// ulis (rerun tak menggandakan);0 refs = tutup saja (jujur); provenance
// source per baris ikut tersimpan.
func TestReplaceArticleRefsTutupUlis(t *testing.T) {
	st := seedRefsDB(t)
	ref2 := []RefRow{
		{RefIndex: 0, DOI: "10.1/a", Author: "Susi", Year: "2020",
			Title: "Judul A"},
		{RefIndex: 1, Unstructured: "Dinas Pendidikan (2019). Panduan."},
	}

	n, err := st.ReplaceArticleRefs(1, "r1", SourceCrossref, ref2)
	if err != nil || n != 2 {
		t.Fatalf("tulis pertama = %d, %v — mau 2, nil", n, err)
	}
	// rerun dgn 3 refs → TAK menggandakan (lama ditutup dulu)
	ref3 := append(ref2, RefRow{RefIndex: 2, Title: "C"})
	if n, err := st.ReplaceArticleRefs(1, "r1", SourceCrossref, ref3); err != nil || n != 3 {
		t.Fatalf("tulis ulang = %d, %v — mau 3, nil", n, err)
	}
	// rerun identik → tetap 3 (idempoten)
	if n, err := st.ReplaceArticleRefs(1, "r1", SourceCrossref, ref3); err != nil || n != 3 {
		t.Fatalf("tulis identik = %d, %v — mau 3, nil", n, err)
	}
	got, err := st.ArticleRefs(1, "r1")
	if err != nil {
		t.Fatalf("baca: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("baris = %d — mau 3 (tak tergandakan)", len(got))
	}
	if got[0].DOI != "10.1/a" || got[0].Author != "Susi" || got[0].Year != "2020" ||
		got[0].Title != "Judul A" || got[1].Unstructured == "" {
		t.Errorf("isi baris tak persis: %+v", got)
	}

	// 0 refs → tutup semua baris lama (jujur: sumber kini kosong)
	if n, err := st.ReplaceArticleRefs(1, "r1", SourceCrossref, nil); err != nil || n != 0 {
		t.Fatalf("tutup = %d, %v — mau 0, nil", n, err)
	}
	if got, _ := st.ArticleRefs(1, "r1"); len(got) != 0 {
		t.Errorf("setelah tutup = %d baris — mau 0", len(got))
	}
}
