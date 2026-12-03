package ojs

import (
	"errors"
	"os"
	"path/filepath"
	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
	"testing"
)

// errNetwork = simulasi kegagalan jaringan tanpa respons (transien).
var errNetwork = errors.New("network down")

// ==== repair_test.go — A3 repair lazy ISSN + A3b fixture garuda (approve 3 Des 2026) ====
//
// A3: canonical gagal dgn RESPONS FINAL (bukan transien murni) → repair lazy
// per ISSN: GET OpenAlex sources/issn:{hyphen} → bila kosong GET DOAJ
// api/search/journals/{key} → kandidat baru → resolve ulang.
// A3b: kandidat "Home Page" dari fixture view-*.html (offline — pola
// e7gHomeMap) utk jurnal BELUM resolved.

// seedISSN = jurnal + ISSN terisi (seedJournal biasa tak punya kolom ISSN).
func seedISSN(t *testing.T, st *storage.Store, id int64, urls map[string]string, eissn, pissn string) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: int(id), Name: "Jurnal Repair", SintaRank: 1, SourcePage: 1,
		PrintISSN: pissn, ElectronicISSN: eissn,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for u, src := range urls {
		if _, err := st.UpsertJournalURL(id, u, "ojs", src, nil, "", ""); err != nil {
			t.Fatalf("UpsertJournalURL %s: %v", u, err)
		}
	}
}

// openalexKosong = respons OpenAlex valid tapi TANPA homepage_url (→ lanjut DOAJ).
const openalexKosong = `{"id":"https://openalex.org/s1","display_name":"X","homepage_url":""}`

// doajRef = respons DOAJ dgn ref.journal (URL situs jurnal).
const doajRef = `{"results":[{"bibjson":{"ref":{"journal":"https://ojs.baru.example/"}}}]}`

// TestRepairISSNA3 — rantai penuh: kandidat404 (respons final) → repair lazy
// ISSN → OpenAlex kosong → DOAJ kasih kandidat baru → GET → canonical →
// SOURCE_RESOLVED terminal. Repaired=1; kandidat source "doaj" tercatat.
func TestRepairISSNA3(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "a3.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedISSN(t, st, 1, map[string]string{"https://tua.example/journal": "sinta"},
		"2088351X", "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://tua.example/journal":                     {body: []byte("gone"), status: 404},
		"https://api.openalex.org/sources/issn:2088-351X": {body: []byte(openalexKosong), status: 200},
		"https://doaj.org/api/search/journals/2088351X":   {body: []byte(doajRef), status: 200},
		"https://ojs.baru.example/":                       {body: homeOJS(false), status: 200, final: "https://ojs.baru.example/"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Ranks: []int{1}, Client: g, Logf: t.Logf})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Resolved != 1 {
		t.Errorf("Resolved = %d — mau 1 (repair ISSN menyelamatkan j404)", rep.Resolved)
	}
	if rep.Repaired != 1 {
		t.Errorf("Repaired = %d — mau 1 (kandidat repair ditambah)", rep.Repaired)
	}
	if g.hits["https://api.openalex.org/sources/issn:2088-351X"] != 1 {
		t.Errorf("GET OpenAlex = %d — mau 1", g.hits["https://api.openalex.org/sources/issn:2088-351X"])
	}
	if g.hits["https://doaj.org/api/search/journals/2088351X"] != 1 {
		t.Errorf("GET DOAJ = %d — mau 1", g.hits["https://doaj.org/api/search/journals/2088351X"])
	}
	// Kandidat repair tercatat di journal_urls (source doaj — audit jujur).
	targets, err := st.OjsTargets([]int{1})
	if err != nil {
		t.Fatalf("OjsTargets: %v", err)
	}
	ada := false
	for _, c := range targets[0].Candidates {
		if c.URL == "https://ojs.baru.example/" && c.Source == "doaj" {
			ada = true
		}
	}
	if !ada {
		t.Errorf("kandidat repair source=doaj tak tercatat: %+v", targets[0].Candidates)
	}
}

// TestRepairISSNSkipKandidatAPISudahAda — idempoten: kandidat source
// openalex/doaj sudah ada (pernah repair) → TANPA GET API sama sekali.
func TestRepairISSNSkipKandidatAPISudahAda(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "a3b.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedISSN(t, st, 1, map[string]string{
		"https://tua.example/journal":  "sinta",
		"https://api.openalex.org/isi": "openalex", // penanda: repair sudah pernah jalan
	}, "2088351X", "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://tua.example/journal":  {body: []byte("gone"), status: 404},
		"https://api.openalex.org/isi": {body: []byte("gone"), status: 404},
	}}
	rep, err := RunOJSStage(st, StageConfig{Ranks: []int{1}, Client: g, Logf: t.Logf})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Repaired != 0 {
		t.Errorf("Repaired = %d — mau 0 (idempoten: kandidat API sudah ada)", rep.Repaired)
	}
	if rep.NoCanonical != 1 {
		t.Errorf("NoCanonical = %d — mau 1", rep.NoCanonical)
	}
	for u, n := range g.hits {
		if u == "https://api.openalex.org/sources/issn:2088-351X" || u == "https://doaj.org/api/search/journals/2088351X" {
			t.Errorf("GET API %s = %d — mau 0 (repair skip)", u, n)
		}
	}
}

// TestRepairISSNTransienMurniTanpaRepair — semua kandidat status-0 (jaringan)
// = transien murni → TANPA repair (spec: hanya bila respons final).
func TestRepairISSNTransienMurniTanpaRepair(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "a3c.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedISSN(t, st, 1, map[string]string{"https://tua.example/journal": "sinta"},
		"2088351X", "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://tua.example/journal": {err: errNetwork},
	}}
	rep, err := RunOJSStage(st, StageConfig{Ranks: []int{1}, Client: g, Logf: t.Logf})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Err != 1 {
		t.Errorf("Err = %d — mau 1 (transien murni, rerun wajib)", rep.Err)
	}
	if rep.Repaired != 0 {
		t.Errorf("Repaired = %d — mau 0 (transien murni tanpa repair)", rep.Repaired)
	}
	if g.hits["https://api.openalex.org/sources/issn:2088-351X"] != 0 ||
		g.hits["https://doaj.org/api/search/journals/2088351X"] != 0 {
		t.Errorf("GET API terjadi (openalex=%d doaj=%d) — mau 0 (transien murni)",
			g.hits["https://api.openalex.org/sources/issn:2088-351X"],
			g.hits["https://doaj.org/api/search/journals/2088351X"])
	}
}

// TestFixtureHomeA3b — kandidat home dari fixture view (offline) utk jurnal
// BELUM resolved; jurnal resolved TAK disentuh; jurnal tanpa match garuda
// TAK disentuh.
func TestFixtureHomeA3b(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "a3d.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// j1: unresolved + match garuda view/123 → fixture view-123 kasih home baru.
	seedISSN(t, st, 1, map[string]string{"https://tua.example/journal": "sinta"}, "", "")
	if err := st.UpsertGarudaMatch(storage.GarudaMatch{
		JournalID: 1, Status: "matched", GarudaID: 123,
		GarudaURL: "https://garuda.kemdiktisaintek.go.id/journal/view/123",
	}); err != nil {
		t.Fatalf("UpsertGarudaMatch: %v", err)
	}
	// j2: SUDAH resolved + match garuda view/456 → fixture tak boleh menyentuh.
	seedISSN(t, st, 2, map[string]string{}, "", "")
	if err := st.SetPhase2(2, "", []string{FlagSourceResolved}, nil, ""); err != nil {
		t.Fatalf("SetPhase2 j2: %v", err)
	}
	if err := st.UpsertGarudaMatch(storage.GarudaMatch{
		JournalID: 2, Status: "matched", GarudaID: 456,
		GarudaURL: "https://garuda.kemdiktisaintek.go.id/journal/view/456",
	}); err != nil {
		t.Fatalf("UpsertGarudaMatch j2: %v", err)
	}
	// j3: tanpa match garuda → fixture apa pun tak menyentuh.
	seedISSN(t, st, 3, map[string]string{}, "", "")

	dir := t.TempDir()
	fixtures := map[string]string{
		"view-123.html": `<html><body><div class="j-meta-title">J1</div>` +
			`<h5><a href="https://ojs.fixture.example/" target="_blank">Home Page</a></h5></body></html>`,
		"view-456.html": `<html><body><div class="j-meta-title">J2</div>` +
			`<h5><a href="https://ojs.resolved.example/" target="_blank">Home Page</a></h5></body></html>`,
	}
	for name, isi := range fixtures {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(isi), 0o644); err != nil {
			t.Fatalf("tulis fixture %s: %v", name, err)
		}
	}

	g := &fakeGetter{responses: map[string]fakeResp{}}
	rep, err := RunOJSStage(st, StageConfig{
		Ranks: []int{1}, Client: g, Logf: t.Logf, FixtureDir: dir,
	})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.FixtureCand != 1 {
		t.Errorf("FixtureCand = %d — mau 1 (hanya j1 unresolved)", rep.FixtureCand)
	}
	targets, err := st.OjsTargets([]int{1})
	if err != nil {
		t.Fatalf("OjsTargets: %v", err)
	}
	byID := map[int64][]storage.OjsCand{}
	for _, tg := range targets {
		byID[tg.ID] = tg.Candidates
	}
	adaJ1 := false
	for _, c := range byID[1] {
		if c.URL == "https://ojs.fixture.example/" && c.Source == "garuda" {
			adaJ1 = true
		}
	}
	if !adaJ1 {
		t.Errorf("j1 tanpa kandidat fixture: %+v", byID[1])
	}
	for _, c := range byID[2] {
		if c.URL == "https://ojs.resolved.example/" {
			t.Errorf("j2 resolved tak boleh disentuh fixture: %+v", byID[2])
		}
	}
}
