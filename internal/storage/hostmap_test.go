package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"sinta-scraper/internal/sinta"
)

// ==== hostmap_test.go — Tahap B1 (approve user 16 Des 2026): stage
// hostmap = update article_url JURNAL/HOST MATI + jejak provenance.
//
// RED: fungsi HostMapTargets / UpdateArticleURL / LiveJournalURLs /
// JournalISSN belum ada → compile-fail = RED sah (TDD rules.md).

// seedHostMapDB = 1 jurnal ber-ISSN + 6 artikel ber kondisi berbeda:
// h1 target ideal (abstract NULL, crossref, doi, vol/iss, provenance toc) ·
// h2 sudah ber-abstrak (TAK boleh disentuh) · h3 source=oai (dikecualikan) ·
// h4 bertanda no_abstract · h5 tanpa URL (dikecualikan filter) ·
// h6 target polos (URL hidup-sekadar, tanpa doi).
func seedHostMapDB(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "hostmap.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Hostmap", SintaRank: 1, SourcePage: 1,
		PrintISSN: "12345678", ElectronicISSN: "87654321",
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	arts := []ArticleRow{
		{JournalID: 1, RecordID: "h1", Title: "Judul Target Sehat",
			DOI: "10.1234/target", VolumeNo: 24, IssueNo: 3, Year: 2017,
			ArticleURL: "http://mati.test/index.php/j/article/view/9",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true,
			// provenance awal dgn entri toc — TAK boleh hilang saat rewrite.
			Provenance: `{"toc":{"url":"http://mati.test/index.php/j/issue/view/3"}}`},
		{JournalID: 1, RecordID: "h2", Title: "Sudah Berabstrak",
			ArticleURL: "http://mati.test/h2", AbstractEN: "Existing abstract.",
			Language: LanguageEN, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "h3", Title: "Sumber OAI Dikecualikan",
			ArticleURL: "http://mati.test/h3",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "h4", Title: "Tertanda No Abstract",
			ArticleURL: "http://mati.test/h4",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "h5", Title: "Tanpa URL",
			ArticleURL: "",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "h6", Title: "Target Polos Tanpa DOI",
			ArticleURL: "http://mati.test/h6",
			Language:   LanguageUnknown, KeywordsJSON: "[]", LicenseStatus: LicenseUnknown,
			Source: ArticleSourceCrossref, IsComplete: true},
	}
	for _, a := range arts {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %s: %v", a.RecordID, err)
		}
	}
	// h4 → bertanda no_abstract (mekanisme 8A — bukan lewat UpsertArticle).
	ids, err := st.recordIDsToIDs(1, []string{"h4"})
	if err != nil || len(ids) != 1 {
		t.Fatalf("cari id h4: %v (%d)", err, len(ids))
	}
	if _, err := st.MarkNoAbstractValue(ids, "no_abstract"); err != nil {
		t.Fatalf("MarkNoAbstract h4: %v", err)
	}
	return st
}

// recordIDsToIDs = util uji: record_id → id baris (deterministik urut).
func (s *Store) recordIDsToIDs(jid int64, recs []string) ([]int64, error) {
	var out []int64
	for _, r := range recs {
		var id int64
		if err := s.db.QueryRow(
			`SELECT id FROM articles WHERE journal_id = ? AND record_id = ?`, jid, r,
		).Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// TestHostMapTargets — filter kandidat hostmap identik dgn A5 (abstract
// NULL + punya URL + non-oai + bukan no_abstract) + field pemetaan
// (doi/vol/iss) terbaca utk tier OAI/browse. Urut id (determinisme).
func TestHostMapTargets(t *testing.T) {
	st := seedHostMapDB(t)
	got, err := st.HostMapTargets()
	if err != nil {
		t.Fatalf("HostMapTargets: %v", err)
	}
	// h1 + h6 (h2 ber-abstrak · h3 oai · h4 no_abstract · h5 tanpa URL).
	if len(got) != 2 {
		t.Fatalf("target = %d (%d) — mau 2 (h1,h6)", len(got), len(got))
	}
	if got[0].RecordID != "h1" || got[1].RecordID != "h6" {
		t.Errorf("urutan = %q/%q — mau h1,h6", got[0].RecordID, got[1].RecordID)
	}
	h1 := got[0]
	if h1.JournalID != 1 || h1.DOI != "10.1234/target" ||
		h1.VolumeNo != 24 || h1.IssueNo != 3 || h1.Year != 2017 {
		t.Errorf("h1 pemetaan = %+v — mau jid1 doi/vol24/iss3/2017", h1)
	}
	if h1.ArticleURL != "http://mati.test/index.php/j/article/view/9" || h1.Title != "Judul Target Sehat" {
		t.Errorf("h1 url/judul = %q/%q — mau URL lama + judul asli", h1.ArticleURL, h1.Title)
	}
	if got[1].DOI != "" || got[1].VolumeNo != 0 {
		t.Errorf("h6 doi/vol = %q/%d — mau kosong/0 (jujur, tanpa sumber)", got[1].DOI, got[1].VolumeNo)
	}
}

// TestUpdateArticleURL — inti skema: rewrite URL + jejak provenance
// $.hostfix (riwayat array, TAK menimpa entri lama) + idempoten +
// guard whitelist (method & scheme) DITOLAK sebelum menyentuh DB.
func TestUpdateArticleURL(t *testing.T) {
	st := seedHostMapDB(t)
	ids, err := st.recordIDsToIDs(1, []string{"h1"})
	if err != nil || len(ids) != 1 {
		t.Fatalf("id h1: %v", err)
	}
	id := ids[0]
	const urlBaru = "https://baru.test/index.php/j/article/view/9"

	n, err := st.UpdateArticleURL(id, urlBaru, "host-substitusi")
	if err != nil {
		t.Fatalf("UpdateArticleURL: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows = %d — mau 1 (perubahan pertama)", n)
	}
	// Baca baris + provenance.
	var (
		url  string
		prov string
	)
	if err := st.db.QueryRow(`SELECT article_url, provenance FROM articles WHERE id = ?`, id).
		Scan(&url, &prov); err != nil {
		t.Fatalf("baca baris: %v", err)
	}
	if url != urlBaru {
		t.Errorf("article_url = %q — mau %q", url, urlBaru)
	}
	var p struct {
		Toc     map[string]any `json:"toc"`
		Hostfix []struct {
			From   string `json:"from"`
			To     string `json:"to"`
			Method string `json:"method"`
			At     string `json:"at"`
		} `json:"hostfix"`
	}
	if err := json.Unmarshal([]byte(prov), &p); err != nil {
		t.Fatalf("provenance bukan JSON valid: %v (%s)", err, prov)
	}
	if p.Toc == nil {
		t.Errorf("entri toc hilang — provenance lama wajib utuh: %s", prov)
	}
	if len(p.Hostfix) != 1 {
		t.Fatalf("hostfix = %d entri — mau 1: %s", len(p.Hostfix), prov)
	}
	hf := p.Hostfix[0]
	if hf.From != "http://mati.test/index.php/j/article/view/9" || hf.To != urlBaru ||
		hf.Method != "host-substitusi" || hf.At == "" {
		t.Errorf("hostfix = %+v — mau from/to/method/at lengkap", hf)
	}

	// Idempoten: URL sama → 0 baris, riwayat TAK bertambah.
	n2, err := st.UpdateArticleURL(id, urlBaru, "host-substitusi")
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if n2 != 0 {
		t.Errorf("rerun rows = %d — mau 0 (idempoten)", n2)
	}

	// Perubahan ke-2 (mis. jalur wayback menyusul) → riwayat menumpuk jujur.
	n3, err := st.UpdateArticleURL(id, "https://web.archive.org/web/2026/x", "wayback")
	if err != nil || n3 != 1 {
		t.Fatalf("update ke-2 = %d err=%v — mau 1,nil", n3, err)
	}
	if err := st.db.QueryRow(`SELECT provenance FROM articles WHERE id = ?`, id).Scan(&prov); err != nil {
		t.Fatalf("baca provenance: %v", err)
	}
	if err := json.Unmarshal([]byte(prov), &p); err != nil {
		t.Fatalf("parse provenance ke-2: %v", err)
	}
	if len(p.Hostfix) != 2 || p.Hostfix[1].Method != "wayback" || p.Toc == nil {
		t.Errorf("hostfix = %d entri/toc=%v — mau 2 entri + toc utuh: %s", len(p.Hostfix), p.Toc != nil, prov)
	}

	// Guard method di luar whitelist → DITOLAK, DB tak berubah.
	if _, err := st.UpdateArticleURL(id, "https://lain.test/z", "ngawur"); err == nil {
		t.Error("method 'ngawur' harusnya DITOLAK (whitelist writer)")
	}
	// Guard scheme non-http(s) → DITOLAK.
	if _, err := st.UpdateArticleURL(id, "ftp://lain.test/z", "wayback"); err == nil {
		t.Error("scheme ftp harusnya DITOLAK")
	}
	// Guard host kosong → DITOLAK.
	if _, err := st.UpdateArticleURL(id, "https://", "wayback"); err == nil {
		t.Error("URL tanpa host harusnya DITOLAK")
	}
	var urlAkhir string
	if err := st.db.QueryRow(`SELECT article_url FROM articles WHERE id = ?`, id).Scan(&urlAkhir); err != nil {
		t.Fatalf("baca ulang: %v", err)
	}
	if urlAkhir != "https://web.archive.org/web/2026/x" {
		t.Errorf("article_url setelah guard = %q — mau tak berubah (wayback ke-2)", urlAkhir)
	}

	// id tak ada → 0, tanpa error (pola UpdateArticleAbstract — caller menghitung).
	if n4, err := st.UpdateArticleURL(999999, urlBaru, "wayback"); err != nil || n4 != 0 {
		t.Errorf("id tak ada = %d/%v — mau 0,nil", n4, err)
	}
}

// TestLiveJournalURLs — kandidat tier substitusi dari journal_urls:
// HANYA http_status=200 (sudah terverifikasi hidup); NULL (belum dicek)
// dan non-200 DITOLAK. Urut url (determinisme).
func TestLiveJournalURLs(t *testing.T) {
	st := seedHostMapDB(t)
	cek := "2026-12-16T00:00:00Z"
	if _, err := st.UpsertJournalURL(1, "https://hidup.test/j", "ojs", "sinta", ptrInt(200), "https://hidup.test/j", cek); err != nil {
		t.Fatalf("upsert 200: %v", err)
	}
	if _, err := st.UpsertJournalURL(1, "https://belum.test/j", "ojs", "garuda", nil, "", ""); err != nil {
		t.Fatalf("upsert null: %v", err)
	}
	if _, err := st.UpsertJournalURL(1, "https://mati.test/j", "ojs", "garuda", ptrInt(403), "https://mati.test/j", cek); err != nil {
		t.Fatalf("upsert 403: %v", err)
	}
	got, err := st.LiveJournalURLs(1)
	if err != nil {
		t.Fatalf("LiveJournalURLs: %v", err)
	}
	if len(got) != 1 || got[0] != "https://hidup.test/j" {
		t.Errorf("kandidat = %v — mau hanya https://hidup.test/j", got)
	}
	// Jurnal tanpa kandidat → kosong, tanpa error.
	if got, err := st.LiveJournalURLs(4242); err != nil || len(got) != 0 {
		t.Errorf("jurnal kosong = %v/%v — mau [],nil", got, err)
	}
}

// TestJournalISSN — verifikasi otomatis kandidat MANUAL (approve user:
// "diverifikasi ISSN otomatis oleh scraper"): ISSN kedua kolom journals.
func TestJournalISSN(t *testing.T) {
	st := seedHostMapDB(t)
	p, e, err := st.JournalISSN(1)
	if err != nil {
		t.Fatalf("JournalISSN: %v", err)
	}
	if p != "12345678" || e != "87654321" {
		t.Errorf("issn = %q/%q — mau 12345678/87654321", p, e)
	}
	if _, _, err := st.JournalISSN(9999); err == nil {
		t.Error("jid tak ada harusnya error (jujur)")
	}
}

func ptrInt(v int) *int { return &v }
