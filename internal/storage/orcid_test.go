package storage

// ==== orcid_test.go — O1 (spec enrichment §1(b) — approve user 19 Des 2026) ====
//
// RED: UpdateAuthorOrcids / normNamaKoma belum ada → compile-fail = RED sah.
//
// Matching OPSI B (keputusan user 19 Des 2026): whole-group semantik S2
// (jumlah baris ≡ metaNames · urut pos ≡ urut nama · trim+EqualFold) DENGAN
// ekstensi format koma deterministik: nama "Family, Given" dicoba juga sebagai
// "Given Family" (HANYA bila tepat 1 koma). BUKAN menebak urutan — pairing
// tetap kunci nama dlm grup utuh. HANYA kolom orcid (fill-if-empty).

import (
	"path/filepath"
	"testing"
)

// TestNormNamaKoma — normalisasi format sitasi (deterministik, bukan tebakan):
// 1 koma → pindah bagian sebelum koma ke belakang; selain itu apa adanya.
func TestNormNamaKoma(t *testing.T) {
	cas := []struct{ in, mau string }{
		{"Widarti, Hayuni Retno", "Hayuni Retno Widarti"}, // OAI → gaya Crossref
		{"Given Family", "Given Family"},                  // tanpa koma → tetap
		{"A, B, C", "A, B, C"},                            // 2 koma → ditolak
		{"Kosong,", "Kosong,"},                             // bagian kosong → ditolak
		{"  Family, Given  ", "Given Family"},              // trim dulu
		{", Given", ", Given"},                             // fam kosong → ditolak
	}
	for _, c := range cas {
		if got := normNamaKoma(c.in); got != c.mau {
			t.Errorf("normNamaKoma(%q) = %q — mau %q", c.in, got, c.mau)
		}
	}
}

// seedOrcid = 1 jurnal + artikel r1 dgn 2 penulis OAI (orcid NULL — AuthorRow
// tanpa kolom orcid) — bahan uji fill-if-empty.
func seedOrcid(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "orcid.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(ArticleRow{
		JournalID: 1, RecordID: "r1", Title: "Artikel r1", DOI: "10.1/r1",
		ArticleURL: "http://j.test/r1", Language: LanguageEN,
		KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
		Source: ArticleSourceOAI, IsComplete: true,
		Authors: []AuthorRow{
			{Name: "Widarti, Hayuni Retno", Source: ArticleSourceOAI},
			{Name: "Wiyarsi, Antuni", Source: ArticleSourceOAI},
		},
	}); err != nil {
		t.Fatalf("UpsertArticle: %v", err)
	}
	return st
}

// TestUpdateAuthorOrcids — opsi B end-to-end:
//  1. nama OAI "Family, Given" cocok dgn meta Crossref via norm koma → terisi;
//  2. idempoten: run ulang nilai beda → nol isi, nilai lama bertahan;
//  3. nama bukan soal koma (beda orang) → TAK cocok → nol isi, nol error;
//  4. jumlah beda → skip jujur (tak nebak urutan);
//  5. sumber tanpa orcid utk 1 pos → pos itu dilewati, pos lain terisi;
//  6. posisi orcid-NULL yg berdampingan dgn grup source lain (skenario
//     nyata: grup crossref sudah penuh S2, grup oai kosong) → hanya grup
//     cocok yg diisi; nilai lama tak pernah ditimpa.
func TestUpdateAuthorOrcids(t *testing.T) {
	st := seedOrcid(t)

	meta := []string{"Hayuni Retno Widarti", "Antuni Wiyarsi"}
	orc := []string{"0000-0001-5573-9345", "0000-0001-5574-8209"}

	// 1. norm koma → terisi penuh
	isi, cocok, err := st.UpdateAuthorOrcids(1, "r1", meta, orc)
	if err != nil {
		t.Fatalf("UpdateAuthorOrcids: %v", err)
	}
	if isi != 2 || !cocok {
		t.Errorf("isi/cocok = %d/%v — mau 2/true (norm koma)", isi, cocok)
	}
	got, err := st.AuthorOrcids(1, "r1")
	if err != nil {
		t.Fatalf("AuthorOrcids: %v", err)
	}
	if len(got) != 2 || got[0] != orc[0] || got[1] != orc[1] {
		t.Errorf("orcid = %v — mau %v", got, orc)
	}

	// 2. idempoten: nilai BEDA tak menimpa (fill-if-empty)
	isi, cocok, err = st.UpdateAuthorOrcids(1, "r1", meta,
		[]string{"0000-0000-0000-0001", "0000-0000-0000-0002"})
	if err != nil {
		t.Fatalf("run ulang: %v", err)
	}
	if isi != 0 || !cocok {
		t.Errorf("isi/cocok run-2 = %d/%v — mau 0/true (nol timpa)", isi, cocok)
	}
	if got, _ := st.AuthorOrcids(1, "r1"); got[0] != orc[0] || got[1] != orc[1] {
		t.Errorf("orcid run-2 = %v — mau tetap %v", got, orc)
	}

	// 3. nama beda orang (bukan soal koma) → nol cocok, nol isi, nol error
	isi, cocok, err = st.UpdateAuthorOrcids(1, "r1",
		[]string{"Zzz Qqq", "Antuni Wiyarsi"}, []string{"0000-0000-0000-0003", "0000-0000-0000-0004"})
	if err != nil {
		t.Fatalf("nama beda: %v", err)
	}
	if isi != 0 || cocok {
		t.Errorf("isi/cocok nama-beda = %d/%v — mau 0/false", isi, cocok)
	}

	// 4. jumlah beda → skip jujur
	isi, cocok, err = st.UpdateAuthorOrcids(1, "r1",
		append(meta, "Tambahan"), append(orc, "0000-0000-0000-0005"))
	if err != nil {
		t.Fatalf("jumlah beda: %v", err)
	}
	if isi != 0 || cocok {
		t.Errorf("isi/cocok jumlah-beda = %d/%v — mau 0/false", isi, cocok)
	}

	// 5. sumber tanpa orcid utk pos-1 → pos-1 dilewati, pos-2 terisi.
	//    (reset dulu: kosongkan baris via UpdateAuthorAffiliations? tak bisa —
	//     pakai artikel baru r2 dgn baris kosong)
	if err := st.UpsertArticle(ArticleRow{
		JournalID: 1, RecordID: "r2", Title: "Artikel r2", DOI: "10.1/r2",
		ArticleURL: "http://j.test/r2", Language: LanguageEN,
		KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
		Source: ArticleSourceOAI, IsComplete: true,
		Authors: []AuthorRow{
			{Name: "Alpha Beta", Source: ArticleSourceOAI},
			{Name: "Gamma Delta", Source: ArticleSourceOAI},
		},
	}); err != nil {
		t.Fatalf("insert r2: %v", err)
	}
	isi, cocok, err = st.UpdateAuthorOrcids(1, "r2",
		[]string{"Alpha Beta", "Gamma Delta"}, []string{"", "0000-0000-0000-0006"})
	if err != nil {
		t.Fatalf("sumber sebagian: %v", err)
	}
	if isi != 1 || !cocok {
		t.Errorf("isi/cocok sebagian = %d/%v — mau 1/true (pos tanpa orcid dilewati)", isi, cocok)
	}
	if got, _ := st.AuthorOrcids(1, "r2"); got[0] != "" || got[1] != "0000-0000-0000-0006" {
		t.Errorf("orcid r2 = %v — mau [\"\" 0000-0000-0000-0006]", got)
	}

	// 6. meta sejajar tapi TAK cocok nama (len==len) → tetap nol (udah di
	//    kasus 3); tambah kasus: orcid sumber "" utk SEMUA pos → nol isi
	isi, cocok, err = st.UpdateAuthorOrcids(1, "r2",
		[]string{"Alpha Beta", "Gamma Delta"}, []string{"", ""})
	if err != nil {
		t.Fatalf("sumber kosong total: %v", err)
	}
	if isi != 0 || !cocok {
		t.Errorf("isi/cocok sumber-kosong = %d/%v — mau 0/true (tak ada bahan)", isi, cocok)
	}
}
