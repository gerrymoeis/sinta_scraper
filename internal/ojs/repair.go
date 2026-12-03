package ojs

import (
	"net/url"
	"sinta-scraper/internal/garuda"
	"sinta-scraper/internal/storage"
)

// ==== repair.go — A3 + A3b (approve user 3 Des 2026) =========================
//
// A3  = repair lazy ISSN HANYA bila canonical gagal dgn RESPONS FINAL (bukan
//       transien murni — spec plan §5): GET OpenAlex sources/issn:{hyphen} →
//       homepage_url; bila kosong GET DOAJ api/search/journals/{key} →
//       ref.journal → kandidat baru (source openalex/doaj) → resolve ulang.
//       Idempoten: kandidat source openalex/doaj sudah ada → tanpa GET API.
// A3b = kandidat "Home Page" dari fixture view-*.html (OFFLINE — pola
//       e7gHomeMap cmd/garuda) utk jurnal BELUM resolved.

// DefaultFixtureDir = fixture view lama (data statis repo; dir tak ada →
// A3b skip halus tanpa error).
const DefaultFixtureDir = "data/stage2/fixtures"

// cobaRepairISSN = rantai repair A3. Mengembalikan (URL, source) kandidat
// baru yang lolos validasi, atau ("", "") bila tak ada hasil / skip.
// GET API di sini (getRetry — 1× retry transien); upsert & resolve ulang
// di caller (processJournal) supaya urutan jujur: kandidat masuk DB SETELAH
// GET sukses.
func cobaRepairISSN(cfg StageConfig, t *storage.OjsTarget, cands []storage.OjsCand) (string, string) {
	// Idempoten: kandidat dari repair sebelumnya sudah ada di journal_urls
	// (source openalex/doaj) → jangan GET API lagi (run depan pakai kandidat
	// itu sbg kandidat biasa).
	for _, c := range cands {
		if c.Source == "openalex" || c.Source == "doaj" {
			return "", ""
		}
	}
	// ISSN: eissn dulu → pissn (NormISSN — polos utk DOAJ; HyphenISSN utk OpenAlex).
	issn := garuda.NormISSN(t.EISSN)
	if issn == "" {
		issn = garuda.NormISSN(t.PISSN)
	}
	if issn == "" {
		return "", ""
	}
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		seen[c.URL] = true
	}
	// 1) OpenAlex homepage (doc 17 §4.2 — terbukti basi, jadi tetap diverifikasi).
	if body, st, _, err := getRetry(cfg, "https://api.openalex.org/sources/issn:"+garuda.HyphenISSN(issn), ""); err == nil && st == 200 {
		if u, err := garuda.OpenAlexHomepage(body); err == nil && u != "" && !seen[u] && kandidatValid(u) {
			return u, "openalex"
		}
	}
	// 2) DOAJ bibjson.ref.journal (fallback bila OpenAlex kosong/dup/tak valid).
	if body, st, _, err := getRetry(cfg, "https://doaj.org/api/search/journals/"+issn, ""); err == nil && st == 200 {
		if u, err := garuda.DoajRefJournal(body); err == nil && u != "" && !seen[u] && kandidatValid(u) {
			return u, "doaj"
		}
	}
	return "", ""
}

// kandidatValid = URL layak jadi kandidat driver (scheme http/https + host).
func kandidatValid(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// fixtureHomeCandidates = A3b: tambah kandidat home dari fixture view
// (offline, 0 GET API) utk jurnal BELUM resolved yang belum punya kandidat
// itu. Kandidat baru di-Upsert (kind ojs, source "garuda" — pola E7g) lalu
// diappend ke targets supaya driver GET di loop berjalan. Mengembalikan
// jumlah kandidat ditambah (FixtureCand).
func fixtureHomeCandidates(store *storage.Store, cfg StageConfig,
	targets []storage.OjsTarget, logf func(string, ...any)) int {
	dir := cfg.FixtureDir
	if dir == "" {
		dir = DefaultFixtureDir
	}
	homes, tanpaLink, err := garuda.FixtureHomeMap(store, dir)
	if err != nil {
		logf("[ojs] A3b fixture %s: dilewati — %v", dir, err)
		return 0
	}
	n := 0
	for i := range targets {
		t := &targets[i]
		if t.Resolved {
			continue // terminal — fixture tak menyentuh
		}
		u := homes[t.ID]
		if u == "" {
			continue
		}
		// Dedupe thd kandidat existing + home + ojs_url (pola dedupeCandidates).
		dup := u == t.HomeURL || u == t.OjsURL
		for _, c := range t.Candidates {
			if c.URL == u {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		// Belum pernah di-GET: http_status NULL + checked_at NULL (konvensi urls.go).
		if _, err := store.UpsertJournalURL(t.ID, u, "ojs", "garuda", nil, "", ""); err != nil {
			logf("[ojs] A3b j%d: upsert kandidat fixture gagal — %v", t.ID, err)
			continue
		}
		t.Candidates = append(t.Candidates, storage.OjsCand{URL: u, Source: "garuda"})
		n++
	}
	if n > 0 || tanpaLink > 0 {
		logf("[ojs] A3b fixture: +%d kandidat home (%d file tanpa link — jujur; %s)", n, tanpaLink, dir)
	}
	return n
}
