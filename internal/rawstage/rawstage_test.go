package rawstage

import (
	"bytes"
	"path/filepath"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== rawstage_test.go — S5 (spec v2.1 §S5): pemecah body Crossref per item ====
//
// Satu implementasi dipakai corpus (route works + primera) dan volume (route
// select) — nol duplikasi logika. Kunci urut: doi → url → reqURL#idx.

const worksBody = `{"status":"ok","message":{"total-results":4,"items":[
	{"DOI":"10.1/P","title":["Halaman Penuh"],"page":"101-113"},
	{"DOI":"10.1/q","URL":"https://j.test/x/2","title":["Duo Identitas"]},
	{"title":["Tanpa Identitas"]},
	{"DOI":"10.1/p","title":["Duplikat DOI"]}
]}}`

const reqURL = "https://api.crossref.org/journals/12345678/works?rows=1000&sort=published&order=desc&select=volume,issue,published"

// TestCrossrefItemsKunciDanByteIdentik — per item (json.RawMessage = byte
// PERSIS respons, bukan re-marshal): doi lower-case → url → reqURL#idx (route
// select kirim 3 field saja — fakta probe 15 Des 2026); DOI kembar dalam 1
// respons = keep pertama (fetched_at sama per batch → PK unik).
func TestCrossrefItemsKunciDanByteIdentik(t *testing.T) {
	ents, skipped, err := CrossrefItems([]byte(worksBody), reqURL)
	if err != nil {
		t.Fatalf("CrossrefItems: %v", err)
	}
	if skipped != 0 {
		t.Errorf("skipped = %d — mau 0 (reqURL ada → fallback #idx)", skipped)
	}
	want := []string{"10.1/p", "10.1/q", reqURL + "#2"}
	if len(ents) != len(want) {
		t.Fatalf("entri = %d — mau %d (4 item − 1 DOI kembar)", len(ents), len(want))
	}
	for i, w := range want {
		if ents[i].RecordID != w {
			t.Errorf("kunci[%d] = %q — mau %q", i, ents[i].RecordID, w)
		}
		if !bytes.Contains([]byte(worksBody), ents[i].Body) {
			t.Errorf("kunci[%d] bukan byte asli respons (re-marshal terjadi!)", i)
		}
	}

	// Tanpa reqURL: item tanpa doi/url = skipped (record_id wajib — jujur)
	ents2, skipped2, err := CrossrefItems([]byte(worksBody), "")
	if err != nil {
		t.Fatalf("tanpa reqURL: %v", err)
	}
	if len(ents2) != 2 || skipped2 != 1 {
		t.Errorf("tanpa reqURL = %d entri/%d skip — mau 2/1", len(ents2), skipped2)
	}

	// Body bukan envelope Crossref → error jujur (bukan entri kosong sunyi)
	if _, _, err := CrossrefItems([]byte("<html>WAF</html>"), reqURL); err == nil {
		t.Error("body HTML harus error (bukan envelope JSON works)")
	}
}

// TestSimpanCrossrefNilStoreDanTersimpan — store nil = staging mati (test
// lama tanpa S5 tetap jalan); store ada → baris tersimpan per kunci.
func TestSimpanCrossrefNilStoreDanTersimpan(t *testing.T) {
	SimpanCrossref(nil, 1, reqURL, []byte(worksBody), t.Logf) // no-op, no panic

	st, err := storage.Open(filepath.Join(t.TempDir(), "rs.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	SimpanCrossref(st, 3, reqURL, []byte(worksBody), t.Logf)
	rows, err := st.RawCrossref(3)
	if err != nil || len(rows) != 3 {
		t.Fatalf("RawCrossref = %d baris err=%v — mau 3", len(rows), err)
	}
	if rows[0].RecordID != "10.1/p" || rows[0].FetchedAt == "" {
		t.Errorf("baris[0] = %q fetched=%q — mau doi key + fetched_at terisi",
			rows[0].RecordID, rows[0].FetchedAt)
	}

	// journal_id ≤ 0 = tanpa konteks jurnal → jangan tulis (jujur, bukan key liar)
	SimpanCrossref(st, 0, reqURL, []byte(worksBody), t.Logf)
	if rows, _ := st.RawCrossref(0); len(rows) != 0 {
		t.Errorf("jid=0 = %d baris — mau 0", len(rows))
	}
}
