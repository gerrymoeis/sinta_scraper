package corpus

// ==== hostmap.go — Tahap B1 (approve user 16 Des 2026): HOST MAP ========
//
// Masalah (log abstract-3, 16 Des): 106 baris gagal SEMUA ber-URL di host
// MATI (dns/refused/timeout) atau doi.org → redirect ke host mati — abstrak
// tak akan pernah terisi selama URL lama dipertahankan. Riset Tahap A
// (16 Des) menguji 6 metode; search engine DITOLAK (fakta CAPTCHA DDG),
// registry basi (tetap Tier-0 repair.go), mirror path-identik & OAI/Wayback
// TERBUKTI → stage hostmap menulis ulang `article_url` ke padanan HIDUP.
//
// Rantai per baris kandidat (HostMapTargets — filter identik A5):
//
//	probe article_url (getRetry: 1 retry transien + limiter T5 bawaan)
//	  200 → Hidup (skip — stage abstract belakangan yang isi)
//	  404/410 → NotFound (terminal, jujur)
//	  403/468 (WAF/CF) ATAU network-err (dns/refused/timeout) → REPAIR
//	  5xx/429/0 habis retry → Gagal (rerun wajib, pola A5)
//	REPAIR — resolve URL lama: bila article_url = doi.org → Crossref
//	`resource.primary.URL` (jangan no-follow doi.org — CF403; fakta Tahap A)
//	lalu rantai tier (hanya menulis bila GET 200 + GERBANG IDENTITAS
//	judulCocok lolos — kecuali browse/OAI yang identitasnya dijamin
//	tautan/DOI record):
//	  (1) substitusi origin — kandidat manual (diverifikasi ISSN otomatis)
//	      + journal_urls status=200; origin sama di-skip (host terbukti mati)
//	  (2) openalex-doi — landing (bukan doi.org) + pdf download→view
//	  (3) browse-toc — {base}/vol{V}/iss{I}/ (pola bepress) + judul TOC
//	  (4) oai-map — discover endpoint {base}/oai → {origin}/oai →
//	      {origin}/do/oai/; peta doi→landing (record tanpa landing dilewati)
//	  (5) site-search — {base}/search/search?query={doi} (OJS) + judul
//	  (6) wayback — archive.org/wayback/available → snapshot https + judul
//	habis → TanpaPadanan (log) · tier kena network-err transien → Gagal
//	(rerun wajib — pola A5 exit 1).
//
// Tulis = store.UpdateArticleURL (guard whitelist + idempoten + jejak
// provenance $.hostfix[]). Urutan stage: TOC → hostmap → abstract.

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/net/html"

	"sinta-scraper/internal/storage"
)

// errHostMapNet = penanda network/transien (429/5xx/err) selama rantai
// tier — pemanggil menghitung Gagal (rerun wajib) vs miss bersih (404 dsb).
var errHostMapNet = errors.New("hostmap: network/transien")

// reISSNTeks = pola ISSN di teks halaman ("1234-5678" / "12345678" /
// "1234-5678X") utk verifikasi otomatis kandidat MANUAL (approve user:
// "diverifikasi ISSN otomatis oleh scraper").
var reISSNTeks = regexp.MustCompile(`\b\d{4}-\d{3}[\dXx]\b|\b\d{7}[\dXx]\b`)

// reDownloadView = pola OJS pdf mirror → landing (fakta Tahap A: pdf
// OpenAlex ijog/IJP memakai `article/download/{id}/{fid}` — derive
// `article/view/{id}` = URL artikel hidup di host mirror).
var reDownloadView = regexp.MustCompile(`(/article/)download/(\d+)(?:/\d+)?/?$`)

// HostMapReport = ringkasan jujur stage hostmap (log + verifikasi exit).
type HostMapReport struct {
	Target       int
	Hidup        int // probe 200 — host masih hidup, dilewati
	Substitusi   int // tier 1: ganti origin (manual/journal_urls)
	OpenAlex     int // tier 2: OpenAlex by DOI
	Browse       int // tier 3: browse TOC vol/iss
	OAI          int // tier 4: peta DOI→landing OAI-PMH
	SiteSearch   int // tier 5: site-search OJS
	Wayback      int // tier 6: snapshot Wayback
	NotFound     int // 404/410 terminal (URL/DOI memang mati)
	TanpaPadanan int // rantai tier habis bersih (jujur — perlu kurasi)
	Gagal        int // network/5xx habis retry → rerun wajib (exit 1)
	GET          int // panggilan getRetry (retry transien tercatat di HTTP global)
	Verified     bool
	VerifyMsg    string
}

// RunHostMap = orkestrator stage hostmap. Error hanya kegagalan fatal
// (client kosong / file mapping rusak / query target / tulis DB); kegagalan
// per-baris masuk report (pola RunAbstractBackfill). Job = per JURNAL
// (kandidat+ISSN+indeks OAI dihitung sekali; satu worker memproses seluruh
// artikel satu jurnal → cache tanpa mutex).
func RunHostMap(store *storage.Store, cfg StageConfig, manualPath string) (*HostMapReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("hostmap: StageConfig.Client wajib (PlainGetter)")
	}
	manual, err := muatHostMapManual(manualPath)
	if err != nil {
		return nil, err
	}
	targets, err := store.HostMapTargets()
	if err != nil {
		return nil, err
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}
	rep := &HostMapReport{Target: len(targets)}

	// Grup per jurnal — urut kemunculan (target sudah ORDER BY id →
	// deterministik); satu jurnal = satu job = satu worker.
	type job struct {
		jid int64
		ts  []storage.HostMapTarget
	}
	var jobsList []job
	byJID := map[int64]int{}
	for _, t := range targets {
		if i, ada := byJID[t.JournalID]; ada {
			jobsList[i].ts = append(jobsList[i].ts, t)
		} else {
			byJID[t.JournalID] = len(jobsList)
			jobsList = append(jobsList, job{jid: t.JournalID, ts: []storage.HostMapTarget{t}})
		}
	}

	jobs := make(chan job)
	hasil := make(chan hmHasil, len(jobsList))
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				k, kerr := buatKonteks(store, cfg, manual, j.jid, j.ts, logf)
				if kerr != nil {
					hasil <- hmHasil{err: kerr}
					continue
				}
				for _, t := range j.ts {
					hasil <- hostMapOne(cfg, store, t, k, logf)
				}
			}
		}()
	}
	go func() {
		for _, j := range jobsList {
			jobs <- j
		}
		close(jobs)
	}()
	go func() {
		wg.Wait()
		close(hasil)
	}()

	var firstErr error
	for h := range hasil {
		rep.Hidup += h.hidup
		rep.Substitusi += h.substitusi
		rep.OpenAlex += h.openalex
		rep.Browse += h.browse
		rep.OAI += h.oai
		rep.SiteSearch += h.siteSearch
		rep.Wayback += h.wayback
		rep.NotFound += h.notFound
		rep.TanpaPadanan += h.tanpaPadanan
		rep.Gagal += h.gagal
		rep.GET += h.get
		if h.err != nil && firstErr == nil {
			firstErr = h.err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}

	rep.Verified = rep.Gagal == 0
	rep.VerifyMsg = fmt.Sprintf(
		"target=%d hidup=%d substitusi=%d openalex=%d browse=%d oai=%d site_search=%d wayback=%d notfound=%d tanpa_padanan=%d gagal=%d get=%d",
		rep.Target, rep.Hidup, rep.Substitusi, rep.OpenAlex, rep.Browse, rep.OAI,
		rep.SiteSearch, rep.Wayback, rep.NotFound, rep.TanpaPadanan, rep.Gagal, rep.GET)
	if rep.Gagal > 0 {
		rep.VerifyMsg += " — BELUM LENGKAP: gagal>0 (network/429/5xx habis retry) → rerun wajib"
	} else {
		rep.VerifyMsg += " — VERIFIED (semua baris terklasifikasi; tanpa_padanan = kandidat perlu kurasi manual)"
	}
	return rep, nil
}

// hmHasil = kontribusi 1 baris (diakumulasi koordinator tanpa lock —
// channel menjamin happen-before; pola abHasil).
type hmHasil struct {
	hidup, substitusi, openalex, browse, oai, siteSearch, wayback int
	notFound, tanpaPadanan, gagal, get                            int
	err                                                           error
}

// hmKonteks = data per-jurnal yang dihitung SEKALI per job (satu worker
// memproses seluruh artikel jurnal → tulis biasa aman, tanpa mutex).
type hmKonteks struct {
	jid      int64
	kandidat []string          // manual (sudah ISSN-verified) + journal_urls 200 — dedupe, urut
	issns    []string          // utk verifikasi ISSN kandidat manual
	needOAI  map[string]bool   // semua DOI target jurnal (indeks OAI sekali jalan)
	oaiPeta  map[string]string // cache doi→landing (lazy, sekali per jurnal)
	oaiDone  bool
	adaNet   bool // sinyal: kena network/transien selama rantai tier → Gagal
}

// buatKonteks = hitung kandidat per jurnal: ISSN jurnal → verifikasi
// kandidat MANUAL (approve user 16 Des — kandidat kurasi wajib cocok ISSN)
// → tambah origin journal_urls status=200 (sudah terverifikasi probe) →
// dedupe. needOAI = seluruh DOI target jurnal.
func buatKonteks(store *storage.Store, cfg StageConfig, manual map[int64][]string,
	jid int64, ts []storage.HostMapTarget, logf func(string, ...any)) (*hmKonteks, error) {
	k := &hmKonteks{jid: jid, needOAI: map[string]bool{}}
	p, e, err := store.JournalISSN(jid)
	if err != nil {
		return nil, err // jurnal hilang = fatal (jujur — bukan kosong sunyi)
	}
	for _, s := range []string{p, e} {
		if s = strings.TrimSpace(s); s != "" {
			k.issns = append(k.issns, s)
		}
	}
	live, err := store.LiveJournalURLs(jid)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	tambah := func(u string) {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		k.kandidat = append(k.kandidat, u)
	}
	for _, cand := range manual[jid] {
		ok, verr := verifikasiISSN(cfg, cand, k.issns)
		if verr != nil {
			// GET gagal (transien) → sinyal Gagal, kandidat tetap dipakai
			// (tier berikutnya boleh mencoba — jangan buang info sia-sia).
			k.adaNet = true
			logf("[hostmap] j%d kandidat manual %s verifikasi GET gagal: %v (tetap dicoba)", jid, cand, verr)
		} else if !ok {
			// ISSN beda = kandidat jurnal LAIN (fakta riset Tahap A) → tolak.
			logf("[hostmap] j%d kandidat manual %s DITOLAK (ISSN tak cocok)", jid, cand)
			continue
		}
		tambah(cand)
	}
	for _, u := range live {
		tambah(u)
	}
	for _, t := range ts {
		if t.DOI != "" {
			k.needOAI[t.DOI] = true
		}
	}
	return k, nil
}

// hostMapOne = probe + (bila perlu) repair SATU baris kandidat.
func hostMapOne(cfg StageConfig, store *storage.Store, t storage.HostMapTarget,
	k *hmKonteks, logf func(string, ...any)) hmHasil {
	var h hmHasil
	t.ArticleURL = strings.TrimSpace(t.ArticleURL)

	// ── Probe ──
	_, st, _, err := getRetry(cfg, t.ArticleURL, "")
	h.get++
	switch {
	case err == nil && st == 200:
		h.hidup = 1
		logf("[hostmap] j%d id=%d HIDUP — %s", t.JournalID, t.ID, t.ArticleURL)
		return h
	case err == nil && (st == 404 || st == 410):
		h.notFound = 1
		logf("[hostmap] j%d id=%d NOT FOUND st=%d — %s (terminal: URL/DOI mati)", t.JournalID, t.ID, st, t.ArticleURL)
		return h
	case err == nil && st != 403 && st != 468:
		// 5xx/429/0 habis retry → transien, rerun wajib (pola A5).
		h.gagal = 1
		logf("[hostmap] j%d id=%d GAGAL st=%d — %s (rerun wajib)", t.JournalID, t.ID, st, t.ArticleURL)
		return h
	}
	// network-err (host mati) ATAU 403/468 (WAF/CF) → lanjut repair.

	// ── Resolve URL lama: doi.org → Crossref resource.primary.URL ──
	oldURL := t.ArticleURL
	if doiOrg(oldURL) && t.DOI != "" {
		crossref := crossrefBase(cfg) + "/works/" + t.DOI
		body, cst, _, cerr := getRetry(cfg, crossref, "")
		h.get++
		switch {
		case cerr != nil:
			k.adaNet = true
			logf("[hostmap] j%d id=%d crossref GET gagal: %v", t.JournalID, t.ID, cerr)
		case cst >= 500 || cst == 429:
			k.adaNet = true
			logf("[hostmap] j%d id=%d crossref st=%d (transien)", t.JournalID, t.ID, cst)
		case cst == 200:
			if u := crossrefResourceURL(body); u != "" {
				logf("[hostmap] j%d id=%d URL lama via crossref: %s", t.JournalID, t.ID, u)
				oldURL = u
			}
		}
	}

	// ── Tier 1: substitusi origin ──
	for _, cand := range k.kandidat {
		newURL, gerr := gantiOrigin(oldURL, cand)
		if gerr != nil {
			continue // origin sama / tak valid — buang GET sia-sia
		}
		body, gst, _, ferr := getRetry(cfg, newURL, "")
		h.get++
		if ferr != nil || gst >= 500 || gst == 429 {
			k.adaNet = true
			continue
		}
		if gst != 200 || !judulCocok(halamanTitle(body), t.Title) {
			continue // bukan 200 ATAU judul beda (kandidat jurnal lain) — jujur
		}
		if h.err = tulisHostfix(store, t, newURL, "host-substitusi", &h, logf); h.err != nil {
			return h
		}
		h.substitusi++
		return h
	}

	// ── Tier 2: OpenAlex by DOI ──
	if t.DOI != "" {
		oax := openAlexBase(cfg) + "/works/doi:" + t.DOI
		body, ost, _, oerr := getRetry(cfg, oax, "")
		h.get++
		switch {
		case oerr != nil:
			k.adaNet = true
		case ost >= 500 || ost == 429:
			k.adaNet = true
		case ost == 200:
			for _, cand := range openAlexWorkURLs(body) {
				if _, gerr := gantiOrigin(oldURL, cand); gerr != nil {
					continue // origin sama (mirror lama = host mati terbukti)
				}
				b2, st2, _, e2 := getRetry(cfg, cand, "")
				h.get++
				if e2 != nil || st2 >= 500 || st2 == 429 {
					k.adaNet = true
					continue
				}
				if st2 != 200 || !judulCocok(halamanTitle(b2), t.Title) {
					continue
				}
				if h.err = tulisHostfix(store, t, cand, "openalex-doi", &h, logf); h.err != nil {
					return h
				}
				h.openalex++
				return h
			}
		}
	}

	// ── Tier 3: browse TOC {base}/vol{V}/iss{I}/ (pola bepress) ──
	if t.VolumeNo > 0 && t.IssueNo > 0 {
		for _, base := range k.kandidat {
			tocURL := fmt.Sprintf("%s/vol%d/iss%d/", base, t.VolumeNo, t.IssueNo)
			entries, terr := fetchTOC(cfg, tocURL)
			if terr != nil {
				if errors.Is(terr, errHostMapNet) {
					k.adaNet = true // network transien → Gagal (rerun)
				}
				continue // st non-200 = miss bersih
			}
			u, ok := cocokTOC(entries, t.Title)
			if !ok {
				continue
			}
			_, st2, _, e2 := getRetry(cfg, u, "")
			h.get++
			if e2 != nil || st2 >= 500 || st2 == 429 {
				k.adaNet = true
				continue
			}
			if st2 != 200 {
				continue
			}
			// Identitas dijamin tautan TOC (judul anchor sudah judulCocok).
			if h.err = tulisHostfix(store, t, u, "browse-toc", &h, logf); h.err != nil {
				return h
			}
			h.browse++
			return h
		}
	}

	// ── Tier 4: peta DOI→landing dari OAI-PMH (indeks sekali per jurnal) ──
	if t.DOI != "" {
		peta := petaOAI(cfg, k, logf)
		landing := peta[t.DOI]
		if landing != "" {
			if _, gerr := gantiOrigin(oldURL, landing); gerr == nil {
				_, st2, _, e2 := getRetry(cfg, landing, "")
				h.get++
				switch {
				case e2 != nil || st2 >= 500 || st2 == 429:
					k.adaNet = true
				case st2 == 200:
					// Identitas dijamin kecocokan DOI record OAI.
					if h.err = tulisHostfix(store, t, landing, "oai-map", &h, logf); h.err != nil {
						return h
					}
					h.oai++
					return h
				}
			}
		}
	}

	// ── Tier 5: site-search OJS (query=doi — pengganti search engine) ──
	if t.DOI != "" {
		for _, base := range k.kandidat {
			u, ok := siteSearchOJS(cfg, base, t.DOI, t.Title)
			if !ok {
				continue
			}
			_, st2, _, e2 := getRetry(cfg, u, "")
			h.get++
			if e2 != nil || st2 >= 500 || st2 == 429 {
				k.adaNet = true
				continue
			}
			if st2 != 200 {
				continue
			}
			if h.err = tulisHostfix(store, t, u, "site-search", &h, logf); h.err != nil {
				return h
			}
			h.siteSearch++
			return h
		}
	}

	// ── Tier 6: Wayback (sumber terakhir — fakta Tahap A: snapshot ada) ──
	wb := waybackBase(cfg) + "/available?url=" + url.QueryEscape(oldURL)
	body, wst, _, werr := getRetry(cfg, wb, "")
	h.get++
	switch {
	case werr != nil:
		k.adaNet = true
	case wst >= 500 || wst == 429:
		k.adaNet = true
	case wst == 200:
		if snap, ok := parseWaybackAvailable(body); ok {
			b2, st2, _, e2 := getRetry(cfg, snap, "")
			h.get++
			switch {
			case e2 != nil || st2 >= 500 || st2 == 429:
				k.adaNet = true
			case st2 == 200 && judulCocok(halamanTitle(b2), t.Title):
				if h.err = tulisHostfix(store, t, snap, "wayback", &h, logf); h.err != nil {
					return h
				}
				h.wayback++
				return h
			}
		}
	}

	// ── Habis ──
	if k.adaNet {
		h.gagal = 1 // ada network/transien selama rantai → rerun wajib
		logf("[hostmap] j%d id=%d GAGAL (network di rantai tier) — %s (rerun wajib)", t.JournalID, t.ID, t.ArticleURL)
	} else {
		h.tanpaPadanan = 1
		logf("[hostmap] j%d id=%d TANPA PADANAN — %s (rantai tier habis bersih; perlu kurasi)", t.JournalID, t.ID, t.ArticleURL)
	}
	return h
}

// tulisHostfix = wrapper UpdateArticleURL (guard sudah di storage); n=0
// berarti URL sudah sama (idempoten / tulisan pihak lain) → tetap sukses.
func tulisHostfix(store *storage.Store, t storage.HostMapTarget, newURL, method string,
	h *hmHasil, logf func(string, ...any)) error {
	n, err := store.UpdateArticleURL(t.ID, newURL, method)
	if err != nil {
		return fmt.Errorf("hostmap: tulis id=%d: %w", t.ID, err)
	}
	logf("[hostmap] j%d id=%d REWRITE %s → %s (rows=%d)", t.JournalID, t.ID, t.ArticleURL, newURL, n)
	return nil
}

// ==== Helper murni (diuji hermetis tanpa jaringan) ====

// gantiOrigin = tuang origin kandidat ke URL lama (path+query utuh —
// mirror path-identik fakta Tahap A). Origin SAMA ditolak (host sudah
// terbukti mati — buang GET sia-sia).
func gantiOrigin(lama, baru string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(lama))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("hostmap: URL lama %q tak valid", lama)
	}
	b, err := url.Parse(strings.TrimSpace(baru))
	if err != nil || b.Host == "" || (b.Scheme != "http" && b.Scheme != "https") {
		return "", fmt.Errorf("hostmap: kandidat %q tak valid", baru)
	}
	if strings.EqualFold(u.Host, b.Host) {
		return "", fmt.Errorf("hostmap: origin sama %q (host terbukti mati)", baru)
	}
	out := *u
	out.Scheme, out.Host = b.Scheme, b.Host
	out.User = nil
	return out.String(), nil
}

// doiOrg = apakah URL ber-host doi.org (redirector — bukan padanan).
func doiOrg(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Host)
	return h == "doi.org" || h == "www.doi.org"
}

// crossrefBase/OpenAlexBase/WaybackBase = base API tier resolver — field
// StageConfig "" → default publik (test inject httptest/mock → hermetis).
func crossrefBase(cfg StageConfig) string {
	if cfg.CrossrefBase != "" {
		return cfg.CrossrefBase
	}
	return "https://api.crossref.org"
}

func openAlexBase(cfg StageConfig) string {
	if cfg.OpenAlexBase != "" {
		return cfg.OpenAlexBase
	}
	return "https://api.openalex.org"
}

func waybackBase(cfg StageConfig) string {
	if cfg.WaybackBase != "" {
		return cfg.WaybackBase
	}
	return "https://archive.org/wayback"
}

// crossrefResourceURL = `message.resource.primary.URL` (fakta Tahap A:
// SATU-satunya pendedah URL lama tanpa no-follow doi.org/CF403). URL
// message (doi.org) TAK dipakai — memang redirect ke host mati.
func crossrefResourceURL(body []byte) string {
	var m struct {
		Message struct {
			Resource *struct {
				Primary *struct {
					URL string `json:"URL"`
				} `json:"primary"`
			} `json:"resource"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return ""
	}
	if m.Message.Resource == nil || m.Message.Resource.Primary == nil {
		return ""
	}
	u := strings.TrimSpace(m.Message.Resource.Primary.URL)
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
		return ""
	}
	return u
}

// openAlexWorkURLs = kandidat URL dari `results[]` OpenAlex: landing
// (BUKAN doi.org — redirector) + pdf mirror → derive view (pola OJS
// download→view). Urut: landing dulu, lalu pdf; dedupe.
func openAlexWorkURLs(body []byte) []string {
	var w struct {
		Results []struct {
			PrimaryLocation *struct {
				LandingPageURL string `json:"landing_page_url"`
			} `json:"primary_location"`
			BestOALocation *struct {
				PDFURL string `json:"pdf_url"`
			} `json:"best_oa_location"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	tambah := func(raw string) {
		u := strings.TrimSpace(raw)
		if u == "" || seen[u] {
			return
		}
		p, err := url.Parse(u)
		if err != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
			return
		}
		h := strings.ToLower(p.Host)
		if h == "doi.org" || h == "www.doi.org" {
			return // redirector ke host mati — bukan padanan
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, r := range w.Results {
		if r.PrimaryLocation != nil {
			tambah(r.PrimaryLocation.LandingPageURL)
		}
		if r.BestOALocation != nil {
			tambah(reDownloadView.ReplaceAllString(r.BestOALocation.PDFURL, "${1}view/${2}"))
		}
	}
	return out
}

// parseWaybackAvailable = `archived_snapshots.closest` — wajib available +
// status 200 (halaman error arsip bukan padanan); http → https (aturan
// Wayback, fakta Tahap A).
func parseWaybackAvailable(body []byte) (string, bool) {
	var w struct {
		ArchivedSnapshots struct {
			Closest *struct {
				Status    string `json:"status"`
				Available bool   `json:"available"`
				URL       string `json:"url"`
			} `json:"closest"`
		} `json:"archived_snapshots"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return "", false
	}
	c := w.ArchivedSnapshots.Closest
	if c == nil || !c.Available || c.Status != "200" {
		return "", false
	}
	u := strings.TrimSpace(c.URL)
	if u == "" {
		return "", false
	}
	if strings.HasPrefix(u, "http://") {
		u = "https://" + strings.TrimPrefix(u, "http://")
	}
	if !strings.HasPrefix(u, "https://") {
		return "", false
	}
	return u, true
}

// muatHostMapManual = file mapping kurasi (approve user 16 Des: file
// mapping manual). File tak ada → map kosong TANPA error (stage jalan
// tanpa kandidat manual); JSON/URL/key rusak → error (kurasi wajib valid —
// teliti, typo tak boleh diam).
func muatHostMapManual(path string) (map[int64][]string, error) {
	out := map[int64][]string{}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("hostmap-manual: baca %s: %w", path, err)
	}
	var f struct {
		Journals map[string][]string `json:"journals"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("hostmap-manual: %s bukan JSON valid: %w", path, err)
	}
	for k, urls := range f.Journals {
		jid, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("hostmap-manual: key journal %q bukan angka", k)
		}
		for _, u := range urls {
			u = strings.TrimSpace(u)
			p, perr := url.Parse(u)
			if perr != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
				return nil, fmt.Errorf("hostmap-manual: j%d URL %q bukan http(s) valid", jid, u)
			}
			out[jid] = append(out[jid], u)
		}
	}
	return out, nil
}

// verifikasiISSN = gerbang otomatis kandidat MANUAL: halaman kandidat
// wajib MEMUAT salah satu ISSN jurnal (fakta Tahap A: kandidat kurasi bisa
// jurnal lain). Jurnal tanpa ISSN di DB → verifikasi dilewati (tak bisa
// dicek — jujur). GET gagal → false+error (tak pernah pakai kandidat tak
// terverifikasi secara diam-diam).
func verifikasiISSN(cfg StageConfig, kandidat string, issns []string) (bool, error) {
	if len(issns) == 0 {
		return true, nil
	}
	body, st, _, err := getRetry(cfg, kandidat, "")
	if err != nil {
		return false, err
	}
	if st != 200 {
		return false, nil
	}
	set := map[string]bool{}
	for _, s := range issns {
		s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
		if s != "" {
			set[s] = true
		}
	}
	for _, m := range reISSNTeks.FindAllString(string(body), -1) {
		n := strings.ToUpper(strings.ReplaceAll(m, "-", ""))
		if set[n] {
			return true, nil
		}
	}
	return false, nil
}

// ==== Tier 3: browse TOC (pola bepress vol/iss/seq) ====

// tocEntry = 1 entri TOC (URL absolut hasil resolve + teks anchor).
type tocEntry struct {
	URL   string
	Title string
}

// fetchTOC = ambil daftar artikel 1 halaman TOC isu — HANYA tautan di
// bawah prefix tocURL (tautan asing/about dibuang); URL relatif di-resolve
// terhadap tocURL.
func fetchTOC(cfg StageConfig, tocURL string) ([]tocEntry, error) {
	body, st, _, err := getRetry(cfg, tocURL, "")
	if err != nil {
		return nil, fmt.Errorf("%w: toc GET %s: %v", errHostMapNet, tocURL, err)
	}
	if st != 200 {
		return nil, fmt.Errorf("hostmap: toc st=%d — %s", st, tocURL)
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("hostmap: parse toc %s: %w", tocURL, err)
	}
	base, err := url.Parse(tocURL)
	if err != nil {
		return nil, fmt.Errorf("hostmap: toc URL %q: %w", tocURL, err)
	}
	var out []tocEntry
	walkHTML(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		href := getAttrLocal(n, "href")
		if href == "" {
			return
		}
		ref, err := url.Parse(href)
		if err != nil {
			return
		}
		u := base.ResolveReference(ref).String()
		if !strings.HasPrefix(u, tocURL) {
			return // di luar isu ini (tautan asing) — jujur
		}
		judul := strings.TrimSpace(nodeText(n))
		if judul == "" {
			return
		}
		out = append(out, tocEntry{URL: u, Title: judul})
	})
	return out, nil
}

// cocokTOC = cari entri TOC dgn gerbang identitas judulCocok (dua arah —
// anchor "Judul : Jurnal" tetap cocok dgn judul DB polos).
func cocokTOC(arts []tocEntry, judul string) (string, bool) {
	for _, a := range arts {
		if judulCocok(a.Title, judul) {
			return a.URL, true
		}
	}
	return "", false
}

// ==== Tier 4: OAI-PMH ====

// cariEndpointOAI = temukan endpoint OAI hidup: {base}/oai (pola OJS) →
// {origin}/oai → {origin}/do/oai/ (pola bepress — fakta Tahap A: jdi
// hanya punya /do/oai/). Probe = Identify; body ber-<error> / non-200 /
// network → lanjut kandidat berikutnya.
func cariEndpointOAI(cfg StageConfig, base string) (string, bool) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	origin := u.Scheme + "://" + u.Host
	kandidat := []string{base + "/oai"}
	if origin+"/oai" != base+"/oai" {
		kandidat = append(kandidat, origin+"/oai")
	}
	kandidat = append(kandidat, origin+"/do/oai/")
	seen := map[string]bool{}
	for _, ep := range kandidat {
		if seen[ep] {
			continue
		}
		seen[ep] = true
		body, st, _, gerr := getRetry(cfg, ep+"?verb=Identify", "")
		if gerr != nil || st != 200 {
			continue
		}
		s := string(body)
		if strings.Contains(s, "<error") || !strings.Contains(s, "<Identify") {
			continue
		}
		return ep, true
	}
	return "", false
}

// petaOAI = indeks doi→landing SEKALI per jurnal (lazily): telusuri
// endpoint tiap kandidat sampai seluruh needOAI ketemu. Kegagalan tier
// dicatat jujur (network → konteks.adaNet; miss bersih → lanjut kandidat).
func petaOAI(cfg StageConfig, k *hmKonteks, logf func(string, ...any)) map[string]string {
	if k.oaiDone {
		return k.oaiPeta
	}
	k.oaiDone = true
	k.oaiPeta = map[string]string{}
	if len(k.needOAI) == 0 {
		return k.oaiPeta
	}
	for _, base := range k.kandidat {
		ep, ok := cariEndpointOAI(cfg, base)
		if !ok {
			continue
		}
		peta, err := indexOAI(cfg, ep, "", k.needOAI, logf)
		if err != nil {
			if errors.Is(err, errHostMapNet) {
				k.adaNet = true
			}
			logf("[hostmap] j%d indeks OAI %s gagal: %v", k.jid, ep, err)
			continue
		}
		for d, u := range peta {
			if _, ada := k.oaiPeta[d]; !ada {
				k.oaiPeta[d] = u
			}
		}
		lengkap := true
		for d := range k.needOAI {
			if k.oaiPeta[d] == "" {
				lengkap = false
				break
			}
		}
		if lengkap {
			break
		}
	}
	return k.oaiPeta
}

// indexOAI = telusuri ListRecords (resumptionToken; cap MaxPages) → peta
// doi→landing utk `need`. Record TANPA landing http(s)-tanpa-pdf dilewati
// (fakta Tahap A: record bepress hanya doi+pdf → bukan padanan landing).
// <error> (noRecordsMatch dsb) = akhir data (bukan kegagalan). Error
// network/429/5xx dibungkus errHostMapNet (pemanggil menghitung Gagal).
func indexOAI(cfg StageConfig, endpoint, set string, need map[string]bool,
	logf func(string, ...any)) (map[string]string, error) {
	peta := map[string]string{}
	q := url.Values{"verb": {"ListRecords"}, "metadataPrefix": {"oai_dc"}}
	if set != "" {
		q.Set("set", set)
	}
	maxPages := cfg.MaxPages
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}
	for hal := 0; hal < maxPages; hal++ {
		u := endpoint + "?" + q.Encode()
		body, st, _, err := getRetry(cfg, u, "")
		if err != nil {
			return peta, fmt.Errorf("%w: GET %s: %v", errHostMapNet, u, err)
		}
		if st >= 500 || st == 429 {
			return peta, fmt.Errorf("%w: GET %s st=%d", errHostMapNet, u, st)
		}
		if st != 200 {
			return peta, fmt.Errorf("hostmap: oai GET %s st=%d", u, st)
		}
		recs, token, adaError, perr := parseOAIPage(body)
		if perr != nil {
			return peta, fmt.Errorf("hostmap: oai parse %s: %w", u, perr)
		}
		for _, rec := range recs {
			doi, landing := "", ""
			for _, id := range rec {
				id = strings.TrimSpace(id)
				if doi == "" {
					if d := normDOI(id); d != "" {
						doi = d
						continue
					}
				}
				if landing == "" && (strings.HasPrefix(id, "http://") || strings.HasPrefix(id, "https://")) &&
					!strings.HasSuffix(strings.ToLower(id), ".pdf") {
					landing = id
				}
			}
			if doi == "" || landing == "" {
				continue // tanpa doi / tanpa landing — jujur, dilewati
			}
			if len(need) > 0 && !need[doi] {
				continue
			}
			if _, ada := peta[doi]; !ada {
				peta[doi] = landing
			}
		}
		if adaError {
			break // noRecordsMatch dsb — akhir data
		}
		lengkap := true
		for d := range need {
			if peta[d] == "" {
				lengkap = false
				break
			}
		}
		if lengkap || token == "" {
			break
		}
		if logf != nil {
			logf("[hostmap] oai halaman %d → %d doi (token %s)", hal+1, len(peta), token)
		}
		q = url.Values{"verb": {"ListRecords"}, "resumptionToken": {token}}
	}
	return peta, nil
}

// parseOAIPage = halaman ListRecords → (per-record dc:identifier,
// resumptionToken, ada-<error>, err). Streaming encoding/xml — namespace
// dc:diambil via Name.Local (bepress & OJS sama-sama oai_dc).
func parseOAIPage(body []byte) (recs [][]string, token string, adaError bool, err error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var (
		rec     []string
		inRec   bool
		inMeta  bool
		inIdent bool
		inToken bool
		inError bool
		buf     strings.Builder
	)
	for {
		tok, derr := dec.Token()
		if derr == io.EOF {
			break
		}
		if derr != nil {
			return nil, "", false, derr
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "record":
				inRec = true
				rec = rec[:0]
			case "metadata":
				if inRec {
					inMeta = true
				}
			case "identifier":
				if inMeta {
					inIdent = true
					buf.Reset()
				}
			case "resumptionToken":
				inToken = true
				buf.Reset()
			case "error":
				adaError = true
				inError = true
			}
		case xml.CharData:
			switch {
			case inIdent:
				buf.Write(t)
			case inToken:
				buf.Write(t)
			case inError:
				// pesan error — tak dipakai
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "record":
				if inRec && len(rec) > 0 {
					recs = append(recs, append([]string(nil), rec...))
				}
				inRec, inMeta = false, false
			case "metadata":
				inMeta = false
			case "identifier":
				if inIdent {
					rec = append(rec, strings.TrimSpace(buf.String()))
					inIdent = false
				}
			case "resumptionToken":
				if inToken {
					token = strings.TrimSpace(buf.String())
					inToken = false
				}
			case "error":
				inError = false
			}
		}
	}
	return recs, token, adaError, nil
}

// normDOI = identitas DOI dari dc:identifier ("info:doi/…" · "doi:…" ·
// "https://doi.org/…" · polos "10.…"); bukan DOI → "".
func normDOI(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	for _, p := range []string{"info:doi/", "doi:", "https://doi.org/", "http://doi.org/",
		"https://dx.doi.org/", "http://dx.doi.org/"} {
		if strings.HasPrefix(low, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	if strings.HasPrefix(s, "10.") {
		return s
	}
	return ""
}

// ==== Tier 5: site-search OJS ====

// siteSearchOJS = {base}/search/search?query={doi} (OJS — fakta Tahap A:
// site-search jurnal berfungsi tanpa CAPTCHA) → kandidat pertama dgn
// gerbang identitas judulCocok pada teks anchor. Tanpa hasil → false.
func siteSearchOJS(cfg StageConfig, base, q, judul string) (string, bool) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || q == "" || judul == "" {
		return "", false
	}
	searchURL := base + "/search/search?" + url.Values{"query": {q}}.Encode()
	body, st, _, err := getRetry(cfg, searchURL, "")
	if err != nil || st != 200 {
		return "", false
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", false
	}
	page, err := url.Parse(searchURL)
	if err != nil {
		return "", false
	}
	var hasil string
	ada := false
	walkHTML(doc, func(n *html.Node) {
		if ada || n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		href := getAttrLocal(n, "href")
		if href == "" {
			return
		}
		ref, rerr := url.Parse(href)
		if rerr != nil {
			return
		}
		abs := page.ResolveReference(ref).String()
		if abs != base && !strings.HasPrefix(abs, base+"/") {
			return // di luar situs jurnal — jujur
		}
		if judulCocok(strings.TrimSpace(nodeText(n)), judul) {
			hasil, ada = abs, true
		}
	})
	return hasil, ada
}

// halamanTitle = <title> halaman utk gerbang identitas (parse sekali).
func halamanTitle(body []byte) string {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	return pageTitle(doc)
}
