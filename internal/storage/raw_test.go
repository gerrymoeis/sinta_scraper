package storage

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"
)

// ==== raw_test.go — S5 (spec v2.1 §S5): tabel staging raw_* ====
//
// Kunci KOMPOSIT (journal_id, record_id, fetched_at) = APPEND-ONLY (keputusan
// user A, 15 Des 2026): rerun MENAMBAH riwayat, tak pernah timpa — dua route
// Crossref (works field-penuh vs volume select-tipis) utk jurnal+DOI sama tak
// saling menghapus. Body = gzip+base64 (opsi spek "teks atau gzip+base64")
// → roundtrip byte-identik. Re-parse konsumen = baris TERBARU per record_id.

// cekRawTables = keberadaan kolom record_id di 3 tabel (pola pragma_table_info).
func cekRawTables(t *testing.T, st *Store) (oai, cr, toc bool) {
	t.Helper()
	cek := func(tabel string) bool {
		var n int
		q := `SELECT COUNT(*) FROM pragma_table_info('` + tabel + `') WHERE name='record_id'`
		if err := st.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatalf("cek %s: %v", tabel, err)
		}
		return n > 0
	}
	return cek("raw_oai"), cek("raw_crossref"), cek("raw_toc")
}

// TestMigrasiRawTables — db baru sudah punya 3 tabel raw; tabel yang di-drop
// kembali saat Open (migrasi CREATE IF NOT EXISTS idempoten — pola addInc).
func TestMigrasiRawTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "raw.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if oai, cr, toc := cekRawTables(t, st); !oai || !cr || !toc {
		t.Fatalf("db baru harus punya 3 tabel raw: oai=%v crossref=%v toc=%v", oai, cr, toc)
	}
	if _, err := st.db.Exec(`DROP TABLE raw_toc`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi): %v", err)
	}
	defer st2.Close()
	if _, _, toc := cekRawTables(t, st2); !toc {
		t.Fatal("migrasi gagal — raw_toc belum kembali")
	}
}

// TestSaveRawRoundtripDanAppend — gzip+base64 roundtrip byte-identik (UTF-8
// multibyte, HTML, byte biner di luar UTF-8), fetched_at = RFC3339Nano UTC
// persis param now, dan APPEND: save ke-2 dgn kunci sama → baris riwayat
// BERTAMBAH (tak menimpa — keputusan user A 15 Des 2026).
func TestSaveRawRoundtripDanAppend(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rawrt.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(2 * time.Hour)

	xml := []byte(`<?xml version="1.0"?><record><header><identifier>oai:j:1</identifier></header>` +
		`<metadata><dc:title>Judul ñ é — uji</dc:title></metadata></record>`)
	biner := []byte{0x1f, 0x8b, 0x00, 0xff, 0xfe, '<', 'x', '>'} // byte di luar UTF-8
	html := []byte("<html><body>TOC mentah &amp; <b>bold</b></body></html>")

	ents := []RawEntry{
		{RecordID: "oai:j:1", Body: xml},
		{RecordID: "oai:j:2", Body: append([]byte(nil), xml...)},
		{RecordID: "oai:j:3", Body: biner},
	}
	if n, err := st.SaveRawOAI(7, ents, t1); err != nil || n != 3 {
		t.Fatalf("SaveRawOAI = %d, %v — mau 3, nil", n, err)
	}
	rows, err := st.RawOAI(7)
	if err != nil || len(rows) != 3 {
		t.Fatalf("RawOAI = %d baris err=%v — mau 3", len(rows), err)
	}
	byID := map[string]RawRow{}
	for _, r := range rows {
		byID[r.RecordID] = r
		if r.FetchedAt != t1.Format(time.RFC3339Nano) {
			t.Errorf("%s fetched_at = %q — mau %q (RFC3339Nano UTC)",
				r.RecordID, r.FetchedAt, t1.Format(time.RFC3339Nano))
		}
	}
	if !bytes.Equal(byID["oai:j:1"].Body, xml) || !bytes.Equal(byID["oai:j:3"].Body, biner) {
		t.Error("roundtrip gzip+base64 rusak — body tak byte-identik dgn asli")
	}

	// ── APPEND: kunci sama, waktu beda → riwayat bertambah (bukan timpa) ──
	xmlBaru := []byte("<record>REVISI</record>")
	if n, err := st.SaveRawOAI(7, []RawEntry{{RecordID: "oai:j:1", Body: xmlBaru}}, t2); err != nil || n != 1 {
		t.Fatalf("append = %d, %v — mau 1, nil", n, err)
	}
	rows2, err := st.RawOAI(7)
	if err != nil || len(rows2) != 4 {
		t.Fatalf("setelah append = %d baris err=%v — mau 4 (riwayat bertambah, bukan timpa)",
			len(rows2), err)
	}
	var j1 []RawRow
	for _, r := range rows2 {
		if r.RecordID == "oai:j:1" {
			j1 = append(j1, r)
		}
	}
	// ORDER BY record_id, fetched_at → lama dulu; konsumen re-parse = index
	// terakhir (baris TERBARU per record).
	if len(j1) != 2 || !bytes.Equal(j1[0].Body, xml) || !bytes.Equal(j1[1].Body, xmlBaru) {
		t.Errorf("riwayat oai:j:1 = %d baris — mau [lama, baru] urut fetched_at", len(j1))
	}

	// ── journal terpisah: PK (journal_id, record_id, fetched_at) gabungan ──
	if n, _ := st.SaveRawOAI(8, ents, t1); n != 3 {
		t.Errorf("journal 8 = %d entri — mau 3 (PK gabungan, bukan global)", n)
	}
	rows8, _ := st.RawOAI(8)
	if len(rows8) != 3 {
		t.Errorf("journal 8 = %d baris — mau 3", len(rows8))
	}

	// ── crossref + toc roundtrip ──
	jsonB := []byte(`{"DOI":"10.1/x","title":["Raw ≥128 byte é"]}`)
	if n, err := st.SaveRawCrossref(7, []RawEntry{{RecordID: "10.1/x", Body: jsonB}}, t1); err != nil || n != 1 {
		t.Fatalf("SaveRawCrossref = %d, %v — mau 1, nil", n, err)
	}
	crs, err := st.RawCrossref(7)
	if err != nil || len(crs) != 1 || !bytes.Equal(crs[0].Body, jsonB) {
		t.Fatalf("RawCrossref roundtrip rusak: %d baris err=%v", len(crs), err)
	}
	if n, err := st.SaveRawTOC(7, "https://j.test/issue/1", html, t1); err != nil || n != 1 {
		t.Fatalf("SaveRawTOC = %d, %v — mau 1, nil", n, err)
	}
	tocs, err := st.RawTOC(7)
	if err != nil || len(tocs) != 1 || !bytes.Equal(tocs[0].Body, html) {
		t.Fatalf("RawTOC roundtrip rusak: %d baris err=%v", len(tocs), err)
	}
	if tocs[0].RecordID != "https://j.test/issue/1" {
		t.Errorf("kunci TOC = %q — mau URL issue (spek: record_id/URL)", tocs[0].RecordID)
	}

	// ── journal kosong → slice kosong, bukan error ──
	if rows, err := st.RawOAI(999); err != nil || len(rows) != 0 {
		t.Errorf("journal kosong = %d baris err=%v — mau 0, nil", len(rows), err)
	}
}
