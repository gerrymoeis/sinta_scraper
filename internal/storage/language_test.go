package storage

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// ── Test S4 — kolom articles.language_detected + Fill via langdetect CLI
// (kontrak spek v2.1 §S4: seed=0, aturan N14, fill-only idempoten, label
// sumber TIDAK dimigrasi). ──

// kolomLangDet = cek keberadaan kolom (pola kolomPagesAff).
func kolomLangDet(t *testing.T, st *Store) bool {
	t.Helper()
	var n int
	if err := st.db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('articles') WHERE name = 'language_detected'`,
	).Scan(&n); err != nil {
		t.Fatalf("cek language_detected: %v", err)
	}
	return n > 0
}

// TestMigrasiLanguageDetected — db baru sudah punya kolom; db pra-S4
// (kolom dibuang) mendapatkannya lagi saat Open — baris lama NULL jujur.
func TestMigrasiLanguageDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "langdet.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !kolomLangDet(t, st) {
		t.Fatal("db baru harus sudah punya kolom language_detected")
	}
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := st.db.Exec(`ALTER TABLE articles DROP COLUMN language_detected`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi): %v", err)
	}
	defer st2.Close()
	if !kolomLangDet(t, st2) {
		t.Fatal("migrasi gagal — language_detected belum kembali")
	}
	var v any
	if err := st2.db.QueryRow(
		`SELECT language_detected FROM articles WHERE record_id = ?`,
		"oai:jurnalku:123").Scan(&v); err != nil {
		t.Fatalf("baca baris lama: %v", err)
	}
	if v != nil {
		t.Errorf("baris lama language_detected = %v — mau NULL jujur (tak ada label karangan)", v)
	}
}

// needPython = test Fill butuh Python nyata (env dev punya 1.0.9); bila tak
// ada, skip jujur — bukan lolos palsu.
func needPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("python tak ada di PATH — test integrasi Fill dilewati")
	}
}

// seedLangDet = 6 baris uji dgn teks jelas (seed=0 deterministik).
func seedLangDet(t *testing.T, st *Store) {
	t.Helper()
	seedArticleJournal(t, st, 1)
	enPanjang := "The rapid development of information technology has changed the way people communicate and share knowledge across the world today. This study examines the impact of digital libraries on academic research in universities, analyzing data collected from students and lecturers over a period of five years."
	idPanjang := "Perkembangan teknologi informasi yang cepat telah mengubah cara masyarakat berkomunikasi dan berbagi pengetahuan di seluruh dunia pada saat ini. Penelitian ini mengkaji dampak perpustakaan digital terhadap penelitian akademik di perguruan tinggi dengan menganalisis data dari mahasiswa dan dosen selama lima tahun."
	for _, r := range []struct {
		rec, judul, abID, abEN, bahasa string
	}{
		{"rec-en", "English Only Article Title", "", enPanjang, "en"},
		{"rec-id", "Judul Artikel Indonesia", idPanjang, "", "unknown"}, // label sumber unknown TIDAK menghalangi deteksi
		{"rec-mix", "Bilingual Study Title", idPanjang, enPanjang, "en"},
		{"rec-shrt", "Pendek", "pendek", "short", "unknown"}, // semua <50 char → unknown
	} {
		row := fullArticleRow(1)
		row.RecordID = r.rec
		row.Title = r.judul
		row.AbstractID = r.abID
		row.AbstractEN = r.abEN
		row.Language = r.bahasa
		if err := st.UpsertArticle(row); err != nil {
			t.Fatalf("insert %s: %v", r.rec, err)
		}
	}
}

// TestFillLanguageDetected — isi penuh (en/id/mixed/unknown) + idempoten
// (fill kedua = nol tulis, label utuh) + label sumber tak dimigrasi.
func TestFillLanguageDetected(t *testing.T) {
	needPython(t)
	// path default skrip relatif ke root modul (pola solver) — test dijalankan
	// dari package dir, jadi override eksplisit via env (jalur resmi kontrak).
	t.Setenv("SINTA_LANGDET", filepath.Join("..", "..", "scripts", "langdetect_batch.py"))
	st, err := Open(filepath.Join(t.TempDir(), "fill.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedLangDet(t, st)

	n, err := st.FillLanguageDetected(t.Context())
	if err != nil {
		t.Fatalf("FillLanguageDetected: %v", err)
	}
	if n != 4 {
		t.Errorf("terisi %d baris — mau 4 (semua baris uji)", n)
	}
	want := map[string]string{
		"rec-en":   "en",
		"rec-id":   "id",
		"rec-mix":  "mixed",
		"rec-shrt": "unknown",
	}
	for rec, w := range want {
		var got string
		if err := st.db.QueryRow(
			`SELECT COALESCE(language_detected,'<NULL>') FROM articles WHERE record_id = ?`,
			rec).Scan(&got); err != nil {
			t.Fatalf("baca %s: %v", rec, err)
		}
		if got != w {
			t.Errorf("%s language_detected = %q — mau %q (aturan N14)", rec, got, w)
		}
	}
	// label sumber TIDAK dimigrasi (raw fidelity) — rec-id tetap 'unknown'
	var src string
	if err := st.db.QueryRow(
		`SELECT language FROM articles WHERE record_id = 'rec-id'`).Scan(&src); err != nil {
		t.Fatalf("baca language: %v", err)
	}
	if src != "unknown" {
		t.Errorf("language sumber = %q — mau 'unknown' utuh (tak ditimpa deteksi)", src)
	}

	// idempoten: fill kedua = nol tulis, label tak berubah
	n2, err := st.FillLanguageDetected(t.Context())
	if err != nil {
		t.Fatalf("fill kedua: %v", err)
	}
	if n2 != 0 {
		t.Errorf("fill kedua terisi %d — mau 0 (fill-only idempoten)", n2)
	}
	var after string
	if err := st.db.QueryRow(
		`SELECT language_detected FROM articles WHERE record_id = 'rec-mix'`).Scan(&after); err != nil {
		t.Fatalf("baca ulang: %v", err)
	}
	if after != "mixed" {
		t.Errorf("label berubah saat rerun: %q — mau 'mixed' utuh", after)
	}
}

// TestFillPythonGagal — Python tak valid saat ada kandidat → ERROR jujur
// (jangan menulis unknown massal diam-diam karena mesin deteksi mati).
func TestFillPythonGagal(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fail.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)
	row := fullArticleRow(1)
	row.AbstractEN = "The rapid development of information technology has changed the way people communicate and share knowledge across the world today for sure."
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Setenv("SINTA_PYTHON", "python-tidak-ada-xyz")
	if _, err := st.FillLanguageDetected(t.Context()); err == nil {
		t.Error("python tak valid + ada kandidat → harus ERROR, bukan sukses diam-diam")
	}
}

// TestFillSemuaPendekTanpaPython — nol kandidat (semua <50 char) → unknown
// ditulis TANPA memanggil Python (aturan butir 4; nol dependensi ekstra).
func TestFillSemuaPendekTanpaPython(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "pendek.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)
	row := fullArticleRow(1)
	row.RecordID = "rec-pendek"
	row.Title = "Pendek"
	row.AbstractEN = "short"
	row.AbstractID = "pendek"
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Setenv("SINTA_PYTHON", "python-tidak-ada-xyz")
	n, err := st.FillLanguageDetected(t.Context())
	if err != nil {
		t.Fatalf("Fill tanpa kandidat seharusnya sukses tanpa Python: %v", err)
	}
	if n != 1 {
		t.Errorf("terisi %d — mau 1 (unknown)", n)
	}
	var got string
	if err := st.db.QueryRow(
		`SELECT language_detected FROM articles WHERE record_id = 'rec-pendek'`).Scan(&got); err != nil {
		t.Fatalf("baca: %v", err)
	}
	if got != "unknown" {
		t.Errorf("language_detected = %q — mau 'unknown' (teks <50 char)", got)
	}
}
