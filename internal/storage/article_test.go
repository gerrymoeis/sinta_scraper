package storage

import (
	"database/sql"
	"path/filepath"
	"sinta-scraper/internal/sinta"
	"testing"
)

func seedArticleJournal(t *testing.T, st *Store, id int) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: id, Name: "Jurnal A", SintaRank: 1, SourcePage: 1}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
}

func fullArticleRow(jid int64) ArticleRow {
	return ArticleRow{
		JournalID: jid, RecordID: "oai:jurnalku:123",
		VolumeNo: 12, IssueNo: 1, Year: 2025,
		Title: "Judul Artikel", DOI: "10.1234/abc",
		ArticleURL:    "https://j.test/index.php/j/article/view/123",
		AbstractID:    "Abstrak dalam Bahasa Indonesia.",
		AbstractEN:    "Abstract in English.",
		Language:      LanguageMixed,
		KeywordsJSON:  `[{"kw":"stunting","src":"author","lang":"id"}]`,
		LicenseStatus: LicenseOpen, LicenseURL: "https://creativecommons.org/licenses/by/4.0/",
		OAStatus: OAFree, LicenseType: "CC BY 4.0", // C7: atribut terpisah
		Source: ArticleSourceOAI, IsComplete: true,
		Provenance: `{"oai":"ok"}`,
	}
}

// TestUpsertArticle — insert valid + guard whitelist/JSON + idempotent rerun.
func TestUpsertArticle(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "art.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	row := fullArticleRow(1)
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	// Rerun idempotent — 1 baris, nilai terbaru.
	row.AbstractID = "Abstrak revisi."
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	got, err := st.Articles(1)
	if err != nil || len(got) != 1 {
		t.Fatalf("Articles = %d baris err=%v — mau 1", len(got), err)
	}
	a := got[0]
	if a.AbstractID != "Abstrak revisi." || a.Language != LanguageMixed ||
		a.LicenseStatus != LicenseOpen || !a.IsComplete {
		t.Errorf("isi baris = %+v — mau ter-update penuh", a)
	}
	if a.OAStatus != OAFree || a.LicenseType != "CC BY 4.0" {
		t.Errorf("atribut C7 = %q/%q — mau free/CC BY 4.0 (roundtrip)", a.OAStatus, a.LicenseType)
	}
	if a.VolumeNo != 12 || a.Year != 2025 || a.DOI != "10.1234/abc" {
		t.Errorf("vol/year/doi = %d/%d/%q — mau 12/2025/10.1234/abc", a.VolumeNo, a.Year, a.DOI)
	}

	// Guard: 4 kelas lisensi.
	bad := fullArticleRow(1)
	bad.RecordID = "rec2"
	bad.LicenseStatus = "free"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("license_status 'free' harusnya DITOLAK (di luar 4 kelas)")
	}
	// Guard: language.
	bad.LicenseStatus = LicenseUnknown
	bad.Language = "de"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("language 'de' harusnya DITOLAK")
	}
	// Guard: keywords JSON.
	bad.Language = LanguageID
	bad.KeywordsJSON = "bukan-json"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("keywords bukan JSON harusnya DITOLAK")
	}
	// Guard C7: oa_status & license_type di luar whitelist DITOLAK (D1);
	// atribut kosong "" → default jujur "unknown" (pemanggil lama).
	bad.KeywordsJSON = "[]"
	bad.OAStatus = "gratis"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("oa_status 'gratis' harusnya DITOLAK (whitelist free|paid|restricted|unknown)")
	}
	bad.OAStatus = OARestricted
	bad.LicenseType = "CC BY-XYZ"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("license_type 'CC BY-XYZ' harusnya DITOLAK (whitelist CC-kanonik|ARR|unknown)")
	}
	bad.OAStatus, bad.LicenseType = "", ""
	if err := st.UpsertArticle(bad); err != nil {
		t.Errorf("atribut kosong harus default unknown: %v", err)
	}
	// Source whitelist (C3b opsi A — approve 27 Okt): oai|crossref|doaj|
	// landing sah; nilai di luar whitelist tetap ditolak.
	bad.KeywordsJSON = "[]"
	bad.Source = "crossref"
	if err := st.UpsertArticle(bad); err != nil {
		t.Errorf("source 'crossref' harusnya DITERIMA (C3b API-merge sbg primer): %v", err)
	}
	bad.RecordID = "rec2b"
	bad.Source = "doaj"
	if err := st.UpsertArticle(bad); err != nil {
		t.Errorf("source 'doaj' harusnya DITERIMA (C3b fallback kedua): %v", err)
	}
	bad.RecordID = "rec2c"
	bad.Source = "scraping"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("source 'scraping' harusnya DITOLAK (whitelist oai|crossref|doaj|landing)")
	}
	// Default JSON: "" → "[]" utk author-kosong.
	ok := fullArticleRow(1)
	ok.RecordID = "rec3"
	ok.KeywordsJSON = ""
	if err := st.UpsertArticle(ok); err != nil {
		t.Fatalf("keywords kosong harus default []: %v", err)
	}
	total, complete, err := st.CountArticles(1)
	if err != nil || total != 4 || complete != 4 {
		t.Errorf("CountArticles = %d/%d err=%v — mau 4/4 (rec1 + crossref + doaj + rec3)", total, complete, err)
	}
}

// TestUpdateArticleKeywords — pass 2 tulis keywords + guard & rec-hilang.
func TestUpdateArticleKeywords(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "art2.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 5)

	row := fullArticleRow(5)
	row.KeywordsJSON = "[]"
	row.IsComplete = false
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	kw := `[{"kw":"gizi balita","src":"tfidf","lang":"id"}]`
	if err := st.UpdateArticleKeywords(5, "oai:jurnalku:123", kw, `{"idf":"v1"}`); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ := st.Articles(5)
	if len(got) != 1 || got[0].KeywordsJSON != kw {
		t.Errorf("keywords = %q — mau hasil pass-2", got[0].KeywordsJSON)
	}
	if err := st.UpdateArticleKeywords(5, "tidak-ada", kw, "{}"); err == nil {
		t.Error("rec tidak-ada harusnya error")
	}
	if err := st.UpdateArticleKeywords(5, "oai:jurnalku:123", "rusak", "{}"); err == nil {
		t.Error("keywords rusak harusnya DITOLAK")
	}
}

// TestUpdateArticleAbstract — A5 backfill (doc 47 §7): isi abstrak HANYA
// bila kedua kolom masih NULL (guard di WHERE — tak pernah menimpa data
// sumber; rerun idempoten) + guard tepat SATU kolom terisi.
func TestUpdateArticleAbstract(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "abs.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	row := fullArticleRow(1)
	row.AbstractID, row.AbstractEN = "", "" // kandidat backfill: kedua NULL
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// 1. isi kolom en → 1 baris kena.
	n, err := st.UpdateArticleAbstract(1, "", "This study presents a novel method for lattice design.")
	if err != nil || n != 1 {
		t.Fatalf("fill en = %d/%v — mau 1 baris tanpa error", n, err)
	}
	got, _ := st.Articles(1)
	if len(got) != 1 || got[0].AbstractEN == "" || got[0].AbstractID != "" {
		t.Fatalf("isi baris = %+v — mau abstract_en terisi, abstract_id tetap NULL", got)
	}

	// 2. rerun (baris sudah terisi) → 0 baris, nilai LAMA tak tertimpa.
	n, err = st.UpdateArticleAbstract(1, "Abstrak lama yang tak boleh ditimpa.", "")
	if err != nil || n != 0 {
		t.Errorf("rerun = %d/%v — mau 0 baris (guard NULL, idempoten)", n, err)
	}
	got, _ = st.Articles(1)
	if got[0].AbstractEN != "This study presents a novel method for lattice design." {
		t.Errorf("abstract_en = %q — tak boleh tertimpa", got[0].AbstractEN)
	}

	// 3. guard: nol kolom / dua kolom → DITOLAK sebelum menyentuh DB.
	if _, err := st.UpdateArticleAbstract(1, "", ""); err == nil {
		t.Error("dua kolom kosong harusnya DITOLAK")
	}
	if _, err := st.UpdateArticleAbstract(1, "id", "en"); err == nil {
		t.Error("dua kolom terisi harusnya DITOLAK")
	}

	// 4. id tak ada → 0 baris, bukan error (jujur — caller menghitung).
	if n, err := st.UpdateArticleAbstract(9999, "", "teks"); err != nil || n != 0 {
		t.Errorf("id hilang = %d/%v — mau 0 baris tanpa error", n, err)
	}
}

// TestMigrasiKolomAtributC7 — db "lama" (sebelum C7, tanpa 2 kolom atribut)
// → Open menambahkannya lewat ALTER dgn DEFAULT 'unknown' (jujur utk baris
// lama), Open ulang idempoten (doc 43 §6.x.8 tahap D1).
func TestMigrasiKolomAtributC7(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c7attr.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	kolomAda := func(st *Store) (oa, lt bool) {
		t.Helper()
		for _, c := range []struct {
			nama string
			*bool
		}{
			{"oa_status", &oa},
			{"license_type", &lt},
		} {
			var n int
			if err := st.db.QueryRow(
				`SELECT COUNT(*) FROM pragma_table_info('articles') WHERE name = ?`,
				c.nama,
			).Scan(&n); err != nil {
				t.Fatalf("cek kolom %s: %v", c.nama, err)
			}
			*c.bool = n > 0
		}
		return oa, lt
	}
	if oa, lt := kolomAda(st); !oa || !lt {
		t.Fatalf("db baru harus sudah punya kolom C7: oa=%v lt=%v", oa, lt)
	}
	// baris lama → simulasi db pra-C7: jatuhkan kedua kolom
	seedArticleJournal(t, st, 1)
	if err := st.UpsertArticle(fullArticleRow(1)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, col := range []string{"oa_status", "license_type"} {
		if _, err := st.db.Exec(`ALTER TABLE articles DROP COLUMN ` + col); err != nil {
			t.Fatalf("drop %s: %v", col, err)
		}
	}
	if oa, lt := kolomAda(st); oa || lt {
		t.Fatal("drop kolom gagal")
	}
	st.Close()

	// Open kedua (migrasi): kolom kembali + baris lama default 'unknown'
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi C7): %v", err)
	}
	defer st2.Close()
	if oa, lt := kolomAda(st2); !oa || !lt {
		t.Fatalf("ALTER C7 tidak menambah kolom: oa=%v lt=%v", oa, lt)
	}
	got, err := st2.Articles(1)
	if err != nil || len(got) != 1 {
		t.Fatalf("Articles = %d err=%v — mau 1", len(got), err)
	}
	if got[0].OAStatus != OAUnknown || got[0].LicenseType != LicenseTypeUnknown {
		t.Errorf("baris pra-C7 = %q/%q — mau default unknown/unknown", got[0].OAStatus, got[0].LicenseType)
	}
	// rerun Open = idempoten (tanpa error, kolom tetap)
	st2.Close()
	if st3, err := Open(path); err != nil {
		t.Fatalf("Open ketiga (idempoten): %v", err)
	} else {
		st3.Close()
	}
}

// TestAllArticles — urut (journal, record) deterministik utk pass 2/gold-test.
func TestAllArticles(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "art3.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)
	seedArticleJournal(t, st, 2)

	for _, j := range []int64{1, 2} {
		for _, rid := range []string{"b", "a"} {
			r := fullArticleRow(j)
			r.RecordID = rid
			if err := st.UpsertArticle(r); err != nil {
				t.Fatalf("insert j%d %s: %v", j, rid, err)
			}
		}
	}
	all, err := st.AllArticles()
	if err != nil || len(all) != 4 {
		t.Fatalf("AllArticles = %d err=%v — mau 4", len(all), err)
	}
	want := []struct {
		jid int64
		rid string
	}{{1, "a"}, {1, "b"}, {2, "a"}, {2, "b"}}
	for i, w := range want {
		if all[i].JournalID != w.jid || all[i].RecordID != w.rid {
			t.Errorf("urutan[%d] = j%d/%s — mau j%d/%s", i, all[i].JournalID, all[i].RecordID, w.jid, w.rid)
		}
	}
}

// TestUpsertArticleMetaP1 — P1-1/2/3 (review data C3, approve user 10 Des
// 2026): children article_authors / article_subjects (REPLACE penuh per
// record — rerun tak menumpuk) + kolom citation_count/reference_count
// (NULL = sumber tak menyediakan — jujur; negatif DITOLAK).
func TestUpsertArticleMetaP1(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 1)

	row := fullArticleRow(1)
	cc, rc := int64(7), int64(42)
	row.CitationCount, row.ReferenceCount = &cc, &rc
	row.Authors = []AuthorRow{
		{Name: "Budi Santoso", Source: ArticleSourceOAI},
		{Name: "Siti Aminah", Source: ArticleSourceOAI},
		{Name: "Vynna Indriyana", Source: ArticleSourceCrossref},
	}
	row.Subjects = []SubjectRow{
		{Subject: "Public Health", Source: ArticleSourceCrossref},
		{Subject: "Kesehatan Masyarakat", Source: ArticleSourceOAI},
	}
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert dgn meta P1: %v", err)
	}

	// counts roundtrip (Articles() belum baca kolom ini — query langsung).
	var cg, rg sql.NullInt64
	if err := st.db.QueryRow(
		`SELECT citation_count, reference_count FROM articles
		 WHERE journal_id = 1 AND record_id = ?`, row.RecordID,
	).Scan(&cg, &rg); err != nil {
		t.Fatalf("baca counts: %v", err)
	}
	if !cg.Valid || cg.Int64 != 7 || !rg.Valid || rg.Int64 != 42 {
		t.Errorf("counts = %v/%v — mau 7/42", cg, rg)
	}

	// authors: 3 baris — pos per source (oai 1..2 · crossref 1).
	type auth struct {
		pos  int
		name string
		src  string
	}
	var got []auth
	rows, err := st.db.Query(
		`SELECT pos, name, source FROM article_authors
		 WHERE journal_id = 1 AND record_id = ? ORDER BY source, pos`, row.RecordID)
	if err != nil {
		t.Fatalf("query authors: %v", err)
	}
	for rows.Next() {
		var a auth
		if err := rows.Scan(&a.pos, &a.name, &a.src); err != nil {
			rows.Close()
			t.Fatalf("scan author: %v", err)
		}
		got = append(got, a)
	}
	rows.Close()
	wantAuth := []auth{
		{1, "Vynna Indriyana", ArticleSourceCrossref},
		{1, "Budi Santoso", ArticleSourceOAI},
		{2, "Siti Aminah", ArticleSourceOAI},
	}
	if len(got) != len(wantAuth) {
		t.Fatalf("authors = %d baris — mau %d (%+v)", len(got), len(wantAuth), got)
	}
	for i, w := range wantAuth {
		if got[i] != w {
			t.Errorf("author[%d] = %+v — mau %+v", i, got[i], w)
		}
	}

	// subjects: 2 baris (PK cegah dup per source).
	var nSubj int
	if err := st.db.QueryRow(
		`SELECT COUNT(*) FROM article_subjects WHERE journal_id = 1 AND record_id = ?`,
		row.RecordID).Scan(&nSubj); err != nil {
		t.Fatalf("query subjects: %v", err)
	}
	if nSubj != 2 {
		t.Errorf("subjects = %d — mau 2", nSubj)
	}

	// Rerun dgn meta lebih pendek/kosong → REPLACE penuh (tak menumpuk) +
	// counts NULL (sumber tak menyediakan — jujur).
	row.Authors = []AuthorRow{{Name: "Satu Saja", Source: ArticleSourceOAI}}
	row.Subjects = nil
	row.CitationCount, row.ReferenceCount = nil, nil
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("rerun meta: %v", err)
	}
	var nAuth int
	if err := st.db.QueryRow(
		`SELECT COUNT(*) FROM article_authors WHERE journal_id = 1 AND record_id = ?`,
		row.RecordID).Scan(&nAuth); err != nil {
		t.Fatalf("query authors rerun: %v", err)
	}
	if nAuth != 1 {
		t.Errorf("authors rerun = %d — mau 1 (replace penuh)", nAuth)
	}
	if err := st.db.QueryRow(
		`SELECT COUNT(*) FROM article_subjects WHERE journal_id = 1 AND record_id = ?`,
		row.RecordID).Scan(&nSubj); err != nil {
		t.Fatalf("query subjects rerun: %v", err)
	}
	if nSubj != 0 {
		t.Errorf("subjects rerun = %d — mau 0 (nil → hapus)", nSubj)
	}
	if err := st.db.QueryRow(
		`SELECT citation_count, reference_count FROM articles
		 WHERE journal_id = 1 AND record_id = ?`, row.RecordID,
	).Scan(&cg, &rg); err != nil {
		t.Fatalf("baca counts rerun: %v", err)
	}
	if cg.Valid || rg.Valid {
		t.Errorf("counts rerun = %v/%v — mau NULL/NULL", cg, rg)
	}

	// Guard: source child di luar whitelist DITOLAK.
	bad := fullArticleRow(1)
	bad.RecordID = "rec-bad"
	bad.Authors = []AuthorRow{{Name: "X", Source: "scraping"}}
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("author source 'scraping' harusnya DITOLAK (whitelist oai|crossref|doaj|landing)")
	}
	// Guard: counts negatif DITOLAK.
	neg := int64(-1)
	bad.Authors = nil
	bad.CitationCount = &neg
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("citation_count -1 harusnya DITOLAK")
	}
}

// TestMigrasiMetaP1 — db "lama" (sebelum P1, tanpa kolom counts & tanpa 2
// tabel children) → Open menambahkannya (ALTER idempoten + CREATE IF NOT
// EXISTS); baris lama counts = NULL jujur; children tetap utuh.
func TestMigrasiMetaP1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p1meta.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	metaAda := func(st *Store) (cc, rc, at, stj bool) {
		t.Helper()
		var n int
		for _, c := range []struct {
			tabel, kolom string
			*bool
		}{
			{"articles", "citation_count", &cc},
			{"articles", "reference_count", &rc},
			{"article_authors", "", &at},
			{"article_subjects", "", &stj},
		} {
			var err error
			if c.kolom == "" {
				err = st.db.QueryRow(
					`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`,
					c.tabel).Scan(&n)
			} else {
				err = st.db.QueryRow(
					`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`,
					c.tabel, c.kolom).Scan(&n)
			}
			if err != nil {
				t.Fatalf("cek %s.%s: %v", c.tabel, c.kolom, err)
			}
			*c.bool = n > 0
		}
		return cc, rc, at, stj
	}
	if cc, rc, at, stj := metaAda(st); !cc || !rc || !at || !stj {
		t.Fatalf("db baru harus sudah punya meta P1: cc=%v rc=%v authors=%v subjects=%v", cc, rc, at, stj)
	}
	// Simulasi db pra-P1: buang 2 kolom counts (tabel children tak ada di db
	// lama — CREATE IF NOT EXISTS di skrip schema yang menambahkannya).
	seedArticleJournal(t, st, 1)
	row := fullArticleRow(1)
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, col := range []string{"citation_count", "reference_count"} {
		if _, err := st.db.Exec(`ALTER TABLE articles DROP COLUMN ` + col); err != nil {
			t.Fatalf("drop %s: %v", col, err)
		}
	}
	if _, err := st.db.Exec(`DROP TABLE article_authors`); err != nil {
		t.Fatalf("drop article_authors: %v", err)
	}
	if _, err := st.db.Exec(`DROP TABLE article_subjects`); err != nil {
		t.Fatalf("drop article_subjects: %v", err)
	}
	st.Close()

	// Open kedua (migrasi P1): kolom + tabel kembali; baris lama NULL jujur.
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open kedua (migrasi P1): %v", err)
	}
	defer st2.Close()
	if cc, rc, at, stj := metaAda(st2); !cc || !rc || !at || !stj {
		t.Fatalf("migrasi P1 gagal: cc=%v rc=%v authors=%v subjects=%v", cc, rc, at, stj)
	}
	var cg, rg sql.NullInt64
	if err := st2.db.QueryRow(
		`SELECT citation_count, reference_count FROM articles
		 WHERE journal_id = 1 AND record_id = ?`, row.RecordID).Scan(&cg, &rg); err != nil {
		t.Fatalf("baca baris lama: %v", err)
	}
	if cg.Valid || rg.Valid {
		t.Errorf("baris pra-P1 = %v/%v — mau NULL/NULL jujur", cg, rg)
	}
	// Idempoten: Open ketiga tanpa error.
	st2.Close()
	if st3, err := Open(path); err != nil {
		t.Errorf("Open ketiga (idempoten): %v", err)
	} else {
		st3.Close()
	}
}

// TestCorpusTargetsFallbackOJSURL — G17b (28 Okt): Canonical fallback ke
// journals.ojs_url bila source_profile kosong (kasus j688 IJEEI/j696 IJASEIT
// — enrichment garuda tanpa baris profile, tapi stage sinta MENYIMPAN
// ojs_url). Profil menang bila ada (NULLIF kedua lapis → kebal string ”).
func TestCorpusTargetsFallbackOJSURL(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "tgt.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	// j10 TANPA profile + ojs_url terisi → fallback aktif.
	// j11 profile ADA + ojs_url juga ada → profil menang.
	// j12 profile ada tapi canonical='' (string kosong, bukan NULL) → ojs_url menang.
	if _, err := st.UpsertJournals([]sinta.Journal{
		{ID: 10, Name: "Tanpa Profil", SintaRank: 1, SourcePage: 1, OJSURL: "https://ojs.tanpaprofil.test/index.php/tp"},
		{ID: 11, Name: "Profil Menang", SintaRank: 1, SourcePage: 1, OJSURL: "https://ojs.lama.test/x"},
		{ID: 12, Name: "Profil Kosong", SintaRank: 1, SourcePage: 1, OJSURL: "https://ojs.profilkosong.test/index.php/pk"},
	}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, p := range []SourceProfile{
		{JournalID: 11, Platform: "ojs", Evidence: "marker", CanonicalURL: "https://baru.test/ny"},
		{JournalID: 12, Platform: "ojs", Evidence: "marker", CanonicalURL: ""},
	} {
		if err := st.UpsertSourceProfile(p); err != nil {
			t.Fatalf("UpsertSourceProfile j%d: %v", p.JournalID, err)
		}
	}
	tgts, err := st.CorpusTargets([]int{1})
	if err != nil {
		t.Fatalf("CorpusTargets: %v", err)
	}
	want := map[int64]string{
		10: "https://ojs.tanpaprofil.test/index.php/tp",
		11: "https://baru.test/ny",
		12: "https://ojs.profilkosong.test/index.php/pk",
	}
	if len(tgts) != 3 {
		t.Fatalf("target = %d — mau 3", len(tgts))
	}
	for _, tg := range tgts {
		if tg.Canonical != want[tg.ID] {
			t.Errorf("j%d Canonical = %q — mau %q", tg.ID, tg.Canonical, want[tg.ID])
		}
	}
}
