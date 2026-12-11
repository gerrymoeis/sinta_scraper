package corpus

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ── Fixture halaman TOC OJS ─────────────────────────────────────────
// 101 anchor ganda (title+galley → 1) · 102 href relatif · 103 judul
// kosong (dilewati) · 104 artikel baru · doi link = bukan artikel.
const tocIssuePage = `<html><body>
<h3><a href="https://j.test/index.php/j/issue/view/77">Vol. 5 No. 1 (2024)</a></h3>
<ul>
<li><a class="obj_article_title" href="https://j.test/index.php/j/article/view/101">Artikel Satu &amp; Dua</a></li>
<li><a href="https://j.test/index.php/j/article/view/101/3">PDF</a></li>
<li><a href="/index.php/j/article/view/102">Artikel Kedua</a></li>
<li><a href="https://j.test/index.php/j/article/view/103">   </a></li>
<li><a href="https://j.test/index.php/j/article/view/104">Artikel Keempat Baru</a></li>
<li><a href="https://doi.org/10.1234/xyz">doi: 10.1234/xyz</a></li>
</ul>
</body></html>`

// tocMockGetter = PlainGetter mock: URL → halaman (default 404).
type tocMockGetter struct {
	pages map[string][]byte
}

func (g *tocMockGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	if b, ok := g.pages[rawURL]; ok {
		return b, 200, rawURL, nil
	}
	return []byte("not found"), 404, rawURL, nil
}

// seedTOCJournal = jid 1 + stats (1 issue_url) + 2 baris existing:
// 101 via OAI (ID cocok) · 102 via crossref (judul+vol/no cocok).
func seedTOCJournal(t *testing.T, st *storage.Store) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{
		{ID: 1, Name: "Jurnal TOC", SintaRank: 1, SourcePage: 1},
	}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertVolumeStats(storage.VolumeStatsRow{
		JournalID: 1, AnchorYear: 2024, WindowStart: 2024, WindowEnd: 2024,
		IssuesJSON:     `[{"vol":5,"no":1,"year":2024,"issue_url":"https://j.test/index.php/j/issue/view/77"}]`,
		Source:         "ojs",
		IsComplete:     true,
		ProvenanceJSON: `{"archive":"ok"}`,
	}); err != nil {
		t.Fatalf("UpsertVolumeStats: %v", err)
	}
	rows := []storage.ArticleRow{
		{
			JournalID: 1, RecordID: "oai:jurnaltoc:article/view/101",
			VolumeNo: 5, IssueNo: 1, Year: 2024, Title: "Judul Lama Satu",
			ArticleURL: "https://j.test/index.php/j/article/view/101",
			Language:   storage.LanguageID, KeywordsJSON: "[]",
			LicenseStatus: storage.LicenseUnknown, Source: storage.ArticleSourceOAI,
			IsComplete: true, Provenance: `{"oai":"ok"}`,
		},
		{
			JournalID: 1, RecordID: "crossref:10.1234/kedua",
			VolumeNo: 5, IssueNo: 1, Year: 2024, Title: "Artikel Kedua",
			DOI:        "10.1234/kedua",
			ArticleURL: "https://doi.org/10.1234/kedua",
			Language:   storage.LanguageEN, KeywordsJSON: "[]",
			LicenseStatus: storage.LicenseUnknown, Source: storage.ArticleSourceCrossref,
			IsComplete: true, Provenance: `{"crossref":"ok"}`,
		},
	}
	for _, r := range rows {
		if err := st.UpsertArticle(r); err != nil {
			t.Fatalf("UpsertArticle seed: %v", err)
		}
	}
}

func openTOCStore(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "toc.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// TestParseIssueArticles — ID unik (anchor ganda → 1), URL absolut
// (relatif di-resolve), entity decode, judul kosong & non-artikel
// dilewati, urut kemunculan.
func TestParseIssueArticles(t *testing.T) {
	got := ParseIssueArticles(tocIssuePage, "https://j.test/index.php/j/issue/view/77")
	if len(got) != 3 {
		t.Fatalf("ParseIssueArticles = %d entri (%+v) — mau 3 (101,102,104)", len(got), got)
	}
	if got[0].ID != 101 || got[0].Title != "Artikel Satu & Dua" {
		t.Errorf("[0] = %+v — mau ID101 judul ter-unescape", got[0])
	}
	if got[1].ID != 102 {
		t.Errorf("[1] = %+v — mau ID102", got[1])
	}
	if got[1].URL != "https://j.test/index.php/j/article/view/102" {
		t.Errorf("URL 102 = %q — mau absolut (resolve vs issue_url)", got[1].URL)
	}
	if got[2].ID != 104 || got[2].Title != "Artikel Keempat Baru" {
		t.Errorf("[2] = %+v — mau ID104", got[2])
	}
	// 103 (judul kosong) & doi link tak boleh muncul.
	for _, a := range got {
		if a.ID == 103 {
			t.Error("ID103 (judul kosong) harus dilewati")
		}
		if strings.Contains(a.URL, "doi.org") {
			t.Errorf("link doi tak boleh jadi artikel: %+v", a)
		}
	}
}

// TestNormalizeTitle — pembanding identitas: huruf kecil + buang
// tanda/baca-spasi (kedua sisi memakai fungsi sama).
func TestNormalizeTitle(t *testing.T) {
	if normalizeTitle("Artikel: Kedua, Vol. 5!") != normalizeTitle("artikel kedua vol 5") {
		t.Errorf("normalizeTitle tak setara utk varian baca-tanda")
	}
	if normalizeTitle("") != "" {
		t.Error("judul kosong harus normalisasi jadi kosong")
	}
}

// TestTOCHarvestE2E — insert 1 baris baru (104), skip ID (101) + skip
// judul (102), audit under=0, VERIFIED; rerun konvergen nol insert.
func TestTOCHarvestE2E(t *testing.T) {
	st := openTOCStore(t)
	seedTOCJournal(t, st)
	cfg := StageConfig{
		Client:  &tocMockGetter{pages: map[string][]byte{"https://j.test/index.php/j/issue/view/77": []byte(tocIssuePage)}},
		Workers: 1,
		Logf:    t.Logf,
	}

	rep, err := RunTOCHarvest(st, cfg)
	if err != nil {
		t.Fatalf("RunTOCHarvest: %v", err)
	}
	if !rep.Verified {
		t.Fatalf("Verified = false (%s) — mau true", rep.VerifyMsg)
	}
	if rep.Journals != 1 || rep.Issues != 1 || rep.OK != 1 || rep.Gagal != 0 || rep.Err != 0 {
		t.Errorf("report = %+v — mau jid1/issue1/ok1/gagal0/err0", rep)
	}
	if rep.Inserted != 1 || rep.SkipID != 1 || rep.SkipTitle != 1 {
		t.Errorf("insert/skip_id/skip_judul = %d/%d/%d — mau 1/1/1", rep.Inserted, rep.SkipID, rep.SkipTitle)
	}
	if rep.Under != 0 || rep.MissingByID != 1 || rep.TOCArticles != 3 {
		// missing_by_id=1 = 102 (baris crossref:doi tanpa ID OJS) —
		// INFORMASI murni Lampiran B; under=0 (guard judul menemukannya)
		// = tolok ukur verifikasi (Q-D2).
		t.Errorf("under/missing_id/artikel = %d/%d/%d — mau 0/1/3", rep.Under, rep.MissingByID, rep.TOCArticles)
	}

	// Cek baris 104 di DB: field wajib Q-D3/D4 + abstract NULL (kandidat A5).
	got, err := st.Articles(1)
	if err != nil || len(got) != 3 {
		t.Fatalf("Articles = %d baris err=%v — mau 3 (2 seed + 1 baru)", len(got), err)
	}
	var baru *storage.ArticleRow
	for i := range got {
		if got[i].Source == storage.ArticleSourceToc {
			baru = &got[i]
		}
	}
	if baru == nil {
		t.Fatal("baris source=toc tidak ditemukan")
	}
	if baru.RecordID != "https://j.test/index.php/j/article/view/104" ||
		baru.ArticleURL != baru.RecordID {
		t.Errorf("record/article url = %q/%q — mau URL absolut artikel", baru.RecordID, baru.ArticleURL)
	}
	if baru.VolumeNo != 5 || baru.IssueNo != 1 || baru.Year != 2024 {
		t.Errorf("vol/no/year = %d/%d/%d — mau 5/1/2024 (dari JSON issue)", baru.VolumeNo, baru.IssueNo, baru.Year)
	}
	if !baru.IsComplete || baru.Language != storage.LanguageUnknown ||
		baru.LicenseStatus != storage.LicenseUnknown || baru.OAStatus != storage.OAUnknown {
		t.Errorf("flags = complete=%v lang=%q lic=%q oa=%q — mau true/unknown/unknown/unknown (Q-D4 + jujur)",
			baru.IsComplete, baru.Language, baru.LicenseStatus, baru.OAStatus)
	}
	if baru.AbstractID != "" || baru.AbstractEN != "" {
		t.Errorf("abstract = %q/%q — mau NULL (kandidat A5)", baru.AbstractID, baru.AbstractEN)
	}
	if !strings.Contains(baru.Provenance, `"toc":"https://j.test/index.php/j/issue/view/77"`) {
		t.Errorf("provenance = %q — mau berisi issue_url", baru.Provenance)
	}

	// ── Rerun: idempoten — nol insert, semua skip, tetap VERIFIED ──
	rep2, err := RunTOCHarvest(st, cfg)
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if !rep2.Verified || rep2.Inserted != 0 || rep2.SkipID != 2 || rep2.SkipTitle != 1 {
		t.Errorf("rerun = verified=%v insert=%d skip_id=%d skip_judul=%d — mau true/0/2/1",
			rep2.Verified, rep2.Inserted, rep2.SkipID, rep2.SkipTitle)
	}
	got2, _ := st.Articles(1)
	if len(got2) != 3 {
		t.Errorf("rerun Articles = %d — mau tetap 3 (idempoten)", len(got2))
	}
}

// TestTOCHarvestGagal404 — TOC 404 = Gagal>0 → BELUM LENGKAP exit-1
// jujur (rerun wajib), nol insert.
func TestTOCHarvestGagal404(t *testing.T) {
	st := openTOCStore(t)
	seedTOCJournal(t, st)
	cfg := StageConfig{
		Client:  &tocMockGetter{pages: map[string][]byte{}}, // 404 semua
		Workers: 1,
		Logf:    t.Logf,
	}
	rep, err := RunTOCHarvest(st, cfg)
	if err != nil {
		t.Fatalf("RunTOCHarvest: %v", err)
	}
	if rep.Verified || rep.Gagal != 1 || rep.OK != 0 || rep.Inserted != 0 {
		t.Errorf("report = %+v — mau verified=false gagal=1 ok=0 insert=0", rep)
	}
	if !strings.Contains(rep.VerifyMsg, "BELUM LENGKAP") {
		t.Errorf("VerifyMsg = %q — mau BELUM LENGKAP", rep.VerifyMsg)
	}
}

// TestTOCHarvestScopeKosong — jid tanpa issue_url terisi = error jelas
// (bukan run sunyi nol kerja).
func TestTOCHarvestScopeKosong(t *testing.T) {
	st := openTOCStore(t)
	seedTOCJournal(t, st)
	cfg := StageConfig{
		Client:     &tocMockGetter{pages: map[string][]byte{}},
		JournalIDs: []int64{1},
		Workers:    1,
	}
	// jid 1 punya issue → scope valid; pakai jid lain dgn stats kosong:
	// tambah jid 2 crossref-only (nol issue_url).
	if _, err := st.UpsertJournals([]sinta.Journal{
		{ID: 2, Name: "Tanpa Issue", SintaRank: 1, SourcePage: 1},
	}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertVolumeStats(storage.VolumeStatsRow{
		JournalID: 2, IssuesJSON: `[{"vol":1,"no":1,"year":2024,"issue_url":""}]`,
		Source: "crossref", ProvenanceJSON: `{"x":1}`,
	}); err != nil {
		t.Fatalf("UpsertVolumeStats: %v", err)
	}
	cfg.JournalIDs = []int64{2}
	if _, err := RunTOCHarvest(st, cfg); err == nil ||
		!strings.Contains(err.Error(), "kosong") {
		t.Errorf("err = %v — mau error 'target kosong'", err)
	}
	// jid tanpa baris stats = error menyebut ID.
	cfg.JournalIDs = []int64{999}
	if _, err := RunTOCHarvest(st, cfg); err == nil ||
		!strings.Contains(err.Error(), "999") {
		t.Errorf("err = %v — mau error menyebut 999", err)
	}
}

// TestVerifyTOCHarvest — gerbang verifikasi: hanya under=0+gagal=0+
// err=0+tanpa-stop = VERIFIED.
// TestParseIssueArticlesHrefSpasi — fakta j492 (al-ahkam) 11 Des 2026:
// href TOC ber-prefix spasi ("  https://…") → url.Parse(ref) GAGAL
// ("first path segment in URL cannot contain colon") → resolveTOCURL
// mengembalikan ref mentah → article_url cacat (85 baris di DB; 85 GET
// abstract pass-5 gagal parse tanpa menyentuh jaringan). Fix: trim href
// sebelum resolve (akar — cegah insert cacat berikutnya).
func TestParseIssueArticlesHrefSpasi(t *testing.T) {
	body := `<a href="  https://j.example.org/index.php/x/article/view/777">Judul Artikel Spasi</a>` +
		`<a href="https://j.example.org/index.php/x/article/view/778">Artikel Bersih</a>`
	got := ParseIssueArticles(body, "https://j.example.org/index.php/x/issue/view/9")
	if len(got) != 2 {
		t.Fatalf("jumlah artikel = %d — mau 2", len(got))
	}
	if got[0].ID != 777 {
		t.Errorf("ID[0] = %d — mau 777 (id terbaca walau href berspasi)", got[0].ID)
	}
	if got[0].URL != "https://j.example.org/index.php/x/article/view/777" {
		t.Errorf("URL[0] = %q — mau bersih tanpa spasi prefix (fakta j492)", got[0].URL)
	}
	if got[1].URL != "https://j.example.org/index.php/x/article/view/778" {
		t.Errorf("URL[1] = %q — mau absolut normal", got[1].URL)
	}
}

func TestVerifyTOCHarvest(t *testing.T) {
	cases := []struct {
		name     string
		rep      TOCHarvestReport
		verified bool
		contains string
	}{
		{"sehat", TOCHarvestReport{Journals: 1, Issues: 2, OK: 2}, true, "VERIFIED"},
		{"gagal", TOCHarvestReport{Journals: 1, Issues: 2, OK: 1, Gagal: 1}, false, "gagal>0"},
		{"err-db", TOCHarvestReport{Journals: 1, Err: 1}, false, "err>0"},
		{"under", TOCHarvestReport{Journals: 1, OK: 1, Under: 2}, false, "under>0"},
		{"stopped", TOCHarvestReport{Journals: 1, Stopped: true}, false, "STOPPED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rep := c.rep
			verifyTOCHarvest(&rep, func(string, ...any) {})
			if rep.Verified != c.verified {
				t.Errorf("Verified = %v (%s) — mau %v", rep.Verified, rep.VerifyMsg, c.verified)
			}
			if !strings.Contains(rep.VerifyMsg, c.contains) {
				t.Errorf("VerifyMsg = %q — mau mengandung %q", rep.VerifyMsg, c.contains)
			}
		})
	}
}
