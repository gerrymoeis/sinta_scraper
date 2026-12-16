package corpus

// ==== stage.go — driver stage corpus PASS 1 (doc 43 §5.3 — spec approve
// user 14 Okt 2026; fase C3) ====
//
// Per jurnal: OAI ListRecords (resumable loop cap DefaultMaxPages) →
// FilterLatestVolume (client-side, 0 GET) → Crossref 1 GET (merge lisensi/
// subject per DOI) → derive (split abstrak · language · lisensi 4 kelas ·
// keyword author→crossref) → UpsertArticle. Kategori jujur pola volume:
// Skip/NoCanonical/OAIMatik/OAIEmpty/NoISSN/NoArticles/Partial/Err.
// Fallback landing OAI-mati = C3b TERPISAH (keputusan user — lihat doc 43).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinta-scraper/internal/rawstage"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
)

// errOAINoRecords = noRecordsMatch (OAI hidup tapi 0 record utk scope) —
// kategori OAIEmpty (jujur, bukan OAI-matik).
var errOAINoRecords = errors.New("oai: noRecordsMatch (0 record untuk scope)")

// errNoOAIURL = G17b (28 Okt): jurnal TANPA kanonik & TANPA link OAI resmi
// TAPI punya ISSN → OAI dilewati sengaja, rantai API-merge (Crossref/DOAJ
// by ISSN) langsung jalan. Kasus nyata j688 IJEEI (situs custom tanpa OAI).
var errNoOAIURL = errors.New("oai: tanpa URL — lompat ke API-merge by ISSN (G17b)")

// PlainGetter = kontrak GET tunggal tanpa retry (dipenuhi garuda.Client
// GetPlain — main.go menyuntik client; pola volume.StageConfig).
type PlainGetter interface {
	GetPlain(rawURL, referer string) ([]byte, int, string, error)
}

// SolverGetter = GET anti-WAF utk C3b tahap C (approve user 27 Okt 2026):
// garuda.Client.Get = std → bila 403 → Hybrid (tls-client Chrome_152 →
// challenge → BrowserSolve chromedp → cf_clearance per-host). Signature 3
// nilai (tanpa final URL) — berbeda dari GetPlain.
type SolverGetter interface {
	Get(rawURL, referer string) ([]byte, int, error)
}

// DefaultMaxPages = safety cap halaman resumption ListRecords per jurnal
// (OJS batch ~100; jurnal 12.000+ artikel = 120 halaman — O-C4 naik dari 40:
// audit G14 — 9 jurnal "OAI mati" sebenarnya cuma kelewat cap lama). Flag
// `-oai-max-pages` (main.go) meng-override per-run.
const DefaultMaxPages = 120

// StageConfig = konfigurasi stage corpus (diisi main.go).
type StageConfig struct {
	Ranks          []int
	Refresh        bool
	VolN           int     // jumlah volume terakhir utk scope (≤0 → 1; flag -vol-n)
	MaxPages       int     // cap halaman resumption OAI per jurnal (≤0 → DefaultMaxPages; flag -oai-max-pages)
	JournalIDs     []int64 // scope eksplisit (flag -journal, smoke C6): kosong = semua; ID wajib ketemu semua
	Client         PlainGetter
	Solver         SolverGetter    // C3b-C: fallback 403/468 → tls-client + BrowserSolve — HANYA bila SolverMode
	SolverMode     bool            // aktifkan jalur solver di getRetry (E7g: jalur normal TETAP GetPlain murni)
	Workers        int             // Tahap 1 (5 Des 2026): pool worker PER JURNAL (≤0 → 1 = serial; flag -workers)
	RetryDelay     time.Duration   // jeda antar retry transien (0 = test)
	OAIBackoffs    []time.Duration // R4: backoff retry halaman OAI (kosong → default {2s,5s,15s}; test inject 0)
	CrossrefMailto string
	Logf           func(format string, args ...any)
	Now            time.Time // inject utk lisensi embargo (0 = time.Now — test deterministik)

	// ==== Tahap B1 hostmap (approve user 16 Des 2026): base API tier
	// resolver — "" = default publik (test inject mock → hermetis).
	CrossrefBase string // Crossref resource.primary.URL (resolve doi.org)
	OpenAlexBase string // OpenAlex by DOI (landing + pdf mirror)
	WaybackBase  string // Wayback available API

	// ==== S5 (spec v2.1 §S5): staging raw_* ====
	// Diisi processCorpusJournal per jurnal (cfg by-value → lokal antar-worker,
	// nol race); Store=nil = staging mati (test lama tanpa S5 tetap jalan —
	// tapi tanpa baris raw, re-parse mustahil → jujur di laporan).
	Store     *storage.Store
	JournalID int64
}

// StageReport = ringkasan jujur (log + verifikasi exit code).
type StageReport struct {
	Target          int
	Skip            int // resume: jurnal dgn artikel complete
	NoCanonical     int // canonical kosong — 0 GET, tanpa baris
	OAIMatik        int // OAI gagal total (status/parse) — antrean C3b fallback landing
	OAIEmpty        int // noRecordsMatch / 0 record scope (jujur — jurnal tanpa artikel terbit)
	NoISSN          int // ISSN kosong — Crossref skip (OAI tetap jalan — pola Gap-E)
	NoArticles      int // OAI OK tapi 0 record lolos scope vol (jujur)
	Processed       int // jurnal dgn ≥1 baris complete
	Partial         int // jurnal dgn sebagian record gagal derive (resume retry)
	Err             int // murni network (rerun wajib — TANPA baris)
	OAIGet          int
	CrossrefGET     int
	DoajGET         int // GET DOAJ (C3b opsi A — fallback kedua setelah Crossref)
	APIFallback     int // jurnal terselamatkan API-merge (OAI gagal → crossref|doaj sbg primer)
	LandingGET      int // GET landing (C3b tahap B — homepage/TOC/WP-REST)
	LandingOK       int // jurnal terselamatkan landing (OAI+API kosong)
	SolverOK        int // jurnal terselamatkan solver chromedp (C3b-C — OAI via jalur anti-WAF)
	ArticlesWritten int
	EmbargoFound    int // artikel kena embargo Crossref (audit §5.5)
	FlagVolMiss     int // record ikut via flag vol_missing (audit scope)
	FlagVolFall     int // jurnal fallback tahun (audit scope)

	// R1+R2 (doc 46 §6) — ukur kelengkapan OAI per jurnal, akumulasi antar
	// jurnal. Defisit = server OJS tumpang-tindih/kehilangan halaman (bukti
	// probe j690: total=4482 unik=2763). Catatan: OAITotal hanya dari panggilan
	// fetchListRecords SUKSES (jalur API-merge tak punya sinyal → nol, jujur).
	OAITotal   int // Σ completeListSize server (0 = server tak memberi sinyal)
	OAIUnique  int // Σ record unik diterima (dedupe identifier — pola seen jalur API)
	OAIDup     int // Σ duplikat dibuang (halaman server saling tindih)
	OAIPartial int // jurnal dgn unik < total server — kelengkapan TAK terbukti (R2)

	Verified  bool
	VerifyMsg string
}

// merge = akumulasi counter dari report worker lokal ke rep koordinator.
// HANYA dipanggil dari goroutine koordinator (RunCorpusStage) — tanpa lock.
// Field non-counter sengaja TIDAK disentuh: Target sudah di-set di awal;
// Verified/VerifyMsg diisi stageVerify/STOPPED di akhir. Setiap jurnal
// terminal di tepat SATU kategori → invariant drift stageVerify (Σ = Target)
// tetap valid baik serial maupun paralel.
func (r *StageReport) merge(o *StageReport) {
	r.Skip += o.Skip
	r.NoCanonical += o.NoCanonical
	r.OAIMatik += o.OAIMatik
	r.OAIEmpty += o.OAIEmpty
	r.NoISSN += o.NoISSN
	r.NoArticles += o.NoArticles
	r.Processed += o.Processed
	r.Partial += o.Partial
	r.Err += o.Err
	r.OAIGet += o.OAIGet
	r.CrossrefGET += o.CrossrefGET
	r.DoajGET += o.DoajGET
	r.APIFallback += o.APIFallback
	r.LandingGET += o.LandingGET
	r.LandingOK += o.LandingOK
	r.SolverOK += o.SolverOK
	r.ArticlesWritten += o.ArticlesWritten
	r.EmbargoFound += o.EmbargoFound
	r.FlagVolMiss += o.FlagVolMiss
	r.FlagVolFall += o.FlagVolFall
	r.OAITotal += o.OAITotal
	r.OAIUnique += o.OAIUnique
	r.OAIDup += o.OAIDup
	r.OAIPartial += o.OAIPartial
}

// RunCorpusStage = orkestrator pass 1. Error hanya kegagalan fatal
// (db/target kosong); kegagalan per-jurnal masuk report.
//
// Tahap 1 paralelisme (5 Des 2026 — approve user; pola pool sinta):
// N worker PER JURNAL → jurnal lambat (rantai OAI 120 halaman · retry ·
// solver) tak lagi menahan jurnal 200-OK di belakangnya. Jaminan identik
// dgn versi serial:
//   - laju request TETAP dijaga limiter global per client (paralelisme
//     hanya menutupi latensi — mengutip pipeline.go sinta);
//   - tulis DB single-writer (storage.Open SetMaxOpenConns(1) + WAL);
//   - koordinator (goroutine ini) satu-satunya penulis rep: worker pakai
//     StageReport lokal → merge (aman -race, tanpa lock di counter);
//   - checkpoint per jurnal idempoten → resume tetap mengulang yang belum;
//   - stop graceful: dispatcher berhenti mengantre sebelum unit baru,
//     unit in-flight tuntas, sisanya diambil resume.
func RunCorpusStage(store *storage.Store, cfg StageConfig) (*StageReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("corpus: StageConfig.Client wajib (PlainGetter)")
	}
	volN := cfg.VolN
	if volN < 1 {
		volN = 1
	}
	now := cfg.Now
	if now.IsZero() {
		now = time.Now()
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	rep := &StageReport{}
	targets, err := store.CorpusTargets(cfg.Ranks)
	if err != nil {
		return nil, fmt.Errorf("baca target: %w", err)
	}
	if len(cfg.JournalIDs) > 0 {
		if targets, err = filterCorpusTargets(targets, cfg.JournalIDs); err != nil {
			return nil, err
		}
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
		if !cfg.Refresh && targets[i].Complete {
			rep.Skip++
			continue
		}
		pending = append(pending, i)
	}
	// Log "target =" di-fire SEBELUM pool hidup: test stop "di tengah"
	// memicu stopflag dari dalam Logf ini → dispatcher berhenti di cek
	// pertamanya (0 GET) — perilaku identik loop serial lama.
	logf("[corpus] target = %d baris (refresh=%v volN=%d scopeJurnal=%d workers=%d)",
		len(targets), cfg.Refresh, volN, len(cfg.JournalIDs), workers)

	// ── Pool: dispatcher → N worker → merge di koordinator ──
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
				if err := processCorpusJournal(store, cfg, &local, &targets[i], volN, now, logf); err != nil {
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
		logf("[corpus] %s", rep.VerifyMsg)
		return rep, nil
	}
	stageVerify(rep, logf)
	return rep, nil
}

// filterCorpusTargets = scope -journal (smoke C6): semua ID wajib ketemu
// (typo = error hening-harus-nyala; dedupe otomatis via map) — bukan
// "sebagian yang ada dipakai" (validitas: salah ID jangan sunyi).
func filterCorpusTargets(targets []storage.CorpusTarget, ids []int64) ([]storage.CorpusTarget, error) {
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]storage.CorpusTarget, 0, len(want))
	found := make(map[int64]bool, len(want))
	for i := range targets {
		if want[targets[i].ID] {
			out = append(out, targets[i])
			found[targets[i].ID] = true
		}
	}
	var missing []int64
	for _, id := range ids {
		if !found[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("corpus: -journal ID %v tak ditemukan di target (cek typo / scope -rank)", missing)
	}
	return out, nil
}

// processCorpusJournal = 1 jurnal: OAI loop → filter vol → Crossref →
// derive per record → tulis.
func processCorpusJournal(store *storage.Store, cfg StageConfig, rep *StageReport,
	t *storage.CorpusTarget, volN int, now time.Time, logf func(string, ...any)) error {

	// S5: konteks staging raw_* utk SEMUA fetch di bawah ini (cfg by-value →
	// lokal per jurnal; cfgS := cfg di jalur solver ikut membawa konteks).
	cfg.Store = store
	cfg.JournalID = t.ID

	// ── Basis OAI (prioritas E5 — TEMUAN G1 fix, doc 34 §4): link RESMI
	// garuda_oai_url (252 terisi — 113/252 beda dari canonical+/oai) dulu;
	// fallback pola lama canonical+"/oai" (C3). Keduanya kosong G17b: bila
	// ISSN ada → OAI dilewati sengaja, API-merge by ISSN tetap jalan
	// (j688 IJEEI — situs custom tanpa OAI/OJS); tanpa ISSN juga =
	// NoCanonical jujur (0 GET).
	oaiBase := strings.TrimRight(t.OAIResmi, "/")
	oaiSkip := false
	if oaiBase == "" {
		if t.Canonical == "" {
			if firstNonEmpty(t.ISSN, t.EISSN) == "" {
				rep.NoCanonical++
				logf("[corpus] j%d %q: TANPA KANONIK & TANPA LINK RESMI & TANPA ISSN (jujur — 0 GET)", t.ID, t.Name)
				return nil
			}
			oaiSkip = true
			logf("[corpus] j%d %q: TANPA KANONIK & TANPA LINK RESMI — lompat OAI, API-merge by ISSN (G17b)", t.ID, t.Name)
		} else {
			oaiBase = strings.TrimRight(t.Canonical, "/") + "/oai"
		}
	}

	// ── OAI ListRecords (primer, E5) — loop resumption ──
	works := CrossrefWorks{Items: map[string]CrossrefItem{}}
	origin := storage.ArticleSourceOAI // asal artikel: oai | crossref | doaj
	var recs []OAIRecord
	var oaiSt oaiStats // R1: ukur kelengkapan (nol bila OAI gagal — lihat fetchListRecords)
	var oaiErr error
	if oaiSkip {
		oaiErr = errNoOAIURL // langsung masuk rantai API-merge di bawah
	} else {
		recs, oaiSt, oaiErr = fetchListRecords(cfg, rep, oaiBase)
	}
	if oaiErr != nil {
		if errors.Is(oaiErr, errOAINoRecords) {
			rep.OAIEmpty++
			logf("[corpus] j%d %q: OAI 0 record (noRecordsMatch — jurnal tanpa artikel terbit)", t.ID, t.Name)
			// noRecordsMatch = server MENJAWAB EKSPLISIT 0 record → terbukti
			// tak ada defisit → kolom oai_partial = 0 (doc 46; NULL dipakai
			// murni utk "tak terukur").
			if err := store.SetOAIPartial(t.ID, false); err != nil {
				return fmt.Errorf("j%d: tulis oai_partial: %w", t.ID, err)
			}
			return nil
		}
		// ── C3b opsi A (approve 27 Okt 2026): API-merge sbg PRIMER ──
		// WAF 403/468 · 404 · DNS mati → Crossref → DOAJ → bila keduanya
		// kosong → LANDING (C3b tahap B) → tetap OAI MATI (jujur).
		apiRecs, apiWorks, apiSrc, ferr := fetchAPIFallback(cfg, rep, t, now)
		if ferr != nil {
			// ── C3b tahap B (approve 27 Okt): landing resmi 2 jurnal khusus ──
			landRecs, lerr := fetchLandingFallback(cfg, rep, t)
			if lerr != nil {
				// ── C3b tahap C (approve 27 Okt): SOLVER chromedp ──
				// 2 jurnal WAF tanpa API apa pun & bukan host landing
				// (j668 IJIMS · j692 Kukila): GET ulang OAI lewat jalur
				// anti-WAF (tls-client → BrowserSolve) — OAI ASLI kembali
				// jadi primer (provenance oai penuh). noRecordsMatch =
				// jurnal kosong (OAIEmpty), bukan mati.
				// oaiSkip (G17b): tanpa URL OAI → solver tak punya target ulang.
				if cfg.Solver != nil && oaiBase != "" {
					cfgS := cfg
					cfgS.SolverMode = true // 403/468 → Solver.Get di getRetry
					recsS, stS, serr := fetchListRecords(cfgS, rep, oaiBase)
					switch {
					case serr == nil && len(recsS) > 0:
						recs, oaiErr, oaiSt = recsS, nil, stS
						rep.SolverOK++
						logf("[corpus] j%d %q: API+landing kosong → SOLVER chromedp: OAI OK — %d record (primer)",
							t.ID, t.Name, len(recs))
					case errors.Is(serr, errOAINoRecords):
						rep.OAIEmpty++
						logf("[corpus] j%d %q: solver OK tapi OAI 0 record (noRecordsMatch — jurnal kosong)", t.ID, t.Name)
						if err := store.SetOAIPartial(t.ID, false); err != nil {
							return fmt.Errorf("j%d: tulis oai_partial: %w", t.ID, err)
						}
						return nil
					default:
						logf("[corpus] j%d %q: solver chromedp ikut gagal (%v)", t.ID, t.Name, serr)
					}
				}
				if oaiErr != nil {
					rep.OAIMatik++
					logf("[corpus] j%d %q: OAI MATI (%v) + API kosong (%v) + landing gagal (%v) — jujur tanpa baris",
						t.ID, t.Name, oaiErr, ferr, lerr)
					return nil
				}
			} else {
				rep.LandingOK++
				recs, origin = landRecs, storage.ArticleSourceLand
				logf("[corpus] j%d %q: OAI gagal (%v) → API kosong → LANDING: %d record (primer)",
					t.ID, t.Name, oaiErr, len(recs))
			}
		} else {
			rep.APIFallback++
			recs, works, origin = apiRecs, apiWorks, apiSrc
			logf("[corpus] j%d %q: OAI gagal (%v) → API-merge %s: %d record (primer)",
				t.ID, t.Name, oaiErr, origin, len(recs))
		}
	}
	// ── R1+R2 (doc 46 §6): kelengkapan OAI — total server vs unik diterima ──
	// HANYA saat OAI sukses (jalur API-merge/skip = oaiSt nol — tak ada sinyal
	// completeListSize di luar OAI, jujur). Defisit = bug resumption server
	// (bukti probe j690) → dicatat LOUD tapi TIDAK memblokir verify: perbaikan
	// = R3 partisi from/until, bukan resume (resume melewati jurnal complete).
	if oaiErr == nil {
		rep.OAITotal += int(oaiSt.Total)
		rep.OAIUnique += oaiSt.Unique
		rep.OAIDup += oaiSt.Dup
		switch {
		case oaiSt.Partial:
			rep.OAIPartial++
			// F1: penyebab jujur dari diagnosis partisi (pagu/depth/grain/
			// tuntas) — jangan blanket "server kehilangan record" (C2: 10 dari
			// 22 partial berhenti di pagu tapi dituduh server).
			penyebab := "partisi tak tercatat (tak terduga — laporkan)"
			if oaiSt.Part != nil {
				penyebab = oaiSt.Part.penyebabKurang()
			}
			logf("[corpus] j%d %q: OAI PARTIAL — server total=%d, unik diterima=%d (kurang %d; dup %d dibuang) — kelengkapan TAK terbukti: %s",
				t.ID, t.Name, oaiSt.Total, oaiSt.Unique, int(oaiSt.Total)-oaiSt.Unique, oaiSt.Dup, penyebab)
		case oaiSt.Total > 0 || oaiSt.Dup > 0:
			logf("[corpus] j%d %q: OAI kelengkapan OK — server total=%d, unik=%d (dup %d dibuang)",
				t.ID, t.Name, oaiSt.Total, oaiSt.Unique, oaiSt.Dup)
		}
		// Tulis kolom journals.oai_partial (doc 46) HANYA bila server
		// mengirim completeListSize (Total>0 = bukti total → 0 lengkap /
		// 1 defisit). Tanpa sinyal total = TAK bisa membuktikan kelengkapan
		// → biarkan NULL (jujur: tak terukur). Gagal tulis = gagal jujur
		// (jangan lanjut dgn sinyal hilang).
		if oaiSt.Total > 0 {
			if err := store.SetOAIPartial(t.ID, oaiSt.Partial); err != nil {
				return fmt.Errorf("j%d: tulis oai_partial: %w", t.ID, err)
			}
		}
	}
	if len(recs) == 0 {
		rep.OAIEmpty++
		logf("[corpus] j%d %q: OAI 0 record (kosong — jujur)", t.ID, t.Name)
		return nil
	}

	// ── Guard identitas (G16): endpoint aggregate = lintas-jurnal ──
	if own, dropped := FilterOwnRecords(recs, t.Name); dropped > 0 {
		logf("[corpus] j%d %q: guard identitas — %d record asing dibuang (endpoint aggregate), %d milik tersisa",
			t.ID, t.Name, dropped, len(own))
		recs = own
	}

	// ── Filter volume terakhir (client-side, 0 GET) ──
	f := FilterLatestVolume(recs, volN)
	if f.Flag == "vol_fallback" {
		rep.FlagVolFall++
	}
	if len(f.Picked) == 0 && f.Flag == "vol_unparsed" && origin == storage.ArticleSourceOAI {
		// G17b (j9155 Ulumuna): OAI hidup tapi SEMUA record tanpa vol DAN
		// tanpa tahun → metadata OAI terlalu miskin utk scope; Crossref/
		// DOAJ biasanya bawa vol+issued → coba API-merge sekali sebelum
		// nyerah (jujur). Guard identitas tetap diterapkan (pola C3b).
		if apiRecs, apiWorks, apiSrc, ferr := fetchAPIFallback(cfg, rep, t, now); ferr == nil {
			if own, dropped := FilterOwnRecords(apiRecs, t.Name); dropped > 0 {
				logf("[corpus] j%d %q: guard identitas (jalur API vol_unparsed) — %d record asing dibuang, %d tersisa",
					t.ID, t.Name, dropped, len(own))
				apiRecs = own
			}
			logf("[corpus] j%d %q: vol_unparsed dari OAI → API-merge %s: %d record (G17b)",
				t.ID, t.Name, apiSrc, len(apiRecs))
			recs, works, origin = apiRecs, apiWorks, apiSrc
			f = FilterLatestVolume(recs, volN)
			if f.Flag == "vol_fallback" {
				rep.FlagVolFall++
			}
		}
	}
	if len(f.Picked) == 0 {
		rep.NoArticles++
		logf("[corpus] j%d %q: scope vol-%d 0 record (flag=%s — jujur)", t.ID, t.Name, volN, f.Flag)
		return nil
	}

	// ── Crossref 1 GET (ISSN; kosong = skip jujur — pola Gap-E volume) ──
	// HANYA jalur OAI: jalur API-merge sudah membawa works dari GET primer
	// (satu GET diparse dua fungsi — tanpa GET ganda).
	if origin == storage.ArticleSourceOAI {
		issn := strings.ReplaceAll(firstNonEmpty(t.ISSN, t.EISSN), "-", "") // pola volume stage
		if issn == "" {
			rep.NoISSN++
		} else {
			u := crossrefWorksURL(issn, cfg.CrossrefMailto)
			body, st, _, err := getRetry(cfg, u, "")
			rep.CrossrefGET++
			if err != nil || st != 200 {
				logf("[corpus] j%d %q: crossref status=%d err=%v (artikel tetap — lisensi dari OAI)", t.ID, t.Name, st, err)
			} else {
				// S5 (spec v2.1 §S5): body mentah route works → raw_crossref
				// per item SEBELUM parse — parse gagal pun raw tetap tersimpan.
				rawstage.SimpanCrossref(cfg.Store, cfg.JournalID, u, body, logf)
				if w, perr := ParseCrossrefWorks(body, now); perr != nil {
					logf("[corpus] j%d %q: crossref parse: %v", t.ID, t.Name, perr)
				} else {
					works = w
				}
			}
		}
	}

	// ── Derive per record → tulis ──
	nWritten, nPartial := 0, 0
	for _, rec := range f.Picked {
		row, ok, msg := deriveArticle(t, rec, works, f, volN, origin)
		if !ok {
			nPartial++ // record gagal derive (jujur — tanpa baris; resume retry)
			logf("[corpus] j%d %q: record %q GAGAL DERIVE — %s", t.ID, t.Name, rec.Identifier, msg)
			continue
		}
		if err := store.UpsertArticle(row); err != nil {
			return err
		}
		// S2 (spec v2.1): merge affiliation+ORCID Crossref → article_authors
		// (fill-only — OJS tak tertimpa; nol isi → nol tulis).
		if err := mergeCrossrefMetaS2(store, rec, works, row, origin); err != nil {
			return err
		}
		nWritten++
		if strings.Contains(row.Provenance, `"embargo":"embargo"`) {
			rep.EmbargoFound++
		}
	}
	rep.ArticlesWritten += nWritten
	if f.Flag == "vol_missing" {
		rep.FlagVolMiss += nWritten
	}
	switch {
	case nWritten > 0 && nPartial == 0:
		rep.Processed++
	case nWritten > 0:
		rep.Partial++
	case nPartial > 0:
		rep.Err++ // semua record gagal derive = jurnal kosong penuh — rerun
	default:
		rep.Err++
	}
	logf("[corpus] j%d %q: vol=%d year=%d flag=%q record=%d tulis=%d partial=%d crossref=%d",
		t.ID, t.Name, f.Vol, f.Year, f.Flag, len(f.Picked), nWritten, nPartial, len(works.Items))
	return nil
}

// oaiStats = hasil ukur kelengkapan SATU panggilan fetchListRecords yang
// SUKSES (R1 — doc 46 §6). Total = completeListSize terbesar antar halaman
// (server mengulang angka sama; 0 = server tak kirim → Total>0 tak bisa
// dinilai → Partial=false karena defisit tak terbukti, bukan dianggap penuh).
type oaiStats struct {
	Total   int64
	Unique  int  // record unik (dedupe identifier) — pola seen apimerge.go:424
	Dup     int  // duplikat dibuang (halaman saling tindih — bug resumption server)
	Partial bool // Unique < Total → kelengkapan TAK terbukti (R2)
	// F1 (doc 46 §7): diagnosis terminal partisi R3 — nil bila partisi tak
	// dipanggil (langkah-1 sehat). penyebabKurang() = penyebab jujur verdict.
	Part *partDiag
}

// fetchListRecords = langkah-1 (rentang penuh, URL identik perilaku lama) +
// R3 partisi ADAPTIF bila defisit. Return: semua record + oaiStats akhir.
// OAI mati/parse-err = error bernama (caller kategori OAIMatik) TANPA stats.
func fetchListRecords(cfg StageConfig, rep *StageReport, oaiBase string) ([]OAIRecord, oaiStats, error) {
	all, stats, base, err := fetchWindow(cfg, rep, oaiBase, "", "")
	if err != nil {
		return nil, oaiStats{}, err
	}
	if !stats.Partial {
		return all, stats, nil // sehat → R3 tak dipanggil (0 GET tambahan)
	}
	// ==== R3 (doc 46 §6): defisit (unik < total server) → partisi from/until
	// adaptif. Hasil partisi di-UNION ke langkah-1: union hanya MENAMBAH →
	// jaring pengaman #1 — partisi gagal pun tak pernah lebih buruk dari
	// tanpa R3. Dup antar-langkah BUKAN bug server (overlap by design) → tak
	// dihitung; Dup internal tiap rantai tetap jujur terhitung.
	partRecs, partDup, diag, perr := partitionAdaptif(cfg, rep, base)
	seen := make(map[string]bool, len(all)+len(partRecs))
	for _, r := range all {
		if r.Identifier != "" {
			seen[r.Identifier] = true
		}
	}
	for _, r := range partRecs {
		if r.Identifier != "" {
			if seen[r.Identifier] {
				continue
			}
			seen[r.Identifier] = true
		}
		all = append(all, r)
	}
	stats.Unique = len(all)
	stats.Dup += partDup
	stats.Partial = stats.Total > 0 && int64(stats.Unique) < stats.Total
	stats.Part = &diag // F1: diagnosis ikut mengalir ke verdict berjid (OAI PARTIAL)
	if cfg.Logf != nil {
		switch {
		case perr != nil:
			cfg.Logf("[corpus] R3 partisi GAGAL: %v — union sejauh ini dipertahankan (%d window · %d GET terpakai)",
				perr, diag.win, diag.get)
		case stats.Partial:
			cfg.Logf("[corpus] R3 partisi: unik akhir %d < server total %d → MASIH KURANG — penyebab: %s",
				stats.Unique, stats.Total, diag.penyebabKurang())
		default:
			cfg.Logf("[corpus] R3 partisi: unik akhir %d ≥ server total %d → LENGKAP TERBUKTI (%d window · %d GET terpakai)",
				stats.Unique, stats.Total, diag.win, diag.get)
		}
	}
	return all, stats, nil
}

// fetchWindow = loop inti ListRecords?metadataPrefix=oai_dc + resumptionToken
// (cap cfg.MaxPages / DefaultMaxPages), dipecah dari fetchListRecords utk R3:
// from/until kosong = rentang penuh (URL langkah-1 PERSIS perilaku lama);
// terisi = satu window partisi. Return base kerja (upgrade http→https bila
// terjadi) supaya langkah partisi lanjut di scheme yang terbukti jalan.
// Body disanitize (O-C4) sebelum parse — server OAI riil kirim U+0000/U+0002
// di tengah XML valid (audit G14: 16 jurnal).
// Fallback http→https (C6-D): 8 dari 45 jurnal "server-side" = server sudah
// hanya layani https — cek HANYA di halaman-1 & saat gagal (0 GET tambahan
// bila http normal).
// R1 dedupe: identifier sama di halaman berbeda = record terlewat bukan record
// baru → dibuang (tulis ganda 3,6% di C1 — doc 46 §A.3); jurnal sehat tanpa
// duplikat = keluaran IDENTIK (nol dampak).
func fetchWindow(cfg StageConfig, rep *StageReport, oaiBase, from, until string) ([]OAIRecord, oaiStats, string, error) {
	maxPages := cfg.MaxPages
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}
	var all []OAIRecord
	var stats oaiStats
	seen := make(map[string]bool)
	bo := oaiBackoffs(cfg)
	next := oaiListURL(oaiBase, from, until)
	for page := 0; page < maxPages; page++ {
		var (
			body  []byte
			st    int
			err   error
			n, nn int
		)
		// ── R4 + fallback https (C6-D riset 25 Okt): halaman-1 basis http
		// dicoba dgn backoff PERTAMA saja (perilaku lama persis: 1 retry) —
		// gagal → upgrade https lalu backoff penuh R4 {2s,5s,15s}. Fase-1
		// pendek: server http-mati tak membakar 22s percobaan sia-sia sebelum
		// upgrade. Selanjutnya token lanjut di scheme yg terbukti jalan.
		// Gagal tetap = jujur OAI mati (tanpa loop upgrade).
		if page == 0 && strings.HasPrefix(oaiBase, "http://") {
			body, st, _, nn, err = getRetryOAI(cfg, next, "", bo[:1])
			n = nn
			if err != nil || st != 200 {
				oaiBase = "https://" + strings.TrimPrefix(oaiBase, "http://")
				next = oaiListURL(oaiBase, from, until)
				if cfg.Logf != nil {
					cfg.Logf("[corpus] OAI http→https (http gagal status=%d err=%v): %s", st, err, oaiBase)
				}
				body, st, _, nn, err = getRetryOAI(cfg, next, "", bo)
				n += nn
			}
		} else {
			body, st, _, nn, err = getRetryOAI(cfg, next, "", bo)
			n = nn
		}
		rep.OAIGet += n // per PERCOBAAN (jujur): retry menambah request → terhitung
		if err != nil || st != 200 {
			return nil, oaiStats{}, oaiBase, fmt.Errorf("GET %s status=%d err=%v", next, st, err)
		}
		clean := string(sanitizeOAIBody(body))
		p, perr := ParseListRecords(clean)
		if perr != nil {
			if OAIErrorIs(clean, "noRecordsMatch") {
				return nil, oaiStats{}, oaiBase, errOAINoRecords
			}
			return nil, oaiStats{}, oaiBase, perr
		}
		// ==== S5 (spec v2.1 §S5): body mentah PER RECORD → raw_oai ====
		// Simpan SEBELUM dedup/derive (append-only, PK komposit): parse halaman
		// sukses = record_id jujur tersedia per span; bug parser field →
		// re-parse dari raw TANPA re-scrape (D97). Selisih jumlah dicatat
		// (span/id dilewati = kehilangan terlihat, bukan sunyi).
		if cfg.Store != nil && cfg.JournalID > 0 {
			ents := oaiRawEntries([]byte(clean))
			if len(ents) != len(p.Records) && cfg.Logf != nil {
				cfg.Logf("[corpus] j%d raw_oai: %d entri dari %d record (span/id dilewati — jujur)",
					cfg.JournalID, len(ents), len(p.Records))
			}
			if len(ents) > 0 {
				if _, err := cfg.Store.SaveRawOAI(cfg.JournalID, ents, time.Now()); err != nil && cfg.Logf != nil {
					cfg.Logf("[corpus] j%d raw_oai: simpan %d entri GAGAL: %v (OAI tetap diproses — raw staging jujur)",
						cfg.JournalID, len(ents), err)
				}
			}
		}
		for _, r := range p.Records {
			if r.Identifier != "" {
				if seen[r.Identifier] {
					stats.Dup++ // halaman tumpang-tindih (bug resumption server)
					continue
				}
				seen[r.Identifier] = true
			}
			all = append(all, r) // identifier kosong = tak bisa di-dedupe (tetap ikut)
		}
		if p.Total > stats.Total {
			stats.Total = p.Total
		}
		if p.Token == "" {
			stats.Unique = len(all)
			stats.Partial = stats.Total > 0 && int64(stats.Unique) < stats.Total
			return all, stats, oaiBase, nil // halaman terakhir — normal
		}
		next = oaiBase + "?verb=ListRecords&resumptionToken=" + url.QueryEscape(p.Token)
	}
	return nil, oaiStats{}, oaiBase, fmt.Errorf("resumption > %d halaman (cap safety)", maxPages)
}

// sanitizeOAIBody = buang karakter XML-illegal dari body OAI — O-C4 (audit
// G14: 16 dari 75 "OAI mati" = XML valid tapi server kirim byte NUL/U+0002 di
// tengah → xml.Unmarshal gagal; putaran ke-2: U+FFFE/U+FFFF noncharacter
// legal-range-nya #x20-#xD7FF & #xE000-#xFFFD). \t \n \r = legal → dipertahankan.
// Fast path: body bersih (mayoritas) = 1 scan, tanpa alokasi.
func sanitizeOAIBody(b []byte) []byte {
	for i := 0; i < len(b); i++ {
		if illegalXMLSeq(b, i) == 0 {
			continue
		}
		out := make([]byte, 0, len(b))
		out = append(out, b[:i]...)
		for j := i; j < len(b); {
			if n := illegalXMLSeq(b, j); n > 0 {
				j += n // buang n byte ilegal (1 utk control, 3 utk U+FFFE/FFFF)
				continue
			}
			out = append(out, b[j])
			j++
		}
		return out
	}
	return b
}

// illegalXMLSeq = panjang sequence XML-1.0 ilegal di posisi i (0 = legal):
//   - control < 0x20 kecuali \t \n \r (U+0000–U+0008 · U+000B · U+000C · U+000E–U+001F)
//   - U+FFFE / U+FFFF (noncharacter; UTF-8 = EF BF BE / EF BF BF)
func illegalXMLSeq(b []byte, i int) int {
	c := b[i]
	if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
		return 1
	}
	if c == 0xEF && i+2 < len(b) && b[i+1] == 0xBF && (b[i+2] == 0xBE || b[i+2] == 0xBF) {
		return 3
	}
	return 0
}

// deriveArticle = 1 record → ArticleRow (murni CPU). ok=false = record tak
// layak tulis (deleted / tanpa judul / tanpa URL) — msg utk log jujur.
// origin = asal record (oai|crossref|doaj — C3b opsi A): menentukan kolom
// source + provenance (bukan OAI → "oai" di provenance = "" + kunci "api";
// provenance = jejak jujur ke mana datangnya baris ini).
func deriveArticle(t *storage.CorpusTarget, rec OAIRecord, works CrossrefWorks,
	f VolFilter, volN int, origin string) (storage.ArticleRow, bool, string) {

	if rec.Deleted {
		return storage.ArticleRow{}, false, "header deleted"
	}
	title := strings.TrimSpace(rec.Title)
	if title == "" {
		return storage.ArticleRow{}, false, "tanpa judul"
	}
	doi := PickDOI(rec.Identifiers)
	articleURL := PickURL(rec.Identifiers)
	if articleURL == "" && doi != "" {
		articleURL = "https://doi.org/" + doi // fallback landing DOI (valid URL — jujur via provenance)
	}
	if articleURL == "" {
		return storage.ArticleRow{}, false, "tanpa URL & tanpa DOI"
	}

	absID, absEN := SplitAbstract(rec.Descriptions)
	lang := DetectLanguage(rec.Languages, absID, absEN,
		title+" "+strings.Join(rec.Subjects, " "))

	// Lisensi 4 kelas: Crossref dulu utk ber-DOI (§5.5) → OAI rights → unknown.
	status, licURL, src := LicenseUnknown, "", "unknown"
	provEmbargo := ""
	crItem, crHit := works.Items[strings.ToLower(doi)]
	if doi != "" && crHit {
		if s, u, ok := licenseFromCrossref(crItem); ok {
			status, licURL, src = s, u, "crossref"
			if crItem.Embargo {
				provEmbargo = "embargo"
			}
		}
	}
	if src == "unknown" {
		if s, u, ok := licenseFromOAI(rec.Rights); ok {
			status, licURL, src = s, u, "oai"
		}
	}

	// ==== 2 atribut C7 (doc 43 §6.x.8 D1) — turunan 0-GET dari bukti di atas.
	// license_type: URL Crossref/OAI → teks rights → (tak ketemu) unknown
	// jujur. oa_status: bukti per-artikel Crossref (embargo/free-to-read) dulu
	// → pernyataan OAI → turunan Q6 CC→free (10 Des 2026 — aturan lama
	// "CC-saja bukan bukti gratis" diganti utk kasus unknown; lihat bawah).
	licType := LicenseTypeOf(licURL, rec.Rights...)
	oa, oaSrc := "", ""
	if doi != "" && crHit {
		oa, _ = OACrossref(crItem)
		if oa != "" {
			oaSrc = "crossref"
		}
	}
	if oa == "" {
		if s, ok := OAFromOAI(rec.Rights); ok {
			oa, oaSrc = s, "oai"
		}
	}
	if oa == "" {
		oa, oaSrc = OAUnknown, "unknown" // probe D3 — jangan ditebak
	}

	// ==== P1-7 / Q6 (review data C3 — approve user 10 Des 2026) ====
	// Turunan CC→free: license_type tervalidasi sbg CC (whitelist storage —
	// pola LicenseReuse) + TANPA sinyal akses lain (embargo/free-to-read
	// Crossref & pernyataan OAI sudah kalah di atas → oa masih unknown di
	// sini) → free dgn jejak oa_src=derived_license. ATURAN LAMA "CC-saja
	// bukan bukti gratis (hybrid)" DIGANTI utk kasus unknown-saja (keputusan
	// Q6 FINAL doc 47 §6) — bukti langsung TIDAK ditimpa.
	//
	// 2A (approve user 13 Des 2026): + jalur GAGAL-tebak-jenis — URL CC
	// ROOT ("https://creativecommons.org/", tanpa /licenses/<kind>/) bikin
	// LicenseTypeFromURL→unknown → prefix "CC" tak kena → 70 baris nyata
	// bocor (fakta recon: license_src=crossref · license_status=open ·
	// oa=unknown). URL creativecommons.org = domain lisensi CC sendiri →
	// izin baca gratis (semua varian CC boleh dibaca — NC/ND soal
	// remix/usaha). license_type TETAP unknown (jenis jujur tak ditebak).
	if oa == OAUnknown && (strings.HasPrefix(licType, "CC") ||
		strings.Contains(strings.ToLower(licURL), "creativecommons.org")) {
		oa, oaSrc = OAFree, "derived_license"
	}

	oaiRef := ""
	if origin == storage.ArticleSourceOAI {
		if t.Canonical != "" {
			oaiRef = t.Canonical + "/oai"
		} else {
			// canonical kosong (j668/j692 — tanpa baris source_profile):
			// jejak = URL OAI RESMI yang benar-benar dipakai (E5), bukan
			// "/oai" yang tak menunjuk apa-apa.
			oaiRef = t.OAIResmi
		}
	}
	provMap := map[string]any{
		"oai": oaiRef, "scope_vol": volN, "scope_flag": f.Flag,
		"license_src": src, "oa_src": oaSrc,
		"vol_parsed": f.Vol, "year": rec.RecordYear(),
		"embargo": provEmbargo, "subjects_oai": len(rec.Subjects),
	}
	switch origin {
	case storage.ArticleSourceCrossref, storage.ArticleSourceDOAJ:
		provMap["api"] = origin // jejak API publik
	case storage.ArticleSourceLand:
		// landing: kolom source='landing' + record_id=URL halaman resmi
		// sudah jadi jejak — TANPA kunci ganda (minimalisme).
	}
	prov, _ := json.Marshal(provMap)
	vol, no := ParseCitationVol(rec.Source) // nullable jujur: 0 = gagal parse

	// ==== P1-1/2/3 (review data C3 — approve 10 Des 2026) ====
	// authors: Creators record (source=origin — oai dc:creator | crossref
	// author[] primer | doaj bibjson) + crossref merge (source=crossref)
	// bila origin BUKAN crossref — baris crossref sudah membawa authors
	// sendiri (dobel sumber identik dihindari). SEMUA sumber disimpan (tak
	// ada pemenang — pembaca pilih; jujur).
	authors := make([]storage.AuthorRow, 0, len(rec.Creators)+4)
	for _, n := range rec.Creators {
		if n = strings.TrimSpace(n); n != "" {
			authors = append(authors, storage.AuthorRow{Name: n, Source: origin})
		}
	}
	if origin != storage.ArticleSourceCrossref && crHit {
		for _, n := range crItem.Authors {
			authors = append(authors, storage.AuthorRow{Name: n, Source: storage.ArticleSourceCrossref})
		}
	}
	// subjects: rec.Subjects (source=origin) + crossref (source=crossref)
	// — TERPISAH dari keywords_json (indeks TF-IDF) utk analisis; dedup
	// per (source, kata) — writer menerima daftar unik.
	subjects := make([]storage.SubjectRow, 0, len(rec.Subjects)+4)
	seenSubj := map[string]bool{}
	addSubj := func(term, src string) {
		term = strings.TrimSpace(term)
		if term == "" {
			return
		}
		k := src + "\x00" + strings.ToLower(term)
		if seenSubj[k] {
			return
		}
		seenSubj[k] = true
		subjects = append(subjects, storage.SubjectRow{Subject: term, Source: src})
	}
	for _, s := range rec.Subjects {
		addSubj(s, origin)
	}
	if origin != storage.ArticleSourceCrossref && crHit {
		for _, s := range crItem.Subject {
			addSubj(s, storage.ArticleSourceCrossref)
		}
	}
	// counts: adapter Crossref (primera → rec; merge works → crItem) — nil
	// jujur bila sumber tak mengirim angka (bukan 0 palsu).
	cc, rc := rec.CitationCount, rec.ReferenceCount
	if cc == nil && crHit {
		cc = crItem.CitationCount
	}
	if rc == nil && crHit {
		rc = crItem.ReferenceCount
	}

	// ==== S1 (spesifikasi v2.1 — kontrak 14 Des 2026): halaman ====
	// crItem (works — route field-penuh) dulu, jatuh ke rec (primera);
	// parse SATU tempat parseCrossrefPage: rentang → dua kolom, tunggal →
	// first, non-angka → apa adanya, kosong → "" (NULL jujur di writer).
	pageFirst, pageLast := parseCrossrefPage(firstNonEmpty(crItem.Page, rec.Page))

	return storage.ArticleRow{
		JournalID: t.ID, RecordID: rec.Identifier,
		VolumeNo: vol, IssueNo: no,
		Year:  rec.RecordYear(),
		Title: title, DOI: doi, ArticleURL: articleURL,
		AbstractID: absID, AbstractEN: absEN, Language: lang,
		KeywordsJSON:  KeywordJSON(rec.Subjects, crItem.Subject, lang),
		LicenseStatus: status, LicenseURL: licURL,
		OAStatus: oa, LicenseType: licType,
		Source:     origin,
		IsComplete: true,
		Provenance: string(prov),
		// P1-1/2/3: children + counts (storage REPLACE children saat upsert).
		Authors:        authors,
		Subjects:       subjects,
		CitationCount:  cc,
		ReferenceCount: rc,
		// S1: halaman ("" → NULL; hukum tulis = pola year 6C — lihat
		// storage.UpsertArticle: non-NULL menang, NULL tak menghapus).
		PageFirst: pageFirst,
		PageLast:  pageLast,
	}, true, ""
}

// mergeCrossrefMetaS2 = tulis affiliation+ORCID Crossref ke article_authors
// PASCA-upsert (S2 — spec v2.1): meta diambil crossrefAuthorMeta (works
// dulu, fallback record), lalu storage.UpdateAuthorAffiliations — fill-only
// (nilai lama/OJS tak pernah tertimpa) + pairing nama/urut = guard
// storage. ok=false (nol isi aff/orcid) → nol query, nol tulis (jujur).
func mergeCrossrefMetaS2(store *storage.Store, rec OAIRecord, works CrossrefWorks,
	row storage.ArticleRow, origin string) error {
	names, insts, orcids, ok := crossrefAuthorMeta(rec, works, row.DOI, origin)
	if !ok {
		return nil
	}
	id, err := store.ArticleID(row.JournalID, row.RecordID)
	if err != nil {
		return fmt.Errorf("S2 merge j%d rec %q: %w", row.JournalID, row.RecordID, err)
	}
	if _, err := store.UpdateAuthorAffiliations(id, names, insts, orcids); err != nil {
		return fmt.Errorf("S2 merge j%d rec %q: %w", row.JournalID, row.RecordID, err)
	}
	return nil
}

// crossrefWorksURL = 1 GET works per jurnal (rows=1000 — semua artikel utk
// index DOI; polite via mailto). TANPA select (review data C3 P1-2 — approve
// 10 Des 2026: `reference-count` ditolak select route /400 fakta probe →
// field penuh utk author+counts P1; 1 GET identik, payload ~1,9×).
// TEMUAN G10 (smoke C6) bila select dipakai kembali: `free-to-read` BUKAN
// select valid di route /journals/{issn}/works → Crossref 400 validation-
// failure utk SEMUA jurnal (lisensi Crossref gagal masuk senyap).
func crossrefWorksURL(issn, mailto string) string {
	u := fmt.Sprintf("https://api.crossref.org/journals/%s/works?rows=1000",
		url.PathEscape(issn))
	if mailto != "" {
		u += "&mailto=" + url.QueryEscape(mailto)
	}
	return u
}

// getRetry = GET + retry 1× transien (pola volume.getRetry).
// C3b tahap C (approve 27 Okt): bila SolverMode AKTIF (hanya fallback
// terakhir — E7g: jalur normal TETAP GetPlain murni tanpa hybrid) dan
// balasan = WAF 403/468 → GET ulang via Solver (garuda.Client.Get →
// tls-client → challenge → BrowserSolve chromedp → cf_clearance per-host;
// halaman resumption berikutnya juga lewat sini — cookie cache membuatnya
// murah tanpa solve ulang).
// Dipakai crossref/landing/API-merge; HALAMAN OAI kini pakai getRetryOAI (R4).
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

// oaiBackoffs = jeda antar percobaan halaman OAI (R4). Default pola
// Client.backoffs garuda {2s,5s,15s} (approve user — doc 46 §6 R4); test
// inject durasi 0 via cfg.OAIBackoffs (pola "0 = test" RetryDelay). RetryDelay
// TIDAK dipakai di sini: retry OAI kini punya pagu & pola sendiri.
func oaiBackoffs(cfg StageConfig) []time.Duration {
	if len(cfg.OAIBackoffs) > 0 {
		return cfg.OAIBackoffs
	}
	return []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}
}

// getRetryOAI = R4 (doc 46 §6): retry lebih gigih HANYA utk halaman OAI
// (ListRecords — halaman-1, rantai resumption, & window partisi R3 ikut).
// Pola backoff {2s,5s,15s} = pola Client.backoffs garuda:
//   - halaman SEHAT = tepat 1 GET (nol retry → nol tidur) — biaya identik;
//   - percobaan tambahan TERJADI HANYA setelah kegagalan transien (status
//     0/429/5xx) → laju normal & delay per-host (limiterFor di GetPlain)
//     TAK berubah — etika politik laju tak dikorbotkan;
//   - pagu = 1+len(backoffs) percobaan; habis → jawaban terakhir apa adanya
//     (caller tetap menilai jujur err/st).
//
// Solver gate (403/468, E7g) identik getRetry — R4 tak menyentuh WAF.
// Return attempts = jumlah GET NYATA (caller menambah OAIGet per percobaan —
// biaya jujur: retry menambah request, jadi request-nya harus terhitung).
func getRetryOAI(cfg StageConfig, rawURL, referer string, backoffs []time.Duration) ([]byte, int, string, int, error) {
	var body []byte
	var st int
	var final string
	var err error
	for attempt := 0; ; attempt++ {
		body, st, final, err = cfg.Client.GetPlain(rawURL, referer)
		if err == nil && !transien(st) {
			if b, s, e, hit := solverGet(cfg, rawURL, referer, st); hit {
				return b, s, rawURL, attempt + 1, e
			}
			return body, st, final, attempt + 1, nil
		}
		if attempt >= len(backoffs) {
			break // habis backoff → serahkan jawaban terakhir apa adanya
		}
		time.Sleep(backoffs[attempt])
	}
	// F1 (doc 46 §7): pertahankan error TRANSPORT terakhir (st=0) — jangan
	// ditelan jadi err=<nil> (C2: 3× "status=0 err=<nil>" menyesatkan).
	// Status transien tanpa error transport (mis. 500) tetap err=nil apa
	// adanya — caller menilai st != 200.
	return body, st, final, len(backoffs) + 1, err
}

// solverGet = gerbang solver: hit=true hanya bila SolverMode + status WAF
// (403 CF/umum · 468 SafeLine). Gagal solve → balasan jujur apa adanya
// (status non-200 → caller menanganinya sebagai kegagalan).
func solverGet(cfg StageConfig, rawURL, referer string, st int) (body []byte, status int, err error, hit bool) {
	if !cfg.SolverMode || cfg.Solver == nil || (st != 403 && st != 468) {
		return nil, 0, nil, false
	}
	b, s, e := cfg.Solver.Get(rawURL, referer)
	return b, s, e, true
}

func transien(st int) bool { return st == 0 || st == 429 || st >= 500 }

func stageVerify(rep *StageReport, logf func(string, ...any)) {
	// Catatan: NoISSN TIDAK terminal di stage ini (OAI tetap jalan — pola
	// Gap-E volume) → hanya statistik, TIDAK dijumlah utk cek drift.
	total := rep.Skip + rep.NoCanonical + rep.OAIMatik + rep.OAIEmpty +
		rep.NoArticles + rep.Processed + rep.Partial + rep.Err
	var masalah []string
	if total != rep.Target {
		masalah = append(masalah, fmt.Sprintf("drift: kategori=%d ≠ target=%d", total, rep.Target))
	}
	if rep.Err > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal gagal (rerun wajib)", rep.Err))
	}
	if rep.Partial > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal parsial (resume retry)", rep.Partial))
	}
	if rep.OAIMatik > 0 {
		masalah = append(masalah, fmt.Sprintf("%d jurnal OAI mati (antrean fallback C3b)", rep.OAIMatik))
	}
	if len(masalah) == 0 {
		rep.Verified = true
		rep.VerifyMsg = fmt.Sprintf("done %d/%d | skip %d | oai_empty %d | no_articles %d | no_issn %d | articles %d | oai_get %d | crossref_get %d",
			rep.Processed, rep.Target, rep.Skip, rep.OAIEmpty, rep.NoArticles,
			rep.NoISSN, rep.ArticlesWritten, rep.OAIGet, rep.CrossrefGET)
		// R2: defisit server (unik < completeListSize) = INFO jujur, BUKAN
		// masalah verify — resume tak bisa memperbaikinya (jurnal complete
		// di-skip) → gagal verify = exit 1 permanen tanpa jalan keluar.
		// Sinyalnya tetap LOUD di sini + log OAI PARTIAL + [RINGKASAN].
		if rep.OAIPartial > 0 {
			rep.VerifyMsg += fmt.Sprintf(" | oai_partial %d (defisit kelengkapan — penyebab per jurnal di log OAI PARTIAL; bukan kegagalan run)",
				rep.OAIPartial)
		}
	} else {
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("%d masalah: %v", len(masalah), masalah)
	}
	logf("[corpus] verifikasi: %s → VERIFIED=%v", rep.VerifyMsg, rep.Verified)
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
