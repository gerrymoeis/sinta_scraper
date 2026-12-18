package corpus

import (
	"path/filepath"
	"testing"
	"time"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ==== refs_test.go — E4 (spec enrichment §E4 — 17 Des 2026): parse
// message.reference[] dari crossref_works_raw (re-parse OFFLINE — bahan
// fetch E3, TANPA GET) → article_references + provenance source per baris.
//
// RED: parseReferences / RunRefsStage belum ada → compile-fail = RED sah.
//
// Bagian OpenAlex (fallback bila Crossref kosong) menyusul — keputusan
// skala (resolve metadata vs ID mentah) ditanyakan dgn fakta setelah run E3.

// TestParseReferences — parser reference[]: fields lengkap · kosong ·
// tanpa key · elemen kosong total (dilewati, index ASLI dipertahankan).
func TestParseReferences(t *testing.T) {
	cas := []struct {
		nama string
		body string
		mau  []storage.RefRow
	}{
		{"2 refs lengkap", `{"message":{"reference":[
			{"key":"ref1","DOI":"10.1/a","article-title":"Judul A",
			 "author":"Susi","year":"2020"},
			{"key":"ref2","unstructured":"Dinas (2019). Panduan."}]}}`,
			[]storage.RefRow{
				{RefIndex: 0, DOI: "10.1/a", Title: "Judul A",
					Author: "Susi", Year: "2020"},
				{RefIndex: 1, Unstructured: "Dinas (2019). Panduan."},
			}},
		{"reference [] → nol baris", `{"message":{"reference":[]}}`, nil},
		{"tanpa key reference → nol", `{"message":{"title":["x"]}}`, nil},
		{"bukan JSON → nol", `{"message":`, nil},
		{"elemen kosong total dilewati, index asli bertahan", `{"message":{"reference":[
			{},{"DOI":"10.1/b"}]}}`,
			[]storage.RefRow{{RefIndex: 1, DOI: "10.1/b"}}},
	}
	for _, c := range cas {
		got := parseReferences([]byte(c.body))
		if len(got) != len(c.mau) {
			t.Errorf("%s: %d baris — mau %d (%+v)", c.nama, len(got), len(c.mau), got)
			continue
		}
		for i := range c.mau {
			if got[i] != c.mau[i] {
				t.Errorf("%s [%d] = %+v — mau %+v", c.nama, i, got[i], c.mau[i])
			}
		}
	}
}

// seedRefsStage = 1 jurnal + 3 artikel (r1 dgn bahan 200+refs · r2 bahan
// 200 tanpa reference + baris BASI sengaja diisi · r3 bahan 404).
func seedRefsStage(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "refsstage.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Stage Refs", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, rid := range []string{"r1", "r2", "r3"} {
		doi := "10.1/" + rid
		if err := st.UpsertArticle(storage.ArticleRow{
			JournalID: 1, RecordID: rid, Title: "Artikel " + rid, DOI: doi,
			ArticleURL: "http://j.test/" + rid, Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true,
		}); err != nil {
			t.Fatalf("UpsertArticle: %v", err)
		}
	}
	return st
}

// TestRunRefsStage — integrasi: bahan 200 diparse → tutup-ulis · bahan
// tanpa reference menutup baris basi · 404 dilewati · idempoten run ulang.
func TestRunRefsStage(t *testing.T) {
	st := seedRefsStage(t)
	// r1:200 dgn 2 reference
	if err := st.SaveCrossrefWorksRaw("10.1/r1", 200,
		[]byte(`{"message":{"reference":[
			{"DOI":"10.9/a","article-title":"A","author":"X","year":"2021"},
			{"unstructured":"Tanpa meta."}]}}`), "",
		time.Now()); err != nil {
		t.Fatalf("save r1: %v", err)
	}
	// r2: 200 TANPA reference — tapi baris BASI sudah ada (wajib ditutup)
	if err := st.SaveCrossrefWorksRaw("10.1/r2", 200,
		[]byte(`{"message":{"title":["tanpa rujukan"]}}`), "", time.Now()); err != nil {
		t.Fatalf("save r2: %v", err)
	}
	if _, err := st.ReplaceArticleRefs(1, "r2", storage.SourceCrossref,
		[]storage.RefRow{{RefIndex: 0, Title: "BASI"}}); err != nil {
		t.Fatalf("seed basi: %v", err)
	}
	// r3: 404 (permanen — tanpa bahan, tak boleh disentuh)
	if err := st.SaveCrossrefWorksRaw("10.1/r3", 404, nil, "", time.Now()); err != nil {
		t.Fatalf("save r3: %v", err)
	}

	rep, err := RunRefsStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunRefsStage: %v", err)
	}
	// raw200=2 · raw_skip=1 (404) · artikel_bahan=2 · artikel_refs=1 · baris=2
	if rep.RawOK != 2 || rep.RawSkip != 1 || rep.ArtikelBahan != 2 ||
		rep.ArtikelRefs != 1 || rep.Baris != 2 {
		t.Errorf("report = %+v — mau rawOK2 skip1 bahan2 refs1 baris2", rep)
	}
	if got, _ := st.ArticleRefs(1, "r1"); len(got) != 2 {
		t.Errorf("r1 baris = %d — mau 2", len(got))
	}
	if got, _ := st.ArticleRefs(1, "r2"); len(got) != 0 {
		t.Errorf("r2 baris basi = %d — mau 0 (ditutup)", len(got))
	}
	if got, _ := st.ArticleRefs(1, "r3"); len(got) != 0 {
		t.Errorf("r3 (404) baris = %d — mau 0", len(got))
	}

	// idempoten: run ulang → report & jumlah identik
	rep2, err := RunRefsStage(st, t.Logf)
	if err != nil {
		t.Fatalf("run ulang: %v", err)
	}
	if rep2 != rep {
		t.Errorf("run ulang berubah: %+v vs %+v", rep2, rep)
	}
}
