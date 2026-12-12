package corpus

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ── Fixture teks (panjang nyata — ambang aturan A5) ──────────────────

const (
	absENFix = "This study presents the design and development of a stress-dependent geometry-gradient lattice spur gear designed for multi-material additive manufacturing. The gear design combines 316 Stainless Steel and Ti-6Al alloy with graded lattice structures validated by finite element analysis under cyclic loading. Results show significant weight reduction while maintaining structural integrity."
	absIDFix = "Penelitian ini menganalisis hubungan antara asupan gizi dengan kejadian stunting pada balita di kabupaten X. Data survei lapangan digunakan untuk mengukur hasil penelitian dan menunjukkan bahwa intervensi gizi memberikan dampak yang signifikan dalam penurunan kasus stunting pada balita di wilayah tersebut secara menyeluruh."
	// sloganSitus = fakta probe j688 11 Des 2026 (meta description halaman
	// arsip IJEEI — 155 char, BUKAN abstrak) — wajib tertolak ambang R3.
	sloganSitus = "International Journal on Electrical Engineering and Informatics is a quarterly publication peer reviewed journal in electrical engineering and informatics."
	// gibberishFix = kandidat lolos R3 tapi ratio bahasa = unknown (nol kata
	// umum id/en) → stage wajib MELEPAS (jujur), bukan mengisi.
	gibberishFix = "Qzxv wplm ftrk bnvh qzpx lrmw tkbd vnsj qzpl wmfx bnht rtkv plmw qxzn vbhk ftlq wnmx zpqv bnhk tlqz xmwp vnkh btqz pxwn khvt bqzp nxwm vhkt bqzn pxwv nhkt bqzp nxwh vtqz pxnv hkbq zpnx whvt bqzp nxwh."
)

// page = kerangka halaman uji (title + isi body).
func page(title, body string) string {
	return `<!DOCTYPE html><html><head><title>` + title + `</title>` + body + `</head><body></body></html>`
}

// ── Test ekstraktor (aturan R1→R2→R3) ───────────────────────────────

func TestExtractLandingAbstract(t *testing.T) {
	cases := []struct {
		nama  string
		body  string
		judul string // judul artikel di DB (input gerbang identitas)
		mau   string // "" = tak ada kandidat lolos
		src   string
	}{
		{
			nama: "R1 citation_abstract menang atas description",
			body: page("Stress Gear Design - Jurnal Teknik",
				`<meta name="citation_abstract" content="`+absENFix+`">`+
					`<meta name="description" content="`+absIDFix+`">`),
			judul: "Stress Gear Design", mau: absENFix, src: "citation_abstract",
		},
		{
			nama:  "R1 citation_abstract pendek (<150) ditolak — tanpa sumber lain → kosong",
			body:  page("X", `<meta name="citation_abstract" content="Editorial note for this issue.">`),
			judul: "X", mau: "",
		},
		{
			nama: "R2 DOM OJS3 (class abstract + label heading) — label dibuang",
			body: page("Analisis Gizi - Jurnal Gizi",
				`<div class="item abstract"><h2>Abstract</h2><p>`+absIDFix+`</p></div>`),
			judul: "Analisis Gizi", mau: absIDFix, src: "dom_abstract",
		},
		{
			// Fakta jpi 9752 (uji live 12 Des): <div class="article-abstract">
			// berisi abstrak penuh — token PERSIS "abstract" tak match
			// "article-abstract" → R2 melewatkan kandidat valid.
			nama: "R2 DOM class article-abstract (fakta jpi 9752) → tertangkap",
			body: page("Islamic Religious Learning for Muallaf at Pesantren - Jurnal Pendidikan Islam",
				`<div class="article-abstract"><p>`+absENFix+`</p></div>`),
			judul: "Islamic Religious Learning for Muallaf at Pesantren",
			mau:   absENFix, src: "dom_abstract",
		},
		{
			// Fakta jpi 9752: meta description berakhir ".Â<NSBP>" — mojibake
			// double-encoding (byte UTF-8 NBSP pernah di-decode Latin-1) →
			// gerbang akhirKalimat menolak walau 3 syarat R3 lain terpenuhi.
			nama: "R3 description ujung mojibake Â+NBSP (fakta jpi 9752) → lolos",
			body: page("Islamic Religious Learning for Muallaf at Pesantren - Jurnal Pendidikan Islam",
				`<meta name="description" content="`+absENFix+"Â "+`">`),
			judul: "Islamic Religious Learning for Muallaf at Pesantren",
			mau:   absENFix, src: "meta_description",
		},
		{
			nama: "R2 DOM heading-only (kasus ijtech) → ditolak, R3 description menyelamatkan",
			body: page("Stress Gear Design - International Journal of Technology",
				`<div class="section-title" id="abstract">Abstract</div>`+
					`<meta name="description" content="`+absENFix+`">`),
			judul: "Stress Gear Design", mau: absENFix, src: "meta_description",
		},
		{
			nama: "R3 slogan situs 155 char (fakta j688) → tolak ambang 200",
			body: page("Stress Gear Design - IJEEI",
				`<meta name="description" content="`+sloganSitus+`">`),
			judul: "Stress Gear Design", mau: "",
		},
		{
			nama: "R3 halaman ARSIP (judul beda) → tolak gerbang identitas walau panjang",
			body: page("Archives - IJEEI",
				`<meta name="description" content="All published issues and archives of the International Journal on Electrical Engineering and Informatics are collected here for free public access to every reader who wants to download the full collection of our quarterly peer reviewed publications.">`),
			judul: "Stress Gear Design", mau: "",
		},
		{
			nama: "R3 description terpotong (berakhir ...) → tolak (rawan truncate)",
			body: page("Stress Gear Design - Jurnal Teknik",
				`<meta name="description" content="`+absENFix[:len(absENFix)-1]+` ...">`),
			judul: "Stress Gear Design", mau: "",
		},
		{
			nama: "og:description DIABAIKAN (rawan truncate OJS3) — tanpa sumber lain → kosong",
			body: page("Stress Gear Design - Jurnal Teknik",
				`<meta property="og:description" content="`+absENFix+`">`),
			judul: "Stress Gear Design", mau: "",
		},
		{
			nama:  "halaman tanpa apa pun → kosong",
			body:  page("Halaman Biasa", `<p>konten</p>`),
			judul: "X", mau: "",
		},
	}
	for _, c := range cases {
		t.Run(c.nama, func(t *testing.T) {
			got, src := extractLandingAbstract([]byte(c.body), c.judul)
			if got != c.mau {
				t.Errorf("teks = %q — mau %q", truncate(got, 60), truncate(c.mau, 60))
			}
			if src != c.src {
				t.Errorf("src = %q — mau %q", src, c.src)
			}
		})
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ── Test meta incremental P2-10/12 (opsi A, approve user 12 Des 2026) ──

// parsePage = kerangka halaman → doc (pola html.Parse ekstraktor).
func parsePage(t *testing.T, body string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatalf("html.Parse: %v", err)
	}
	return doc
}

func TestExtractLandingPagesDanAuthorMeta(t *testing.T) {
	// Halaman OJS3: halaman + 2 penulis berpasangan institution.
	doc := parsePage(t, page("X - Jurnal",
		`<meta name="citation_firstpage" content="309">`+
			`<meta name="citation_lastpage" content="333">`+
			`<meta name="citation_author" content="Dr. Alpha">`+
			`<meta name="citation_author_institution" content="Univ A">`+
			`<meta name="citation_author" content="Beta Gamma">`+
			`<meta name="citation_author_institution" content="Inst B">`))
	if first, last := extractLandingPages(doc); first != "309" || last != "333" {
		t.Errorf("pages = %q/%q — mau 309/333", first, last)
	}
	names, insts := extractAuthorMeta(doc)
	if len(names) != 2 || names[0] != "Dr. Alpha" || names[1] != "Beta Gamma" {
		t.Errorf("names = %v — mau [Dr. Alpha Beta Gamma]", names)
	}
	if len(insts) != 2 || insts[0] != "Univ A" || insts[1] != "Inst B" {
		t.Errorf("insts = %v — mau [Univ A Inst B]", insts)
	}

	// Tanpa meta apa pun → kosong (jujur — caller tak menulis).
	doc2 := parsePage(t, page("Kosong", `<p>konten</p>`))
	if first, last := extractLandingPages(doc2); first != "" || last != "" {
		t.Errorf("pages kosong = %q/%q — mau dua kosong", first, last)
	}
	if names, insts := extractAuthorMeta(doc2); len(names) != 0 || len(insts) != 0 {
		t.Errorf("meta kosong = %v/%v — mau dua kosong", names, insts)
	}

	// Penulis ke-2 tanpa institution (OJS bisa tak mencetak) → insts
	// lebih pendek — VERIFIKASI jumlah = tugas storage (bukan tebakan di sini).
	doc3 := parsePage(t, page("Sebagian - Jurnal",
		`<meta name="citation_author" content="Dr. Alpha">`+
			`<meta name="citation_author_institution" content="Univ A">`+
			`<meta name="citation_author" content="Beta Gamma">`))
	if _, insts := extractAuthorMeta(doc3); len(insts) != 1 {
		t.Errorf("insts sebagian = %v — mau 1 (yang tercetak saja)", insts)
	}
}

// TestRunAbstractBackfillSimpanMetaLanding — e2e incremental: meta halaman
// + afiliasi TERSIMPAN walau abstrak kosong (jalur simpan = sebelum return
// kosong), nol GET tambahan (body dari GET yang memang terjadi).
func TestRunAbstractBackfillSimpanMetaLanding(t *testing.T) {
	st := seedBackfillDB(t)
	// a1 diberi 2 penulis (REPLACE children — target akuntansi tak berubah).
	if err := st.UpsertArticle(storage.ArticleRow{
		JournalID: 1, RecordID: "a1", Title: "Stress Gear Design",
		ArticleURL: "https://j.test/abs1", Language: LanguageUnknown,
		KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
		Source: storage.ArticleSourceCrossref, IsComplete: true,
		Authors: []storage.AuthorRow{
			{Name: "Dr. Alpha", Source: storage.ArticleSourceCrossref},
			{Name: "Beta Gamma", Source: storage.ArticleSourceCrossref},
		},
	}); err != nil {
		t.Fatalf("upsert a1 + authors: %v", err)
	}

	g := &mockGetter{}
	g.set("https://j.test/abs1",
		page("Stress Gear Design - Jurnal Teknik",
			`<meta name="citation_abstract" content="`+absENFix+`">`+
				`<meta name="citation_firstpage" content="309">`+
				`<meta name="citation_lastpage" content="333">`+
				`<meta name="citation_author" content="Dr. Alpha">`+
				`<meta name="citation_author_institution" content="Univ A">`+
				`<meta name="citation_author" content="Beta Gamma">`+
				`<meta name="citation_author_institution" content="Inst B">`), 200)
	// a3: abstrak KOSONG tapi punya halaman → meta tetap terisi.
	g.set("https://j.test/abs3",
		page("Artikel Tanpa Abstrak - Jurnal",
			`<p>tanpa abstrak di mana pun</p><meta name="citation_firstpage" content="77">`), 200)
	// abs2/abs4/abs5 tak di-set → 404 (tak ada body → tak ada meta).

	cfg := StageConfig{Client: &syncGetter{g: g}, RetryDelay: 0, Workers: 2}
	rep, err := RunAbstractBackfill(st, cfg)
	if err != nil {
		t.Fatalf("RunAbstractBackfill: %v", err)
	}
	// Akuntansi tetap SAMA seperti pola e2e (meta = sampingan, nol gangguan).
	if rep.Filled != 1 || rep.Kosong != 1 || rep.NotFound != 3 {
		t.Errorf("filled/kosong/notfound = %d/%d/%d — mau 1/1/3", rep.Filled, rep.Kosong, rep.NotFound)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s) — mau true (meta tak boleh mengubah akuntansi)", rep.VerifyMsg)
	}

	// a1: halaman + afiliasi terisi.
	if first, last, err := st.ArticlePages(1, "a1"); err != nil || first != "309" || last != "333" {
		t.Errorf("a1 pages = %q/%q err=%v — mau 309/333", first, last, err)
	}
	aff, err := st.AuthorAffiliations(1, "a1")
	if err != nil || len(aff) != 2 || aff[0] != "Univ A" || aff[1] != "Inst B" {
		t.Errorf("a1 aff = %v err=%v — mau [Univ A Inst B]", aff, err)
	}
	// a3: halaman terisi WALAU abstrak tetap kosong (bukti urutan simpan).
	if first, _, err := st.ArticlePages(1, "a3"); err != nil || first != "77" {
		t.Errorf("a3 page_first = %q err=%v — mau 77 (walau abstrak kosong)", first, err)
	}
}

// ── Test stage e2e ───────────────────────────────────────────────────

// seedBackfillDB = 7 artikel jurnal 1: 5 kandidat (a1 fill-en · a2 fill-id ·
// a3 kosong · a4 notfound · a5 lang-unknown) + 2 YANG TAK BOLEH disentuh
// (a6 source=oai — dikecualikan target · a7 sudah ber-abstrak).
func seedBackfillDB(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: 1, Name: "Jurnal Uji", SintaRank: 1, SourcePage: 1}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	arts := []storage.ArticleRow{
		{JournalID: 1, RecordID: "a1", Title: "Stress Gear Design",
			ArticleURL: "https://j.test/abs1", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a2", Title: "Analisis Gizi Balita",
			ArticleURL: "https://j.test/abs2", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a3", Title: "Artikel Tanpa Abstrak",
			ArticleURL: "https://j.test/abs3", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a4", Title: "Artikel URL Mati",
			ArticleURL: "https://j.test/abs4", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a5", Title: "Artikel Bahasa Aneh",
			ArticleURL: "https://j.test/abs5", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		// a6: source=oai → TAK masuk target (A1: sumber kosong/non-artikel).
		{JournalID: 1, RecordID: "a6", Title: "Artikel Sumber OAI",
			ArticleURL: "https://j.test/abs6", Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		// a7: sudah ber-abstrak → TAK masuk target (tak boleh ditimpa).
		{JournalID: 1, RecordID: "a7", Title: "Artikel Sudah Lengkap",
			ArticleURL: "https://j.test/abs7", AbstractEN: "Existing abstract.",
			Language: LanguageEN, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
	}
	for _, a := range arts {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %s: %v", a.RecordID, err)
		}
	}
	return st
}

// TestRunAbstractBackfill — e2e A5: target filter (oai + sudah-terisi
// dikecualikan) · ekstrak → bahasa → kolom · klasifikasi jujur · verifikasi
// sisa==target-filled · rerun idempoten (target menyusut).
func TestRunAbstractBackfill(t *testing.T) {
	st := seedBackfillDB(t)
	g := &mockGetter{}
	g.set("https://j.test/abs1",
		page("Stress Gear Design - Jurnal Teknik", `<meta name="citation_abstract" content="`+absENFix+`">`), 200)
	g.set("https://j.test/abs2",
		page("Analisis Gizi Balita - Jurnal Gizi", `<meta name="description" content="`+absIDFix+`">`), 200)
	g.set("https://j.test/abs3",
		page("Artikel Tanpa Abstrak - Jurnal", `<p>tanpa abstrak di mana pun</p>`), 200)
	// abs4: tak di-set → mock default 404 (URL mati).
	g.set("https://j.test/abs5",
		page("Artikel Bahasa Aneh - Jurnal", `<meta name="description" content="`+gibberishFix+`">`), 200)

	cfg := StageConfig{Client: &syncGetter{g: g}, RetryDelay: 0, Workers: 2}
	rep, err := RunAbstractBackfill(st, cfg)
	if err != nil {
		t.Fatalf("RunAbstractBackfill: %v", err)
	}
	if rep.Target != 5 {
		t.Errorf("Target = %d — mau 5 (oai + sudah-terisi dikecualikan)", rep.Target)
	}
	if rep.Filled != 2 || rep.Kosong != 1 || rep.NotFound != 1 || rep.LangUnknown != 1 || rep.Gagal != 0 {
		t.Errorf("filled/kosong/notfound/langunknown/gagal = %d/%d/%d/%d/%d — mau 2/1/1/1/0",
			rep.Filled, rep.Kosong, rep.NotFound, rep.LangUnknown, rep.Gagal)
	}
	if rep.GET != 5 {
		t.Errorf("GET = %d — mau 5 (satu per target, tanpa retry)", rep.GET)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s) — mau true", rep.VerifyMsg)
	}

	// Isi DB: kolom benar per bahasa; a6/a7 tak tersentuh.
	got, err := st.Articles(1)
	if err != nil {
		t.Fatalf("Articles: %v", err)
	}
	byRec := map[string]storage.ArticleRow{}
	for _, a := range got {
		byRec[a.RecordID] = a
	}
	if byRec["a1"].AbstractEN != absENFix || byRec["a1"].AbstractID != "" {
		t.Errorf("a1 = id:%q en:%q — mau abstract_en terisi (R1)", byRec["a1"].AbstractID, truncate(byRec["a1"].AbstractEN, 40))
	}
	if byRec["a2"].AbstractID != absIDFix || byRec["a2"].AbstractEN != "" {
		t.Errorf("a2 = id:%q en:%q — mau abstract_id terisi (R3 + bahasa id)", truncate(byRec["a2"].AbstractID, 40), byRec["a2"].AbstractEN)
	}
	if byRec["a6"].AbstractID != "" || byRec["a6"].AbstractEN != "" {
		t.Error("a6 (source=oai) tak boleh disentuh backfill")
	}
	if byRec["a7"].AbstractEN != "Existing abstract." {
		t.Errorf("a7 (sudah terisi) tertimpa: %q", byRec["a7"].AbstractEN)
	}

	// ── Rerun idempoten: target menyusut ke sisa (a3+a4+a5), nol isi baru ──
	rep2, err := RunAbstractBackfill(st, cfg)
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if rep2.Target != 3 || rep2.Filled != 0 || !rep2.Verified {
		t.Errorf("rerun target/filled/verified = %d/%d/%v — mau 3/0/true", rep2.Target, rep2.Filled, rep2.Verified)
	}
}

// TestRunAbstractBackfillGagal — 500 habis retry (RetryDelay=0) → Gagal=1,
// GET jujur 2 percobaan, Verified=false (exit 1 = rerun wajib, pola C3b).
func TestRunAbstractBackfillGagal(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "gagal.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: 1, Name: "Jurnal Uji", SintaRank: 1, SourcePage: 1}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertArticle(storage.ArticleRow{
		JournalID: 1, RecordID: "g1", Title: "Artikel Server Error",
		ArticleURL: "https://j.test/500", Language: LanguageUnknown,
		KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
		Source: storage.ArticleSourceCrossref, IsComplete: true,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	g := &mockGetter{}
	g.set("https://j.test/500", "", 500)

	rep, err := RunAbstractBackfill(st, StageConfig{Client: &syncGetter{g: g}, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rep.Gagal != 1 || rep.Verified {
		t.Errorf("gagal/verified = %d/%v — mau 1/false", rep.Gagal, rep.Verified)
	}
	if n := g.hits["https://j.test/500"]; n != 2 {
		t.Errorf("hits = %d — mau 2 (retry transien pola getRetry)", n)
	}
	if !strings.Contains(rep.VerifyMsg, "gagal=1") {
		t.Errorf("VerifyMsg = %q — harus menyebut gagal=1", rep.VerifyMsg)
	}
}

// TestRunAbstractBackfillSolver403 — C3b-C di A5 (approve user 11 Des 2026):
// 403 CF challenge (fakta probe: Cf-Mitigated: challenge di petita/bnj) →
// SolverMode aktif → solver (tls-client + BrowserSolve) menang → isi; solver
// gagal → Gagal jujur + Verified=false. Jalur normal 200 tetap tanpa solver
// (gate E7g di getRetry — bukan urusan stage ini).
// TestRunAbstractBackfillURLSpasi — fakta j492 11 Des 2026: 85 baris
// article_url ber-prefix "  " (2 spasi) → url.Parse gagal ("first path
// segment … colon") → 85 GET pass-5 GAGAL parse tanpa jaringan. Fix:
// trim di abstractOne SEBELUM getRetry (pertahanan utk data lama — insert
// TOC idempoten tak pernah menimpa URL tersimpan, jadi 85 baris lama wajib
// bisa di-fetch apa adanya).
func TestRunAbstractBackfillURLSpasi(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "spasi.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if _, err := st.UpsertJournals([]sinta.Journal{{ID: 1, Name: "Jurnal Uji", SintaRank: 1, SourcePage: 1}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertArticle(storage.ArticleRow{
		JournalID: 1, RecordID: "sp1", Title: "Artikel URL Berspasi",
		ArticleURL: "  https://j.test/spasi1", Language: LanguageUnknown,
		KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
		Source: storage.ArticleSourceToc, IsComplete: true,
	}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	g := &mockGetter{}
	g.set("https://j.test/spasi1",
		page("Artikel URL Berspasi - Jurnal", `<meta name="citation_abstract" content="`+absENFix+`">`), 200)
	rep, err := RunAbstractBackfill(st, StageConfig{Client: &syncGetter{g: g}, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rep.Filled != 1 || rep.NotFound != 0 || !rep.Verified {
		t.Errorf("filled/notfound/verified = %d/%d/%v — mau 1/0/true (URL di-trim sebelum GET)",
			rep.Filled, rep.NotFound, rep.Verified)
	}
	if n := g.hits["https://j.test/spasi1"]; n != 1 {
		t.Errorf("hits URL bersih = %d — mau 1 (GET memakai URL hasil trim)", n)
	}
	if n := g.hits["  https://j.test/spasi1"]; n != 0 {
		t.Errorf("hits URL berspasi = %d — mau 0 (tak pernah GET membawa spasi)", n)
	}
	got, err := st.Articles(1)
	if err != nil || len(got) != 1 || got[0].AbstractEN != absENFix {
		t.Errorf("DB = %d/en=%q — mau abstrak terisi lewat URL bersih",
			len(got), truncate(got[0].AbstractEN, 40))
	}
}

func TestRunAbstractBackfillSolver403(t *testing.T) {
	seed := func(t *testing.T, url string) *storage.Store {
		t.Helper()
		st, err := storage.Open(filepath.Join(t.TempDir(), "solver403.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { st.Close() })
		if _, err := st.UpsertJournals([]sinta.Journal{{ID: 1, Name: "Jurnal Uji", SintaRank: 1, SourcePage: 1}}); err != nil {
			t.Fatalf("UpsertJournals: %v", err)
		}
		if err := st.UpsertArticle(storage.ArticleRow{
			JournalID: 1, RecordID: "s1", Title: "Stress Gear Design",
			ArticleURL: url, Language: LanguageUnknown,
			KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true,
		}); err != nil {
			t.Fatalf("insert: %v", err)
		}
		return st
	}

	t.Run("403-challenge-solver-menang-terisi", func(t *testing.T) {
		const u = "https://j.test/waf403"
		st := seed(t, u)
		g := &mockGetter{}
		g.set(u, "<html>Just a moment</html>", 403)
		sol := &mockSolver{body: page("Stress Gear Design - Jurnal",
			`<meta name="citation_abstract" content="`+absENFix+`">`), status: 200}
		cfg := StageConfig{Client: &syncGetter{g: g}, Solver: sol, SolverMode: true, RetryDelay: 0}
		rep, err := RunAbstractBackfill(st, cfg)
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if rep.Filled != 1 || rep.Gagal != 0 || !rep.Verified {
			t.Errorf("filled/gagal/verified = %d/%d/%v — mau 1/0/true", rep.Filled, rep.Gagal, rep.Verified)
		}
		if sol.hits != 1 {
			t.Errorf("solver hits = %d — mau 1 (403 CF challenge → solver)", sol.hits)
		}
		if n := g.hits[u]; n != 1 {
			t.Errorf("GetPlain hits = %d — mau 1 (403 non-transien: tanpa retry, langsung solver)", n)
		}
		got, err := st.Articles(1)
		if err != nil || len(got) != 1 || got[0].AbstractEN != absENFix {
			t.Errorf("isi DB = %d baris/en=%q — mau 1 baris terisi via solver", len(got), truncate(got[0].AbstractEN, 40))
		}
	})

	t.Run("solver-gagal-403-jujur-tanpa-isi", func(t *testing.T) {
		const u = "https://j.test/waf403b"
		st := seed(t, u)
		g := &mockGetter{}
		g.set(u, "challenge", 403)
		sol := &mockSolver{body: "masih diblokir", status: 403}
		cfg := StageConfig{Client: &syncGetter{g: g}, Solver: sol, SolverMode: true, RetryDelay: 0}
		rep, err := RunAbstractBackfill(st, cfg)
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if rep.Gagal != 1 || rep.Filled != 0 || rep.Verified {
			t.Errorf("gagal/filled/verified = %d/%d/%v — mau 1/0/false", rep.Gagal, rep.Filled, rep.Verified)
		}
		if sol.hits != 1 {
			t.Errorf("solver hits = %d — mau 1 (harus dicoba dulu sebelum menyerah)", sol.hits)
		}
		got, err := st.Articles(1)
		if err != nil || got[0].AbstractEN != "" || got[0].AbstractID != "" {
			t.Error("solve gagal → baris tak boleh terisi")
		}
	})
}
