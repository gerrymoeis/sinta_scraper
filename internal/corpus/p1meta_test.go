package corpus

import (
	"strings"
	"testing"
	"time"

	"sinta-scraper/internal/storage"
)

// ==== P1-1/2/3 capture (review data C3 — approve user 10 Des 2026) ====
// Bukti TDD: adapter Crossref menangkap author+counts, dan deriveArticle
// membangun children (authors/subjects) + counts jujur per sumber.

// TestParseCrossrefPrimeraP1 — adapter PRIMER tanpa select (P1-2) harus
// menangkap author[] + kedua counts. nil = field tak dikirim (jujur).
func TestParseCrossrefPrimeraP1(t *testing.T) {
	body := []byte(`{"status":"ok","message":{"total-results":2,"items":[
	{"DOI":"10.1/a","title":["Judul A"],"issued":{"date-parts":[[2025]]},
	 "author":[{"given":"Budi","family":"Santoso"},{"given":"","family":"Siti"}],
	 "is-referenced-by-count":7,"reference-count":12},
	{"DOI":"10.1/b","title":["Judul B"],"issued":{"date-parts":[[2024]]}}
	]}}`)
	recs, err := ParseCrossrefPrimera(body)
	if err != nil {
		t.Fatalf("ParseCrossrefPrimera: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("recs = %d — mau 2", len(recs))
	}
	a := recs[0]
	if len(a.Creators) != 2 || a.Creators[0] != "Budi Santoso" || a.Creators[1] != "Siti" {
		t.Errorf("Creators = %#v — mau [Budi Santoso Siti]", a.Creators)
	}
	if a.CitationCount == nil || *a.CitationCount != 7 {
		t.Errorf("CitationCount = %v — mau 7", a.CitationCount)
	}
	if a.ReferenceCount == nil || *a.ReferenceCount != 12 {
		t.Errorf("ReferenceCount = %v — mau 12", a.ReferenceCount)
	}
	// item tanpa field → nil jujur (bukan 0 palsu)
	if recs[1].CitationCount != nil || recs[1].ReferenceCount != nil {
		t.Errorf("item tanpa counts harus nil: cc=%v rc=%v",
			recs[1].CitationCount, recs[1].ReferenceCount)
	}
}

// TestParseCrossrefWorksP1 — pelengkap merge works juga menangkap author +
// counts (fallback bila primer tak mengirim).
func TestParseCrossrefWorksP1(t *testing.T) {
	body := []byte(`{"status":"ok","message":{"total-results":1,"items":[
	{"DOI":"10.1/x","author":[{"given":"Ani","family":"Wijaya"}],
	 "is-referenced-by-count":3,"reference-count":0}
	]}}`)
	w, err := ParseCrossrefWorks(body, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ParseCrossrefWorks: %v", err)
	}
	it, ok := w.Items["10.1/x"]
	if !ok {
		t.Fatal("item 10.1/x hilang")
	}
	if len(it.Authors) != 1 || it.Authors[0] != "Ani Wijaya" {
		t.Errorf("Authors = %#v — mau [Ani Wijaya]", it.Authors)
	}
	if it.CitationCount == nil || *it.CitationCount != 3 {
		t.Errorf("CitationCount = %v — mau 3", it.CitationCount)
	}
	// reference-count = 0 NYATA (bukan nil) — angka 0 valid
	if it.ReferenceCount == nil || *it.ReferenceCount != 0 {
		t.Errorf("ReferenceCount = %v — mau 0 (angka nyata)", it.ReferenceCount)
	}
}

// TestDeriveArticleMetaP1 — origin=oai + hit crossref: SEMUA sumber masuk
// (oai creators + crossref authors; oai subjects + crossref subjects),
// counts fallback ke crossref bila record kosong.
func TestDeriveArticleMetaP1(t *testing.T) {
	target := &storage.CorpusTarget{ID: 1, Name: "Jurnal Uji", Canonical: "https://j.test/index.php/j"}
	rec := OAIRecord{
		Identifier:  "oai:j.test:1",
		Title:       "Artikel Uji",
		Identifiers: []string{"https://j.test/index.php/j/article/view/1"},
		Creators:    []string{"Dewi Kartika"},
		Subjects:    []string{"Stunting"},
		Source:      "Jurnal Uji, Vol 1 No 1 (2025)",
	}
	works := CrossrefWorks{Items: map[string]CrossrefItem{}}
	// tanpa DOI di record → crHit tak mungkin (works di-index by DOI) —
	// pakai rec dgn DOI supaya merge crossref ikut teruji.
	rec.Identifiers = append(rec.Identifiers, "doi:10.1/uji")
	works.Items["10.1/uji"] = CrossrefItem{
		DOI: "10.1/uji", Authors: []string{"Budi Santoso"},
		Subject:       []string{"Gizi"},
		CitationCount: ptrI64(5), ReferenceCount: ptrI64(9),
	}
	row, ok, msg := deriveArticle(target, rec, works, VolFilter{}, 0, storage.ArticleSourceOAI)
	if !ok {
		t.Fatalf("deriveArticle gagal: %s", msg)
	}
	// authors: 2 baris — oai (pos 1) + crossref (pos 1)
	if len(row.Authors) != 2 {
		t.Fatalf("Authors = %d baris (%#v) — mau 2 (oai+crossref)", len(row.Authors), row.Authors)
	}
	if row.Authors[0].Name != "Dewi Kartika" || row.Authors[0].Source != "oai" {
		t.Errorf("Authors[0] = %#v — mau Dewi Kartika/oai", row.Authors[0])
	}
	if row.Authors[1].Name != "Budi Santoso" || row.Authors[1].Source != "crossref" {
		t.Errorf("Authors[1] = %#v — mau Budi Santoso/crossref", row.Authors[1])
	}
	// subjects: 2 baris — oai + crossref (TERPISAH dari keywords_json)
	if len(row.Subjects) != 2 {
		t.Fatalf("Subjects = %d (%#v) — mau 2 (oai+crossref)", len(row.Subjects), row.Subjects)
	}
	// counts: record kosong → fallback crossref
	if row.CitationCount == nil || *row.CitationCount != 5 {
		t.Errorf("CitationCount = %v — mau 5 (fallback crossref)", row.CitationCount)
	}
	if row.ReferenceCount == nil || *row.ReferenceCount != 9 {
		t.Errorf("ReferenceCount = %v — mau 9 (fallback crossref)", row.ReferenceCount)
	}
}

// TestDeriveArticleMetaP1OriginCrossref — origin=crossref (primera): cre-
// ators/subjects record = crossref → baris ganda DILARANG (dobel identik).
func TestDeriveArticleMetaP1OriginCrossref(t *testing.T) {
	target := &storage.CorpusTarget{ID: 2, Name: "Jurnal CR", Canonical: "https://c.test/index.php/c"}
	rec := OAIRecord{
		Identifier:    "crossref:10.1/cr",
		Title:         "Artikel Crossref",
		Identifiers:   []string{"https://c.test/index.php/c/article/view/9", "doi:10.1/cr"},
		Creators:      []string{"Ani Wijaya"},
		Subjects:      []string{"Epidemiologi"},
		CitationCount: ptrI64(2),
	}
	works := CrossrefWorks{Items: map[string]CrossrefItem{
		"10.1/cr": {DOI: "10.1/cr", Authors: []string{"Ani Wijaya"},
			Subject: []string{"Epidemiologi"}, CitationCount: ptrI64(2)},
	}}
	row, ok, msg := deriveArticle(target, rec, works, VolFilter{}, 0, storage.ArticleSourceCrossref)
	if !ok {
		t.Fatalf("deriveArticle gagal: %s", msg)
	}
	if len(row.Authors) != 1 {
		t.Errorf("Authors = %d (%#v) — mau 1 (tak dobel)", len(row.Authors), row.Authors)
	}
	if len(row.Subjects) != 1 {
		t.Errorf("Subjects = %d (%#v) — mau 1 (tak dobel)", len(row.Subjects), row.Subjects)
	}
	if row.CitationCount == nil || *row.CitationCount != 2 {
		t.Errorf("CitationCount = %v — mau 2 (dari record)", row.CitationCount)
	}
	// keywords_json TETAP ada (indeks lama tak berubah)
	if !strings.Contains(row.KeywordsJSON, "Epidemiologi") {
		t.Errorf("KeywordsJSON = %s — harus tetap memuat subject", row.KeywordsJSON)
	}
}

// ==== P1-7 / Q6 turunan CC→free (review data C3 — approve 10 Des 2026) ====

// TestDeriveOACCturunan — aturan Q6: lisensi CC + TANPA sinyal akses lain →
// free + oa_src=derived_license; sinyal bukti langsung TIDAK ditimpa
// (embargo → restricted; pernyataan OAI → oa_src=oai); non-CC → unknown.
func TestDeriveOACCturunan(t *testing.T) {
	target := &storage.CorpusTarget{ID: 3, Name: "Jurnal OA", Canonical: "https://o.test/index.php/o"}
	base := func(rights string, cr CrossrefItem) (OAIRecord, CrossrefWorks) {
		rec := OAIRecord{
			Identifier: "oai:o.test:1", Title: "Artikel OA",
			Identifiers: []string{"https://o.test/index.php/o/article/view/1", "doi:10.1/oa"},
			Rights:      []string{rights},
		}
		w := CrossrefWorks{Items: map[string]CrossrefItem{}}
		if cr.DOI != "" {
			w.Items[cr.DOI] = cr
		}
		return rec, w
	}
	t.Run("cc_tanpa_sinyal_free", func(t *testing.T) {
		rec, w := base("https://creativecommons.org/licenses/by/4.0/", CrossrefItem{DOI: "10.1/oa"})
		row, ok, _ := deriveArticle(target, rec, w, VolFilter{}, 0, storage.ArticleSourceOAI)
		if !ok || row.OAStatus != OAFree {
			t.Fatalf("oa = %q — mau free (turunan Q6)", row.OAStatus)
		}
		if !strings.Contains(row.Provenance, `"oa_src":"derived_license"`) {
			t.Errorf("prov = %s — mau derived_license", row.Provenance)
		}
	})
	t.Run("embargo_tidak_ditimpa", func(t *testing.T) {
		rec, w := base("https://creativecommons.org/licenses/by/4.0/", CrossrefItem{
			DOI: "10.1/oa", Embargo: true})
		row, ok, _ := deriveArticle(target, rec, w, VolFilter{}, 0, storage.ArticleSourceOAI)
		if !ok || row.OAStatus != OARestricted {
			t.Fatalf("oa = %q — embargo harus tetap restricted (bukti langsung menang)", row.OAStatus)
		}
		if strings.Contains(row.Provenance, "derived_license") {
			t.Errorf("prov = %s — embargo bukan derived", row.Provenance)
		}
	})
	t.Run("pernyataan_oai_menang", func(t *testing.T) {
		rec, w := base("Open Access Journal — CC BY 4.0", CrossrefItem{DOI: "10.1/oa"})
		row, ok, _ := deriveArticle(target, rec, w, VolFilter{}, 0, storage.ArticleSourceOAI)
		if !ok || row.OAStatus != OAFree {
			t.Fatalf("oa = %q — mau free", row.OAStatus)
		}
		if !strings.Contains(row.Provenance, `"oa_src":"oai"`) {
			t.Errorf("prov = %s — bukti OAI harus menang (oa_src=oai, bukan derived)", row.Provenance)
		}
	})
	t.Run("non_cc_tetap_unknown", func(t *testing.T) {
		rec, w := base("Copyright 2025 — All Rights Reserved", CrossrefItem{DOI: "10.1/oa"})
		row, ok, _ := deriveArticle(target, rec, w, VolFilter{}, 0, storage.ArticleSourceOAI)
		if !ok || row.OAStatus != OAUnknown {
			t.Fatalf("oa = %q — ARR/unknown tak boleh jadi free", row.OAStatus)
		}
		if !strings.Contains(row.Provenance, `"oa_src":"unknown"`) {
			t.Errorf("prov = %s — oa_src tetap unknown", row.Provenance)
		}
	})
}

func ptrI64(v int64) *int64 { return &v }
