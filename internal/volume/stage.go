package volume

// ==== stage.go — driver stage volume (doc 41 §13.7 K6 REVISED + syarat
// H17 — urutan revisi approve user 14 Okt 2026) ====
//
// GET nyata pola stage ojs/garuda: target dari VolumeTargets (canonical+
// platform+ISSN), retry 1× transien, polite via garuda.Client. Alur OJS:
// home → findArchive (pola probep4: href filter "issue/archive" + fallback
// canonical+/issue/archive) → archive + PAGINASI offset (all-year — user
// konfirmasi 14 Okt) → Crossref H17 (sort=published&order=desc — syarat
// #1 utk cap 1000 rows) → Compute#1 (TOC kosong → anchor+window) → TOC GET
// utk issue dlm window (match BY issue_url — D1) → Compute#2 final → tulis.
//
// Non-OJS (platform custom/wordpress/static): tanpa archive/TOC — Crossref
// derive saja dgn label source='crossref' (approve user). S6 (keputusan user
// 15 Des 2026): platform "unknown" DGN canonical ikut jalur OJS (home→archive
// dulu; gagal → crossref-only jujur) + resume: complete TANPA issue_url =
// layak proses ulang. IsComplete driver override: result && archive pagination
// tanpa kegagalan transien (parsial = retry resume H18).

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinta-scraper/internal/rawstage"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
)

// PlainGetter = kontrak GET tunggal tanpa retry (dipenuhi garuda.Client
// GetPlain — main.go menyuntik client; pola ojs.StageConfig).
type PlainGetter interface {
	GetPlain(rawURL, referer string) ([]byte, int, string, error)
}

// SolverGetter = GET anti-WAF C3b-C (pola identik corpus E7g & ojs E5 —
// approve user 18 Des 2026 utk E6): garuda.Client.Get = std → bila 403 →
// Hybrid (tls-client → challenge → BrowserSolve chromedp → cf_clearance
// per-host). Katalis: 23/24 home OJS kena 403 permanen tanpa solver →
// archive mustahil → issue_url mustahil. Signature 3 nilai (tanpa final URL).
type SolverGetter interface {
	Get(rawURL, referer string) ([]byte, int, error)
}

const (
	// DefaultMaxTOC = safety cap TOC/jurnal. 40 = window V3 (3 tahun) × 12
	// bulan + buffer — jurnal bulanan WindowTOCable=36 HARUS ter-TOC penuh
	// (Gap-C: cap 12 → counted<TOCable → parsial FOREVER utk bulanan; #1
	// di atas #3 — approve user (b′) = TOC SEMUA issue dlm window).
	DefaultMaxTOC          = 40
	DefaultMaxArchivePages = 15 // cap halaman archive (safety — jurnal 20+ thn)
)

// StageConfig = konfigurasi stage volume (diisi main.go).
type StageConfig struct {
	Ranks           []int
	JournalIDs      []int64 // opsi: scope ID jurnal (kosong = semua) — pola -journal corpus
	Refresh         bool
	Client          PlainGetter
	Solver          SolverGetter // C3b-C (E6): fallback 403/468 → tls-client + BrowserSolve — HANYA bila SolverMode
	SolverMode      bool         // aktifkan gerbang solver di getRetry (jalur normal TETAP GetPlain murni)
	RetryDelay      time.Duration // jeda antar retry transien (0 = test)
	MaxTOC          int           // ≤0 → DefaultMaxTOC
	MaxArchivePages int           // ≤0 → DefaultMaxArchivePages
	CrossrefMailto  string
	Logf            func(format string, args ...any)
	Workers         int // Tahap 2 (5 Des 2026): pool worker PER JURNAL (≤0 → 1 = serial; flag -workers)

	// ==== S5 (spec v2.1 §S5): staging raw_* ====
	// Diisi processJournal per jurnal (cfg by-value → lokal antar-worker);
	// Store=nil = staging mati (test lama tanpa S5 tetap jalan).
	Store     *storage.Store
	JournalID int64
}

// StageReport = ringkasan jujur (log + verifikasi exit code).
type StageReport struct {
	Target      int
	Skip        int // resume is_complete=1 + window punya ≥1 issue_url (S6)
	NoCanonical int // canonical kosong — 0 GET, tanpa baris (rerun bila resolve menyusul)
	NoISSN      int // non-OJS tanpa Crossref tersedia (ISSN kosong / terdaftar-tapi-404 permanen) — jujur
	Processed   int // baris ditulis is_complete=1
	Partial     int // baris ditulis is_complete=0 (retry resume — H18 anti-infinite utk kasus permanen TOCable)
	Err         int // murni network (rerun wajib — TANPA baris)
	ArchiveGET  int
	CrossrefGET int
	TOCGET      int

	Verified  bool
	VerifyMsg string
}

// merge = akumulasi counter dari report worker lokal ke rep koordinator.
// HANYA dipanggil dari goroutine koordinator (RunVolumeStage) — tanpa lock.
// Field non-counter sengaja TIDAK disentuh: Target sudah di-set di awal;
// Verified/VerifyMsg diisi stageVerify/STOPPED di akhir. Setiap jurnal
// terminal di tepat SATU kategori → invariant drift stageVerify (Σ = Target)
// tetap valid baik serial maupun paralel (pola Tahap 1 corpus).
func (r *StageReport) merge(o *StageReport) {
	r.Skip += o.Skip
	r.NoCanonical += o.NoCanonical
	r.NoISSN += o.NoISSN
	r.Processed += o.Processed
	r.Partial += o.Partial
	r.Err += o.Err
	r.ArchiveGET += o.ArchiveGET
	r.CrossrefGET += o.CrossrefGET
	r.TOCGET += o.TOCGET
}

var (
	reHrefAll   = regexp.MustCompile(`(?i)href="([^"]+)"`)
	reOffsetVal = regexp.MustCompile(`(?i)(?:[?&]|&amp;)offset=(\d+)`)
)

// RunVolumeStage = orkestrator stage volume. Error hanya kegagalan fatal
// (db/target kosong); kegagalan per-jurnal masuk report.
//
// Tahap 2 paralelisme (5 Des 2026 — approve user; pola pool Tahap 1 corpus):
// N worker PER JURNAL → jurnal lambat (archive ≤15 halaman + Crossref +
// TOC ≤40 GET) tak lagi menahan jurnal ringan di belakangnya. Jaminan
// identik dgn versi serial:
//   - laju request TETAP dijaga limiter global per client (paralelisme
//     hanya menutupi latensi — mengutip pipeline.go sinta);
//   - tulis DB single-writer (storage.Open SetMaxOpenConns(1) + WAL);
//   - koordinator (goroutine ini) satu-satunya penulis rep: worker pakai
//     StageReport lokal → merge (aman -race, tanpa lock di counter);
//   - checkpoint per jurnal idempoten → resume tetap mengulang yang belum;
//   - stop graceful: dispatcher berhenti mengantre sebelum unit baru,
//     unit in-flight tuntas, sisanya diambil resume.
func RunVolumeStage(store *storage.Store, cfg StageConfig) (*StageReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("volume: StageConfig.Client wajib (PlainGetter)")
	}
	maxTOC := cfg.MaxTOC
	if maxTOC <= 0 {
		maxTOC = DefaultMaxTOC
	}
	maxPages := cfg.MaxArchivePages
	if maxPages <= 0 {
		maxPages = DefaultMaxArchivePages
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	rep := &StageReport{}
	targets, err := store.VolumeTargets(cfg.Ranks)
	if err != nil {
		return nil, fmt.Errorf("baca target: %w", err)
	}
	// Scope -journal (pola corpus): saring SEBELUM rep.Target dihitung —
	// stageVerify cek total kategori == target, jadi target = tersaring saja;
	// jurnal di luar scope TAK dihitung & TAK disentuh (0 GET, baris utuh).
	if len(cfg.JournalIDs) > 0 {
		want := make(map[int64]bool, len(cfg.JournalIDs))
		for _, id := range cfg.JournalIDs {
			want[id] = true
		}
		saring := make([]storage.VolumeTarget, 0, len(targets))
		for i := range targets {
			if want[targets[i].ID] {
				saring = append(saring, targets[i])
			}
		}
		targets = saring
	}
	rep.Target = len(targets)
	if len(targets) == 0 {
		return nil, fmt.Errorf("target kosong — tidak ada baris journals utk scope -rank/-journal ini")
	}
	// Resume skip dihitung koordinator SEBELUM antre (fakta, bukan aksi):
	// deterministik — sama serial/paralel maupun stop/normal — dan tidak
	// memakai worker (unit complete = 0 GET, tetap tercatat di Skip).
	pending := make([]int, 0, len(targets))
	for i := range targets {
		// S6 (keputusan user 15 Des 2026): resume skip HANYA bila complete
		// DENGAN ≥1 issue_url. complete TANPA issue_url (jalur crossref-only —
		// 32-blocker: cabang lama platform≠ojs → archive GET tak pernah
		// dicoba) = layak proses ulang; jurnal custom/wordpress ikut
		// terproses ulang (crossref derive idempoten — issue_url tetap kosong
		// jujur, dicatat audit; identik audit v2).
		if !cfg.Refresh && targets[i].Complete && targets[i].HasIssueURL {
			rep.Skip++
			continue
		}
		pending = append(pending, i)
	}
	// Log "target =" di-fire SEBELUM pool hidup: test stop "di tengah"
	// memicu stopflag dari dalam Logf ini → dispatcher berhenti di cek
	// pertamanya (0 GET) — perilaku identik loop serial lama.
	logf("[volume] target = %d baris (refresh=%v journal=%v maxTOC=%d maxPages=%d workers=%d)",
		len(targets), cfg.Refresh, cfg.JournalIDs, maxTOC, maxPages, workers)

	// ── Pool: dispatcher → N worker → merge di koordinator ──
	// (Tahap 2 paralelisme — pola identik Tahap 1 corpus; jaminan sama:
	//  laju request dijaga limiter global per client · tulis DB single-writer ·
	//  koordinator satu-satunya penulis rep (worker pakai StageReport lokal →
	//  merge, aman -race) · checkpoint per jurnal idempoten · stop graceful.)
	type jresult struct {
		local StageReport // counter terminal jurnal ini (0 bila fatal sebelum tulis)
		err   error       // fatal db — bukan kegagalan per-jurnal
	}
	var (
		wg      sync.WaitGroup
		fatal   atomic.Bool // kegagalan fatal db → dispatcher & worker berhenti
		stopHit atomic.Bool // dispatcher berhenti krn stop SEBELUM semua unit antre
	)
	jobs := make(chan int)                 // dispatcher → worker (backpressure alami)
	results := make(chan jresult, workers) // worker → koordinator (buffer = workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if fatal.Load() {
					continue // db sudah rusak — jangan mulai unit baru
				}
				var local StageReport
				if err := processJournal(store, cfg, &local, &targets[i], maxTOC, maxPages, logf); err != nil {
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
	go func() { // dispatcher
		defer close(jobs)
		for _, i := range pending {
			if stopflag.Stopped() {
				// Stop graceful (Tahap 2e pola sinta): berhenti mengantre
				// unit baru — worker menghabiskan yang sudah diambil lalu
				// keluar; sisa diambil resume (checkpoint idempoten).
				stopHit.Store(true)
				return
			}
			if fatal.Load() {
				return
			}
			jobs <- i
		}
	}()

	done := 0 // jurnal tuntas diterima koordinator (termasuk in-flight saat stop)
	var fatalErr error
	for r := range results {
		if r.err != nil {
			if fatalErr == nil {
				fatalErr = r.err
			}
			continue
		}
		rep.merge(&r.local)
		done++
	}
	if fatalErr != nil {
		return nil, fatalErr // fatal db — pola serial: report dibuang
	}
	if stopHit.Load() {
		// Stop graceful: unit in-flight sudah tuntas (done mencakupnya);
		// verify diganti STOPPED (stageVerify dilewati — hitungan sengaja
		// tak dinilai). Skip ikut dihitung karena unit complete memang
		// sudah selesai (dari run sebelumnya) — bukan unit yang tertahan.
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("STOPPED — permintaan user setelah %d/%d jurnal; sisanya belum diproses (resume mengulang yang belum)",
			rep.Skip+done, rep.Target)
		logf("[volume] %s", rep.VerifyMsg)
		return rep, nil
	}
	stageVerify(rep, logf)
	return rep, nil
}

// processJournal = satu jurnal: non-OJS → Crossref derive; OJS → archive
// (+paginasi) → Crossref → Compute#1 → TOC window → Compute#2 → tulis.
func processJournal(store *storage.Store, cfg StageConfig, rep *StageReport,
	t *storage.VolumeTarget, maxTOC, maxPages int, logf func(string, ...any)) error {

	// S5: konteks staging raw_* utk SEMUA fetch di bawah ini (cfg by-value →
	// lokal per jurnal — nol race antar worker).
	cfg.Store = store
	cfg.JournalID = t.ID

	if t.Canonical == "" {
		rep.NoCanonical++
		logf("[volume] j%d %q: TANPA KANONIK (jujur — 0 GET)", t.ID, t.Name)
		return nil
	}
	issns := issnList(t)

	// ── Non-OJS (platform custom/wordpress/static — approve user): Crossref
	// derive, label jujur ──
	// S6 (keputusan user 15 Des 2026): platform "unknown" DGN canonical ikut
	// jalur OJS (home→archive dulu) — akar blocker issue_url (cabang lama
	// platform≠ojs → archive GET tak pernah dicoba). Gagal jalur OJS →
	// jatuh crossref-only (perilaku Fix-A1 tetap jujur).
	if t.Platform != "ojs" && t.Platform != "unknown" {
		if len(issns) == 0 {
			rep.NoISSN++
			logf("[volume] j%d %q: non-OJS TANPA ISSN — Crossref tak bisa (jujur)", t.ID, t.Name)
			return nil
		}
		cr, st, err := getCrossref(cfg, issns, rep)
		if err != nil || st != 200 {
			if err != nil || transien(st) {
				rep.Err++
				logf("[volume] j%d %q: crossref status=%d err=%v (rerun)", t.ID, t.Name, st, err)
			} else {
				// Fix-B1 (approve 1 Des 2026): 404 PERMENEN = ISSN tak terdaftar
				// di Crossref (j687-case: 404 + query judul nihil) → kategori
				// jujur NoISSN (tak memblokir verify — stageVerify hanya
				// menyalahkan Err/Partial/drift), BUKAN Err rerun mustahil.
				rep.NoISSN++
				logf("[volume] j%d %q: crossref status=%d permanen — ISSN tak terdaftar di Crossref (jujur)",
					t.ID, t.Name, st)
			}
			return nil
		}
		r := Compute(Input{Crossref: cr})
		prov, _ := json.Marshal(map[string]any{
			"crossref_issn": strings.Join(issns, "|"), "crossref_rows": cr.Rows, "h17": "sort=published&order=desc",
		})
		if err := store.UpsertVolumeStats(storage.VolumeStatsRow{
			JournalID: t.ID, AnchorYear: r.AnchorYear, WindowStart: r.WindowStart,
			WindowEnd: r.WindowEnd, VolPerYearAvg: r.VolPerYear,
			ArticlesPerVolumeAvg: r.ArtPerVol, ReleaseMonths: r.ReleaseMonths,
			IssuesJSON: r.IssuesJSON, Source: "crossref",
			IsComplete:     r.IsComplete && r.AnchorYear > 0,
			ProvenanceJSON: string(prov),
		}); err != nil {
			return err
		}
		if r.AnchorYear > 0 && r.IsComplete {
			rep.Processed++
		} else {
			rep.Partial++
		}
		logf("[volume] j%d %q: non-OJS crossref derive — anchor=%d issues=%s",
			t.ID, t.Name, r.AnchorYear, short(r.IssuesJSON))
		return nil
	}

	// ── OJS: home → archive (+paginasi) ──
	homeBody, hSt, hFinal, _ := getRetry(cfg, t.Canonical, "")
	if hSt != 200 && transien(hSt) {
		rep.Err++
		logf("[volume] j%d %q: home status=%d transien (rerun)", t.ID, t.Name, hSt)
		return nil
	}
	var archive []ArchiveIssue
	archiveParsial := false
	archiveURL := ""
	if hSt == 200 {
		archiveURL = findArchive(hFinal, string(homeBody))
		archive, archiveParsial = fetchArchive(cfg, rep, archiveURL, hFinal, maxPages, logf)
		if len(archive) == 0 {
			// Archive 0 issue: 404 / body tak ter-parse — baris tetap
			// ditulis dgn anchor-crossref-only (Compute fallback) bila Crossref
			// ada; parsial jujur. Tanpa archive & tanpa crossref → Err rerun.
			logf("[volume] j%d %q: archive 0 issue (status/body) — lanjut crossref", t.ID, t.Name)
		}
	} else {
		// Fix-A1 (approve 1 Des 2026): home 403/404 PERMENEN (WAF — j1614-case,
		// solver hybrid sudah gagal di 2 run) → archive mustahil utk run ini;
		// lanjut crossref-only dgn provenance home_status jujur. Tiap run tetap
		// coba home dulu (WAF longgar → archive kembali jalan).
		logf("[volume] j%d %q: home status=%d permanen — archive dilewati, crossref-only (jujur)",
			t.ID, t.Name, hSt)
	}

	// ── Crossref (H17: sort=published&order=desc — syarat #1 cap 1000 rows;
	// Fix-D fallback print→e-ISSN — j4957-case) ──
	var cr CrossrefData
	crossOK := false
	if len(issns) > 0 {
		data, st, err := getCrossref(cfg, issns, rep)
		switch {
		case err == nil && st == 200:
			cr, crossOK = data, true
		case err != nil || transien(st):
			archiveParsial = true // transien → resume retry (H18)
			logf("[volume] j%d %q: crossref status=%d err=%v transien (resume retry)", t.ID, t.Name, st, err)
		default:
			// Fix-E (approve 1 Des 2026): 404 PERMENEN = ISSN tak terdaftar di
			// Crossref (j679-case: print=e=23382732 → 404) — TIDAK men-set
			// parsial: archive+TOC tetap dasar completeness (Gap-E analog:
			// "mustahil" ≠ "sementara"); provenance crossref_ok=false jujur.
			logf("[volume] j%d %q: crossref status=%d permanen — archive+TOC tetap dasar (jujur)",
				t.ID, t.Name, st)
		}
	}
	// Gap-E (H18): OJS tanpa ISSN = crossref MUSTAHIL (bukan gagal sementara)
	// — TIDAK set archiveParsial; archive+TOC tetap bisa lengkap → complete.

	// ── C2 (approve user 12 Des 2026): baca JSON lama SEBELUM upsert —
	// merge tahun-riil hasil diagnosis (kandyear0 -apply) supaya rerun
	// stage volume TIDAK mengembalikan placeholder year=0. Anchor/window
	// TIDAK disentuh (merge murni level issues — Compute tetap jalan dgn
	// data mentah archive). Jalur crossref-only TIDAK diwire (issues-nya
	// VI crossref tanpa issue_url — year0 berasal dari archive; resolve
	// hilang saat jalur itu jalan = kondisi pra-C2 juga begitu; ulang
	// -apply bila perlu).
	oldVS, okOld, err := store.VolumeStats(t.ID)
	if err != nil {
		return err
	}
	oldJSON := ""
	if okOld {
		oldJSON = oldVS.IssuesJSON
	}

	// ── Compute#1 (TOC kosong) → anchor + window + issues raw ──
	r1 := Compute(Input{Archive: archive, Crossref: cr})
	if r1.AnchorYear == 0 {
		rep.Err++
		logf("[volume] j%d %q: ANCHOR GAGAL (archive+crossref tanpa tahun) — rerun", t.ID, t.Name)
		return nil
	}

	// ── C2 merge SEBELUM tocTargets: issue year0 dgn tahun-riil terisi
	// ikut terpilih jadi target TOC bila jatuh dalam window (3 vol-valid
	// case — tanpa merge, year0 tak pernah terpilih → TOC & audit buta). ──
	issues1, nMerge1 := MergeIssueYears(r1.IssuesJSON, oldJSON)
	if nMerge1 > 0 {
		logf("[volume] j%d: C2 merge tahun-riil diagnosis → %d issue year0 terisi (sebelum TOC)", t.ID, nMerge1)
	}

	// ── TOC GET utk issue dlm window (BY issue_url — D1; cap maxTOC) ──
	toc := map[string]int{}
	tocTarget := tocTargets(issues1, r1.WindowStart, r1.WindowEnd, maxTOC)
	for _, u := range tocTarget {
		body, st, _, _ := getRetry(cfg, u, archiveURL)
		rep.TOCGET++
		if st != 200 {
			// Gap-D (H18): status NON-TRANSIEN (404/403/410 permanen — issue
			// dihapus) = "sudah dicek, tak tersedia" → key=0 (counted utk
			// completeness, D2 exclude). Transien (0/429/5xx) TANPA key →
			// resume retry run berikut (WAF/transien bisa membaik).
			if !transien(st) {
				toc[u] = 0
				logf("[volume] j%d %q: TOC %s status=%d permanen — ditandai sudah-dicek", t.ID, t.Name, u, st)
			} else {
				archiveParsial = true
				logf("[volume] j%d %q: TOC %s status=%d transien (resume retry)", t.ID, t.Name, u, st)
			}
			continue
		}
		// S5 (spec v2.1 §S5): body mentah TOC issue → raw_toc SEBELUM parse
		// (append-only; ParseTOC 0 artikel pun raw tersimpan — jaring pengaman
		// D97: re-parse dari raw tanpa re-scrape).
		if _, err := store.SaveRawTOC(t.ID, u, body, time.Now()); err != nil && logf != nil {
			logf("[volume] j%d raw_toc %s: simpan GAGAL: %v (TOC tetap diparse — raw staging jujur)",
				t.ID, u, err)
		}
		// Key ADA dlm map = "sudah GET & dicek" (H18 anti-resume-loop); nilai 0
		// = issue valid 0 artikel / template beda — D2 exclude, complete tetap.
		toc[u] = ParseTOC(string(body)).ArticleCount
	}

	// ── Compute#2 final + tulis ──
	r2 := Compute(Input{Archive: archive, Crossref: cr, TOC: toc})
	// C2 merge final: tahun-riil diagnosis ikut tertulis (idempoten —
	// rerun berikut old sudah berisi year>0 → nol merge).
	issues2, nMerge2 := MergeIssueYears(r2.IssuesJSON, oldJSON)
	if nMerge2 > 0 {
		logf("[volume] j%d: C2 merge tahun-riil diagnosis → %d issue year0 terisi (final)", t.ID, nMerge2)
	}
	complete := r2.IsComplete && !archiveParsial
	src := "ojs"
	if hSt != 200 {
		src = "crossref" // Fix-A1: tanpa archive — label sumber jujur
	}
	prov, _ := json.Marshal(map[string]any{
		"archive": archiveURL, "archive_issues": len(archive),
		"archive_parsial": archiveParsial, "home_status": hSt,
		"crossref_issn": strings.Join(issns, "|"),
		"crossref_rows": cr.Rows, "crossref_ok": crossOK,
		"toc_got": len(toc), "toc_target": len(tocTarget),
		"h17": "sort=published&order=desc", "notes": r2.Notes,
	})
	if err := store.UpsertVolumeStats(storage.VolumeStatsRow{
		JournalID: t.ID, AnchorYear: r2.AnchorYear, WindowStart: r2.WindowStart,
		WindowEnd: r2.WindowEnd, VolPerYearAvg: r2.VolPerYear,
		ArticlesPerVolumeAvg: r2.ArtPerVol, ReleaseMonths: r2.ReleaseMonths,
		IssuesJSON: issues2, Source: src, IsComplete: complete,
		ProvenanceJSON: string(prov),
	}); err != nil {
		return err
	}
	if complete {
		rep.Processed++
	} else {
		rep.Partial++
	}
	logf("[volume] j%d %q: anchor=%d (%s) window=%d-%d issues=%d toc=%d/%d complete=%v",
		t.ID, t.Name, r2.AnchorYear, r2.AnchorSource, r2.WindowStart, r2.WindowEnd,
		len(archive), len(toc), len(tocTarget), complete)
	return nil
}

// fetchArchive = GET archive + paginasi offset (all-year; pola P4: offset
// link di body). Stop: offset tak ada lagi · 0 issue baru · non-200 · cap.
// Return issues gabungan (dedup URL) + flag parsial (ada page gagal transien).
func fetchArchive(cfg StageConfig, rep *StageReport, archiveURL, referer string,
	maxPages int, logf func(string, ...any)) ([]ArchiveIssue, bool) {

	seen := map[string]bool{}
	var out []ArchiveIssue
	pageURL := archiveURL
	parsial := false
	for page := 0; page < maxPages; page++ {
		body, st, final, _ := getRetry(cfg, pageURL, referer)
		rep.ArchiveGET++
		if st != 200 {
			parsial = true
			logf("[volume] archive page %d status=%d url=%s", page+1, st, pageURL)
			break
		}
		issues := ParseArchiveIssues(string(body), final)
		barubaru := 0
		for _, iss := range issues {
			if iss.IssueURL == "" || seen[iss.IssueURL] {
				continue
			}
			seen[iss.IssueURL] = true
			out = append(out, iss)
			barubaru++
		}
		if page > 0 && barubaru == 0 {
			break // page dup penuh (OJS offset loop) — stop normal
		}
		next := nextOffset(string(body), final)
		if next == "" || next == pageURL {
			break // offset habis — normal all-year
		}
		pageURL = next
	}
	return out, parsial
}

// nextOffset = URL archive page berikutnya (offset minimal lebih besar dari
// current — pola pagination OJS; "" bila tak ada). Fix-A (approve 1 Des 2026):
// kandidat offset WAJIB se-host dgn current (link offset lintas-host —
// scopus.com dlm badan OJS, j1710-case — ditolak: fetch page-2 lintas-host =
// parsial palsu).
func nextOffset(body, current string) string {
	cur := 0
	if m := reOffsetVal.FindStringSubmatch(current); m != nil {
		cur, _ = strconv.Atoi(m[1])
	}
	best, bestVal := "", -1
	for _, m := range reHrefAll.FindAllStringSubmatch(body, -1) {
		href := m[1]
		if !strings.Contains(strings.ToLower(href), "offset=") {
			continue
		}
		om := reOffsetVal.FindStringSubmatch(href)
		if om == nil {
			continue
		}
		v, _ := strconv.Atoi(om[1])
		if v > cur && (bestVal < 0 || v < bestVal) {
			// entitas href di-decode di absURL (sub-C3 — ReplaceAll ad-hoc
			// lama subsumed; decode dulu, baru banding host)
			if u := absURL(current, href); u != "" &&
				urlHost(u) == urlHost(current) {
				best, bestVal = u, v
			}
		}
	}
	return best
}

// findArchive = URL absolut link archive dari body home (pola probep4:
// filter "issue/archive" pada href utuh; fallback canonical+/issue/archive).
func findArchive(base, body string) string {
	for _, m := range reHrefAll.FindAllStringSubmatch(body, -1) {
		if !strings.Contains(strings.ToLower(m[1]), "issue/archive") {
			continue
		}
		if u := absURL(base, m[1]); u != "" {
			return u
		}
	}
	return strings.TrimRight(base, "/") + "/issue/archive"
}

// getCrossref = GET works H17 (rows=1000 + sort=published&order=desc — syarat
// #1: items terbaru dulu → cap 1000 = jendela V3 selalu keambil utk jurnal
// besar; P4 TANPA sort = gap H17). Polite via Client (garuda).
// Fix-D (approve 1 Des 2026): fallback print→e-ISSN — print 404 TIDAK berarti
// e-ISSN 404 (j4957-case: print 20891790→404, e-ISSN 26228645→139 rows).
// Kandidat berurutan (issnList: print dulu, lalu e-ISSN, dedup) sampai 200
// pertama; CrossrefGET dihitung per panggilan getRetry (per URL riil).
func getCrossref(cfg StageConfig, issns []string, rep *StageReport) (CrossrefData, int, error) {
	if len(issns) == 0 {
		return CrossrefData{}, 0, fmt.Errorf("tanpa issn")
	}
	st := 0
	var err error
	for i, issn := range issns {
		u := fmt.Sprintf("https://api.crossref.org/journals/%s/works?rows=1000&sort=published&order=desc&select=volume,issue,published",
			issn)
		if cfg.CrossrefMailto != "" {
			u += "&mailto=" + cfg.CrossrefMailto
		}
		// getRetry — 429/5xx = transien Crossref (rate-limit pool polite);
		// tanpa retry = parsial massal palsu utk semua jurnal kena 429.
		body, got, _, e := getRetry(cfg, u, "")
		rep.CrossrefGET++
		st, err = got, e
		if err == nil && st == 200 {
			// S5 (spec v2.1 §S5): body mentah route select → raw_crossref per
			// item SEBELUM parse (route select TANPA DOI/URL → kunci reqURL#idx;
			// fakta probe 15 Des 2026). Parse gagal pun raw tetap tersimpan.
			rawstage.SimpanCrossref(cfg.Store, cfg.JournalID, u, body, cfg.Logf)
			return ParseCrossref(string(body)), st, nil
		}
		if i+1 < len(issns) && cfg.Logf != nil {
			cfg.Logf("[volume] crossref issn=%s status=%d err=%v — coba ISSN berikut", issn, st, err)
		}
	}
	return CrossrefData{}, st, err
}

// tocTargets = URL TOC utk issue dlm window (issues JSON Compute#1: year dlm
// [ws,we] & issue_url≠"" & Vol≠"0" — Vol=0 di luar WindowIssues (G2) → GET
// TOC-nya percuma utk D2; urut JSON = archive order; cap maxTOC.
func tocTargets(issuesJSON string, ws, we int64, maxTOC int) []string {
	var arr []struct {
		Vol      int64  `json:"vol"`
		Year     int64  `json:"year"`
		IssueURL string `json:"issue_url"`
	}
	if err := json.Unmarshal([]byte(issuesJSON), &arr); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, it := range arr {
		if it.Vol == 0 || it.Year < ws || it.Year > we || it.IssueURL == "" || seen[it.IssueURL] {
			continue
		}
		seen[it.IssueURL] = true
		out = append(out, it.IssueURL)
		if len(out) >= maxTOC {
			break
		}
	}
	return out
}

// getRetry = GET + retry 1× transien (pola ojs.StageConfig). Gerbang solver
// C3b-C (E6): bila status final WAF (403/468) + SolverMode → solverGet —
// jalur normal TETAP GetPlain murni (pola identik corpus E7g & ojs E5).
func getRetry(cfg StageConfig, rawURL, referer string) ([]byte, int, string, error) {
	body, st, final, err := cfg.Client.GetPlain(rawURL, referer)
	if err == nil && !transien(st) {
		if b, s, e, hit := solverGet(cfg, rawURL, referer, st); hit {
			return b, s, rawURL, e
		}
		return body, st, final, nil
	}
	if cfg.RetryDelay > 0 {
		time.Sleep(cfg.RetryDelay)
	}
	body2, st2, final2, err2 := cfg.Client.GetPlain(rawURL, referer)
	if err2 == nil && !transien(st2) {
		if b, s, e, hit := solverGet(cfg, rawURL, referer, st2); hit {
			return b, s, rawURL, e
		}
		return body2, st2, final2, nil
	}
	if err2 != nil {
		return body2, st2, final2, err2
	}
	return body2, st2, final2, nil
}

// solverGet = gerbang solver (pola identik corpus E7g & ojs E5): hit=true
// hanya bila SolverMode + status WAF (403 CF/umum · 468 SafeLine). Gagal
// solve → balasan jujur apa adanya (status non-200 → caller menangani
// sebagai kegagalan — Fix-A1 crossref-only / ANCHOR GAGAL tetap jujur).
func solverGet(cfg StageConfig, rawURL, referer string, st int) (body []byte, status int, err error, hit bool) {
	if !cfg.SolverMode || cfg.Solver == nil || (st != 403 && st != 468) {
		return nil, 0, nil, false
	}
	b, s, e := cfg.Solver.Get(rawURL, referer)
	return b, s, e, true
}

func transien(st int) bool { return st == 0 || st == 429 || st >= 500 }

func stageVerify(rep *StageReport, logf func(string, ...any)) {
	total := rep.Skip + rep.NoCanonical + rep.NoISSN + rep.Processed + rep.Partial + rep.Err
	var masalah []string
	if total != rep.Target {
		masalah = append(masalah, fmt.Sprintf("drift: kategori=%d ≠ target=%d", total, rep.Target))
	}
	if rep.Err > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal network gagal (rerun wajib)", rep.Err))
	}
	if rep.Partial > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal parsial (is_complete=0 — resume retry)", rep.Partial))
	}
	if len(masalah) == 0 {
		rep.Verified = true
		rep.VerifyMsg = fmt.Sprintf("done %d/%d | skip %d | no_canonical %d | no_issn %d | archive_get %d | crossref_get %d | toc_get %d",
			rep.Processed, rep.Target, rep.Skip, rep.NoCanonical, rep.NoISSN,
			rep.ArchiveGET, rep.CrossrefGET, rep.TOCGET)
	} else {
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("%d masalah: %v", len(masalah), masalah)
	}
	logf("[volume] verifikasi: %s → VERIFIED=%v", rep.VerifyMsg, rep.Verified)
}

// issnList = kandidat ISSN utk Crossref: print dulu, lalu e-ISSN (fallback
// Fix-D — j4957/j13087/j4748/j3203-case), bersih dari tanda hubung + dedup
// bila identik (j679: print=e=23382732 → 1 kandidat saja).
func issnList(t *storage.VolumeTarget) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range []string{t.ISSN, t.EISSN} {
		s := strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func short(s string) string {
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}
