package storage

import (
	"path/filepath"
	"testing"
)

// ── Test kolom + tulis/baca incremental P2-10/12 (opsi A, approve
// user 12 Des 2026): page_first/page_last di articles + affiliation di
// article_authors — skema sekarang, isi incremental (nol GET massal). ──

// kolomPagesAff = cek 3 kolom incremental (pola metaAda TestMigrasiMetaP1).
func kolomPagesAff(t *testing.T, st *Store) (pf, pl, aff bool) {
	t.Helper()
	cek := func(tabel, kolom string) bool {
		var n int
		if err := st.db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`,
			tabel, kolom).Scan(&n); err != nil {
			t.Fatalf("cek %s.%s: %v", tabel, kolom, err)
		}
		return n > 0
	}
	return cek("articles", "page_first"), cek("articles", "page_last"),
		cek("article_authors", "affiliation")
}

// TestMigrasiPagesAff — db baru sudah punya 3 kolom; db pra-tahap (kolom
// dibuang) mendapatkannya lagi saat Open — baris lama NULL jujur.
func TestMigrasiPagesAff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pagesaff.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if pf, pl, aff := kolomPagesAff(t, st); !pf || !pl || !aff {
		t.Fatalf("db baru harus sudah punya kolom: page_first=%v page_last=%v affiliation=%v", pf, pl, aff)
	}
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, c := range []struct{ tabel, kolom string }{
		{"articles", "page_first"}, {"articles", "page_last"}, {"article_authors", "affiliation"},
	} {
		if _, err := st.db.Exec(`ALTER TABLE ` + c.tabel + ` DROP COLUMN ` + c.kolom); err != nil {
			t.Fatalf("drop %s.%s: %v", c.tabel, c.kolom, err)
		}
	}
	st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi): %v", err)
	}
	defer st2.Close()
	if pf, pl, aff := kolomPagesAff(t, st2); !pf || !pl || !aff {
		t.Fatalf("migrasi gagal: page_first=%v page_last=%v affiliation=%v", pf, pl, aff)
	}
	var a, b any
	if err := st2.db.QueryRow(
		`SELECT page_first, page_last FROM articles WHERE record_id = ?`,
		"oai:jurnalku:123").Scan(&a, &b); err != nil {
		t.Fatalf("baca page baris lama: %v", err)
	}
	if a != nil || b != nil {
		t.Errorf("baris lama page = %v/%v — mau NULL jujur (tak ada tebakan 0/kosong)", a, b)
	}
}

// idArtikel = id baris tunggal utk update by-id (test storage boleh query).
func idArtikel(t *testing.T, st *Store, rec string) int64 {
	t.Helper()
	var id int64
	if err := st.db.QueryRow(`SELECT id FROM articles WHERE record_id = ?`, rec).Scan(&id); err != nil {
		t.Fatalf("cari id %s: %v", rec, err)
	}
	return id
}

func TestUpdateArticlePages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pages.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	id := idArtikel(t, st, "oai:jurnalku:123")

	n, err := st.UpdateArticlePages(id, "309", "333")
	if err != nil {
		t.Fatalf("UpdateArticlePages: %v", err)
	}
	if n != 1 {
		t.Errorf("rows = %d — mau 1", n)
	}
	// COALESCE nol timpa: run kedua membawa nilai beda → lama bertahan.
	if _, err := st.UpdateArticlePages(id, "999", "888"); err != nil {
		t.Fatalf("UpdateArticlePages kedua: %v", err)
	}
	first, last, err := st.ArticlePages(1, "oai:jurnalku:123")
	if err != nil {
		t.Fatalf("ArticlePages: %v", err)
	}
	if first != "309" || last != "333" {
		t.Errorf("page = %q/%q — mau 309/333 (COALESCE nol timpa)", first, last)
	}
	// Argumen kosong → NULL (jujur), bukan string kosong.
	if _, err := st.UpdateArticlePages(id, "", ""); err != nil {
		t.Fatalf("UpdateArticlePages kosong: %v", err)
	}
	if first, last, _ := st.ArticlePages(1, "oai:jurnalku:123"); first != "309" || last != "333" {
		t.Errorf("page setelah arg kosong = %q/%q — mau tetap 309/333", first, last)
	}
}

func TestUpdateAuthorAffiliations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aff.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	// 2 artikel: rec1 = 2 penulis crossref; rec2 = 2 penulis crossref.
	for _, rec := range []string{"rec1", "rec2"} {
		if err := st.UpsertArticle(ArticleRow{
			JournalID: 1, RecordID: rec, Title: "Judul " + rec,
			ArticleURL: "https://j.test/" + rec, Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true,
			Authors: []AuthorRow{
				{Name: "Dr. Alpha", Source: ArticleSourceCrossref},
				{Name: "Beta Gamma", Source: ArticleSourceCrossref},
			},
		}); err != nil {
			t.Fatalf("insert %s: %v", rec, err)
		}
	}

	// 1. Urut nama halaman ≡ urut name di tabel → terisi per pos.
	n, err := st.UpdateAuthorAffiliations(idArtikel(t, st, "rec1"),
		[]string{"Dr. Alpha", "Beta Gamma"}, []string{"Univ A", "Inst B"})
	if err != nil {
		t.Fatalf("UpdateAuthorAffiliations: %v", err)
	}
	if n != 2 {
		t.Errorf("rows = %d — mau 2 (2 penulis terisi)", n)
	}
	aff, err := st.AuthorAffiliations(1, "rec1")
	if err != nil {
		t.Fatalf("AuthorAffiliations: %v", err)
	}
	if len(aff) != 2 || aff[0] != "Univ A" || aff[1] != "Inst B" {
		t.Errorf("aff = %v — mau [Univ A Inst B]", aff)
	}

	// 2. Nol timpa: run kedua nilai beda → lama bertahan.
	if _, err := st.UpdateAuthorAffiliations(idArtikel(t, st, "rec1"),
		[]string{"Dr. Alpha", "Beta Gamma"}, []string{"X", "Y"}); err != nil {
		t.Fatalf("UpdateAuthorAffiliations kedua: %v", err)
	}
	if aff, _ := st.AuthorAffiliations(1, "rec1"); aff[0] != "Univ A" || aff[1] != "Inst B" {
		t.Errorf("aff setelah update kedua = %v — mau tetap [Univ A Inst B]", aff)
	}

	// 3. Jumlah institution ≠ jumlah nama → SKIP (tak nebak urutan).
	n, err = st.UpdateAuthorAffiliations(idArtikel(t, st, "rec2"),
		[]string{"Dr. Alpha", "Beta Gamma"}, []string{"Cuma Satu"})
	if err != nil {
		t.Fatalf("UpdateAuthorAffiliations jumlah beda: %v", err)
	}
	if n != 0 {
		t.Errorf("rows = %d — mau 0 (jumlah beda → skip jujur)", n)
	}
	// 4. Urut nama terbalik vs tabel → SKIP (tak nebak pasangan).
	n, err = st.UpdateAuthorAffiliations(idArtikel(t, st, "rec2"),
		[]string{"Beta Gamma", "Dr. Alpha"}, []string{"A", "B"})
	if err != nil {
		t.Fatalf("UpdateAuthorAffiliations urut beda: %v", err)
	}
	if n != 0 {
		t.Errorf("rows = %d — mau 0 (urut nama tak cocok → skip jujur)", n)
	}
	if aff, _ := st.AuthorAffiliations(1, "rec2"); len(aff) != 2 || aff[0] != "" || aff[1] != "" {
		t.Errorf("aff rec2 = %v — mau dua-tidak-terisi", aff)
	}
}
