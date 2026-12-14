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
	// a1: ber-abstrak (>50 — aturan S3: ≤50 = "kosong") · a2: SUDAH
	// ber-abstrak (DITOLAK).
	a1 := fullArticleRow(1)
	a1.AbstractID, a1.AbstractEN = "", s3TeksPenuh
	if err := st.UpsertArticle(a1); err != nil {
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
	// Isi abstrak PENUH (>50 — abstrak sah) → status 'no_abstract' BATAL
	// otomatis (jujur; teks ≤50 = "kosong" diuji terpisah di S3).
	if n, err := st.UpdateArticleAbstract(id, "", s3TeksPenuh); err != nil || n != 1 {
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

// ==== S3 (spesifikasi scraper v2.1 — kontrak 14 Des 2026) ====
// Rekonsiliasi keputusan user 15 Des (temuan: IFF penuh via upsert =
// mematikan target A5/AbstractBackfillTargets) → ATURAN ASIMETRIS:
//   - UpsertArticle: abstrak BARU terisi >50 → CLEAR 'no_abstract' (sisi
//     terisi→NULL dijaga penuh); abstrak kosong → status LAMA dipertahankan
//     ('no_abstract' verifikasi 8A bertahan; NULL = belum dinilai → target
//     A5 tetap hidup); INSERT baru = default NULL (belum dinilai).
//   - UpdateArticleAbstract (isi): teks ≤50 → 'no_abstract' (sama dgn
//     aturan kosong), >50 → NULL (clear).
//   - MarkNoAbstract (set): guard kosong diperluas — kedua kolom NULL
//     ATAU ≤50 karakter (menangkap baris pendek yg kini lolos; hitungan
//     aktual raw = 853: 849 kedua-NULL + 4 pendek-slogan).
// Verifikasi spek = dua kueri saling melengkapi = 0 baris.

// s3TeksPenuh = abstrak >50 char (anggap sah — bukan "kosong").
const s3TeksPenuh = "This study presents a full abstract well over fifty characters for testing."

// s3Pendek = abstrak ≤50 char nyata dari raw ("Cover and Table of Content"
// = 4 baris slogan non-artikel di freshC3 — kosong menurut aturan S3).
const s3Pendek = "Cover and Table of Content"

// bacaStatus = abstract_status 1 baris (NULL = "belum dinilai").
func bacaStatus(t *testing.T, st *Store, rec string) any {
	t.Helper()
	var v any
	if err := st.db.QueryRow(
		`SELECT abstract_status FROM articles WHERE record_id = ?`, rec,
	).Scan(&v); err != nil {
		t.Fatalf("baca status %s: %v", rec, err)
	}
	return v
}

// TestS3UpsertAsimetris — keputusan user 15 Des: upsert ikut menjaga IFF
// secara ASIMETRIS (clear saat terisi, pertahankan saat kosong) supaya
// verifikasi 8A & target A5 tak hancur.
func TestS3UpsertAsimetris(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s3up.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)

	mk := func(rec, absID, absEN string) ArticleRow {
		r := fullArticleRow(1)
		r.RecordID = rec
		r.AbstractID, r.AbstractEN = absID, absEN
		return r
	}
	// 1. INSERT baru abstrak kosong → NULL (belum dinilai — A5 tetap hidup).
	if err := st.UpsertArticle(mk("r1", "", "")); err != nil {
		t.Fatalf("insert r1: %v", err)
	}
	if v := bacaStatus(t, st, "r1"); v != nil {
		t.Errorf("r1 INSERT kosong = %v — mau NULL (belum dinilai)", v)
	}
	// 2. INSERT baru abstrak >50 → NULL (jujur: belum pernah dinilai).
	if err := st.UpsertArticle(mk("r2", "", s3TeksPenuh)); err != nil {
		t.Fatalf("insert r2: %v", err)
	}
	if v := bacaStatus(t, st, "r2"); v != nil {
		t.Errorf("r2 INSERT terisi = %v — mau NULL (belum dinilai)", v)
	}
	// 3. baris NULL → rerupsert kosong → tetap NULL.
	if err := st.UpsertArticle(mk("r1", "", "")); err != nil {
		t.Fatalf("rerun r1: %v", err)
	}
	if v := bacaStatus(t, st, "r1"); v != nil {
		t.Errorf("r1 rerun kosong = %v — mau tetap NULL", v)
	}
	// 4. baris 'no_abstract' (verifikasi 8A) → rerupsert kosong → TETAP.
	if err := st.UpsertArticle(mk("r3", "", "")); err != nil {
		t.Fatalf("insert r3: %v", err)
	}
	if n, err := st.MarkNoAbstract([]int64{idArtikel(t, st, "r3")}); err != nil || n != 1 {
		t.Fatalf("mark r3 = %d/%v — mau 1", n, err)
	}
	if err := st.UpsertArticle(mk("r3", "", "")); err != nil {
		t.Fatalf("rerun r3 kosong: %v", err)
	}
	if v := bacaStatus(t, st, "r3"); v != "no_abstract" {
		t.Errorf("r3 setelah rerun kosong = %v — mau 'no_abstract' bertahan (bukti 8A)", v)
	}
	// 5. baris 'no_abstract' → rerupsert abstrak PEND ≤50 → tetap (masih kosong).
	if err := st.UpsertArticle(mk("r3", "", s3Pendek)); err != nil {
		t.Fatalf("rerun r3 pendek: %v", err)
	}
	if v := bacaStatus(t, st, "r3"); v != "no_abstract" {
		t.Errorf("r3 setelah rerun pendek = %v — mau tetap 'no_abstract'", v)
	}
	// 6. baris 'no_abstract' → rerupsert abstrak >50 → CLEAR NULL (IFF).
	if err := st.UpsertArticle(mk("r3", "", s3TeksPenuh)); err != nil {
		t.Fatalf("rerun r3 penuh: %v", err)
	}
	if v := bacaStatus(t, st, "r3"); v != nil {
		t.Errorf("r3 setelah rerun penuh = %v — mau NULL (terisi >50 → clear)", v)
	}
}

// TestS3UpdateAbstractAturanIFF — jalur isi abstrak: ≤50 = "kosong" →
// 'no_abstract' (aturan S3); >50 = abstrak sah → clear NULL.
func TestS3UpdateAbstractAturanIFF(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s3upd.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	// a: kedua NULL → isi teks PENUH (>50) → clear NULL.
	a := fullArticleRow(1)
	a.AbstractID, a.AbstractEN = "", ""
	if err := st.UpsertArticle(a); err != nil {
		t.Fatalf("insert a: %v", err)
	}
	idA := idArtikel(t, st, "oai:jurnalku:123")
	if n, err := st.UpdateArticleAbstract(idA, "", s3TeksPenuh); err != nil || n != 1 {
		t.Fatalf("isi penuh = %d/%v — mau 1", n, err)
	}
	if v := bacaStatus(t, st, "oai:jurnalku:123"); v != nil {
		t.Errorf("status setelah isi >50 = %v — mau NULL (abstrak sah)", v)
	}
	// b: kedua NULL → isi teks PEND ≤50 → 'no_abstract' (aturan IFF).
	b := a
	b.RecordID = "r-b"
	if err := st.UpsertArticle(b); err != nil {
		t.Fatalf("insert b: %v", err)
	}
	idB := idArtikel(t, st, "r-b")
	if n, err := st.UpdateArticleAbstract(idB, s3Pendek, ""); err != nil || n != 1 {
		t.Fatalf("isi pendek = %d/%v — mau 1", n, err)
	}
	if v := bacaStatus(t, st, "r-b"); v != "no_abstract" {
		t.Errorf("status setelah isi ≤50 = %v — mau 'no_abstract' (masih kosong)", v)
	}
}

// TestS3MarkNoAbstractGuardPendek — guard "kosong" diperluas ≤50: baris
// slogan pendek (4 di raw) kini ikut tertanda; baris abstrak >50 tetap
// ditolak; idempoten.
func TestS3MarkNoAbstractGuardPendek(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s3mark.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	mk := func(rec, absID, absEN string) ArticleRow {
		r := fullArticleRow(1)
		r.RecordID = rec
		r.AbstractID, r.AbstractEN = absID, absEN
		return r
	}
	// pendek: AbstractEN slogan ≤50 → TERTANDA (guard lama menolak = RED).
	if err := st.UpsertArticle(mk("r-pendek", "", s3Pendek)); err != nil {
		t.Fatalf("insert pendek: %v", err)
	}
	// penuh: >50 → DITOLAK (tetap jujur — baris ber-abstrak tak ditandai).
	if err := st.UpsertArticle(mk("r-penuh", "", s3TeksPenuh)); err != nil {
		t.Fatalf("insert penuh: %v", err)
	}
	// kosong: kedua NULL → tertanda (regresi guard lama).
	if err := st.UpsertArticle(mk("r-kosong", "", "")); err != nil {
		t.Fatalf("insert kosong: %v", err)
	}
	idPendek := idArtikel(t, st, "r-pendek")
	idPenuh := idArtikel(t, st, "r-penuh")
	idKosong := idArtikel(t, st, "r-kosong")

	if n, err := st.MarkNoAbstract([]int64{idPendek}); err != nil || n != 1 {
		t.Errorf("mark pendek ≤50 = %d/%v — mau 1 (guard baru menangkap)", n, err)
	}
	if v := bacaStatus(t, st, "r-pendek"); v != "no_abstract" {
		t.Errorf("status pendek = %v — mau 'no_abstract'", v)
	}
	if n, err := st.MarkNoAbstract([]int64{idPenuh}); err != nil || n != 0 {
		t.Errorf("mark penuh >50 = %d/%v — mau 0 (ber-abstrak ditolak)", n, err)
	}
	if n, err := st.MarkNoAbstract([]int64{idKosong}); err != nil || n != 1 {
		t.Errorf("mark kosong = %d/%v — mau 1 (regresi)", n, err)
	}
	if n, err := st.MarkNoAbstract([]int64{idPendek, idKosong}); err != nil || n != 0 {
		t.Errorf("rerun = %d/%v — mau 0 (idempoten)", n, err)
	}
}

// TestS3DuaKueriVerifikasi — VERIFIKASI RESMI spek S3: dua kueri saling
// melengkapi = 0 baris, dijalankan atas fixture jalur penuh (insert +
// mark + isi + rerupsert). Catatan jujur: kueri-1 versi KETAT
// (abstract_status IS NULL OR !=) — literal spek `<>` tak menangkap NULL
// (SQL three-valued logic → trivial-0, tak menguji apa pun).
func TestS3DuaKueriVerifikasi(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "s3kueri.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	mk := func(rec, absID, absEN string) ArticleRow {
		r := fullArticleRow(1)
		r.RecordID = rec
		r.AbstractID, r.AbstractEN = absID, absEN
		return r
	}
	// r1 terisi >50 (INSERT → NULL) · r2 kosong → mark · r3 pendek → mark ·
	// r4 'no_abstract' lalu isi penuh (clear) · r5 'no_abstract' lalu
	// rerupsert penuh (clear) · r6 'no_abstract' rerupsert kosong (bertahan) ·
	// r7 pendek via UpdateArticleAbstract (→ no_abstract).
	if err := st.UpsertArticle(mk("r1", "", s3TeksPenuh)); err != nil {
		t.Fatalf("r1: %v", err)
	}
	if err := st.UpsertArticle(mk("r2", "", "")); err != nil {
		t.Fatalf("r2: %v", err)
	}
	if err := st.UpsertArticle(mk("r3", "", s3Pendek)); err != nil {
		t.Fatalf("r3: %v", err)
	}
	if err := st.UpsertArticle(mk("r4", "", "")); err != nil {
		t.Fatalf("r4: %v", err)
	}
	if err := st.UpsertArticle(mk("r5", "", "")); err != nil {
		t.Fatalf("r5: %v", err)
	}
	if err := st.UpsertArticle(mk("r6", "", "")); err != nil {
		t.Fatalf("r6: %v", err)
	}
	if err := st.UpsertArticle(mk("r7", "", "")); err != nil {
		t.Fatalf("r7: %v", err)
	}
	ids := map[string]int64{}
	for _, rec := range []string{"r2", "r3", "r4", "r5", "r6", "r7"} {
		ids[rec] = idArtikel(t, st, rec)
	}
	// mark: r2, r3, r4, r5, r6 → 'no_abstract'.
	if n, err := st.MarkNoAbstract([]int64{ids["r2"], ids["r3"], ids["r4"],
		ids["r5"], ids["r6"]}); err != nil || n != 5 {
		t.Fatalf("mark batch = %d/%v — mau 5", n, err)
	}
	// r4: isi penuh → clear · r7: isi pendek → no_abstract.
	if n, err := st.UpdateArticleAbstract(ids["r4"], "", s3TeksPenuh); err != nil || n != 1 {
		t.Fatalf("isi r4 = %d/%v — mau 1", n, err)
	}
	if n, err := st.UpdateArticleAbstract(ids["r7"], s3Pendek, ""); err != nil || n != 1 {
		t.Fatalf("isi r7 = %d/%v — mau 1", n, err)
	}
	// r5: rerupsert penuh → clear · r6: rerupsert kosong → bertahan.
	if err := st.UpsertArticle(mk("r5", "", s3TeksPenuh)); err != nil {
		t.Fatalf("rerun r5: %v", err)
	}
	if err := st.UpsertArticle(mk("r6", "", "")); err != nil {
		t.Fatalf("rerun r6: %v", err)
	}

	var n1, n2 int
	if err := st.db.QueryRow(`
		SELECT COUNT(*) FROM articles
		WHERE (abstract_id IS NULL OR length(abstract_id) <= 50)
		  AND (abstract_en IS NULL OR length(abstract_en) <= 50)
		  AND (abstract_status IS NULL OR abstract_status != 'no_abstract')`,
	).Scan(&n1); err != nil {
		t.Fatalf("kueri-1: %v", err)
	}
	if n1 != 0 {
		t.Errorf("kueri-1 (kosong tapi belum tertanda) = %d — mau 0", n1)
	}
	if err := st.db.QueryRow(`
		SELECT COUNT(*) FROM articles
		WHERE (COALESCE(length(abstract_id),0) > 50 OR COALESCE(length(abstract_en),0) > 50)
		  AND abstract_status = 'no_abstract'`,
	).Scan(&n2); err != nil {
		t.Fatalf("kueri-2: %v", err)
	}
	if n2 != 0 {
		t.Errorf("kueri-2 (terisi tapi tertanda) = %d — mau 0", n2)
	}
}
