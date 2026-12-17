package storage

import (
	"path/filepath"
	"testing"
	"time"

	"sinta-scraper/internal/sinta"
)

// ==== refetch_test.go — E3 (spec enrichment §E3 — 17 Des 2026): tabel
// crossref_works_raw (bahan re-fetch, keputusan user 17 Des: TABEL TERPISAH
// dari raw_crossref — E1/E2 tetap stabil) + kolom articles.funding +
// writer nol-timpa UpdateFundingByDOI.
//
// RED: tabel/kolom/fungsi belum ada → compile-fail = RED sah (TDD rules.md).

// seedRefetchDB = 1 jurnal + 3 artikel ber-DOI (d1 · d2 · d3).
func seedRefetchDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "refetch.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Refetch", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for i, doi := range []string{"10.1/d1", "10.1/d2", "10.1/d3"} {
		if err := st.UpsertArticle(ArticleRow{
			JournalID: 1, RecordID: doi, Title: "Artikel " + doi, DOI: doi,
			ArticleURL: "http://j.test/" + doi, Language: LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true,
		}); err != nil {
			t.Fatalf("UpsertArticle %d: %v", i, err)
		}
	}
	return st
}

// TestTabelRefetchDanKolomFundingAda — Open() wajib membuat tabel
// crossref_works_raw (DDL) + kolom articles.funding (addIncColumns).
func TestTabelRefetchDanKolomFundingAda(t *testing.T) {
	st := seedRefetchDB(t)
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='table' AND name='crossref_works_raw'`).Scan(&n); err != nil {
		t.Fatalf("sqlite_master: %v", err)
	}
	if n != 1 {
		t.Errorf("tabel crossref_works_raw ada = %d — mau 1", n)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('articles')
		WHERE name='funding'`).Scan(&n); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if n != 1 {
		t.Errorf("kolom articles.funding ada = %d — mau 1", n)
	}
}

// TestRefetchPendingResume — resume: DOI blm ada baris / status bukan
// 200/404 → antre; 200/404 → selesai (tak di-GET ulang). Terbaru menang.
func TestRefetchPendingResume(t *testing.T) {
	st := seedRefetchDB(t)
	t0 := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

	cek := func(etape string, mau []string) {
		t.Helper()
		got, err := st.RefetchPending()
		if err != nil {
			t.Fatalf("%s: %v", etape, err)
		}
		if len(got) != len(mau) {
			t.Fatalf("%s: pending = %v — mau %v", etape, got, mau)
		}
		for i := range mau {
			if got[i] != mau[i] {
				t.Errorf("%s: pending = %v — mau %v", etape, got, mau)
			}
		}
	}
	cek("awal (blm ada baris)", []string{"10.1/d1", "10.1/d2", "10.1/d3"})

	// d1 sukses 200 (body tersimpan) · d2 404 (permanen) · d3 error jaringan
	if err := st.SaveCrossrefWorksRaw("10.1/d1", 200,
		[]byte(`{"status":"ok","message":{}}`), "", t0); err != nil {
		t.Fatalf("save d1: %v", err)
	}
	if err := st.SaveCrossrefWorksRaw("10.1/d2", 404, nil, "", t0); err != nil {
		t.Fatalf("save d2: %v", err)
	}
	if err := st.SaveCrossrefWorksRaw("10.1/d3", 0, nil, "dial tcp timeout", t0); err != nil {
		t.Fatalf("save d3: %v", err)
	}
	cek("setelah run1", []string{"10.1/d3"}) // 200/404 selesai · error diulang

	// body 200 ter-decode byte-identik (jaring pengaman D97 utk E4)
	var enc string
	if err := st.db.QueryRow(`SELECT body_gzip FROM crossref_works_raw
		WHERE doi='10.1/d1'`).Scan(&enc); err != nil {
		t.Fatalf("baca body: %v", err)
	}
	asli, err := ungzipB64(enc)
	if err != nil || string(asli) != `{"status":"ok","message":{}}` {
		t.Errorf("body terdecode = %q, %v — byte-identik dgn asli", string(asli), err)
	}

	// run2: d3 kini 200 → terbaru menang (PK doi upsert)
	if err := st.SaveCrossrefWorksRaw("10.1/d3", 200,
		[]byte(`{"status":"ok","message":{"funder":[]}}`), "", t0.Add(time.Hour)); err != nil {
		t.Fatalf("save d3 run2: %v", err)
	}
	cek("setelah run2", []string{})
}

// TestUpdateFundingByDOINolTimpa — writer E3: sekali terisi TAK berubah
// (nol-timpa KETAT: guard WHERE funding kosong — pola spek E3.3); "" →
// NULL utk baris yang belum terisi; record tanpa artikel → 0.
func TestUpdateFundingByDOINolTimpa(t *testing.T) {
	st := seedRefetchDB(t)
	isi := `[{"name":"NSF","doi":"10.13039/nsf","award":["12345"]}]`

	n, err := st.UpdateFundingByDOI("10.1/d1", isi)
	if err != nil || n != 1 {
		t.Fatalf("isi pertama = %d, %v — mau 1, nil", n, err)
	}
	got, err := st.ArticleFunding(1, "10.1/d1")
	if err != nil || got != isi {
		t.Errorf("funding d1 = %q, %v — mau %q", got, err, isi)
	}

	// nol-timpa: nilai BARU pun tak menimpa yang sudah terisi
	if n, err := st.UpdateFundingByDOI("10.1/d1", `[{"name":"LAIN"}]`); err != nil || n != 0 {
		t.Errorf("timpa dgn nilai baru = %d, %v — mau 0 (nol-timpa ketat)", n, err)
	}
	// nol-timpa: "" tak mengosongkan yang sudah terisi
	if n, err := st.UpdateFundingByDOI("10.1/d1", ""); err != nil || n != 0 {
		t.Errorf("timpa dgn kosong = %d, %v — mau 0 (nol-timpa)", n, err)
	}
	if got, _ := st.ArticleFunding(1, "10.1/d1"); got != isi {
		t.Errorf("setelah percobaan timpa = %q — harus tetap %q", got, isi)
	}

	// "" utk baris BELUM terisi → NULL jujur (1 baris lewat, jadi NULL)
	if n, err := st.UpdateFundingByDOI("10.1/d2", ""); err != nil || n != 1 {
		t.Errorf("isi kosong utk NULL = %d, %v — mau 1, nil", n, err)
	}
	if got, _ := st.ArticleFunding(1, "10.1/d2"); got != "" {
		t.Errorf("d2 = %q — mau NULL (\"\")", got)
	}

	// DOI tanpa artikel → 0
	if n, err := st.UpdateFundingByDOI("10.9/tak-ada", "x"); err != nil || n != 0 {
		t.Errorf("doi tanpa artikel = %d, %v — mau 0, nil", n, err)
	}
}
