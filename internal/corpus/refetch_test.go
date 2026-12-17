package corpus

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ==== refetch_test.go — E3 (spec enrichment §E3 — 17 Des 2026): parse
// message.funder[] → articles.funding (JSON ringkas — keputusan format:
// JSON array, dicatat di commit) + stage re-fetch RunRefetchStage (resume,
// nol-timpa, rincian GET jujur).
//
// RED: parseFunder / RunRefetchStage belum ada → compile-fail = RED sah.
//
// Etika (spek E3): polite pool mailto · delay per-host T5 bawaan client
// (TANPA mematikan) · volume GET dicatat di log [RINGKASAN].

// TestParseFunder — parser envelope works/{doi}: funder[] ada & kosong.
func TestParseFunder(t *testing.T) {
	cas := []struct{ nama, body, mau string }{
		{"funder lengkap (name+DOI+award)",
			`{"status":"ok","message":{"funder":[
				{"name":"National Science Foundation","DOI":"10.13039/nsf","award":["12345"]}]}}`,
			`[{"name":"National Science Foundation","doi":"10.13039/nsf","award":["12345"]}]`},
		{"funder hanya name",
			`{"message":{"funder":[{"name":"Kemdikbud"}]}}`,
			`[{"name":"Kemdikbud"}]`},
		{"funder kosong [] → \"\" (jujur)",
			`{"status":"ok","message":{"funder":[]}}`, ""},
		{"tanpa key funder → \"\"", `{"status":"ok","message":{"title":["x"]}}`, ""},
		{"bukan JSON → \"\"", `{"status":`, ""},
		{"name kosong saja → \"\" (tak berguna)",
			`{"message":{"funder":[{"name":"  ","DOI":"10.1/x"}]}}`, ""},
	}
	for _, c := range cas {
		if got := parseFunder([]byte(c.body)); got != c.mau {
			t.Errorf("%s:\n got  %s\n want %s", c.nama, got, c.mau)
		}
	}
}

// fakePlain = PlainGetter palsu utk test TANPA jaringan: respons per DOI +
// jejak panggilan (bukti resume: GET ulang hanya yang pending).
type fakeResp struct {
	body   []byte
	status int
	err    error
}

type fakePlain struct {
	byDoi map[string]fakeResp
	calls []string // URL penuh tiap GET (urut)
}

func (f *fakePlain) GetPlain(rawURL, _ string) ([]byte, int, string, error) {
	f.calls = append(f.calls, rawURL)
	doi := rawURL
	if i := strings.Index(doi, "/works/"); i >= 0 {
		doi = doi[i+len("/works/"):]
	}
	if j := strings.Index(doi, "?"); j >= 0 {
		doi = doi[:j]
	}
	r := f.byDoi[doi]
	return r.body, r.status, rawURL, r.err
}

// panggilanSejak = panggilan GET sejak index n (slice in-place aman utk test).
func (f *fakePlain) panggilanSejak(n int) []string { return f.calls[n:] }

// seedRefetchStage = 1 jurnal + 3 artikel ber-DOI (d1 · d2 · d3).
func seedRefetchStage(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "refetchstage.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Stage Refetch", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, doi := range []string{"10.1/d1", "10.1/d2", "10.1/d3"} {
		if err := st.UpsertArticle(storage.ArticleRow{
			JournalID: 1, RecordID: doi, Title: "Artikel " + doi, DOI: doi,
			ArticleURL: "http://j.test/" + doi, Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true,
		}); err != nil {
			t.Fatalf("UpsertArticle: %v", err)
		}
	}
	return st
}

// TestRunRefetchStage — integrasi 3 run: resume (GET hanya pending) ·
// nol-timpa funding · rincian 200/404/error jujur · idempoten (run3 = 0 GET).
func TestRunRefetchStage(t *testing.T) {
	st := seedRefetchStage(t)
	env200Funder := `{"status":"ok","message":{"funder":[
		{"name":"NSF","DOI":"10.13039/nsf","award":["1"]}]}}`
	env200Kosong := `{"status":"ok","message":{"funder":[]}}`

	fk := &fakePlain{byDoi: map[string]fakeResp{
		"10.1/d1": {body: []byte(env200Funder), status: 200},
		"10.1/d2": {status: 404},
		"10.1/d3": {err: errJaringan{}}, // gagal jaringan → retry 1× → tetap gagal
	}}

	// ── run 1 ──
	rep, err := RunRefetchStage(st, fk, "u@t.ac.id", t.Logf)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	// pending=3 · ok=1 · 404=1 · gagal=1 · retry=1 (d3 dicoba 2×) · funding=1
	if rep.Pending != 3 || rep.OK != 1 || rep.NotFound != 1 || rep.Gagal != 1 ||
		rep.Retry != 1 || rep.FundingSet != 1 || rep.FundingKosong != 0 {
		t.Errorf("run1 report = %+v — mau pending3 ok1 4041 gagal1 retry1 set1 kosong0", rep)
	}
	if len(fk.calls) != 4 {
		t.Errorf("run1 GET = %d — mau 4 (d1, d2, d3×2 retry); calls=%v", len(fk.calls), fk.calls)
	}
	// URL wajib polite mailto + route works/{doi}
	if !strings.Contains(fk.calls[0], "api.crossref.org/works/10.1/d1?mailto=u%40t.ac.id") {
		t.Errorf("URL GET pertama = %q — mau route works/{doi}?mailto=…", fk.calls[0])
	}
	// funding terisi utk d1 (JSON persis) · d2/d3 NULL
	got, err := st.ArticleFunding(1, "10.1/d1")
	if err != nil || got != `[{"name":"NSF","doi":"10.13039/nsf","award":["1"]}]` {
		t.Errorf("funding d1 = %q, %v", got, err)
	}
	if got, _ := st.ArticleFunding(1, "10.1/d2"); got != "" {
		t.Errorf("funding d2 = %q — mau NULL", got)
	}

	// ── run 2: d3 kini 200 tanpa funder; d1/d2 TAK boleh di-GET ulang ──
	fk.byDoi["10.1/d3"] = fk.resp(env200Kosong, 200)
	n0 := len(fk.calls)
	rep2, err := RunRefetchStage(st, fk, "u@t.ac.id", t.Logf)
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	ulang := fk.panggilanSejak(n0)
	if len(ulang) != 1 || !strings.Contains(ulang[0], "10.1/d3") {
		t.Errorf("run2 GET = %v — mau HANYA d3 (resume)", ulang)
	}
	// pending=1 ok=1 funding_set=0 (d3 kosong) funding_kosong=1 — nol-timpa
	// d1 tetap (tak di-fetch, tak ditimpa)
	if rep2.Pending != 1 || rep2.OK != 1 || rep2.NotFound != 0 || rep2.Gagal != 0 ||
		rep2.Retry != 0 || rep2.FundingSet != 0 || rep2.FundingKosong != 1 {
		t.Errorf("run2 report = %+v — mau pending1 ok1 set0 kosong1", rep2)
	}
	if got, _ := st.ArticleFunding(1, "10.1/d1"); got != `[{"name":"NSF","doi":"10.13039/nsf","award":["1"]}]` {
		t.Errorf("funding d1 berubah setelah run2 = %q — nol-timpa!", got)
	}

	// ── run 3: semua selesai → 0 GET (idempoten) ──
	n1 := len(fk.calls)
	rep3, err := RunRefetchStage(st, fk, "u@t.ac.id", t.Logf)
	if err != nil {
		t.Fatalf("run3: %v", err)
	}
	if len(fk.calls) != n1 || rep3.Pending != 0 || rep3.OK != 0 {
		t.Errorf("run3: GET tambahan = %d, report = %+v — mau 0 GET, pending0", len(fk.calls)-n1, rep3)
	}
}

// errJaringan = error palsu utk simulasi GetPlain gagal (status 0).
type errJaringan struct{}

func (errJaringan) Error() string { return "dial tcp: connection refused" }

// resp = helper susun fakeResp.
func (f *fakePlain) resp(body string, status int) fakeResp {
	return fakeResp{body: []byte(body), status: status}
}
