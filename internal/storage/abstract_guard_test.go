package storage

import (
	"path/filepath"
	"testing"
)

// ==== abstract_guard_test.go — guard nol-timpa abstrak di UpsertArticle ====
//
// Fakta run v2.1 15 Des 2026 (salinan frozen-v1): 294 artikel PUNYA abstrak
// di frozen (abstract_en 1.057–1.927 char) → KOSONG setelah corpus -refresh.
// Akar: upsert `abstract_id = excluded.abstract_id` TANPA guard — fetch baru
// tanpa abstrak (OAI gagal → API-merge crossref) menulis "" → MENGHAPUS
// abstrak lama. Preseden satu arah yang SUDAH ada: COALESCE year (6C), guard
// oa_status+provenance (2A), COALESCE page_first (S1). Baris tanpa abstrak
// tetap bisa DIISI (fill-only); koreksi non-kosong tetap menang.

// TestUpsertArticleAbstractNolTimpa — rerun tanpa abstrak tak boleh menghapus
// abstrak lama; abstrak baru non-kosong tetap menang (koreksi sah).
func TestUpsertArticleAbstractNolTimpa(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "absguard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	// (1) artikel dgn abstrak lengkap (kondisi frozen).
	row := fullArticleRow(1)
	row.RecordID = "rec-abs"
	row.AbstractID = "Abstrak lama berbahasa Indonesia."
	row.AbstractEN = "Old English abstract that must survive a rerun."
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// (2) rerun corpus TANPA abstrak (OAI gagal → merge crossref tanpa abstract)
	// — guard wajib menahan penghapusan; field lain tetap update.
	row.AbstractID = ""
	row.AbstractEN = ""
	row.Title = "Judul Baru Hasil Rerun"
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun tanpa abstrak: %v", err)
	}

	got := cariArtikel(t, st, 1, "rec-abs")
	if got.AbstractEN != "Old English abstract that must survive a rerun." {
		t.Errorf("abstract_en = %q — rerun TANPA abstrak TAK BOLEH menghapus abstrak lama", got.AbstractEN)
	}
	if got.AbstractID != "Abstrak lama berbahasa Indonesia." {
		t.Errorf("abstract_id = %q — ikut wajib bertahan", got.AbstractID)
	}
	if got.Title != "Judul Baru Hasil Rerun" {
		t.Errorf("title = %q — field lain tetap wajib ikut update", got.Title)
	}

	// (3) fill-only: baris kosong BISA diisi abstrak baru (koreksi sah menang).
	row2 := fullArticleRow(1)
	row2.RecordID = "rec-fill-abs"
	row2.AbstractID = ""
	row2.AbstractEN = ""
	if err := st.UpsertArticle(row2); err != nil {
		t.Fatalf("insert kosong: %v", err)
	}
	row2.AbstractEN = "Fresh abstract from a later fetch."
	if err := st.UpsertArticle(row2); err != nil {
		t.Fatalf("fill abstrak: %v", err)
	}
	got2 := cariArtikel(t, st, 1, "rec-fill-abs")
	if got2.AbstractEN != "Fresh abstract from a later fetch." {
		t.Errorf("abstract_en = %q — fill abstrak baru wajib menang", got2.AbstractEN)
	}

	// (4) koreksi non-kosong MENIMPA versi lama (bukan write-once).
	row3 := fullArticleRow(1)
	row3.RecordID = "rec-abs"
	row3.AbstractEN = "Revised and improved abstract."
	if err := st.UpsertArticle(row3); err != nil {
		t.Fatalf("koreksi: %v", err)
	}
	got3 := cariArtikel(t, st, 1, "rec-abs")
	if got3.AbstractEN != "Revised and improved abstract." {
		t.Errorf("abstract_en = %q — koreksi non-kosong wajib menang", got3.AbstractEN)
	}
}
