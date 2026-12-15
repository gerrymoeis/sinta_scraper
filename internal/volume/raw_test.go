package volume

import (
	"bytes"
	"path/filepath"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== raw_test.go — S5 (spec v2.1 §S5): staging raw_* di volume ====
// Route Crossref select (getCrossref) + TOC issue (loop processJournal).

// TestGetCrossrefSimpanRaw — body mentah route select tersimpan SEBELUM
// ParseCrossref, per item. Fakta probe 15 Des 2026: select=volume,issue,published
// TANPA DOI/URL → kunci = reqURL#idx (fallback ketiga — diuji di sini).
func TestGetCrossrefSimpanRaw(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "cr.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	badan := crossrefBody(crItem(12, 1, 2025, 3), crItem(11, 2, 2024, 9))
	u := crossrefURL("12345678")
	g := &fakeGetter{responses: map[string]fakeResp{
		u: {body: badan, status: 200, final: u},
	}}
	cfg := StageConfig{Client: g, RetryDelay: 0}
	cfg.Store = st
	cfg.JournalID = 7

	_, got, err := getCrossref(cfg, []string{"12345678"}, &StageReport{})
	if err != nil || got != 200 {
		t.Fatalf("getCrossref = st=%d err=%v — mau 200/nil", got, err)
	}

	rows, err := st.RawCrossref(7)
	if err != nil || len(rows) != 2 {
		t.Fatalf("raw_crossref = %d baris err=%v — mau 2 (2 item select tanpa DOI)",
			len(rows), err)
	}
	if rows[0].RecordID != u+"#0" || rows[1].RecordID != u+"#1" {
		t.Errorf("kunci = %q/%q — mau %q/#0 & #1 (fallback reqURL#idx)",
			rows[0].RecordID, rows[1].RecordID, u)
	}
	for _, r := range rows {
		if !bytes.Contains(badan, r.Body) {
			t.Errorf("%q: body bukan byte asli respons (re-marshal terjadi)", r.RecordID)
		}
	}
}

// TestStageVolumeSimpanRaw — wiring penuh RunVolumeStage: TOC issue → raw_toc
// per URL (SEBELUM ParseTOC) + Crossref select → raw_crossref per item.
func TestStageVolumeSimpanRaw(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j1.test/index.php/j1"
	seedVolume(t, st, 1, "ojs", base, "1234-5678")

	tocURL := base + "/issue/view/2"
	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{tocURL, "Vol. 12 No. 1 (Maret 2025)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("12345678"): {
			body:   crossrefBody(crItem(12, 1, 2025, 3), crItem(11, 2, 2024, 9)),
			status: 200, final: crossrefURL("12345678"),
		},
		tocURL: {body: tocPage(3), status: 200, final: tocURL},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.TOCGET != 1 || rep.CrossrefGET != 1 {
		t.Fatalf("tocGET/crossrefGET = %d/%d — mau 1/1 (fixture)", rep.TOCGET, rep.CrossrefGET)
	}

	tocs, err := st.RawTOC(1)
	if err != nil || len(tocs) != 1 {
		t.Fatalf("raw_toc = %d baris err=%v — mau 1", len(tocs), err)
	}
	if tocs[0].RecordID != tocURL || !bytes.Equal(tocs[0].Body, tocPage(3)) {
		t.Errorf("raw_toc = %q/%d byte — mau URL issue + byte persis tocPage",
			tocs[0].RecordID, len(tocs[0].Body))
	}

	crs, err := st.RawCrossref(1)
	if err != nil || len(crs) != 2 {
		t.Fatalf("raw_crossref = %d baris err=%v — mau 2 (2 item select)", len(crs), err)
	}
	if crs[0].RecordID != crossrefURL("12345678")+"#0" {
		t.Errorf("raw_crossref kunci[0] = %q — mau reqURL#0 (route select tanpa DOI)", crs[0].RecordID)
	}
}
