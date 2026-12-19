package corpus

// ==== orcid_test.go — O1 (spec enrichment §1(b) — approve user 19 Des 2026) ====
//
// RED: parseAuthorMeta / RunOrcidStage / OrcidReport belum ada → compile-fail
// = RED sah.
//
// Stage OFFLINE: re-parse author[] dari crossref_works_raw (bahan E3 — TANPA
// GET) → fill-if-empty article_authors.orcid (opsi B: whole-group + norm
// koma — keputusan user 19 Des). Idempoten: run ulang → data TAK berubah.

import (
	"path/filepath"
	"testing"
	"time"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// TestParseAuthorMeta — envelope works/{doi}: names+orcids SEJAJAR · ORCID
// strip prefix · penulis tanpa nama dilewati di kedua array · author tanpa
// ORCID tetap sejajar dgn "" · body rusak → nol (jujur).
func TestParseAuthorMeta(t *testing.T) {
	cas := []struct {
		nama   string
		body   string
		names  []string
		orcids []string
	}{
		{"lengkap dgn prefix", `{"message":{"author":[
			{"given":"Hayuni Retno","family":"Widarti",
			 "ORCID":"https://orcid.org/0000-0001-5573-9345"},
			{"given":"Antuni","family":"Wiyarsi",
			 "ORCID":"0000-0001-5574-8209"}]}}`,
			[]string{"Hayuni Retno Widarti", "Antuni Wiyarsi"},
			[]string{"0000-0001-5573-9345", "0000-0001-5574-8209"}},
		{"penulis tanpa nama dilewati di kedua array", `{"message":{"author":[
			{"ORCID":"0000-0001-5573-9345"},
			{"given":"Budi","family":"Santoso",
			 "ORCID":"0000-0003-1637-5598"}]}}`,
			[]string{"Budi Santoso"},
			[]string{"0000-0003-1637-5598"}},
		{"author tanpa ORCID → kosong sejajar", `{"message":{"author":[
			{"given":"Budi","family":"Santoso"}]}}`,
			[]string{"Budi Santoso"}, []string{""}},
		{"tanpa key author → nol", `{"message":{"title":["x"]}}`, nil, nil},
		{"bukan JSON → nol", `{"message":`, nil, nil},
	}
	for _, c := range cas {
		names, orcids := parseAuthorMeta([]byte(c.body))
		if len(names) != len(c.names) || len(orcids) != len(c.orcids) {
			t.Errorf("%s: %d nama/%d orcid — mau %d/%d (%v %v)", c.nama,
				len(names), len(orcids), len(c.names), len(c.orcids), names, orcids)
			continue
		}
		for i := range c.names {
			if names[i] != c.names[i] || orcids[i] != c.orcids[i] {
				t.Errorf("%s [%d] = %q/%q — mau %q/%q", c.nama, i,
					names[i], orcids[i], c.names[i], c.orcids[i])
			}
		}
	}
}

// seedOrcidStage = 1 jurnal + 6 artikel (r1 kandidat isi · r2 nama beda ·
// r3 tanpa baris author · r4 bahan tanpa ORCID · r6 sudah penuh) + bahan
// crossref_works_raw (r5 404 · r7 tanpa author · r8 ORCID tanpa artikel).
func seedOrcidStage(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "orcidstage.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Stage Orcid", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	kas := []struct {
		rid     string
		doi     string
		authors []storage.AuthorRow
	}{
		{"r1", "10.1/r1", []storage.AuthorRow{ // kandidat: nama OAI koma
			{Name: "Widarti, Hayuni Retno", Source: storage.ArticleSourceOAI},
			{Name: "Wiyarsi, Antuni", Source: storage.ArticleSourceOAI}}},
		{"r2", "10.1/r2", []storage.AuthorRow{ // nama beda orang
			{Name: "Zzz Qqq", Source: storage.ArticleSourceOAI},
			{Name: "Antuni Wiyarsi", Source: storage.ArticleSourceOAI}}},
		{"r3", "10.1/r3", nil}, // artikel TANPA baris author
		{"r4", "10.1/r4", []storage.AuthorRow{ // bahan nanti tanpa ORCID
			{Name: "Alpha Beta", Source: storage.ArticleSourceOAI}}},
		{"r6", "10.1/r6", []storage.AuthorRow{ // sudah penuh (diisi manual)
			{Name: "Penuh Satu", Source: storage.ArticleSourceOAI},
			{Name: "Penuh Dua", Source: storage.ArticleSourceOAI}}},
	}
	for _, k := range kas {
		if err := st.UpsertArticle(storage.ArticleRow{
			JournalID: 1, RecordID: k.rid, Title: "Artikel " + k.rid, DOI: k.doi,
			ArticleURL: "http://j.test/" + k.rid, Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true,
			Authors: k.authors,
		}); err != nil {
			t.Fatalf("UpsertArticle %s: %v", k.rid, err)
		}
	}
	// r6: pre-fill SAMA SEPERTI meta (grup sudah penuh → stage harus nol baru)
	meta6 := []string{"Penuh Satu", "Penuh Dua"}
	orc6 := []string{"0000-0000-0000-0061", "0000-0000-0000-0062"}
	if _, _, err := st.UpdateAuthorOrcids(1, "r6", meta6, orc6); err != nil {
		t.Fatalf("pre-fill r6: %v", err)
	}
	return st
}

// TestRunOrcidStage — integrasi: setiap kategori jujur terhitung · fill-if-
// empty bekerja · data tak berubah saat run ulang (idempoten).
func TestRunOrcidStage(t *testing.T) {
	st := seedOrcidStage(t)
	save := func(doi string, status int, body string) {
		t.Helper()
		var b []byte
		if body != "" {
			b = []byte(body)
		}
		if err := st.SaveCrossrefWorksRaw(doi, status, b, "", time.Now()); err != nil {
			t.Fatalf("save %s: %v", doi, err)
		}
	}
	// r1: 200 + ORCID (nama meta gaya Crossref — OAI koma cocok via norm)
	save("10.1/r1", 200, `{"message":{"author":[
		{"given":"Hayuni Retno","family":"Widarti","ORCID":"https://orcid.org/0000-0001-5573-9345"},
		{"given":"Antuni","family":"Wiyarsi","ORCID":"0000-0001-5574-8209"}]}}`)
	// r2: 200 + ORCID tapi nama satu penulis beda orang → grup gagal
	save("10.1/r2", 200, `{"message":{"author":[
		{"given":"Beda","family":"Orang","ORCID":"0000-0000-0000-0002"},
		{"given":"Antuni","family":"Wiyarsi","ORCID":"0000-0000-0000-0022"}]}}`)
	// r3: 200 + ORCID, artikel ada tapi TANPA baris author
	save("10.1/r3", 200, `{"message":{"author":[
		{"given":"Tanpa","family":"Baris","ORCID":"0000-0000-0000-0003"}]}}`)
	// r4: 200 author TANPA ORCID → TanpaORCID
	save("10.1/r4", 200, `{"message":{"author":[
		{"given":"Alpha","family":"Beta"}]}}`)
	// r5: 404 → RawSkip
	save("10.1/r5", 404, "")
	// r6: 200 + ORCID, grup sudah penuh → cocok tapi nol baru
	save("10.1/r6", 200, `{"message":{"author":[
		{"given":"Penuh","family":"Satu","ORCID":"0000-0000-0000-0061"},
		{"given":"Penuh","family":"Dua","ORCID":"0000-0000-0000-0062"}]}}`)
	// r7: 200 tanpa key author → TanpaPenulis
	save("10.1/r7", 200, `{"message":{"title":["tanpa penulis"]}}`)
	// r8: 200 + ORCID tapi TANPA artikel pemilik → TanpaArtikel
	save("10.1/r8", 200, `{"message":{"author":[
		{"given":"Hantu","family":"Artikel","ORCID":"0000-0000-0000-0008"}]}}`)

	rep, err := RunOrcidStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunOrcidStage: %v", err)
	}
	// raw200 = r1,r2,r3,r4,r6,r7,r8 = 7 · skip = r5 = 1
	// tanpa_penulis = r7 · tanpa_orcid = r4 (bahan TAK layak → tak diproses)
	// artikel = r1,r2,r3,r6 = 4 · cocok = r1,r6 = 2 · isi_artikel = r1
	// isi_baris = 2 · nol_baru = r6 · tanpa_artikel = r8
	if rep.RawOK != 7 || rep.RawSkip != 1 || rep.TanpaPenulis != 1 ||
		rep.TanpaORCID != 1 || rep.Artikel != 4 || rep.Cocok != 2 ||
		rep.ArtikelIsi != 1 || rep.Isi != 2 || rep.NolBaru != 1 ||
		rep.TanpaArtikel != 1 || rep.DecodeGagal != 0 {
		t.Errorf("report = %+v — mau rawOK7 skip1 tp1 to1 artikel4 cocok2 isi1 baris2 nb1 ta1", rep)
	}

	// data: r1 terisi (norm koma), r2/r3/r4 tetap kosong, r6 tak berubah
	if got, _ := st.AuthorOrcids(1, "r1"); got[0] != "0000-0001-5573-9345" ||
		got[1] != "0000-0001-5574-8209" {
		t.Errorf("r1 orcid = %v — mau terisi penuh", got)
	}
	for _, rid := range []string{"r2", "r3", "r4"} {
		if got, _ := st.AuthorOrcids(1, rid); len(got) > 0 {
			for _, o := range got {
				if o != "" {
					t.Errorf("%s orcid = %v — mau kosong (tak cocok/tak ada bahan)", rid, got)
				}
			}
		}
	}
	if got, _ := st.AuthorOrcids(1, "r6"); got[0] != "0000-0000-0000-0061" ||
		got[1] != "0000-0000-0000-0062" {
		t.Errorf("r6 orcid = %v — mau tetap nilai pre-fill", got)
	}

	// idempoten: run ulang → DATA identik (isi jadi 0 — fill-if-empty)
	rep2, err := RunOrcidStage(st, t.Logf)
	if err != nil {
		t.Fatalf("run ulang: %v", err)
	}
	if rep2.Isi != 0 || rep2.ArtikelIsi != 0 || rep2.Cocok != rep.Cocok {
		t.Errorf("run-2 isi/artikel/cocok = %d/%d/%d — mau 0/0/sama(%d)",
			rep2.Isi, rep2.ArtikelIsi, rep2.Cocok, rep.Cocok)
	}
	if got, _ := st.AuthorOrcids(1, "r1"); got[0] != "0000-0001-5573-9345" {
		t.Errorf("r1 orcid run-2 = %v — data berubah!", got)
	}
}
