package ojs

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
)

// ==== stage.go — driver stage ojs (doc 42 §4 F3.3 — approve user 13 Okt 2026) ====
//
// GET nyata pola stage garuda: target dari OjsTargets (journal_urls +
// garuda_home_url), retry 1× transien (429/5xx/network — §7.1 butir 7; client
// GetPlain tanpa retry by design), Resolve → canonical, lalu (bila canonical
// ketemu) Detect + FindPolicyLinks + ExtractFees HANYA di halaman policy
// (LOCKED §7.3 — home body TIDAK dievaluasi utk fee).
//
// Terminal (SOURCE_RESOLVED) = canonical ketemu DAN semua GET policy selesai
// (sukses/non-transien). Canonical kosong (WAF/down/404 semua) = flag jujur
// TANPA terminal → rerun mencoba lagi (§7.1 butir 5 — jangan blokir state).
// Policy GET gagal jaringan BELUM persisten = canonical ada tapi fees mungkin
// terlewat → TANPA terminal (validitas #1 > pagu GET #2/#3; rerun mengulang).
// Kecuali Opsi 2 (approve 13 Okt): persisten ≥2 run + ≥1 link lain respons
// final → terminal jujur dgn flag POLICY_PARTIAL (lihat cabang processJournal).
//
// Opsi B (approve user 13 Okt 2026): murni network PERSISTEN (≥2 run berturut
// semua kandidat status 0 — bukti journal_urls: checked_at terisi + http_status
// NULL sebelum GET run ini) = kategori FINAL jujur `Unreachable` utk Verified,
// TETAP tanpa SOURCE_RESOLVED → run berikutnya tetap mencoba ulang (pemulihan
// otomatis bila host bangkit; tanpa GET tambahan).

// PlainGetter = kontrak GET tunggal tanpa retry (dipenuhi garuda.Client
// GetPlain — driver ojs TIDAK import garuda; main.go menyuntik client).
type PlainGetter interface {
	GetPlain(rawURL, referer string) ([]byte, int, string, error)
}

// SolverGetter = GET anti-WAF C3b-C (pola identik corpus; approve user
// 18 Des 2026 utk E5 — 31 jurnal pending diblokir 403/468): garuda.Client.Get
// = std → bila 403 → Hybrid (tls-client → challenge → BrowserSolve chromedp
// → cf_clearance per-host). Signature 3 nilai (tanpa final URL).
type SolverGetter interface {
	Get(rawURL, referer string) ([]byte, int, error)
}

// Pagu driver (default bila config ≤0): kandidat per jurnal (P1 butir 1 —
// semua source; bukti 1 sumber bisa salah/stub/mati) & link policy per jurnal
// (fallback §7.3 butir 5 — 2 GET/jurnal tipikal: home + 1 policy; 3 = buffer
// theme multi-halaman bukti P3 j681).
const (
	DefaultMaxCand   = 4
	DefaultMaxPolicy = 3
	// DefaultMaxNestedPolicy (Q2 — approve user 2 Des 2026): pagu link fee
	// depth-2 per jurnal. 2 = buffer utk OJS dgn 2 halaman tarif (domestic/
	// foreign split) — bukti rata-rata 1; 0/3 link fee di 3 probe pertama
	// → scan murah, GET hanya bila link fee NYATA ada.
	DefaultMaxNestedPolicy = 2
)

// StageConfig = konfigurasi stage ojs (diisi main.go).
type StageConfig struct {
	Ranks      []int   // scope sinta_rank (ParseRankSet; nil = semua)
	JournalIDs []int64 // scope -journal (pola K1; nil = semua — Q2 2 Des 2026)
	Refresh    bool    // abaikan resume SOURCE_RESOLVED
	Client     PlainGetter
	Solver     SolverGetter // C3b-C (E5): fallback 403/468 → tls-client + BrowserSolve — HANYA bila SolverMode
	SolverMode bool         // aktifkan gerbang solver di getRetry (jalur normal TETAP GetPlain murni)
	MaxCand    int           // kandidat/jurnal (≤0 → DefaultMaxCand)
	MaxPolicy  int           // link policy/jurnal (≤0 → DefaultMaxPolicy)
	RetryDelay time.Duration // jeda antar retry transien (0 = tanpa jeda — test)
	FixtureDir string        // A3b: fixture view-*.html utk kandidat home ("" → DefaultFixtureDir)
	Workers    int           // Tahap T4 (6 Des 2026): pool worker PER JURNAL (≤0 → 1 = pola lama; flag -workers)
	Logf       func(format string, args ...any)
}

// StageReport = ringkasan jujur (utk log + verifikasi exit code).
type StageReport struct {
	Target        int
	Skip          int // resume (flag SOURCE_RESOLVED lama)
	NoCandidate   int // tanpa kandidat URL (0 GET — tak ada yg bisa diproses)
	Resolved      int // canonical ketemu + SOURCE_RESOLVED terminal
	NoCanonical   int // canonical kosong — minimal 1 respons final (403/404/5xx), flags jujur, TANPA terminal (rerun)
	Err           int // canonical kosong murni network (semua status 0 — transient, pola garuda ViewErr; rerun wajib)
	Unreachable   int // murni network PERSISTEN ≥2 run (bukti journal_urls sebelum GET — opsi B approve 13 Okt): FINAL jujur utk Verified, TANPA SOURCE_RESOLVED (run depan tetap mencoba ulang)
	FeesFound     int // journals.author_fees terisi
	NoFeePage     int // canonical ada, fees nil di semua halaman policy (flag jujur)
	PolicyGET     int // GET halaman policy
	PolicyErr     int // jurnal dgn policy GET network-gagal (BELUM terminal — rerun)
	PolicyPartial int // terminal POLICY_PARTIAL persisten (Opsi 2 — fees mungkin terlewat)
	Repaired      int // A3: kandidat repair lazy ISSN (OpenAlex/DOAJ) ditambah & di-GET
	FixtureCand   int // A3b: kandidat home dari fixture view ditambah (offline)
	OAIGET        int // S6: GET probe {canonical}/oai?verb=Identify (verifikasi evidence-based; copy garuda = 0 GET)

	Verified  bool
	VerifyMsg string
}

// merge = akumulasi counter dari report worker lokal ke rep koordinator.
// HANYA dipanggil dari goroutine koordinator (RunOJSStage) — tanpa lock.
// Field non-counter sengaja TIDAK disentuh: Target/FixtureCand sudah di-set
// di awal; Skip dihitung koordinator sebelum antre; Verified/VerifyMsg diisi
// stageVerify/STOPPED di akhir. Setiap jurnal terminal di tepat SATU kategori
// → invariant drift stageVerify (Σ kategori = Target) tetap valid baik serial
// maupun paralel (pola Tahap 1 corpus & Tahap 2 volume).
func (r *StageReport) merge(o *StageReport) {
	r.Skip += o.Skip
	r.NoCandidate += o.NoCandidate
	r.Resolved += o.Resolved
	r.NoCanonical += o.NoCanonical
	r.Err += o.Err
	r.Unreachable += o.Unreachable
	r.FeesFound += o.FeesFound
	r.NoFeePage += o.NoFeePage
	r.PolicyGET += o.PolicyGET
	r.PolicyErr += o.PolicyErr
	r.PolicyPartial += o.PolicyPartial
	r.Repaired += o.Repaired
	r.OAIGET += o.OAIGET
}

// RunOJSStage = orkestrator stage ojs (F3.3). Error hanya utk kegagalan fatal
// (db/query/target kosong); kegagalan per-jurnal masuk report → Verified=false
// → exit code jujur dari main; resume mengulang hanya yang belum terminal.
func RunOJSStage(store *storage.Store, cfg StageConfig) (*StageReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("ojs: StageConfig.Client wajib (PlainGetter)")
	}
	maxCand := cfg.MaxCand
	if maxCand <= 0 {
		maxCand = DefaultMaxCand
	}
	maxPolicy := cfg.MaxPolicy
	if maxPolicy <= 0 {
		maxPolicy = DefaultMaxPolicy
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	rep := &StageReport{}
	targets, err := store.OjsTargets(cfg.Ranks)
	if err != nil {
		return nil, fmt.Errorf("baca target: %w", err)
	}
	// Q2: scope -journal (pola K1 — filter SEBELUM rep.Target, jadi target
	// tersaring; ID di luar scope TAK dihitung & TAK disentuh 0 GET).
	if len(cfg.JournalIDs) > 0 {
		allow := map[int64]bool{}
		for _, id := range cfg.JournalIDs {
			allow[id] = true
		}
		filtered := targets[:0]
		for i := range targets {
			if allow[targets[i].ID] {
				filtered = append(filtered, targets[i])
			}
		}
		targets = filtered
	}
	rep.Target = len(targets)
	if len(targets) == 0 {
		return nil, fmt.Errorf("target kosong — tidak ada baris journals utk scope -rank ini (cek -rank & isi db)")
	}
	logf("[ojs] target = %d baris (refresh=%v maxCand=%d maxPolicy=%d workers=%d)",
		len(targets), cfg.Refresh, maxCand, maxPolicy, workers)

	// A3b (approve 3 Des 2026): kandidat "Home Page" dari fixture view-*.html
	// (OFFLINE 0 GET — pola e7gHomeMap) utk jurnal BELUM resolved; kandidat
	// baru di-Upsert + diappend ke targets supaya di-GET di loop berjalan.
	rep.FixtureCand = fixtureHomeCandidates(store, cfg, targets, logf)

	// Resume skip dihitung koordinator SEBELUM antre (fakta, bukan aksi —
	// pola Tahap 2 volume): deterministik sama serial/paralel; unit complete
	// memang 0 GET (tetap tercatat jujur di Skip). Keputusan skip hanya
	// membaca field target yang sudah dimuat di OjsTargets — aman di sini.
	pending := make([]int, 0, len(targets))
	for i := range targets {
		// Q2 (approve user 2 Des 2026): raw-only (tanpa info terstruktur &
		// belum penelusuran depth-2) TIDAK di-skip — halaman fee mungkin ada
		// di sub-halaman (bukti 93 raw-only). FeeUnexplored=false (sudah ada
		// nominal / marker nested_searched / fees kosong-total) = final → skip.
		if !cfg.Refresh && targets[i].Resolved && !feeUnexplored(targets[i].AuthorFees) {
			rep.Skip++
			continue
		}
		pending = append(pending, i)
	}

	// ── Pool: dispatcher → N worker → merge di koordinator ──
	// (Tahap T4 paralelisme 6 Des 2026 — pola identik Tahap 1 corpus & Tahap 2
	//  volume; jaminan sama: laju request dijaga limiter per-host client (T3)
	//  · tulis DB single-writer (SetMaxOpenConns(1)+WAL) · koordinator
	//  satu-satunya penulis rep (worker pakai StageReport lokal → merge,
	//  aman -race) · checkpoint per jurnal idempoten · stop graceful.)
	type jresult struct {
		local StageReport // counter terminal jurnal ini (0 bila fatal sebelum tulis)
		err   error       // fatal db — bukan kegagalan per-jurnal
	}
	var (
		wg      sync.WaitGroup
		fatal   atomic.Bool // kegagalan fatal db → dispatcher & worker berhenti
		stopHit atomic.Bool // stop diamati dispatcher ATAU worker sebelum unit mulai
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
				if stopflag.Stopped() {
					// Stop graceful: unit sudah diantar ke worker tapi BELUM
					// mulai diproses → lepas (bukan in-flight); TANPA hasil →
					// tak dihitung done. Cek di worker (bukan hanya dispatcher)
					// wajib: dengan N worker, dispatcher bisa mengantre unit
					// berikutnya SEBELUM stop terpicu di unit sebelumnya —
					// tanpa cek ini unit ke-2 ikut diproses (test stop ojs
					// "di tengah loop" menuntut j2 TAK disentuh).
					stopHit.Store(true)
					continue
				}
				var local StageReport
				if err := processJournal(store, cfg, &local, &targets[i], maxCand, maxPolicy, logf); err != nil {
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
				// Stop SEBELUM unit ini diantar — berhenti mengantre; unit
				// in-flight (sudah di worker) tetap tuntas, sisanya resume.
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
		// tak dinilai). Beda halus dgn loop serial lama: Skip sudah dihitung
		// koordinator untuk SEMUA unit (bukan berhenti di titik stop) —
		// pola volume; angka tetap jujur (unit memang complete dari run lalu).
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("STOPPED — permintaan user setelah %d/%d jurnal; sisanya belum diproses (resume mengulang yang belum)",
			rep.Skip+done, rep.Target)
		logf("[ojs] %s", rep.VerifyMsg)
		return rep, nil
	}
	if err := stageVerify(store, cfg, rep, logf); err != nil {
		return nil, err
	}
	return rep, nil
}

// processJournal = satu jurnal: GET kandidat → Resolve → (canonical) Detect +
// policy + fees → SetPhase2. Kategori report: NoCandidate | NoCanonical |
// Resolved (terminal) | PolicyErr (canonical ada, belum terminal).
func processJournal(store *storage.Store, cfg StageConfig, rep *StageReport,
	t *storage.OjsTarget, maxCand, maxPolicy int, logf func(string, ...any)) error {

	// Kandidat: journal_urls + garuda_home_url (dedupe; §7.1 butir 1 — semua
	// source; home dari Garuda = kandidat tambahan bila belum di journal_urls).
	cands := dedupeCandidates(t, maxCand)
	if len(cands) == 0 {
		rep.NoCandidate++
		// E5 butir 2: non-terminal = wajib ber-bukti di journals.ojs_error.
		if err := store.SetOjsError(t.ID, "tanpa kandidat URL (0 GET) — tak bisa diproses; rerun mencoba lagi"); err != nil {
			return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
		}
		logf("[ojs] j%d %q: TANPA KANDIDAT URL (jujur — 0 GET; tak bisa diproses)", t.ID, t.Name)
		return nil
	}

	// GET tiap kandidat (retry 1× transien) + upsert hasil jujur ke
	// journal_urls (riwayat E7g dipertahankan; st=0/network → http_status
	// NULL + checked_at terisi — konvensi urls.go).
	gcands := make([]Candidate, 0, len(cands))
	bodies := make(map[string][]byte, len(cands))
	finals := make(map[string]string, len(cands))
	statuses := make(map[string]int, len(cands))
	for _, c := range cands {
		body, st, final, _ := getRetry(cfg, c.URL, "")
		bodies[c.URL], finals[c.URL], statuses[c.URL] = body, final, st
		gcands = append(gcands, Candidate{
			URL: c.URL, Source: c.Source, Status: st,
			FinalURL: final, BodyLen: len(body),
		})
		var stPtr *int
		if st != 0 {
			s := st
			stPtr = &s
		}
		if _, err := store.UpsertJournalURL(t.ID, c.URL, "ojs", c.Source,
			stPtr, final, nowRFC3339()); err != nil {
			return fmt.Errorf("ojs: upsert kandidat j%d %s: %w", t.ID, c.URL, err)
		}
	}

	out := Resolve(gcands)

	// Canonical kosong → flag jujur TANPA terminal (rerun mencoba lagi).
	if out.CanonicalURL == "" {
		// Murni network (semua status 0 — transient, pola garuda ViewErr).
		allNetwork := true
		for _, c := range gcands {
			if c.Status != 0 {
				allNetwork = false
				break
			}
		}
		if allNetwork && prevRunAllZero(cands) {
			// Opsi B (approve 13 Okt): persisten ≥2 run status-0 berturut =
			// kategori FINAL jujur Unreachable utk Verified. TANPA terminal
			// (SOURCE_RESOLVED) — run depan tetap mencoba ulang utk pemulihan.
			rep.Unreachable++
			// remove SOURCE_RESOLVED (Q2 fix — konsisten dgn "TANPA terminal"):
			// jurnal terminal LAMA yg kini unreachable tak boleh klaim terminal
			// di DB (drift verify db vs report; juga biarkan run depan mencoba
			// ulang — pemulihan).
			if err := store.SetPhase2(t.ID, "", out.Flags, []string{FlagSourceResolved},
				"murni network persisten ≥2 run (Unreachable final jujur — run depan tetap mencoba ulang)"); err != nil {
				return fmt.Errorf("ojs: flag j%d: %w", t.ID, err)
			}
			// S6: gagal jaringan PERSISTEN (pernah di-GET sebelumnya & gagal
			// lagi) → 'dead' — cermin fakta; run depan tetap mencoba (pemulihan
			// bila bangkit → status ikut ditulis ulang ke 'done').
			if err := store.SetOjsStatus(t.ID, "dead"); err != nil {
				return fmt.Errorf("ojs: status j%d: %w", t.ID, err)
			}
			// E5 butir 2: bukti jujur utk status non-done (meski 'dead').
			if err := store.SetOjsError(t.ID, fmt.Sprintf(
				"canonical gagal: %d kandidat semua status-0 (network) ≥2 run berturut; flags=%v — dead final (run depan tetap mencoba pemulihan)",
				len(cands), out.Flags)); err != nil {
				return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
			}
			logf("[ojs] j%d %q: canonical GAGAL — UNREACHABLE PERSISTEN (%d kandidat status-0 ≥2 run berturut; flags=%v) — kategori final jujur utk Verified, TANPA terminal (run depan mencoba lagi)",
				t.ID, t.Name, len(cands), out.Flags)
			return nil
		}
		// A3 (approve 3 Des 2026): repair lazy ISSN — HANYA bila canonical
		// gagal dgn RESPONS FINAL (bukan transien murni — spec plan §5):
		// GET OpenAlex sources/issn:{hyphen} → homepage_url; bila kosong
		// GET DOAJ api/search/journals/{key} → ref.journal → kandidat baru
		// (source openalex/doaj) → GET → resolve ulang. Gagal repair →
		// hitungan & flag di bawah berlaku utuh.
		if !allNetwork {
			if newURL, src := cobaRepairISSN(cfg, t, cands); newURL != "" {
				body, st, final, _ := getRetry(cfg, newURL, "")
				if _, err := store.UpsertJournalURL(t.ID, newURL, "ojs", src,
					statusPtr(st), final, nowRFC3339()); err != nil {
					return fmt.Errorf("ojs: upsert repair j%d: %w", t.ID, err)
				}
				gcands = append(gcands, Candidate{
					URL: newURL, Source: src, Status: st,
					FinalURL: final, BodyLen: len(body),
				})
				bodies[newURL], finals[newURL], statuses[newURL] = body, final, st
				rep.Repaired++
				logf("[ojs] A3 repair j%d %q: kandidat baru source=%s url=%q st=%d",
					t.ID, t.Name, src, newURL, st)
				out = Resolve(gcands)
			}
		}
		// Canonical MASIH kosong setelah (potensi) repair A3 → hitung jujur.
		// (Nested di sini supaya allNetwork terlihat & jurnal yg diselamatkan
		// repair TAK dihitung NoCanonical/Err — stageVerify tetap konsisten.)
		if out.CanonicalURL == "" {
			if allNetwork {
				rep.Err++ // transien (belum cukup bukti persistensi) → rerun wajib
			} else {
				rep.NoCanonical++ // minimal 1 respons final (403/404/5xx)
				// S6: 404-410 PERMANEN (SEMUA kandidat final hanya 404/410) →
				// 'dead' — URL situs hilang. 403 WAF/5xx campuran = situs masih
				// ada → tetap pending (bisa pulih; D4: cermin hasil stage).
				if semua404_410(gcands) {
					if err := store.SetOjsStatus(t.ID, "dead"); err != nil {
						return fmt.Errorf("ojs: status j%d: %w", t.ID, err)
					}
					logf("[ojs] j%d %q: SEMUA kandidat 404/410 permanen → ojs_status=dead", t.ID, t.Name)
				}
			}
			flags := out.Flags
			// remove SOURCE_RESOLVED (Q2 fix — bukti j681: jurnal terminal LAMA
			// (raw-only) diproses ulang Q2, canonical kini gagal → flag lama
			// bertahan add-only = drift verify db=93 vs report=92. "TANPA
			// terminal" = flag terminal ikut dihapus; run depan mencoba lagi).
			if err := store.SetPhase2(t.ID, "", flags, []string{FlagSourceResolved}, ""); err != nil {
				return fmt.Errorf("ojs: flag j%d: %w", t.ID, err)
			}
			// E5 butir 2: bukti jujur utk jurnal yg TETAP pending (atau dead-404):
			// status final per kandidat + flags resolve + klasifikasi nasib.
			sts := make([]int, 0, len(gcands))
			for _, c := range gcands {
				sts = append(sts, c.Status)
			}
			bukti := fmt.Sprintf("canonical gagal: kandidat=%v; flags=%v; network_murni=%v", sts, flags, allNetwork)
			switch {
			case semua404_410(gcands):
				bukti += "; SEMUA kandidat 404/410 permanen → ojs_status=dead"
			case allNetwork:
				bukti += "; murni network (status 0) → rerun wajib, tetap pending"
			default:
				bukti += "; respons final campuran (situs masih ada) → tetap pending, rerun mencoba lagi"
			}
			if err := store.SetOjsError(t.ID, bukti); err != nil {
				return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
			}
			logf("[ojs] j%d %q: canonical GAGAL (%d kandidat; flags=%v network_murni=%v) — tanpa terminal, rerun mencoba lagi",
				t.ID, t.Name, len(cands), flags, allNetwork)
			return nil
		}
	}

	// ---- canonical ketemu: mark + detect + policy + fees ----------------
	wURL := out.CanonicalURL
	wSt, wBody, wFinal := statuses[wURL], bodies[wURL], finals[wURL]

	if err := store.MarkCanonicalURL(t.ID, wURL, statusPtr(wSt), wFinal, nowRFC3339()); err != nil {
		return fmt.Errorf("ojs: canonical j%d: %w", t.ID, err)
	}
	det := Detect(wSt, wBody)
	if err := store.UpsertSourceProfile(storage.SourceProfile{
		JournalID: t.ID, Platform: det.Platform, Evidence: det.Evidence,
		Confidence: det.Confidence, OJSVersionHint: det.OJSVersion,
		CanonicalURL: wFinal,
	}); err != nil {
		return fmt.Errorf("ojs: profile j%d: %w", t.ID, err)
	}

	// FindPolicyLinks: base = final_url canonical (fallback asal bila "").
	base := wFinal
	if base == "" {
		base = wURL
	}

	// ---- S6 (keputusan user 15 Des 2026): oai_url ------------------------
	// (1) copy garuda_oai_url bila terisi (3 jurnal — salinan persis, TANPA
	// GET); (2) GET verifikasi {canonical}/oai?verb=Identify (delay T5 via
	// client — getRetry, retry 1× transien) → 200 + XML OAI-PMH → isi
	// {canonical}/oai; gagal → biarkan kosong (jujur). nol GET di luar run.
	// Fill-if-empty (SetSourceOAI): 169 salinan garuda tak tertimpa rerun.
	if t.OAIURL == "" {
		if t.GarudaOAI != "" {
			if err := store.SetSourceOAI(t.ID, t.GarudaOAI); err != nil {
				return fmt.Errorf("ojs: oai copy j%d: %w", t.ID, err)
			}
			logf("[ojs] j%d %q: oai_url = salinan garuda_oai_url %q (tanpa GET)", t.ID, t.Name, t.GarudaOAI)
		} else {
			oaiBase := strings.TrimRight(base, "/") + "/oai"
			obody, ost, _, _ := getRetry(cfg, oaiBase+"?verb=Identify", base)
			rep.OAIGET++
			if ost == 200 && strings.Contains(string(obody), "<OAI-PMH") {
				if err := store.SetSourceOAI(t.ID, oaiBase); err != nil {
					return fmt.Errorf("ojs: oai j%d: %w", t.ID, err)
				}
				logf("[ojs] j%d %q: oai_url terverifikasi %q (200 + OAI-PMH)", t.ID, t.Name, oaiBase)
			} else {
				logf("[ojs] j%d %q: probe %q status=%d — biarkan oai_url kosong (jujur)", t.ID, t.Name, oaiBase, ost)
			}
		}
	}

	links := FindPolicyLinks(base, wBody, maxPolicy)

	// GET tiap link policy (Referer = canonical — navigasi natural). ExtractFees
	// HANYA utk body 200 lolos link (LOCKED §7.3 butir 2 — home tak dievaluasi).
	// PolicyPrevMap dibaca SEBELUM GET (bukti persistensi — Opsi 2; jangan
	// ditimpa hasil run ini — pola OjsCand utk unreachable persisten).
	prevPol, err := store.PolicyPrevMap(t.ID)
	if err != nil {
		return fmt.Errorf("ojs: policy prev j%d: %w", t.ID, err)
	}
	var (
		rows         []storage.PolicyRow
		fees         *FeeEntry
		policyNetErr bool
		netFail      []string // URL policy dgn hasil network run ini
		// Q2: body final_url halaman policy status 200 — bahan scan
		// FindNestedFeeLinks (sudah di-GET, jadi scan-nya 0 GET).
		polBodies = map[string][]byte{}
		linkSet   = map[string]bool{}
	)
	for _, l := range links {
		rep.PolicyGET++
		pbody, pst, pfinal, perr := getRetry(cfg, l.URL, base)
		linkSet[l.URL] = true
		rows = append(rows, storage.PolicyRow{
			PolicyType: ClassifyPolicyType(l.URL),
			URL:        l.URL,
			HTTPStatus: pst,
		})
		if perr != nil || pst == 0 {
			policyNetErr = true // jaringan gagal setelah retry — fees mungkin di halaman ini
			netFail = append(netFail, l.URL)
			continue
		}
		if pst == 200 {
			furl := pfinal
			if furl == "" {
				furl = l.URL
			}
			polBodies[furl] = pbody
			if fees == nil {
				fees = ExtractFees(l.URL, pbody) // pertama non-nil menang (skor desc)
			}
		}
	}

	// ---- Q2: penelusuran depth-2 (approve user 2 Des 2026) ---------------
	// fees belum punya info TERSTRUKTUR (bukti 93 raw-only: ExtractFees
	// non-nil krn kata kunci "Author Fees" di nav, tapi TANPA nominal —
	// halaman fee ada di sub-halaman OJS) → telusuri href halaman policy
	// yg SUDAH di-GET (FindNestedFeeLinks, 0 GET utk scan). GET hanya link
	// fee BARU (pagu 2/jurnal). HANYA bila SEMUA link level-1 sukses
	// (policyNetErr=false) — cabang Opsi 2 menangani bila ada yang gagal.
	nestedDone := false
	if !fees.HasFee() && !policyNetErr && len(polBodies) > 0 {
		nestedDone = true
		nested := FindNestedFeeLinks(polBodies, linkSet, DefaultMaxNestedPolicy)
		for _, l := range nested {
			rep.PolicyGET++
			nbody, nst, _, nerr := getRetry(cfg, l.URL, base)
			rows = append(rows, storage.PolicyRow{
				PolicyType: ClassifyPolicyType(l.URL),
				URL:        l.URL,
				HTTPStatus: nst,
			})
			if nerr != nil || nst == 0 {
				// Gagal GET link fee baru — BELUM boleh klaim "tanpa tarif":
				// ikut cabang Opsi 2 (persisten? → rerun mencoba lagi).
				policyNetErr = true
				netFail = append(netFail, l.URL)
				continue
			}
			if nst == 200 {
				// Halaman fee BARU menang HANYA bila memuat info terstruktur
				// (HasFee) — entry raw-only level-1 tetap dipertahankan bila
				// nested juga tanpa nominal (audit Raw asli tak hilang).
				if got := ExtractFees(l.URL, nbody); got.HasFee() {
					fees = got
				}
			}
		}
		// Marker idempoten: penelusuran selesai & tetap tanpa tarif →
		// nested_searched=true → run berikutnya skip (tanpa marker: raw-only
		// diproses ulang terus = boros GET #3). Entry lama (Raw/SourceURL
		// audit) dipertahankan; entry kosong-total TIDAK ditulis — NO_FEE_PAGE
		// sudah jujur & skip by Resolved (perilaku lama utuh, #4 minimalisme).
		if !fees.HasFee() && nestedDone {
			switch {
			case fees != nil:
				fees.NestedSearched = true // raw-only (level-1) — tandai
			case t.AuthorFees != "":
				fees = nestedMarkerEntry(t.AuthorFees) // entry lama + marker
			}
		}
	}
	if len(rows) > 0 {
		if err := store.UpsertPolicies(t.ID, rows); err != nil {
			return fmt.Errorf("ojs: policy j%d: %w", t.ID, err)
		}
	}

	flags := out.Flags
	if policyNetErr {
		// Opsi 2 (approve 13 Okt 2026): SEMUA link yang gagal network run ini
		// juga network di run lalu (journal_policy: http_status 0 + checked_at
		// terisi) = PERSISTEN → terminal jujur dgn flag POLICY_PARTIAL. Syarat
		// tambahan: ≥1 link lain selesai non-network (respons final — fees
		// bila ada dari link 200 saja). All-network persisten = BELUM terminal
		// (nol halaman terbaca → fees mustahil; belum teramati di run mana pun).
		// Tanpa persetujuan ini: exit 1 permanen (keputusan LOCKED F3.3).
		persisten := len(netFail) > 0
		for _, u := range netFail {
			p, ok := prevPol[u]
			if !ok || p.HTTPStatus != 0 || p.CheckedAt == "" {
				persisten = false
				break
			}
		}
		adaResponsFinal := false
		for _, r := range rows {
			if r.HTTPStatus != 0 {
				adaResponsFinal = true
				break
			}
		}
		if persisten && adaResponsFinal {
			if err := simpanFees(store, t.ID, fees, rep); err != nil {
				return err
			}
			// fees nil → TANPA NO_FEE_PAGE (sebagian halaman belum terevaluasi
			// — jangan klaim "tidak ada fee page").
			flags = append(flags, FlagPolicyPartial, FlagSourceResolved)
			lastErr := fmt.Sprintf("%d link policy gagal jaringan persisten (POLICY_PARTIAL — fees mungkin terlewat dari link gagal)", len(netFail))
			if err := store.SetPhase2(t.ID, "", flags, nil, lastErr); err != nil {
				return fmt.Errorf("ojs: flag j%d: %w", t.ID, err)
			}
			// S6: terminal POLICY_PARTIAL (canonical ketemu + policy final) →
			// 'done' + ojs_scraped_at — cermin hasil stage nyata (D4).
			if err := store.SetOjsStatus(t.ID, "done"); err != nil {
				return fmt.Errorf("ojs: status j%d: %w", t.ID, err)
			}
			// E5 butir 2: terminal sukses → bukti lama dihapus (tak basi).
			if err := store.SetOjsError(t.ID, ""); err != nil {
				return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
			}
			rep.Resolved++
			rep.PolicyPartial++
			logf("[ojs] j%d %q: canonical=%q policy=%d fees=%v POLICY_PARTIAL (%d link persisten network) terminal",
				t.ID, t.Name, wURL, len(links), fees != nil, len(netFail))
			return nil
		}
		// Belum persisten (transien/ link baru) — BELUM terminal (tanpa
		// SOURCE_RESOLVED; tanpa NO_FEE_PAGE — fee page mungkin gagal di-GET).
		rep.PolicyErr++
		// remove SOURCE_RESOLVED (Q2 fix — pola sama: "BELUM terminal" dari
		// komentar L394, tapi flag terminal lama tak pernah dihapus → drift
		// bila jurnal sebelumnya sudah terminal).
		if err := store.SetPhase2(t.ID, "", flags, []string{FlagSourceResolved}, "policy GET gagal jaringan (belum terminal)"); err != nil {
			return fmt.Errorf("ojs: flag j%d: %w", t.ID, err)
		}
		// E5 butir 2: non-terminal → bukti jujur (canonical ada, policy gagal).
		if err := store.SetOjsError(t.ID, fmt.Sprintf(
			"canonical=%q ada tapi %d link policy gagal jaringan (belum terminal) — rerun mengulang",
			wURL, len(netFail))); err != nil {
			return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
		}
		logf("[ojs] j%d %q: canonical=%q policy GET GAGAL jaringan (%d link; fees=%v) — BELUM terminal, rerun mengulang",
			t.ID, t.Name, wURL, len(links), fees != nil)
		return nil
	}

	// Terminal: canonical ketemu + semua policy GET selesai.
	if err := simpanFees(store, t.ID, fees, rep); err != nil {
		return err
	}
	// Q2: NO_FEE_PAGE ditilasi HasFee (bukan fees==nil) — entry marker
	// (nested_searched tanpa nominal) TETAP NO_FEE_PAGE = jujur: halaman fee
	// sudah ditelusuri tapi tak memuat tarif.
	if !fees.HasFee() {
		// Canonical ada, 0 link ATAU semua link sukses tapi ExtractFees nil →
		// NO_FEE_PAGE jujur (§7.3 butir 5 — jangan nebak).
		rep.NoFeePage++
		flags = append(flags, FlagNoFeePage)
	}
	flags = append(flags, FlagSourceResolved)
	if err := store.SetPhase2(t.ID, "", flags, nil, ""); err != nil {
		return fmt.Errorf("ojs: flag j%d: %w", t.ID, err)
	}
	// S6: terminal sukses → 'done' + ojs_scraped_at (cermin hasil stage nyata).
	if err := store.SetOjsStatus(t.ID, "done"); err != nil {
		return fmt.Errorf("ojs: status j%d: %w", t.ID, err)
	}
	// E5 butir 2: terminal sukses → bukti lama dihapus (tak basi).
	if err := store.SetOjsError(t.ID, ""); err != nil {
		return fmt.Errorf("ojs: ojs_error j%d: %w", t.ID, err)
	}
	rep.Resolved++
	logf("[ojs] j%d %q: canonical=%q platform=%s policy=%d fees=%v terminal",
		t.ID, t.Name, wURL, det.Platform, len(links), fees != nil)
	return nil
}

// simpanFees = tulis author_fees + provenance (dipanggil terminal normal &
// POLICY_PARTIAL — dedup tulis fees; rep.FeesFound dinaikkan bila fees nilai).
func simpanFees(store *storage.Store, journalID int64, fees *FeeEntry, rep *StageReport) error {
	if fees == nil {
		return nil
	}
	raw, err := json.Marshal(fees)
	if err != nil {
		return fmt.Errorf("ojs: marshal fees j%d: %w", journalID, err)
	}
	if _, err := store.SetAuthorFees(journalID, string(raw)); err != nil {
		return fmt.Errorf("ojs: fees j%d: %w", journalID, err)
	}
	if err := store.MergeProvenance(journalID, "journals_author_fees", storage.ProvEntry{
		Value: string(raw), Source: "ojs", Confidence: 1.0,
	}); err != nil {
		return fmt.Errorf("ojs: prov fees j%d: %w", journalID, err)
	}
	rep.FeesFound++
	return nil
}

// semua404_410 (S6 — keputusan user 15 Des 2026): SETIAP kandidat ber-status
// final 404/410 dan minimal 1 ada = bukti permanen URL hilang ('dead').
// Status 0 (network) menolak — tak membuktikan apa pun; respons final LAIN
// (403 WAF/5xx) = situs masih ada → bukan dead (tetap pending, bisa pulih).
func semua404_410(cs []Candidate) bool {
	n := 0
	for _, c := range cs {
		if c.Status != 404 && c.Status != 410 {
			return false
		}
		n++
	}
	return n > 0
}

// stageVerify = verifikasi jujur utk exit code (pola stageVerify garuda).
// Syarat Verified: (a) setiap target masuk kategori jujur (skip/no-candidate/
// resolved (termasuk **POLICY_PARTIAL persisten** — Opsi 2)/no-canonical/
// unreachable persisten — canonical-ketemu+policy-err & murni-network-belum-
// persisten = belum termasuk), (b) nol error network murni transien (rerun
// wajib), (c) nol policy GET error BELUM-terminal. Opsi B approve 13 Okt:
// Unreachable = FINAL jujur (bukti ≥2 run status-0 berturut) — TIDAK
// memblokir Verified; baris tetap di-GET ulang tiap run (pemulihan otomatis
// bila host bangkit → terminal normal run depan).
func stageVerify(store *storage.Store, cfg StageConfig, rep *StageReport, logf func(string, ...any)) error {
	terisi, err := store.CountSourceResolved(cfg.Ranks, cfg.JournalIDs)
	if err != nil {
		return fmt.Errorf("verifikasi: %w", err)
	}
	done := rep.Skip + rep.NoCandidate + rep.Resolved + rep.NoCanonical + rep.Unreachable
	var masalah []string
	if done+rep.Err+rep.PolicyErr != rep.Target {
		masalah = append(masalah, fmt.Sprintf("kategori %d+err %d+policy_err %d ≠ target %d (bug hitung?)",
			done, rep.Err, rep.PolicyErr, rep.Target))
	}
	if terisi != rep.Skip+rep.Resolved {
		masalah = append(masalah, fmt.Sprintf("SOURCE_RESOLVED db=%d, report skip+resolved=%d (drift?)",
			terisi, rep.Skip+rep.Resolved))
	}
	if rep.Err > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal canonical gagal murni network (transien — rerun wajib)", rep.Err))
	}
	if rep.PolicyErr > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal policy GET gagal jaringan (BELUM terminal — rerun mengulang)", rep.PolicyErr))
	}
	if len(masalah) == 0 {
		rep.Verified = true
		rep.VerifyMsg = fmt.Sprintf("SOURCE_RESOLVED %d/%d | skip %d | tanpa kandidat %d | canonical gagal %d | unreachable persisten %d (final jujur) | policy_partial %d (persisten) | fees %d | no_fee_page %d",
			terisi, rep.Target, rep.Skip, rep.NoCandidate, rep.NoCanonical, rep.Unreachable, rep.PolicyPartial, rep.FeesFound, rep.NoFeePage)
	} else {
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("%d masalah: %v", len(masalah), masalah)
	}
	logf("[ojs] verifikasi: %s → VERIFIED=%v", rep.VerifyMsg, rep.Verified)
	return nil
}

// prevRunAllZero = SEMUA kandidat sudah pernah di-GET pada run SEBELUMNYA dan
// hasilnya murni network (checked_at terisi + http_status NULL — konvensi
// urls.go "dicek tapi jaringan gagal"). Bukti persistensi ≥2 run status-0
// berturut utk kategori Unreachable (opsi B approve 13 Okt). Kandidat baru
// (belum pernah di-GET) ATAU ada yang punya respons final → false (bukti
// belum cukup — tetap Err transien, rerun wajib).
func prevRunAllZero(cands []storage.OjsCand) bool {
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if c.CheckedAt == "" || c.HTTPStatus != nil {
			return false
		}
	}
	return true
}

// dedupeCandidates = journal_urls + garuda_home_url (source "garuda") +
// journals.ojs_url (source "sinta" — A1 approve 3 Des 2026), dedupe per URL,
// cap maxCand (deterministik: urutan db → home → ojs_url di belakang).
func dedupeCandidates(t *storage.OjsTarget, maxCand int) []storage.OjsCand {
	seen := make(map[string]bool, len(t.Candidates)+2)
	out := make([]storage.OjsCand, 0, len(t.Candidates)+2)
	for _, c := range t.Candidates {
		if c.URL == "" || seen[c.URL] {
			continue
		}
		seen[c.URL] = true
		out = append(out, c)
	}
	if t.HomeURL != "" && !seen[t.HomeURL] {
		seen[t.HomeURL] = true // tandai: URL sama dari ojs_url tak boleh dobel
		out = append(out, storage.OjsCand{URL: t.HomeURL, Source: "garuda"})
	}
	// A1: ojs_url = kandidat TERAKHIR — kandidat existing tak bergeser
	// (canonical lama stabil); utk jurnal tanpa journal_urls & tanpa home
	// (53 no_candidate run fresh — ojs_url terisi 263/263) = satu-satunya
	// kandidat. Cap maxCand tetap memotong ekor bila penuh.
	if t.OjsURL != "" && !seen[t.OjsURL] {
		out = append(out, storage.OjsCand{URL: t.OjsURL, Source: "sinta"})
	}
	if maxCand > 0 && len(out) > maxCand {
		out = out[:maxCand]
	}
	return out
}

// getRetry = GET tunggal + retry 1× transien (status 0/429/5xx/network —
// §7.1 butir 7; GetPlain tanpa retry by design pagu per percobaan).
// C3b-C (E5, approve user 18 Des 2026): bila SolverMode AKTIF dan balasan
// = WAF 403/468 → GET ulang via Solver (garuda.Client.Get → tls-client →
// challenge → BrowserSolve → cf_clearance per-host; jalur normal tetap
// GetPlain murni — gerbang identik corpus E7g).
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
	// Retry gagal juga — kembalikan hasil terakhir apa adanya (st/network
	// jujur; err2 utk body-read gagal dgn status tetap).
	if err2 != nil {
		return body2, st2, final2, err2
	}
	return body2, st2, final2, nil
}

// solverGet = gerbang solver (pola identik corpus E7g): hit=true hanya bila
// SolverMode + status WAF (403 CF/umum · 468 SafeLine). Gagal solve →
// balasan jujur apa adanya (status non-200 → caller menangani sebagai
// kegagalan).
func solverGet(cfg StageConfig, rawURL, referer string, st int) (body []byte, status int, err error, hit bool) {
	if !cfg.SolverMode || cfg.Solver == nil || (st != 403 && st != 468) {
		return nil, 0, nil, false
	}
	b, s, e := cfg.Solver.Get(rawURL, referer)
	return b, s, e, true
}

// transien = status layak retry 1× (429 WAF-limit & 5xx server; 403 WAF &
// 404 = final — §7.1 butir 7: retry transien, bukan semua).
func transien(st int) bool {
	return st == 0 || st == 429 || st >= 500
}

func statusPtr(st int) *int {
	if st == 0 {
		return nil // tak ada respons (network) — konvensi urls.go
	}
	s := st
	return &s
}

func nowRFC3339() string { return time.Now().UTC().Format(time.RFC3339) }
