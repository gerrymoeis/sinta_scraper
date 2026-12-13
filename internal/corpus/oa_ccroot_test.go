package corpus

import (
	"strings"
	"testing"

	"sinta-scraper/internal/storage"
)

// TestDeriveArticleCCRootURL — 2A (approve user 13 Des 2026): lisensi CC
// dgn URL ROOT "https://creativecommons.org/" — jenis CC GAGAL ditebak
// LicenseTypeFromURL (butuh /licenses/<kind>/) → license_type=unknown →
// turunan Q6 lama (prefix "CC") tak kena → 70 baris nyata di DB (fakta
// recon: license_src=crossref · license_status=open · oa=unknown).
// Turunan baru: oa unknown + license_url creativecommons.org → free +
// jejak derived_license. Hanya GAGAL-tebak-jenis yang ditutup — URL jenis
// ("…/licenses/by/4.0/") tetap lewat jalur prefix "CC" lama; URL NON-CC
// (doi.org-case, 2 baris) TAK boleh ikut (jangan nebak).
func TestDeriveArticleCCRootURL(t *testing.T) {
	doi := "10.5555/ccroot"
	rec := OAIRecord{
		Identifier:  "oai:j.test:901",
		Title:       "Artikel Lisensi CC Root",
		Identifiers: []string{"https://j.test/index.php/j/article/view/901", "https://doi.org/" + doi},
	}
	works := CrossrefWorks{Items: map[string]CrossrefItem{
		strings.ToLower(doi): {
			DOI:         doi,
			LicenseOpen: true,                           // license ada & start ≤ now → license_status=open
			LicenseURL:  "https://creativecommons.org/", // root — jenis tak bisa ditebak
		},
	}}

	row, ok, _ := deriveArticle(&storage.CorpusTarget{}, rec, works, VolFilter{}, 1,
		storage.ArticleSourceCrossref)
	if !ok {
		t.Fatal("deriveArticle gagal — seharusnya valid (ada DOI + URL)")
	}
	if row.OAStatus != OAFree {
		t.Errorf("oa_status = %q, mau %q — CC-root = izin baca gratis (Q6)", row.OAStatus, OAFree)
	}
	if !strings.Contains(row.Provenance, `"oa_src":"derived_license"`) {
		t.Errorf("provenance = %s — mau jejak derived_license", row.Provenance)
	}
	if row.LicenseType != LicenseTypeUnknown {
		t.Errorf("license_type = %q, mau unknown — jenis TETAP jujur tak ditebak", row.LicenseType)
	}

	// Guard: license_url NON-CC (doi.org — 2 baris nyata di DB) TAK boleh
	// dianggap free — hanya creativecommons.org yang kena turunan.
	doi2 := "10.5555/noncc"
	rec2 := OAIRecord{
		Identifier:  "oai:j.test:902",
		Title:       "Artikel License URL Bukan CC",
		Identifiers: []string{"https://j.test/index.php/j/article/view/902", "https://doi.org/" + doi2},
	}
	works2 := CrossrefWorks{Items: map[string]CrossrefItem{
		strings.ToLower(doi2): {
			DOI:         doi2,
			LicenseOpen: true,
			LicenseURL:  "https://doi.org/10.24843/UJLC.2025.v09.i02.p03",
		},
	}}
	row2, ok2, _ := deriveArticle(&storage.CorpusTarget{}, rec2, works2, VolFilter{}, 1,
		storage.ArticleSourceCrossref)
	if !ok2 {
		t.Fatal("deriveArticle non-CC gagal")
	}
	if row2.OAStatus != OAUnknown {
		t.Errorf("oa_status = %q, mau unknown — doi.org bukan bukti lisensi (jangan nebak)", row2.OAStatus)
	}
}
