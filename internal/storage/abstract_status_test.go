package storage

import (
	"path/filepath"
	"testing"
)

// ── T8 tandai no_abstract (opsi 8A — approve user 12 Des 2026) ──────────
//
// Kolom articles.abstract_status TEXT (nullable — migrasi incremental):
// 'no_abstract' = artikel TERBUKTI tanpa abstrak (st=200, halaman utuh,
// extractor lolos aturan menolak — verifikasi sampel 8A) · NULL = belum
// dinilai / punya abstrak. TANPA penghapusan data (aturan 9A: tambah,
// jangan kurangi) · baris bertanda DIELIMINASI dari target A5 (tak GET
// ulang sia-sia) · UpdateArticleAbstract meng-CLEAR status saat isi
// (konsekuensi jujur: abstrak terisi → 'no_abstract' batal).

func TestMigrasiAbstractStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absstat.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	cek := func(st *Store) bool {
		t.Helper()
		var n int
		if err := st.db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('articles') WHERE name = 'abstract_status'`,
		).Scan(&n); err != nil {
			t.Fatalf("cek kolom: %v", err)
		}
		return n > 0
	}
	if !cek(st) {
		t.Fatalf("db baru harus punya kolom articles.abstract_status")
	}
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := st.db.Exec(`ALTER TABLE articles DROP COLUMN abstract_status`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi): %v", err)
	}
	defer st2.Close()
	if !cek(st2) {
		t.Fatalf("migrasi gagal: kolom abstract_status hilang")
	}
	var v any
	if err := st2.db.QueryRow(
		`SELECT abstract_status FROM articles WHERE record_id = ?`,
		"oai:jurnalku:123").Scan(&v); err != nil {
		t.Fatalf("baca baris lama: %v", err)
	}
	if v != nil {
		t.Errorf("baris lama = %v — mau NULL jujur (belum dinilai)", v)
	}
}

func TestMarkNoAbstract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mark.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	// a1: tanpa abstrak (layak ditandai) · a2: SUDAH ber-abstrak (DITOLAK).
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert a1: %v", err)
	}
	kosong := fullArticleRow(1)
	kosong.RecordID = "oai:jurnalku:999"
	kosong.AbstractID, kosong.AbstractEN = "", ""
	if err := st.UpsertArticle(kosong); err != nil {
		t.Fatalf("insert a2: %v", err)
	}
	id1, id2 := idArtikel(t, st, "oai:jurnalku:123"), idArtikel(t, st, "oai:jurnalku:999")

	// 1. a1 (ber-abstrak) → DITOLAK (0 baris — guard jujur).
	if n, err := st.MarkNoAbstract([]int64{id1}); err != nil || n != 0 {
		t.Errorf("mark ber-abstrak = %d/%v — mau 0 baris tanpa error", n, err)
	}
	// 2. a2 (kosong) → tertanda.
	n, err := st.MarkNoAbstract([]int64{id2})
	if err != nil || n != 1 {
		t.Fatalf("mark kosong = %d/%v — mau 1", n, err)
	}
	var v any
	if err := st.db.QueryRow(`SELECT abstract_status FROM articles WHERE id = ?`, id2).Scan(&v); err != nil {
		t.Fatalf("baca status: %v", err)
	}
	if v != "no_abstract" {
		t.Errorf("status = %v — mau no_abstract", v)
	}
	// 3. Rerun idempoten → 0 baris (tak menumpuk, tak error).
	if n, err := st.MarkNoAbstract([]int64{id2}); err != nil || n != 0 {
		t.Errorf("rerun = %d/%v — mau 0 (idempoten)", n, err)
	}
	// 4. Nilai liar DITOLAK sebelum menyentuh DB.
	if _, err := st.MarkNoAbstractValue([]int64{id2}, "bebas"); err == nil {
		t.Errorf("nilai liar 'bebas' harusnya DITOLAK")
	}
	// 5. id tak ada → 0 baris (jujur, bukan error).
	if n, err := st.MarkNoAbstract([]int64{999999}); err != nil || n != 0 {
		t.Errorf("id tak ada = %d/%v — mau 0", n, err)
	}
}

func TestAbstractTargetKecualiNoAbstract(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tgt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	// a1: tanpa abstrak + non-oai (target A5) · a2: sama + ditandai.
	a := fullArticleRow(1)
	a.AbstractID, a.AbstractEN = "", ""
	a.Source = ArticleSourceCrossref // A5 = non-oai (fullArticleRow default oai)
	a.RecordID = "rec-a"
	b := a
	b.RecordID = "rec-b"
	for _, row := range []ArticleRow{a, b} {
		if err := st.UpsertArticle(row); err != nil {
			t.Fatalf("insert %s: %v", row.RecordID, err)
		}
	}
	idB := idArtikel(t, st, "rec-b")
	if _, err := st.MarkNoAbstract([]int64{idB}); err != nil {
		t.Fatalf("mark: %v", err)
	}
	targets, err := st.AbstractBackfillTargets()
	if err != nil {
		t.Fatalf("targets: %v", err)
	}
	adaB := false
	for _, tg := range targets {
		if tg.ID == idB {
			adaB = true
		}
	}
	if adaB {
		t.Errorf("baris bertanda no_abstract masih jadi target A5 — harusnya DIELIMINASI (tak GET ulang sia-sia)")
	}
	if len(targets) == 0 {
		t.Errorf("target kosong — rec-a harusnya masih target")
	}
}

func TestUpdateArticleAbstractClearStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clr.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	a := fullArticleRow(1)
	a.AbstractID, a.AbstractEN = "", ""
	if err := st.UpsertArticle(a); err != nil {
		t.Fatalf("insert: %v", err)
	}
	id := idArtikel(t, st, "oai:jurnalku:123")
	if _, err := st.MarkNoAbstract([]int64{id}); err != nil {
		t.Fatalf("mark: %v", err)
	}
	// Isi abstrak (jalur A5) → status 'no_abstract' BATAL otomatis (jujur).
	if n, err := st.UpdateArticleAbstract(id, "", "Abstract filled."); err != nil || n != 1 {
		t.Fatalf("isi = %d/%v — mau 1", n, err)
	}
	var v any
	if err := st.db.QueryRow(`SELECT abstract_status FROM articles WHERE id = ?`, id).Scan(&v); err != nil {
		t.Fatalf("baca status: %v", err)
	}
	if v != nil {
		t.Errorf("status setelah isi = %v — mau NULL (no_abstract batal)", v)
	}
}
