package corpus

import (
	"testing"
	"time"

	"sinta-scraper/internal/storage"
)

// ==== S1+S2 (spesifikasi scraper v2.1 — kontrak 14 Des 2026) ====
// Bukti TDD RED→GREEN: page Crossref → page_first/page_last (S1) dan
// affiliation+ORCID penulis → article_authors (S2). Fixture API nyata
// dipanen live 14 Des 2026 (etika T5): jurnal 08520682 (forgeo) +
// 23562129 (ilrev) — 15 DOI yang punya page di API.

// ---- S1: parse halaman ----

// TestParseCrossrefPage — aturan parse SATU tempat (spec S1): rentang
// "101-113" → keduanya; tunggal "130" → page_first saja; non-angka
// ("e12345") → apa adanya di page_first, page_last NULL (jujur).
// 15 baris pertama = page asli API (hasil split independen PowerShell
// saat panen); sisanya kasus tepi sintetis (diberi label).
func TestParseCrossrefPage(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		first, last string
	}{
		// — API nyata forgeo (14 Des 2026) —
		{"api_range_forgeo", "101-113", "101", "113"},
		{"api_range_benchmark", "309-333", "309", "333"},
		{"api_range_forgeo_2", "161-177", "161", "177"},
		{"api_range_forgeo_3", "130-139", "130", "139"},
		{"api_tunggal_forgeo", "130", "130", ""},
		{"api_tunggal_forgeo_2", "112", "112", ""},
		{"api_tunggal_forgeo_3", "64", "64", ""},
		{"api_tunggal_forgeo_4", "169", "169", ""},
		// — API nyata ilrev (14 Des 2026) —
		{"api_tunggal_ilrev", "345", "345", ""},
		{"api_tunggal_ilrev_2", "418", "418", ""},
		{"api_tunggal_ilrev_3", "307", "307", ""},
		{"api_tunggal_ilrev_4", "158", "158", ""},
		{"api_tunggal_ilrev_5", "239", "239", ""},
		{"api_tunggal_ilrev_6", "263", "263", ""},
		{"api_tunggal_ilrev_7", "135", "135", ""},
		// — kasus tepi sintetis (bentuk literatur Crossref; bukan panen) —
		{"sintetis_non_angka", "e12345", "e12345", ""},
		{"sintetis_non_angka_rentang", "A1-A5", "A1-A5", ""},
		{"sintetis_spasi_rentang", "309 - 333", "309", "333"},
		{"sintetis_tiga_bagian", "1-2-3", "1-2-3", ""},
		{"sintetis_buntut_kosong", "309-", "309-", ""},
		{"sintetis_kosong", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			first, last := parseCrossrefPage(c.raw)
			if first != c.first || last != c.last {
				t.Errorf("parseCrossrefPage(%q) = (%q, %q) — mau (%q, %q)",
					c.raw, first, last, c.first, c.last)
			}
		})
	}
}

// ---- S2: turunan crAuthor (nama + afiliasi + ORCID sejajar) ----

// TestCrAuthorMeta — SATU loop menghasilkan ketiga array SEJAJAR (penulis
// tanpa nama dilewati di ketiganya — jaminan alignment); afiliasi = entri
// pertama yg punya nama (Crossref bisa multi — jujur, bukan gabungan);
// ORCID strip prefix https://orcid.org/. String afiliasi/ORCID = asli API
// (panen 14 Des 2026).
func TestCrAuthorMeta(t *testing.T) {
	auth := []crAuthor{
		{Given: "Budi", Family: "Santoso",
			Affiliation: []crAffiliation{{Name: "Faculty of Law, Universitas Andalas, Indonesia"}},
			ORCID:       "https://orcid.org/0000-0003-1637-5598"},
		{Given: "", Family: "Siti",
			Affiliation: []crAffiliation{{Name: "Forest Research Development Agency"}}},
		{Given: "", Family: ""}, // tanpa nama → dilewati di KETIGA array
		{Given: "Ani", Family: "Wijaya",
			Affiliation: []crAffiliation{{Name: "  "}, {Name: "Charles Sturt University"}},
			ORCID:       "0000-0009-9656-7963"}, // tanpa prefix → dipertahankan
	}
	names, affs, orcids := crAuthorMeta(auth)
	wantNames := []string{"Budi Santoso", "Siti", "Ani Wijaya"}
	wantAffs := []string{
		"Faculty of Law, Universitas Andalas, Indonesia",
		"Forest Research Development Agency",
		"Charles Sturt University",
	}
	wantOrcids := []string{"0000-0003-1637-5598", "", "0000-0009-9656-7963"}
	if len(names) != len(wantNames) || len(affs) != len(wantAffs) || len(orcids) != len(wantOrcids) {
		t.Fatalf("panjang names/affs/orcids = %d/%d/%d — mau %d/%d/%d (alignment)",
			len(names), len(affs), len(orcids),
			len(wantNames), len(wantAffs), len(wantOrcids))
	}
	for i := range wantNames {
		if names[i] != wantNames[i] || affs[i] != wantAffs[i] || orcids[i] != wantOrcids[i] {
			t.Errorf("[%d] = (%q, %q, %q) — mau (%q, %q, %q)",
				i, names[i], affs[i], orcids[i],
				wantNames[i], wantAffs[i], wantOrcids[i])
		}
	}
}

// ---- parse body: dua route Crossref ----

const v21WorksBody = `{"status":"ok","message":{"total-results":2,"items":[
	{"DOI":"10.1/p","title":["Halaman Penuh"],"page":"101-113",
	 "author":[
		{"given":"Budi","family":"Santoso","ORCID":"https://orcid.org/0000-0003-1637-5598",
		 "affiliation":[{"name":"Faculty of Law, Universitas Andalas, Indonesia"}]},
		{"given":"","family":"Siti","affiliation":[{"name":"Forest Research Development Agency"}]}]},
	{"DOI":"10.1/q","title":["Tanpa Meta"]}
]}}`

// TestParseCrossrefWorksV21 — route works (S1 lokasi pertama): field page
// + author lengkap ikut ter-parse (body TANPA select — field penuh);
// item tanpa field → kosong jujur.
func TestParseCrossrefWorksV21(t *testing.T) {
	w, err := ParseCrossrefWorks([]byte(v21WorksBody),
		time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ParseCrossrefWorks: %v", err)
	}
	p, ok := w.Items["10.1/p"]
	if !ok {
		t.Fatal("item 10.1/p hilang")
	}
	if p.Page != "101-113" {
		t.Errorf("Page = %q — mau %q (raw dari API, parse di derive)",
			p.Page, "101-113")
	}
	if len(p.Authors) != 2 || p.Authors[0] != "Budi Santoso" || p.Authors[1] != "Siti" {
		t.Errorf("Authors = %#v — mau [Budi Santoso Siti]", p.Authors)
	}
	if len(p.AuthorAffs) != 2 || p.AuthorAffs[0] != "Faculty of Law, Universitas Andalas, Indonesia" ||
		p.AuthorAffs[1] != "Forest Research Development Agency" {
		t.Errorf("AuthorAffs = %#v — mau 2 afiliasi API sejajar Authors", p.AuthorAffs)
	}
	if len(p.AuthorOrcids) != 2 || p.AuthorOrcids[0] != "0000-0003-1637-5598" || p.AuthorOrcids[1] != "" {
		t.Errorf("AuthorOrcids = %#v — mau [0000-0003-1637-5598 \"\"] (prefix strip)",
			p.AuthorOrcids)
	}
	q := w.Items["10.1/q"]
	if q.Page != "" || len(q.AuthorAffs) != 0 || len(q.AuthorOrcids) != 0 {
		t.Errorf("item tanpa meta harus kosong: page=%q affs=%v orcids=%v",
			q.Page, q.AuthorAffs, q.AuthorOrcids)
	}
}

// TestParseCrossrefPrimeraV21 — route primera (adapter → OAIRecord):
// page + meta penulis ikut terbawa sejajar Creators.
func TestParseCrossrefPrimeraV21(t *testing.T) {
	recs, err := ParseCrossrefPrimera([]byte(v21WorksBody))
	if err != nil {
		t.Fatalf("ParseCrossrefPrimera: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("recs = %d — mau 2", len(recs))
	}
	p := recs[0]
	if p.Page != "101-113" {
		t.Errorf("Page = %q — mau %q", p.Page, "101-113")
	}
	if len(p.Creators) != 2 || len(p.CreatorAffs) != 2 || len(p.CreatorOrcids) != 2 {
		t.Fatalf("Creators/Affs/Orcids = %d/%d/%d — mau 2/2/2 (sejajar)",
			len(p.Creators), len(p.CreatorAffs), len(p.CreatorOrcids))
	}
	if p.CreatorAffs[0] != "Faculty of Law, Universitas Andalas, Indonesia" ||
		p.CreatorOrcids[0] != "0000-0003-1637-5598" {
		t.Errorf("CreatorAffs[0]/CreatorOrcids[0] = %q/%q — mau nilai API",
			p.CreatorAffs[0], p.CreatorOrcids[0])
	}
	q := recs[1]
	if q.Page != "" || len(q.CreatorAffs) != 0 {
		t.Errorf("item tanpa meta: page=%q affs=%v — mau kosong", q.Page, q.CreatorAffs)
	}
}

// ---- extract + derive ----

// TestCrossrefAuthorMeta — prioritas works (index DOI) dulu; miss +
// origin=crossref → meta record (primera URL-only); nol isi aff/orcid →
// ok=false (nol tulis — jujur).
func TestCrossrefAuthorMeta(t *testing.T) {
	rec := OAIRecord{
		Creators:      []string{"Ani Wijaya"},
		CreatorAffs:   []string{"Palma Foundation"},
		CreatorOrcids: []string{"0000-0009-9656-7963"},
	}
	works := CrossrefWorks{Items: map[string]CrossrefItem{
		"10.1/uji": {DOI: "10.1/uji", Authors: []string{"Budi Santoso"},
			AuthorAffs:   []string{"Charles Sturt University"},
			AuthorOrcids: []string{"0000-0003-1637-5598"}},
	}}
	// hit works → meta works (bukan rec)
	names, insts, orcids, ok := crossrefAuthorMeta(rec, works, "10.1/UJI", storage.ArticleSourceOAI)
	if !ok || len(names) != 1 || names[0] != "Budi Santoso" ||
		insts[0] != "Charles Sturt University" || orcids[0] != "0000-0003-1637-5598" {
		t.Fatalf("hit works: ok=%v names=%v insts=%v orcids=%v — mau meta works",
			ok, names, insts, orcids)
	}
	// miss + origin=crossref → meta record
	names, insts, orcids, ok = crossrefAuthorMeta(rec, CrossrefWorks{Items: map[string]CrossrefItem{}},
		"10.1/takada", storage.ArticleSourceCrossref)
	if !ok || names[0] != "Ani Wijaya" || insts[0] != "Palma Foundation" ||
		orcids[0] != "0000-0009-9656-7963" {
		t.Fatalf("miss+crossref: ok=%v names=%v insts=%v orcids=%v — mau meta record",
			ok, names, insts, orcids)
	}
	// miss + origin=oai → nol meta
	if _, _, _, ok := crossrefAuthorMeta(rec, CrossrefWorks{Items: map[string]CrossrefItem{}},
		"10.1/takada", storage.ArticleSourceOAI); ok {
		t.Error("miss+oai harus ok=false (tak ada sumber meta Crossref)")
	}
	// hit tapi tanpa aff/orcid (aff=0 — fakta forgeo) → ok=false
	nol := CrossrefWorks{Items: map[string]CrossrefItem{
		"10.1/uji": {DOI: "10.1/uji", Authors: []string{"Budi Santoso"}},
	}}
	if _, _, _, ok := crossrefAuthorMeta(rec, nol, "10.1/uji", storage.ArticleSourceOAI); ok {
		t.Error("hit tanpa aff/orcid harus ok=false (nol tulis — bukan 0 palsu)")
	}
}

// TestDeriveArticlePageV21 — derive: page dari crItem (works) dulu, jatuh
// ke rec (primera) bila kosong; non-angka → first apa adanya; kosong →
// "" (NULL jujur di writer).
func TestDeriveArticlePageV21(t *testing.T) {
	target := &storage.CorpusTarget{ID: 1, Name: "Jurnal Uji", Canonical: "https://j.test/index.php/j"}
	base := func() OAIRecord {
		return OAIRecord{
			Identifier:  "oai:j.test:1",
			Title:       "Artikel Uji",
			Identifiers: []string{"https://j.test/index.php/j/article/view/1", "doi:10.1/uji"},
		}
	}
	worksWith := func(page string) CrossrefWorks {
		return CrossrefWorks{Items: map[string]CrossrefItem{
			"10.1/uji": {DOI: "10.1/uji", Page: page},
		}}
	}
	// crItem punya page → rentang terurai
	row, ok, _ := deriveArticle(target, base(), worksWith("309-333"), VolFilter{}, 0, storage.ArticleSourceOAI)
	if !ok || row.PageFirst != "309" || row.PageLast != "333" {
		t.Errorf("cr page: ok=%v first=%q last=%q — mau 309/333", ok, row.PageFirst, row.PageLast)
	}
	// crItem tanpa page + rec.Page ada (primera) → fallback rec
	rec := base()
	rec.Page = "64"
	row, ok, _ = deriveArticle(target, rec, worksWith(""), VolFilter{}, 0, storage.ArticleSourceCrossref)
	if !ok || row.PageFirst != "64" || row.PageLast != "" {
		t.Errorf("fallback rec: ok=%v first=%q last=%q — mau 64/\"", ok, row.PageFirst, row.PageLast)
	}
	// dua-duanya kosong → "" (jujur — kolom NULL)
	row, ok, _ = deriveArticle(target, base(), worksWith(""), VolFilter{}, 0, storage.ArticleSourceOAI)
	if !ok || row.PageFirst != "" || row.PageLast != "" {
		t.Errorf("kosong: ok=%v first=%q last=%q — mau kosong", ok, row.PageFirst, row.PageLast)
	}
	// non-angka → first apa adanya, last kosong
	row, ok, _ = deriveArticle(target, base(), worksWith("e12345"), VolFilter{}, 0, storage.ArticleSourceOAI)
	if !ok || row.PageFirst != "e12345" || row.PageLast != "" {
		t.Errorf("non-angka: ok=%v first=%q last=%q — mau e12345/\"", ok, row.PageFirst, row.PageLast)
	}
}

// ---- verifikasi spesifikasi S1: 15 DOI acak yang punya page di API ----

// page15Body = 15 item works ASLI (panen live 14 Des 2026 — forgeo 8 +
// ilrev 7; route /journals/{issn}/works?rows=1000 tanpa select). page15Want
// = split INDEPENDEN (PowerShell saat panen) — expected & fixture datang
// dari dua jalur berbeda, parse Go diuji terhadap keduanya.
const page15Body = `{"status":"ok","message":{"total-results":15,"items":[
	{"DOI":"10.23917/forgeo.v33i1.8421","title":["A"],"page":"101-113"},
	{"DOI":"10.23917/forgeo.18745","title":["B"],"page":"309-333"},
	{"DOI":"10.23917/forgeo.11324","title":["C"],"page":"161-177"},
	{"DOI":"10.23917/forgeo.v33i1.7332","title":["D"],"page":"130-139"},
	{"DOI":"10.23917/forgeo.v25i2.5040","title":["E"],"page":"130"},
	{"DOI":"10.23917/forgeo.v23i2.5005","title":["F"],"page":"112"},
	{"DOI":"10.23917/forgeo.v7i1.4798","title":["G"],"page":"64"},
	{"DOI":"10.23917/forgeo.v22i2.4992","title":["H"],"page":"169"},
	{"DOI":"10.15742/ilrev.v6n3.219","title":["I"],"page":"345"},
	{"DOI":"10.15742/ilrev.v7n3.358","title":["J"],"page":"418"},
	{"DOI":"10.15742/ilrev.v6n3.190","title":["K"],"page":"307"},
	{"DOI":"10.15742/ilrev.v6n2.230","title":["L"],"page":"158"},
	{"DOI":"10.15742/ilrev.v8n2.490","title":["M"],"page":"239"},
	{"DOI":"10.15742/ilrev.v6n2.231","title":["N"],"page":"263"},
	{"DOI":"10.15742/ilrev.v7n1.294","title":["O"],"page":"135"}
]}}`

var page15Want = map[string][2]string{
	"10.23917/forgeo.v33i1.8421": {"101", "113"},
	"10.23917/forgeo.18745":      {"309", "333"},
	"10.23917/forgeo.11324":      {"161", "177"},
	"10.23917/forgeo.v33i1.7332": {"130", "139"},
	"10.23917/forgeo.v25i2.5040": {"130", ""},
	"10.23917/forgeo.v23i2.5005": {"112", ""},
	"10.23917/forgeo.v7i1.4798":  {"64", ""},
	"10.23917/forgeo.v22i2.4992": {"169", ""},
	"10.15742/ilrev.v6n3.219":    {"345", ""},
	"10.15742/ilrev.v7n3.358":    {"418", ""},
	"10.15742/ilrev.v6n3.190":    {"307", ""},
	"10.15742/ilrev.v6n2.230":    {"158", ""},
	"10.15742/ilrev.v8n2.490":    {"239", ""},
	"10.15742/ilrev.v6n2.231":    {"263", ""},
	"10.15742/ilrev.v7n1.294":    {"135", ""},
}

// TestS1Page15DOIAPI — verifikasi spesifikasi S1 (baseline review 0/15):
// 15 DOI acak yg punya page di API → jalur PENUH parse → derive → tulis →
// baca: page_first/page_last terisi & COCOK PERSIS split independen API.
// (Tanpa jaringan: fixture = tangkapan live; angka DB run v2.1 menyusul.)
func TestS1Page15DOIAPI(t *testing.T) {
	st := seedCorpusDB(t, false, false)
	w, err := ParseCrossrefWorks([]byte(page15Body),
		time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ParseCrossrefWorks: %v", err)
	}
	if len(w.Items) != 15 {
		t.Fatalf("items = %d — mau 15 (fixture API)", len(w.Items))
	}
	target := &storage.CorpusTarget{ID: 1, Name: "Jurnal Gizi", Canonical: "https://j1.test/index.php/j1"}
	n := 0
	for doi, want := range page15Want {
		ci, hit := w.Items[doi]
		if !hit {
			t.Fatalf("item %s hilang dari parse", doi)
		}
		rec := OAIRecord{
			Identifier:  "doi:" + doi,
			Title:       "Artikel " + doi,
			Identifiers: []string{"doi:" + doi},
			Page:        ci.Page,
		}
		row, ok, msg := deriveArticle(target, rec, w, VolFilter{}, 0, storage.ArticleSourceOAI)
		if !ok {
			t.Fatalf("derive %s gagal: %s", doi, msg)
		}
		if err := st.UpsertArticle(row); err != nil {
			t.Fatalf("upsert %s: %v", doi, err)
		}
		first, last, err := st.ArticlePages(1, "doi:"+doi)
		if err != nil {
			t.Fatalf("baca page %s: %v", doi, err)
		}
		if first != want[0] || last != want[1] {
			t.Errorf("%s: page_first/page_last = %q/%q — mau %q/%q (cocok persis API)",
				doi, first, last, want[0], want[1])
		}
		n++
	}
	if n != 15 {
		t.Errorf("terverifikasi = %d DOI — mau 15", n)
	}
}

// TestStageTulisPageAffOrcid — e2e S1+S2: RunCorpusStage dgn fixture
// crossrefJ1 (item z: page 101-113 + 2 penulis ber-affiliasi/ORCID;
// penulis kosong ke-3 diabaikan) → page artikel terisi, afiliasi+ORCID
// penulis terisi (fill-only), artikel TANPA page tetap NULL (kontrol).
func TestStageTulisPageAffOrcid(t *testing.T) {
	st := seedCorpusDB(t, false, false)
	m := corpusMock()
	if _, err := RunCorpusStage(st, corpusCfg(m)); err != nil {
		t.Fatalf("RunCorpusStage: %v", err)
	}
	// S1: record125 (doi:10.1/z — ada di works) → page terurai
	first, last, err := st.ArticlePages(1, "oai:j1.test:125")
	if err != nil {
		t.Fatalf("ArticlePages 125: %v", err)
	}
	if first != "101" || last != "113" {
		t.Errorf("page 125 = %q/%q — mau 101/113", first, last)
	}
	// kontrol: record123 (doi:10.1/x TANPA di works) → tetap kosong
	if first, last, err := st.ArticlePages(1, "oai:j1.test:123"); err != nil || first != "" || last != "" {
		t.Errorf("page 123 = %q/%q err=%v — mau kosong (jujur)", first, last, err)
	}
	// S2: afiliasi + ORCID penulis crossref record125 (urut pos)
	aff, err := st.AuthorAffiliations(1, "oai:j1.test:125")
	if err != nil {
		t.Fatalf("AuthorAffiliations: %v", err)
	}
	if len(aff) != 2 || aff[0] != "Universitas Airlangga" || aff[1] != "Institut Teknologi Bandung" {
		t.Errorf("aff = %#v — mau 2 afiliasi fixture", aff)
	}
	orc, err := st.AuthorOrcids(1, "oai:j1.test:125")
	if err != nil {
		t.Fatalf("AuthorOrcids: %v", err)
	}
	if len(orc) != 2 || orc[0] != "0000-0002-1825-0097" || orc[1] != "" {
		t.Errorf("orcid = %#v — mau [0000-0002-1825-0097 \"\"] (prefix strip)", orc)
	}
}
