package storage

import (
	"encoding/json"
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

// ── Opsi B (approve user 12 Des 2026): DIAGNOSIS read-only issue year=0 ──

// TestYear0IssueTargets — target = issue year=0 SAJA (urut deterministik
// journal,vol,no); issue ber-tahun bukan target; issue_url/key absen → 0/""
// (jujur — caller tangani); window/anchor ikut ter-scan utk klasifikasi
// dampak (dalam/luar window → is_complete).
func TestYear0IssueTargets(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "year0.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	rows := []VolumeStatsRow{
		{JournalID: 1, AnchorYear: 2026, WindowStart: 2024, WindowEnd: 2026,
			IssuesJSON: `[{"vol":31,"no":2,"year":0,"issue_url":"https://j.test/i/31"},` +
				`{"vol":30,"no":1,"year":0,"issue_url":"https://j.test/i/30"},` +
				`{"vol":32,"no":1,"year":2025,"issue_url":"https://j.test/i/32"}]`,
			Source: "ojs", IsComplete: true, ProvenanceJSON: "{}"},
		{JournalID: 2, AnchorYear: 2026, WindowStart: 2024, WindowEnd: 2026,
			// vol0 = baris gagal-parse (G2) — tetap target diagnosis; tanpa key issue_url.
			IssuesJSON: `[{"vol":0,"no":0,"year":0}]`,
			Source:     "ojs", IsComplete: true, ProvenanceJSON: "{}"},
	}
	for _, r := range rows {
		if err := st.UpsertVolumeStats(r); err != nil {
			t.Fatalf("UpsertVolumeStats jid %d: %v", r.JournalID, err)
		}
	}

	targets, err := st.Year0IssueTargets()
	if err != nil {
		t.Fatalf("Year0IssueTargets: %v", err)
	}
	// 3 year-0 (j1 vol31+vol30 · j2 vol0); year=2025 BUKAN target.
	if len(targets) != 3 {
		t.Fatalf("targets = %d — mau 3 (year0 saja; year2025 bukan target)", len(targets))
	}
	// Urut deterministik: j1 vol30 dulu, lalu vol31, lalu j2.
	if targets[0].JournalID != 1 || targets[0].Vol != 30 || targets[0].No != 1 {
		t.Errorf("targets[0] = %+v — mau j1 vol30no1 (urut vol naik)", targets[0])
	}
	if targets[0].IssueURL != "https://j.test/i/30" {
		t.Errorf("url vol30 = %q — mau issue_url dari JSON", targets[0].IssueURL)
	}
	if targets[1].Vol != 31 || targets[1].IssueURL != "https://j.test/i/31" {
		t.Errorf("targets[1] = %+v — mau j1 vol31 dgn url", targets[1])
	}
	if targets[2].JournalID != 2 || targets[2].Vol != 0 {
		t.Errorf("targets[2] = %+v — mau j2 vol0 (gagal-parse tetap target)", targets[2])
	}
	if targets[2].IssueURL != "" {
		t.Errorf("url vol0 = %q — mau \"\" (key absen, jujur)", targets[2].IssueURL)
	}
	// Window/anchor ter-scan utk klasifikasi dampak.
	if targets[0].AnchorYear != 2026 || targets[0].WindowStart != 2024 || targets[0].WindowEnd != 2026 {
		t.Errorf("window j1 = anchor %d [%d..%d] — mau 2026 [2024..2026]",
			targets[0].AnchorYear, targets[0].WindowStart, targets[0].WindowEnd)
	}
}

// TestSetIssueYear — tulis tahun-riil hasil diagnosis ke issues[] (C2):
// HANYA issue year=0 (nol-timpa, idempoten — pola UpdateArticleYear),
// year_source="issue_title" (sumber = halaman issue, konsisten 6C),
// guard rentang [1900..2030] + url kosong DITOLAK sebelum DB,
// url tak ketemu → 0 baris (jujur).
func TestSetIssueYear(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sety.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	issues := `[{"vol":1,"no":1,"year":0,"issue_url":"https://j.test/i/1","year_source":""},` +
		`{"vol":1,"no":2,"year":2024,"issue_url":"https://j.test/i/2","year_source":"archive"},` +
		`{"vol":2,"no":1,"year":0,"issue_url":"https://j.test/i/3","year_source":""}]`
	if err := st.UpsertVolumeStats(VolumeStatsRow{
		JournalID: 1, AnchorYear: 2026, WindowStart: 2024, WindowEnd: 2026,
		IssuesJSON: issues, Source: "ojs", IsComplete: true, ProvenanceJSON: "{}",
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// 1) year0 → terisi 2026 dgn label issue_title.
	n, err := st.SetIssueYear(1, "https://j.test/i/1", 2026)
	if err != nil || n != 1 {
		t.Fatalf("SetIssueYear = %d err=%v — mau 1/nil", n, err)
	}
	v, ok, err := st.VolumeStats(1)
	if err != nil || !ok {
		t.Fatalf("VolumeStats: %v ok=%v", err, ok)
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(v.IssuesJSON), &arr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if y := int(arr[0]["year"].(float64)); y != 2026 {
		t.Errorf("i/1 year = %d — mau 2026", y)
	}
	if src, _ := arr[0]["year_source"].(string); src != "issue_title" {
		t.Errorf("i/1 source = %q — mau issue_title", src)
	}
	// 2) Idempoten: ulang (year sudah terisi) → 0 baris.
	if n, err := st.SetIssueYear(1, "https://j.test/i/1", 2025); err != nil || n != 0 {
		t.Errorf("ulang = %d err=%v — mau 0 (nol-timpa)", n, err)
	}
	// 3) Issue year-terisi (archive) tak pernah disentuh.
	if n, err := st.SetIssueYear(1, "https://j.test/i/2", 2025); err != nil || n != 0 {
		t.Errorf("year-terisi = %d err=%v — mau 0", n, err)
	}
	// 4) Guard rentang + url kosong DITOLAK sebelum DB.
	if _, err := st.SetIssueYear(1, "https://j.test/i/3", 1899); err == nil {
		t.Error("1899 harusnya DITOLAK")
	}
	if _, err := st.SetIssueYear(1, "https://j.test/i/3", 2031); err == nil {
		t.Error("2031 harusnya DITOLAK")
	}
	if _, err := st.SetIssueYear(1, "", 2026); err == nil {
		t.Error("url kosong harusnya DITOLAK")
	}
	// 5) Url tak ketemu → 0 (jujur).
	if n, err := st.SetIssueYear(1, "https://j.test/i/999", 2026); err != nil || n != 0 {
		t.Errorf("url asing = %d err=%v — mau 0", n, err)
	}
	// 6) i/3 (year0, belum disentuh) masih 0 — sisa jujur.
	if y := int(arr[2]["year"].(float64)); y != 0 {
		t.Errorf("i/3 year = %d — mau tetap 0", y)
	}
}
