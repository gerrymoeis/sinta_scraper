package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestUpsertArticleOANolTimpa — 2A (approve user 13 Des 2026): guard
// nol-timpa oa_status + provenance di UpsertArticle. Rerun pipeline
// menghitung ulang tanpa probe → 'unknown' — TAK BOLEH menurunkan bukti
// akses yang sudah ada (tes %PDF / embargo Crossref) dan jejaknya
// (oa_src=access_probe). Preseden satu arah: COALESCE year (6C), guard
// anti-timpa C2, oaprobe -apply WHERE oa_status='unknown'. Baris unknown
// tetap BISA diisi (fill-only); field LAIN (title dll) tetap ikut update.
func TestUpsertArticleOANolTimpa(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "oaguard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	// (1) artikel baru — unknown (hasil hitungan pipeline normal).
	row := fullArticleRow(1)
	row.RecordID = "rec-bukti"
	row.OAStatus = OAUnknown
	row.Provenance = `{"oa_src":"unknown"}`
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert unknown: %v", err)
	}

	// (2) probe tes-PDF: unknown → free + jejak access_probe.
	row.OAStatus = OAFree
	row.Provenance = `{"oa_src":"access_probe"}`
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("apply probe: %v", err)
	}

	// (3) rerun corpus: hitungan TANPA probe balik ke unknown + provenance
	// baru — guard wajib menahan penurunan (field lain tetap update).
	row.OAStatus = OAUnknown
	row.Title = "Judul Baru Hasil Rerun"
	row.Provenance = `{"oa_src":"unknown","scope_vol":7}`
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun: %v", err)
	}

	got := cariArtikel(t, st, 1, "rec-bukti")
	if got.OAStatus != OAFree {
		t.Errorf("oa_status = %q, mau %q — rerun TAK BOLEH menurunkan bukti probe", got.OAStatus, OAFree)
	}
	if !strings.Contains(got.Provenance, `"oa_src":"access_probe"`) {
		t.Errorf("provenance = %s — jejak access_probe hilang (wajib bertahan)", got.Provenance)
	}
	if got.Title != "Judul Baru Hasil Rerun" {
		t.Errorf("title = %q — field lain tetap wajib ikut update", got.Title)
	}

	// (4) fill-only tetap jalan: baris unknown BISA diisi jadi free.
	row2 := fullArticleRow(1)
	row2.RecordID = "rec-fill"
	row2.OAStatus = OAUnknown
	row2.Provenance = `{"oa_src":"unknown"}`
	if err := st.UpsertArticle(row2); err != nil {
		t.Fatalf("insert fill: %v", err)
	}
	row2.OAStatus = OAFree
	row2.Provenance = `{"oa_src":"derived_license"}`
	if err := st.UpsertArticle(row2); err != nil {
		t.Fatalf("fill free: %v", err)
	}
	got2 := cariArtikel(t, st, 1, "rec-fill")
	if got2.OAStatus != OAFree {
		t.Errorf("oa_status = %q, mau %q — baris unknown wajib bisa diisi", got2.OAStatus, OAFree)
	}

	// (5) restricted (embargo Crossref) juga bertahan dari rerun unknown.
	row3 := fullArticleRow(1)
	row3.RecordID = "rec-embargo"
	row3.OAStatus = OARestricted
	row3.Provenance = `{"oa_src":"crossref","embargo":"embargo"}`
	if err := st.UpsertArticle(row3); err != nil {
		t.Fatalf("insert embargo: %v", err)
	}
	row3.OAStatus = OAUnknown
	row3.Provenance = `{"oa_src":"unknown"}`
	if err := st.UpsertArticle(row3); err != nil {
		t.Fatalf("rerun embargo: %v", err)
	}
	got3 := cariArtikel(t, st, 1, "rec-embargo")
	if got3.OAStatus != OARestricted {
		t.Errorf("oa_status = %q, mau %q — embargo Crossref juga bukti", got3.OAStatus, OARestricted)
	}
}
