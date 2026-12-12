package storage

import (
	"fmt"
	"path/filepath"
	"testing"
)

// ── Tahap 6C (approve user 12 Des 2026): isi articles.year yang NULL —
// target query + guard nol-timpa (keputusan user: "lengkapi hanya yang
// NULL";9A: tambah jangan kurangi). ──

// seedYearArtikel = 1 artikel dgn year opsional (0 → NULL via intOrZero)
// + provenance.toc (sumber lapis-1 kand6c).
func seedYearArtikel(t *testing.T, st *Store, jid int64, rec, toc, arturl, title string, year int64) {
	t.Helper()
	row := fullArticleRow(jid)
	row.RecordID = rec
	row.Title = title
	row.Year = year
	row.ArticleURL = arturl
	row.Provenance = fmt.Sprintf(`{"toc":%q}`, toc)
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("UpsertArticle %s: %v", rec, err)
	}
}

// cariArtikel = baris per record_id (assert isi year).
func cariArtikel(t *testing.T, st *Store, jid int64, rec string) ArticleRow {
	t.Helper()
	got, err := st.Articles(jid)
	if err != nil {
		t.Fatalf("Articles(%d): %v", jid, err)
	}
	for _, a := range got {
		if a.RecordID == rec {
			return a
		}
	}
	t.Fatalf("artikel rec %q tidak ada di jurnal %d", rec, jid)
	return ArticleRow{}
}

// TestYearNullTargets + TestUpdateArticleYear — target = year-NULL saja
// (urut journal,id; twin-year dari judul-sama) dan guard: isi bila NULL,
// ulang/nilai-baris-terisi → 0 baris (year terisi TIDAK PERNAH ditimpa).
func TestYearNullTargetsDanUpdate(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "year.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	// rec-null: year NULL, tanpa twin. rec-isi: year 2020 (bukan target).
	// rec-twin: year NULL, judul SAMA dgn rec-isi → TwinYear=2020.
	seedYearArtikel(t, st, 1, "rec-null", "https://j.test/index.php/j/issue/view/11",
		"https://j.test/index.php/j/article/view/101", "Judul Kosong Tahun", 0)
	seedYearArtikel(t, st, 1, "rec-isi", "https://j.test/index.php/j/issue/view/12",
		"https://j.test/index.php/j/article/view/102", "Judul Ber-Tahun", 2020)
	seedYearArtikel(t, st, 1, "rec-twin", "https://j.test/index.php/j/issue/view/12",
		"https://j.test/index.php/j/article/view/103", "Judul Ber-Tahun", 0)

	targets, err := st.YearNullTargets()
	if err != nil {
		t.Fatalf("YearNullTargets: %v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("targets = %d — mau 2 (rec-null + rec-twin; rec-isi bukan target)", len(targets))
	}
	// urutan deterministik id: rec-null dulu.
	if targets[0].RecordID != "rec-null" || targets[0].TwinYear != 0 {
		t.Errorf("targets[0] = %+v — mau rec-null TwinYear=0", targets[0])
	}
	if targets[0].Toc != "https://j.test/index.php/j/issue/view/11" ||
		targets[0].ArticleURL != "https://j.test/index.php/j/article/view/101" {
		t.Errorf("toc/arturl rec-null = %q/%q — mau sesuai provenance/artikel",
			targets[0].Toc, targets[0].ArticleURL)
	}
	if targets[1].RecordID != "rec-twin" || targets[1].TwinYear != 2020 {
		t.Errorf("targets[1] = %+v — mau rec-twin TwinYear=2020 (judul sama rec-isi)", targets[1])
	}

	// Isi bila NULL → 1 baris.
	n, err := st.UpdateArticleYear(targets[0].ID, 2024)
	if err != nil || n != 1 {
		t.Fatalf("UpdateArticleYear = %d err=%v — mau 1/nil", n, err)
	}
	if a := cariArtikel(t, st, 1, "rec-null"); a.Year != 2024 {
		t.Errorf("year rec-null = %d — mau 2024", a.Year)
	}
	// Idempoten: ulang dgn nilai BEDA → 0 baris, year tetap 2024 (nol timpa).
	if n, err := st.UpdateArticleYear(targets[0].ID, 2025); err != nil || n != 0 {
		t.Errorf("ulang = %d err=%v — mau 0 baris (guard year IS NULL)", n, err)
	}
	if a := cariArtikel(t, st, 1, "rec-null"); a.Year != 2024 {
		t.Errorf("year rec-null sesudah ulang = %d — mau tetap 2024", a.Year)
	}
	// Baris sudah terisi (rec-isi 2020) → 0 baris, tahun asli utuh.
	got, err := st.Articles(1)
	if err != nil || len(got) != 3 {
		t.Fatalf("Articles = %d baris err=%v — mau 3", len(got), err)
	}
	var idRecIsi int64
	if err := st.db.QueryRow(
		`SELECT id FROM articles WHERE journal_id = ? AND record_id = ?`,
		1, "rec-isi").Scan(&idRecIsi); err != nil {
		t.Fatalf("id rec-isi: %v", err)
	}
	if n, err := st.UpdateArticleYear(idRecIsi, 1999); err != nil || n != 0 {
		t.Errorf("baris terisi = %d err=%v — mau 0 baris", n, err)
	}
	if a := cariArtikel(t, st, 1, "rec-isi"); a.Year != 2020 {
		t.Errorf("year rec-isi = %d — mau tetap 2020", a.Year)
	}
	// Guard rentang: tahun di luar [1900..2030] DITOLAK sebelum DB.
	if _, err := st.UpdateArticleYear(targets[1].ID, 1899); err == nil {
		t.Error("year 1899 harusnya DITOLAK (di luar [1900..2030])")
	}
	if _, err := st.UpdateArticleYear(targets[1].ID, 2031); err == nil {
		t.Error("year 2031 harusnya DITOLAK (di luar [1900..2030])")
	}
}

// TestUpsertYearNolTimpa — re-upsert Year:0 (rerun TOC tanpa tahun) TIDAK
// menimpa year terisi (daya tahan 6C — pola COALESCE 1A); year non-NULL
// baru tetap menang (koreksi sah dari harvest ulang).
func TestUpsertYearNolTimpa(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "year2.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	row := fullArticleRow(1) // Year: 2025
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	row.Year = 0 // rerun tanpa tahun → NULL di excluded — jangan timpa
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun year=0: %v", err)
	}
	if a := cariArtikel(t, st, 1, row.RecordID); a.Year != 2025 {
		t.Errorf("year sesudah rerun Year:0 = %d — mau tetap 2025 (COALESCE nol-timpa)", a.Year)
	}
	row.Year = 2019 // koreksi non-NULL → menang
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun year=2019: %v", err)
	}
	if a := cariArtikel(t, st, 1, row.RecordID); a.Year != 2019 {
		t.Errorf("year sesudah koreksi = %d — mau 2019 (nilai baru non-NULL menang)", a.Year)
	}
}
