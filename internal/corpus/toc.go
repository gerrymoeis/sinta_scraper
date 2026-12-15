package corpus

// ==== toc.go — Tahap D (doc 47 §7-D): STAGE `toc` — issue-TOC harvest + audit ====
//
// Masalah (review data C3, D1/G7): 20+ jurnal artikelnya KURANG dari
// TOC live (audit Lampiran B — missing≥5 total −1.610 + Ulumuna −266);
// re-scrape pola-lama tak menolong (server OAI/crossref stale, doc 47
// §3) → fitur S2b: baca issue_url dari journal_volume_stats → GET
// halaman TOC → daftar artikel → ingest baris HILANG (additive,
// idempoten) → audit Lampiran B dihitung di run yang sama (TOC live vs
// DB, ID unik — bukan issues[].article_count, larangan review).
//
// Kunci anti-artikel-kembar (Q-D2, approve user 11 Des):
//
//	1. ID OJS — pola article/(?:view/)?(\d+) di record_id/article_url;
//	2. guard judul ternormalisasi pada (vol,no) SAMA — baris crossref
//	   (doi.org, tanpa ID OJS — 1.190 baris di 21 jid scope) tertangkap
//	   tanpa risiko salah-skip tinggi (validitas #1).
//
// Skip bila salah satu cocok → nol duplikat baru (additive, #4). Baris
// TOC: source=`toc` · record_id=URL absolut artikel · vol/no/year dari
// JSON issue · language=unknown jujur · is_complete=true (Q-D4 —
// "lengkap dari sumbernya" konsisten deriveArticle) · abstract NULL →
// otomatis kandidat backfill A5 pada -stages=abstract berikutnya.
//
// Etika: 1 GET/issue via getRetry (limiter per-host T5 bawaan +
// solver gate 403/468 pola C3b-C) — delay TAK DIUBAH. Tanpa cap GET:
// semua issue terisi ikut diaudit (cap membuat under tak-0 permanen).

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
)

var (
	// Anchor dgn href (lazy — atribut sebelum href ikut tercakup) + teks
	// non-greedy sampai </a> pertama (anchor OJS tak bersarang).
	reTOCArticleAnchor = regexp.MustCompile(`(?s)<a\s+[^>]*?href="([^"]*)"[^>]*>(.*?)</a>`)
	reArticlePathID    = regexp.MustCompile(`article/(?:view/)?(\d+)`)
	// reHTMLTag = strip-tag dipakai bersama ParseOSCMTOC (landing.go).
)

// TOCArticle = 1 entri artikel dari halaman TOC issue.
type TOCArticle struct {
	ID    int64
	Title string // teks anchor (strip-tag + unescape + rapikan spasi)
	URL   string // absolut (resolve vs issue_url)
}

// ParseIssueArticles = parser daftar artikel halaman TOC OJS (S2b).
// ID unik per halaman — anchor ganda per artikel (title + galley) → 1
// baris (pola fix P1-4). Judul kosong = anchor tanpa teks → dilewati
// (bukan artikel bermakna). Urut kemunculan (determinisme).
func ParseIssueArticles(body, issueURL string) []TOCArticle {
	seen := map[int64]bool{}
	var out []TOCArticle
	for _, m := range reTOCArticleAnchor.FindAllStringSubmatch(body, -1) {
		href, rawTitle := m[1], m[2]
		// Trim — fakta j492 (al-ahkam) 11 Des 2026: href "  https://…" (2
		// spasi) → url.Parse gagal ("first path segment … colon") →
		// resolveTOCURL balikkan ref mentah → article_url cacat (85 baris
		// DB; 85 GET abstract pass-5 GAGAL parse tanpa jaringan).
		href = strings.TrimSpace(href)
		idm := reArticlePathID.FindStringSubmatch(href)
		if idm == nil {
			continue // bukan link artikel (nav, issue lain, doi, dst)
		}
		id, err := strconv.ParseInt(idm[1], 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		title := strings.Join(strings.Fields(html.UnescapeString(
			reHTMLTag.ReplaceAllString(rawTitle, " "))), " ")
		if title == "" {
			continue
		}
		seen[id] = true
		out = append(out, TOCArticle{
			ID: id, Title: title, URL: resolveTOCURL(issueURL, href),
		})
	}
	return out
}

// resolveTOCURL = href → absolut relatif ke issue_url (net/url standar;
// href OJS pada umumnya sudah absolut — resolve utk varian relatif).
func resolveTOCURL(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// normalizeTitle = huruf kecil + hanya huruf/angka (pembanding identitas
// — tanpa spasi/baca-tanda; kedua sisi memakai fungsi yang sama).
func normalizeTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// titleVolKey = kunci guard judul+(vol,no) (Q-D2 lapis-2).
func titleVolKey(title string, vol, no int64) string {
	return fmt.Sprintf("%s\x00%d\x00%d", normalizeTitle(title), vol, no)
}

// tocMatch = kunci kecocokan anti-dup per jurnal.
type tocMatch struct {
	ids    map[string]bool // ID artikel (record_id/article_url)
	titles map[string]bool // titleVolKey
}

func newTOCMatch(arts []storage.ArticleRow) *tocMatch {
	m := &tocMatch{ids: map[string]bool{}, titles: map[string]bool{}}
	for _, a := range arts {
		for _, s := range []string{a.RecordID, a.ArticleURL} {
			if idm := reArticlePathID.FindStringSubmatch(s); idm != nil {
				m.ids[idm[1]] = true
			}
		}
		if strings.TrimSpace(a.Title) != "" {
			m.titles[titleVolKey(a.Title, a.VolumeNo, a.IssueNo)] = true
		}
	}
	return m
}

// TOCHarvestReport = ringkasan stage `toc`. Under/missing_by_id =
// audit Lampiran B dihitung dari QUERY ULANG (pola A5 — bukan percaya
// run-loop): under = TOC artikel tanpa padanan identitas (target 0) ·
// missing_by_id = ID TOC tanpa baris ber-ID (info murni Lampiran B —
// baris crossref-held memang hidup di lapis judul).
type TOCHarvestReport struct {
	Journals    int // jid dengan target diproses
	Issues      int // halaman TOC direncanakan
	OK          int // st=200
	Gagal       int // GET non-200/transport habis retry → rerun wajib
	Err         int // kegagalan DB (baca/tulis) — jurnal terhenti
	TOCArticles int // artikel unik ter-parse (dedup lintas issue)
	Inserted    int // baris baru masuk DB
	SkipID      int // skip: ID OJS cocok
	SkipTitle   int // skip: judul+(vol,no) cocok
	Under       int // audit akhir: tanpa padanan (query ulang)
	MissingByID int // audit akhir: ID tanpa baris ber-ID (info)
	Stopped     bool
	Verified    bool
	VerifyMsg   string
}

func (r *TOCHarvestReport) merge(o TOCHarvestReport) {
	r.Journals += o.Journals
	r.Issues += o.Issues
	r.OK += o.OK
	r.Gagal += o.Gagal
	r.Err += o.Err
	r.TOCArticles += o.TOCArticles
	r.Inserted += o.Inserted
	r.SkipID += o.SkipID
	r.SkipTitle += o.SkipTitle
	r.Under += o.Under
	r.MissingByID += o.MissingByID
	r.Stopped = r.Stopped || o.Stopped
}

// RunTOCHarvest = stage `toc`: pool per-jurnal (pola RunCorpusStage) —
// GET tiap issue_url → parse → ingest baris hilang → audit akhir.
func RunTOCHarvest(store *storage.Store, cfg StageConfig) (*TOCHarvestReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("toc: StageConfig.Client wajib (PlainGetter)")
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	targets, err := store.TOCJournalTargets(cfg.JournalIDs)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("toc: target kosong — jid scope tak punya issue_url terisi (cek -journal / jalankan stage volume dulu)")
	}
	rep := &TOCHarvestReport{} // Journals/Issues diisi merge (tanpa inisialisasi ganda)
	totalIssues := 0
	for _, tj := range targets {
		totalIssues += len(tj.Issues)
	}
	logf("[toc] target = %d jid · %d issue_url terisi (scopeJurnal=%d workers=%d)",
		len(targets), totalIssues, len(cfg.JournalIDs), workers)

	// ── Pool: dispatcher → N worker → merge di koordinator (pola corpus) ──
	type jresult struct {
		local TOCHarvestReport
		err   error // fatal db — bukan kegagalan per-jurnal
	}
	var (
		wg      sync.WaitGroup
		fatal   atomic.Bool
		stopHit atomic.Bool
	)
	jobs := make(chan int)
	results := make(chan jresult, workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if fatal.Load() {
					continue
				}
				local, err := harvestTOCJournal(store, cfg, &targets[i], logf)
				if err != nil {
					fatal.Store(true)
					results <- jresult{err: err}
					continue
				}
				results <- jresult{local: local}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	go func() {
		defer close(jobs)
		for i := range targets {
			if stopflag.Stopped() {
				stopHit.Store(true)
				return
			}
			if fatal.Load() {
				return
			}
			jobs <- i
		}
	}()

	var fatalErr error
	for r := range results {
		if r.err != nil {
			if fatalErr == nil {
				fatalErr = r.err
			}
			continue
		}
		rep.merge(r.local)
	}
	if fatalErr != nil {
		return nil, fatalErr
	}
	if stopHit.Load() {
		rep.Stopped = true
	}
	verifyTOCHarvest(rep, logf)
	return rep, nil
}

// harvestTOCJournal = 1 jurnal: baca match set → GET tiap issue →
// parse → insert baris hilang → AUDIT ULANG (query segar).
func harvestTOCJournal(store *storage.Store, cfg StageConfig,
	tj *storage.TOCJournal, logf func(string, ...any)) (TOCHarvestReport, error) {

	var local TOCHarvestReport
	local.Journals = 1
	local.Issues = len(tj.Issues)

	arts, err := store.Articles(tj.JournalID)
	if err != nil {
		return local, fmt.Errorf("toc: baca artikel jid %d: %w", tj.JournalID, err)
	}
	m := newTOCMatch(arts)

	// parsed = semua artikel TOC ter-parse (untuk audit query-ulang) —
	// vol/no dari JSON issue (bukan dari halaman).
	type parsed struct {
		a   TOCArticle
		vol int64
		no  int64
	}
	var all []parsed
	for _, is := range tj.Issues {
		if stopflag.Stopped() {
			local.Stopped = true
			break
		}
		body, st, _, err := getRetry(cfg, is.IssueURL, "")
		if err != nil {
			local.Gagal++
			logf("[toc] j%d GAGAL GET %s: %v (rerun wajib)", tj.JournalID, is.IssueURL, err)
			continue
		}
		if st != 200 {
			local.Gagal++
			logf("[toc] j%d st=%d %s (rerun wajib)", tj.JournalID, st, is.IssueURL)
			continue
		}
		local.OK++
		// S5 (spec v2.1 §S5): body mentah TOC issue → raw_toc SEBELUM parse
		// (append-only; halaman 200 yang gagal parse pun tersimpan — itu inti
		// jaring pengaman D97: re-parse dari raw tanpa re-scrape).
		if _, err := store.SaveRawTOC(tj.JournalID, is.IssueURL, body, time.Now()); err != nil && logf != nil {
			logf("[toc] j%d raw_toc %s: simpan GAGAL: %v (TOC tetap diparse — raw staging jujur)",
				tj.JournalID, is.IssueURL, err)
		}
		for _, a := range ParseIssueArticles(string(body), is.IssueURL) {
			all = append(all, parsed{a: a, vol: is.Vol, no: is.No})
			key := titleVolKey(a.Title, is.Vol, is.No)
			idKey := strconv.FormatInt(a.ID, 10)
			switch {
			case m.ids[idKey]:
				local.SkipID++
			case m.titles[key]:
				local.SkipTitle++
			default:
				row := storage.ArticleRow{
					JournalID:     tj.JournalID,
					RecordID:      a.URL,
					VolumeNo:      is.Vol,
					IssueNo:       is.No,
					Year:          is.Year,
					Title:         a.Title,
					ArticleURL:    a.URL,
					Language:      storage.LanguageUnknown, // jujur — TOC tanpa info bahasa
					KeywordsJSON:  "[]",
					LicenseStatus: storage.LicenseUnknown,
					Source:        storage.ArticleSourceToc, // Q-D3: sumber baru, provenance terpisah
					IsComplete:    true,                     // Q-D4: konsisten deriveArticle
					Provenance:    tocProvenance(is.IssueURL),
				}
				if err := store.UpsertArticle(row); err != nil {
					local.Err++
					logf("[toc] j%d INSERT GAGAL id=%d %s: %v", tj.JournalID, a.ID, a.URL, err)
					continue // audit ulang akan menghitungnya Under (jujur)
				}
				local.Inserted++
				m.ids[idKey] = true // cross-issue: artikel sama di 2 issue
				m.titles[key] = true
			}
		}
	}

	// ── Audit akhir per jurnal (pola A5: QUERY ULANG, bukan hitungan loop) ──
	arts2, err := store.Articles(tj.JournalID)
	if err != nil {
		return local, fmt.Errorf("toc: audit jid %d: %w", tj.JournalID, err)
	}
	final := newTOCMatch(arts2)
	seen := map[int64]bool{}
	for _, p := range all {
		if seen[p.a.ID] {
			continue // artikel sama muncul di >1 issue = hitung 1× (ID unik)
		}
		seen[p.a.ID] = true
		local.TOCArticles++
		idKey := strconv.FormatInt(p.a.ID, 10)
		if !final.ids[idKey] {
			local.MissingByID++
			if !final.titles[titleVolKey(p.a.Title, p.vol, p.no)] {
				local.Under++
				logf("[toc] j%d UNDER id=%d %s — %q (vol %d no %d) tak dikenali di DB",
					tj.JournalID, p.a.ID, p.a.URL, p.a.Title, p.vol, p.no)
			}
		}
	}
	logf("[toc] j%d: issue ok=%d gagal=%d · artikel=%d insert=%d skip_id=%d skip_judul=%d under=%d missing_id=%d",
		tj.JournalID, local.OK, local.Gagal, local.TOCArticles, local.Inserted,
		local.SkipID, local.SkipTitle, local.Under, local.MissingByID)
	return local, nil
}

// tocProvenance = JSON {"toc": issue_url} (json.Marshal — URL aman
// dari quote/backslash liar).
func tocProvenance(issueURL string) string {
	b, err := json.Marshal(map[string]string{"toc": issueURL})
	if err != nil {
		return "{}" // mustahil utk string biasa — fallback jujur
	}
	return string(b)
}

func verifyTOCHarvest(rep *TOCHarvestReport, logf func(string, ...any)) {
	msg := fmt.Sprintf("jid=%d issue=%d ok=%d gagal=%d err=%d · TOC artikel=%d insert=%d (id=%d judul=%d) · under=%d missing_by_id=%d",
		rep.Journals, rep.Issues, rep.OK, rep.Gagal, rep.Err, rep.TOCArticles,
		rep.Inserted, rep.SkipID, rep.SkipTitle, rep.Under, rep.MissingByID)
	switch {
	case rep.Stopped:
		rep.Verified = false
		rep.VerifyMsg = "STOPPED — permintaan user di tengah run; sisa issue belum diproses (resume mengulang — idempoten)"
	case rep.Gagal > 0:
		rep.Verified = false
		rep.VerifyMsg = msg + " — BELUM LENGKAP: gagal>0 (network/HTTP non-200 habis retry) → rerun wajib"
	case rep.Err > 0:
		rep.Verified = false
		rep.VerifyMsg = msg + " — BELUM LENGKAP: err>0 (kegagalan DB) → cek log"
	case rep.Under > 0:
		rep.Verified = false
		rep.VerifyMsg = msg + " — BELUM LENGKAP: under>0 (artikel TOC hilang — lihat log UNDER)"
	default:
		rep.Verified = true
		rep.VerifyMsg = msg + " — VERIFIED"
	}
	logf("[toc] verifikasi: %s", rep.VerifyMsg)
}
