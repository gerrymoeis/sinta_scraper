package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sinta-scraper/internal/corpus"
	"sinta-scraper/internal/garuda"
	"sinta-scraper/internal/metrics"
	"sinta-scraper/internal/ojs"
	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
	"sinta-scraper/internal/volume"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	// Seleksi apa yang di scrape
	stages := flag.String("stages", "sinta", "stage pipeline, dipisah koma: sinta,garuda,ojs,pdf | all (semua token)")
	rank := flag.String("rank", "1", "filter SINTA: 1-6 | rentang A-B (mis. 1-3) | daftar (mis. 1,5 — di PowerShell WAJIB kutip: -rank \"1,5\") | all")
	year := flag.String("year", "latest", "filter tahun issue OJS: latest | tahun (2024) | all")
	latestVol := flag.String("latest-vol", "1", "jumlah volume terbaru dari cakupan -year: angka (1) | all")
	volN := flag.Int("vol-n", 1, "scope stage corpus: volume terakhir ke-N per jurnal (1 = terbaru [default]; 2 = HANYA volume terakhir kedua [tambahan tanpa ulang vol-1 — jalankan: -stages=corpus -vol-n 2 -refresh -db <db sama>]; dst; N melebihi vol tersedia → cap ke vol terlama) — doc 43 §5.1")
	oaiMaxPages := flag.Int("oai-max-pages", corpus.DefaultMaxPages, "cap halaman resumption OAI ListRecords per jurnal (safety; O-C4 — naikkan bila log: resumption > N halaman cap safety)")
	oaiProbe := flag.Bool("oai-probe", false, "S6b (approve user 18 Des 2026): probe-OAI-only — isi journal_source_profile.oai_url (fill-if-empty) utk jurnal canonical-ada + oai_url-kosong; HANYA kolom oai_url, TANPA sentuh ojs_status/canonical/fees (karantina #1); jalan di luar -stages, setelah stage yang diminta")
	journalIDs := flag.String("journal", "", "scope stage corpus, volume & ojs: daftar ID jurnal (mis. 673,689 — di PowerShell WAJIB kutip) | kosong = semua — utk smoke C6 & re-run per jurnal (doc 43 §5.7)")
	// Teknis bagaimana scrape berjalan
	workers := flag.Int("workers", 4, "jumlah worker goroutine")
	minDelay := flag.Duration("min-delay", 1*time.Second, "delay minimum antar request KE HOST YANG SAMA (kesopanan per server — T3; lintas host boleh paralel)")
	maxDelay := flag.Duration("max-delay", 3*time.Second, "delay maksimum antar request ke host yang sama (pasangan -min-delay)")
	userAgent := flag.String("user-agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 sinta-scraper/0.1 (riset-akademik; gerry.23164@mhs.unesa.ac.id)", "header User-Agent — hibrida: prefix browser (filter server) + identitas & kontak asli")
	// Output folder
	dbPath := flag.String("db", "", "path file SQLite output; KOSONG (default) = auto-unique per run: data/sinta-r<rank>-<run_id>.db (B1 — tak pernah menimpa file lama / anti-WrongDB); isi eksplisit utk resume produksi")
	logPath := flag.String("log", "data/runs/{run_id}/log.txt", "path file log; {run_id} akan diganti dengan kode waktu run")
	// Advanced Settings (optional)
	baseURL := flag.String("base-url", "https://sinta.kemdiktisaintek.go.id/journals", "base URL SINTA Listing Jurnal")
	filterData := flag.String("filter", "", "override raw POST filter (menimpa -rank)")
	extraQuery := flag.String("query", "", "query string GET alternatif dari address bar (mis. sinta=6)")
	maxPages := flag.Int("max-pages", 0, "batas halaman SINTA (0 = auto-detect)")
	sortKey := flag.Int("sort", 4, "kunci urutan SINTA via POST changesort (tersimpan di sesi; GET ?sort= diabaikan): 1=Impact 2=H5 3=H 4=Citations 5=Citations-5yr | 0=urutan default server (doc 19 Bagian 9)")
	noDelay := flag.Bool("no-delay", false, "matikan jeda etika global (paksa min-delay=max-delay=0s) — HANYA untuk eksperimen/load-test terkontrol; risiko throttling/blokir ditanggung pengguna")
	refresh := flag.Bool("refresh", false, "abaikan + wipe checkpoint: semua halaman discrape ulang, perubahan data terdeteksi & dicatat (doc 16)")
	statusOnly := flag.Bool("status", false, "laporkan progres db (auto-detect / -db) + saran resume — 0 GET, TANPA artefak run baru, lalu keluar (Tahap 2a/2b)")
	maxRepairRounds := flag.Int("max-repair-rounds", 6, "batas atas round repair fixpoint; round berhenti lebih awal bila plateau (+0 unik) atau unik==T0 (0 = default 6; -1 = one-pass pass-1 murni tanpa repair, mode ukur eksperimen L4 doc 28)")
	repairFreeze := flag.Int("repair-freeze", 11, "soft-freeze: halaman 1..N ditahan dari refetch repair sebagai optimasi; otomatis dibuka (thaw) saat plateau lalu berhenti bila tetap +0 (0 = mati; doc 24 Tahap I2)")
	altSort := flag.Int("alt-sort", 0, "sort alternatif fallback saat plateau repair (POST changesort in-place di sesi hidup): 0 = otomatis (bila -sort=5→s4, selain itu→s5), -1 = mati, 1..5 = eksplisit (sama dengan -sort = mati; doc 24 Tahap I3)")
	repairRegion := flag.String("repair-region", "kumulatif", "model region repair: kumulatif = dupPages menumpuk dari pass (default, perilaku lama); recompute = dupPages di-reset tiap round, region hanya dari duplikat round terakhir (doc 25 L1)")
	t0Recheck := flag.Bool("t0-recheck", true, "guard L2: re-check TotalRecords (T0) dengan +1 request saat fixpoint berhenti dgn defisit (plateau/maks-round/tanpa-kandidat) — deteksi perubahan total server di tengah run, bukan blocker round tambahan (doc 26)")
	recoverKatalog := flag.String("recover-katalog", "", "path db katalog ekspektasi utk publisher recovery (L3): missing ID = katalog \\ run → resolve affiliation_url (offline) → crawl /journals/index/{affid} (kosong = mati; first-run buta dilewati, R9 doc 23; doc 27)")
	recoverMaxPages := flag.Int("recover-max-pages", 20, "cap total halaman partition selama publisher recovery — backstop, bukan sweep penuh (doc 27)")
	hostmapManual := flag.String("hostmap-manual", "data/hostmap-manual.json", "path file mapping kandidat host pengganti utk stage hostmap (JSON: {\"journals\":{\"<jid>\":[\"https://…\"]}}) — tiap kandidat diverifikasi ISSN otomatis; file hilang = stage jalan tanpa kandidat manual (Tahap B1)")

	flag.Parse()
	// -status (Tahap 2b): handler AWAL sebelum setup log — nol GET, nol
	// artefak run baru (folder/file log, metrics, run_id tak disentuh).
	if *statusOnly {
		os.Exit(runStatus(os.Stdout, os.Stderr, "data", *dbPath, *rank, *filterData, *extraQuery))
	}
	if *noDelay {
		*minDelay = 0
		*maxDelay = 0
	}
	start := time.Now()
	runID := start.Format("20060102_150405")
	*logPath = strings.ReplaceAll(*logPath, "{run_id}", runID)

	if err := os.MkdirAll(filepath.Dir(*logPath), 0755); err != nil {
		log.Fatalf("GAGAL: tidak bisa membuat folder log: %v", err)
	}
	logFile, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		log.Fatalf("GAGAL: tidak bisa membuka file log: %v", err)
	}
	defer logFile.Close()
	log.SetOutput(io.MultiWriter(os.Stdout, logFile))

	// T5 (approve 6 Des 2026): dua host khusus memakai jeda [0,5..1,0]s
	// (X1 crossref 44% pagu polite 3 req/s; G1 garuda) — host lain jeda
	// flag. -no-delay → tak ada jeda sama sekali (tak dicatat override).
	if *minDelay > 0 || *maxDelay > 0 {
		log.Printf("delay khusus per-host T5: api.crossref.org & garuda.kemdiktisaintek.go.id = [0,5s..1,0s] | host lain = [%v..%v]",
			*minDelay, *maxDelay)
	}

	// Stop graceful (Tahap 2e): sinyal ke-1 → stopflag (unit berjalan
	// diselesaikan dulu → ringkasan → hint → exit 130); sinyal ke-2 →
	// paksa exit 130. Diinstal SETELAH log siap supaya pesan stop ikut
	// tertulis ke log file; handler = watchStopSignals (stop.go, teruji).
	stopCh := make(chan os.Signal, 2)
	signal.Notify(stopCh, os.Interrupt, syscall.SIGTERM)
	go watchStopSignals(stopCh, log.Printf, os.Exit)

	for _, err := range []error{
		validStages(*stages),
		validRank(*rank),
		validYear(*year),
		validLatestVol(*latestVol),
		validVolN(*volN),
		validOAIMaxPages(*oaiMaxPages),
	} {
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
	}
	if *workers < 1 {
		log.Fatalf("GAGAL: -workers harus >= 1 (dapat %d)", *workers)
	}
	if *minDelay > *maxDelay {
		log.Fatalf("GAGAL: -min-delay (%v) harus <= -max-delay (%v)", *minDelay, *maxDelay)
	}
	if *maxPages < 0 {
		log.Fatalf("GAGAL: -max-pages harus >= 0 (dapat %d)", *maxPages)
	}
	if *maxRepairRounds < -1 {
		log.Fatalf("GAGAL: -max-repair-rounds harus >= -1 (dapat %d)", *maxRepairRounds)
	}
	if *repairFreeze < 0 {
		log.Fatalf("GAGAL: -repair-freeze harus >= 0 (dapat %d)", *repairFreeze)
	}
	if *altSort < -1 {
		log.Fatalf("GAGAL: -alt-sort harus >= -1 (dapat %d)", *altSort)
	}
	if *repairRegion != "kumulatif" && *repairRegion != "recompute" {
		log.Fatalf("GAGAL: -repair-region harus kumulatif|recompute (dapat %q)", *repairRegion)
	}
	if *recoverMaxPages < 0 {
		log.Fatalf("GAGAL: -recover-max-pages harus >= 0 (dapat %d)", *recoverMaxPages)
	}
	// Nilai efektif -alt-sort: 0 = otomatis (paling berdasar data: main s5 →
	// alt s4 ala Eksperimen D; selain itu → s5 ala Eksperimen A); eksplisit
	// yang sama dengan -sort dimatikan (ganti sort ke dirinya sendiri = no-op).
	alt := *altSort
	if alt == 0 {
		if *sortKey == 5 {
			alt = 4
		} else {
			alt = 5
		}
	}
	if alt > 0 && *sortKey > 0 && alt == *sortKey {
		log.Printf("[PERINGATAN] -alt-sort s%d sama dengan -sort — fallback alt dimatikan", alt)
		alt = 0
	}
	if *userAgent == "" {
		log.Fatalf("GAGAL: -user-agent tidak boleh kosong")
	}

	// B1 (approve user 2 Des 2026) + AUTO-DETECT opsi a (Tahap 2c, approve
	// user 3 Des 2026): -db kosong → kandidat terbaru dgn run_state —
	// done → run BARU unik; running/failed/stopped/db-lama → RESUME kandidat
	// itu (loud, idempoten); korup → run BARU + warning; tanpa kandidat →
	// nama unik per run (mencegah WrongDB). -db eksplisit MENANG (perilaku
	// lama, resume produksi).
	if *dbPath == "" {
		var note string
		*dbPath, note = resolveRunDB("", "data", *rank, runID)
		if note != "" {
			log.Println(note)
		}
	}

	log.Println("=========== CONFIG ===========")
	log.Printf("   stages   =   %s", *stages)
	log.Printf("   rank     =   %s", *rank)
	log.Printf("   year     =   %s", *year)
	log.Printf("   latestVol=   %s", *latestVol)
	log.Printf("   workers  =   %d", *workers)
	log.Printf("   delay    =   %v - %v", *minDelay, *maxDelay)
	log.Printf("   userAgent=   %s", *userAgent)
	log.Printf("   dbPath  =   %s", *dbPath)
	log.Printf("   logPath =   %s", *logPath)
	log.Printf("   baseURL =   %s", *baseURL)
	log.Printf("   filterData= %q", *filterData)
	log.Printf("   extraQuery= %q", *extraQuery)
	log.Printf("   maxPages =   %d", *maxPages)
	log.Printf("   refresh  =   %v", *refresh)
	// Nilai efektif -max-repair-rounds: 0 = default 6 (normalisasi sama dengan
	// pipeline); -1 = one-pass (pass-1 murni; doc 28 L4).
	repairRounds := *maxRepairRounds
	if repairRounds == 0 {
		repairRounds = 6
	}
	if repairRounds < 0 {
		log.Print("   repair   =   ONE-PASS (pass-1 murni tanpa repair/alt-sort; -max-repair-rounds -1, doc 28 L4)")
	} else {
		log.Printf("   repair   =   fixpoint, maks %d round, freeze p1..%d (soft; 0 = mati)", repairRounds, *repairFreeze)
	}
	log.Printf("   region   =   %s", *repairRegion)
	log.Printf("   t0-recheck = %v (re-check T0 saat fixpoint berhenti dgn defisit; guard, bukan blocker)", *t0Recheck)
	if *recoverKatalog != "" {
		log.Printf("   recover  =   %s (katalog → publisher recovery; cap %d halaman)", *recoverKatalog, *recoverMaxPages)
	} else {
		log.Printf("   recover  =   off (tanpa -recover-katalog; first-run buta, L3 mati)")
	}
	if alt > 0 {
		log.Printf("   alt-sort =   s%d (fallback 1+ round saat plateau)", alt)
	} else {
		log.Printf("   alt-sort =   mati")
	}
	if *noDelay {
		log.Print("[PERINGATAN] -no-delay AKTIF — jeda etika global DIMATIKAN (0s) untuk semua request.")
		log.Print("[PERINGATAN] Murni untuk eksperimen/load-test terkontrol; risiko throttling/429/blokir server ditanggung pengguna (doc 14).")
	}

	// ── Stage pipeline ────────────────────────────────────────────────
	runKey := sinta.RunKeyFor(*filterData, *extraQuery, *rank)
	var stageErr error
	var sintaRes *sinta.StageResult
	var garudaRes *garuda.StageReport
	var stageDur time.Duration

	// Satu handle db dipakai bersama stage yang membutuhkan (sinta+garuda+ojs
	// +volume+corpus) — storage.Open otomatis DDL tabel Tahap 2 (phase2_progress
	// dsb) utk stage garuda/ojs pada db mana pun (doc 40 + doc 42 F3.4) +
	// tabel articles utk corpus (doc 43 §5.2). TEMUAN G9 C6: condition lama
	// lupa volume+corpus → store=nil → panic saat stage tsb dijalankan sendiri.
	var store *storage.Store
	if stagesInclude(*stages, "sinta") || stagesInclude(*stages, "garuda") || stagesInclude(*stages, "ojs") ||
		stagesInclude(*stages, "volume") || stagesInclude(*stages, "corpus") || stagesInclude(*stages, "abstract") ||
		stagesInclude(*stages, "toc") || stagesInclude(*stages, "hostmap") || stagesInclude(*stages, "enrich") ||
		stagesInclude(*stages, "refetch") || stagesInclude(*stages, "refs") ||
		stagesInclude(*stages, "orcid") || *oaiProbe { // S6b: -oai-probe tanpa stage network pun butuh store (pola G9 C6)
		s, err := storage.Open(*dbPath)
		if err != nil {
			log.Fatalf("GAGAL: buka db: %v", err)
		}
		store = s
		defer store.Close()
		// Penanda run (Tahap 2a): status running ditulis SEBELUM stage
		// apa pun; status akhir (done/failed) ditulis di blok exit di
		// bawah — defer store.Close tidak jalan saat os.Exit, jadi
		// penanda & checkpoint WAL ditutup eksplisit di sana.
		if err := store.MarkRunStart(runID, *stages, *rank); err != nil {
			log.Printf("[PERINGATAN] run_state tidak terisi (lanjut): %v", err)
		}
	}

	if stagesInclude(*stages, "sinta") && !stopflag.Stopped() {
		sess, err := sinta.NewSession("sinta", *userAgent, *minDelay, *maxDelay)
		if err != nil {
			log.Fatalf("GAGAL: buat session: %v", err)
		}

		formData, err := resolveFilterForm(*filterData, *extraQuery, *rank)
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
		// ExpectedRanks (sanity GAGAL-FILTER, doc 20) hanya untuk jalur -rank:
		// -filter/-query memakai payload bebas → tanpa cek rank.
		var expectedRanks []int
		if *filterData == "" && *extraQuery == "" {
			expectedRanks, err = sinta.ParseRankSet(*rank)
			if err != nil {
				log.Fatalf("GAGAL: %v", err)
			}
		}
		// Katalog ekspektasi utk publisher recovery (L3 doc 27) — baca
		// read-only; gagal buka = GAGAL total (jangan diam-diam jalan tanpa
		// guard yang diminta user).
		recoverCatalog := map[int]int{}
		if *recoverKatalog != "" {
			recoverCatalog, err = storage.CatalogAffIDsFile(*recoverKatalog, expectedRanks)
			if err != nil {
				log.Fatalf("GAGAL: baca katalog -recover-katalog: %v", err)
			}
			log.Printf("katalog = %s → %d id→affid (rank %v)", *recoverKatalog, len(recoverCatalog), expectedRanks)
		}
		if err := sess.SetSortKey(*sortKey); err != nil {
			log.Fatalf("GAGAL: -sort: %v", err)
		}
		log.Printf("run-key = %s | filter POST = %q | rank = %v | sort = %d", runKey, formData, expectedRanks, *sortKey)
		stageStart := time.Now()

		sintaRes, stageErr = sinta.RunSintaStage(sess, store, sinta.StageConfig{
			BaseURL:         *baseURL,
			FilterData:      formData,
			ExtraQuery:      *extraQuery,
			RunKey:          runKey,
			Refresh:         *refresh,
			MaxPages:        *maxPages,
			Workers:         *workers,
			MinDelay:        *minDelay,
			MaxDelay:        *maxDelay,
			Logf:            log.Printf,
			ExpectedRanks:   expectedRanks,
			MaxRepairRounds: repairRounds,
			RepairFreeze:    *repairFreeze,
			AltSort:         alt,
			RegionMode:      *repairRegion,
			T0Recheck:       *t0Recheck,
			RecoverCatalog:  recoverCatalog,
			RecoverMaxPages: *recoverMaxPages,
		})
		stageDur = time.Since(stageStart)
		if stageErr != nil {
			log.Printf("stage sinta GAGAL: %v", stageErr)
		}
	} else if stagesInclude(*stages, "sinta") {
		log.Println("stage sinta dilewati — stop diminta")
	} else {
		log.Println("stage sinta tidak diminta (-stages), dilewati")
	}

	// ── Stage garuda (Q4 §9.1: wiring logika internal/garuda — doc 40) ─
	// P0 (28 Okt, doc 44 §5): dipindah dari posisi paling akhir ke setelah
	// sinta. REORDER A1 (approve user 3 Des 2026): garuda kini SEBELUM ojs —
	// bukti run fresh 2026-12-03: kandidat ojs = garuda_home_url (diisi
	// stage INI lewat view) + journal_urls (merge E7g); pada DB BARU ojs
	// selalu no_candidate bila garuda belum jalan → source_profile kosong →
	// volume no_canonical semua (exit=1). Urutan `all` kini:
	// sinta → garuda → ojs → corpus → volume → pdf — semua dependency
	// terpenuhi: garuda←sinta · ojs←garuda · corpus/volume←ojs+garuda.
	if stagesInclude(*stages, "garuda") && !stopflag.Stopped() {
		ranks, err := sinta.ParseRankSet(*rank)
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
		if ranks == nil {
			log.Printf("stage garuda: scope rank=all | refresh=%v | fixtures=%s",
				*refresh, filepath.Join(filepath.Dir(*logPath), "garuda"))
		} else {
			log.Printf("stage garuda: scope rank=%v | refresh=%v | fixtures=%s",
				ranks, *refresh, filepath.Join(filepath.Dir(*logPath), "garuda"))
		}
		gStart := time.Now()
		garudaRes, err = garuda.RunGarudaStage(store, garuda.StageConfig{
			Ranks:       ranks,
			Refresh:     *refresh,
			UserAgent:   *userAgent,
			MinDelay:    *minDelay,
			MaxDelay:    *maxDelay,
			FixturesDir: filepath.Join(filepath.Dir(*logPath), "garuda"),
			Logf:        log.Printf,
		})
		log.Printf("stage garuda durasi: %.1fs", time.Since(gStart).Seconds())
		switch {
		case err != nil:
			log.Printf("stage garuda GAGAL: %v", err)
			if stageErr == nil {
				stageErr = err
			}
		case stopflag.Stopped() && !garudaRes.Verified:
			log.Printf("stage garuda DIHENTIKAN (stop diminta): %s", garudaRes.VerifyMsg)
		case !garudaRes.Verified:
			log.Printf("stage garuda BELUM LENGKAP: %s", garudaRes.VerifyMsg)
			log.Printf("resume: hanya sub-fase garuda yang gagal yang diulang — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage garuda belum lengkap: %s", garudaRes.VerifyMsg)
			}
		}
	} else if stagesInclude(*stages, "garuda") {
		log.Println("stage garuda dilewati — stop diminta")
	} else {
		log.Println("stage garuda tidak diminta (-stages), dilewati")
	}

	if stagesInclude(*stages, "ojs") && !stopflag.Stopped() {
		ranks, err := sinta.ParseRankSet(*rank)
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
		// Q2 (approve user 2 Des 2026): -journal kini juga scope stage ojs
		// (pola K1 corpus/volume) — eksekusi target kecil (mis. 93 raw-only)
		// tanpa mengulang 261 penuh (#2/#3).
		jids, jerr := parseJournalIDs(*journalIDs)
		if jerr != nil {
			log.Fatalf("GAGAL: %v", jerr)
		}
		if ranks == nil {
			log.Printf("stage ojs: scope rank=all | journal=%v | refresh=%v", jids, *refresh)
		} else {
			log.Printf("stage ojs: scope rank=%v | journal=%v | refresh=%v", ranks, jids, *refresh)
		}
		ojsStart := time.Now()
		og := garuda.NewClient("ojs", *userAgent, *minDelay, *maxDelay)
		ojsRes, ojsErr := ojs.RunOJSStage(store, ojs.StageConfig{
			Ranks:      ranks,
			JournalIDs: jids,
			Refresh:    *refresh,
			Client:     og,
			Solver:     og,      // C3b-C (E5): 403/468 → tls-client + BrowserSolve — HANYA bila SolverMode
			SolverMode: true,    // 31 pending WAF (403/468) → solver chromedp; jalur normal tetap GetPlain murni
			RetryDelay: 2 * time.Second,
			Workers:    *workers, // Tahap T4: pool per jurnal (sama dgn -workers sinta/corpus/volume)
			Logf:       log.Printf,
		})
		log.Printf("stage ojs durasi: %.1fs", time.Since(ojsStart).Seconds())
		switch {
		case ojsErr != nil:
			log.Printf("stage ojs GAGAL: %v", ojsErr)
			if stageErr == nil {
				stageErr = ojsErr
			}
		case stopflag.Stopped() && !ojsRes.Verified:
			log.Printf("stage ojs DIHENTIKAN (stop diminta): %s", ojsRes.VerifyMsg)
		case !ojsRes.Verified:
			log.Printf("stage ojs BELUM LENGKAP: %s", ojsRes.VerifyMsg)
			log.Printf("resume: hanya jurnal tanpa SOURCE_RESOLVED yang diulang — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage ojs belum lengkap: %s", ojsRes.VerifyMsg)
			}
		}
		if ojsRes != nil {
			log.Printf("[RINGKASAN] ojs      : target=%d skip=%d resolved=%d no_candidate=%d no_canonical=%d unreachable=%d fees=%d no_fee_page=%d policy_get=%d policy_err=%d repair_issn=%d fixture_cand=%d",
				ojsRes.Target, ojsRes.Skip, ojsRes.Resolved, ojsRes.NoCandidate, ojsRes.NoCanonical, ojsRes.Unreachable,
				ojsRes.FeesFound, ojsRes.NoFeePage, ojsRes.PolicyGET, ojsRes.PolicyErr, ojsRes.Repaired, ojsRes.FixtureCand)
			log.Printf("[RINGKASAN] ojs      : verifikasi %s", ojsRes.VerifyMsg)
		}
	} else if stagesInclude(*stages, "ojs") {
		log.Println("stage ojs dilewati — stop diminta")
	} else {
		log.Println("stage ojs tidak diminta (-stages), dilewati")
	}

	// ── Stage volume (doc 41 §13.7 K6 REVISED — driver Tahap 3) ─
	if stagesInclude(*stages, "volume") && !stopflag.Stopped() {
		ranks, err := sinta.ParseRankSet(*rank)
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
		jids, jerr := parseJournalIDs(*journalIDs)
		if jerr != nil {
			log.Fatalf("GAGAL: %v", jerr)
		}
		if ranks == nil {
			log.Printf("stage volume: scope rank=all | journal=%v | refresh=%v", jids, *refresh)
		} else {
			log.Printf("stage volume: scope rank=%v | journal=%v | refresh=%v", ranks, jids, *refresh)
		}
		volStart := time.Now()
		vg := garuda.NewClient("volume", *userAgent, *minDelay, *maxDelay)
		volRes, volErr := volume.RunVolumeStage(store, volume.StageConfig{
			Ranks:          ranks,
			JournalIDs:     jids,
			Refresh:        *refresh,
			Client:         vg,
			Solver:         vg,   // C3b-C (E6): 403/468 → tls-client + BrowserSolve — HANYA bila SolverMode
			SolverMode:     true, // E6: 23/24 home OJS 403 permanen → solver; jalur normal tetap GetPlain murni
			RetryDelay:     2 * time.Second,
			CrossrefMailto: "gerry.23164@mhs.unesa.ac.id",
			Logf:           log.Printf,
			Workers:        *workers, // Tahap 2: pool per jurnal (sama dgn -workers sinta/corpus)
		})
		log.Printf("stage volume durasi: %.1fs", time.Since(volStart).Seconds())
		switch {
		case volErr != nil:
			log.Printf("stage volume GAGAL: %v", volErr)
			if stageErr == nil {
				stageErr = volErr
			}
		case stopflag.Stopped() && !volRes.Verified:
			log.Printf("stage volume DIHENTIKAN (stop diminta): %s", volRes.VerifyMsg)
		case !volRes.Verified:
			log.Printf("stage volume BELUM LENGKAP: %s", volRes.VerifyMsg)
			log.Printf("resume: hanya jurnal tanpa is_complete=1 yang diulang — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage volume belum lengkap: %s", volRes.VerifyMsg)
			}
		}
		if volRes != nil {
			log.Printf("[RINGKASAN] volume  : target=%d skip=%d processed=%d partial=%d err=%d no_canonical=%d no_issn=%d archive_get=%d crossref_get=%d toc_get=%d",
				volRes.Target, volRes.Skip, volRes.Processed, volRes.Partial, volRes.Err,
				volRes.NoCanonical, volRes.NoISSN, volRes.ArchiveGET, volRes.CrossrefGET, volRes.TOCGET)
			log.Printf("[RINGKASAN] volume  : verifikasi %s", volRes.VerifyMsg)
		}
	} else if stagesInclude(*stages, "volume") {
		log.Println("stage volume dilewati — stop diminta")
	} else {
		log.Println("stage volume tidak diminta (-stages), dilewati")
	}

	// ── Stage corpus PASS 1 (doc 43 §5.3 — driver Tahap 3 rekomendasi) ──
	if stagesInclude(*stages, "corpus") && !stopflag.Stopped() {
		ranks, err := sinta.ParseRankSet(*rank)
		if err != nil {
			log.Fatalf("GAGAL: %v", err)
		}
		jids, jerr := parseJournalIDs(*journalIDs)
		if jerr != nil {
			log.Fatalf("GAGAL: %v", jerr)
		}
		log.Printf("stage corpus: scope rank=%v | journal=%v | vol-n=%d | oai-max-pages=%d | refresh=%v", ranks, jids, *volN, *oaiMaxPages, *refresh)
		cStart := time.Now()
		cg := garuda.NewClient("corpus", *userAgent, *minDelay, *maxDelay)
		corpusRes, corpusErr := corpus.RunCorpusStage(store, corpus.StageConfig{
			Ranks:          ranks,
			Refresh:        *refresh,
			VolN:           *volN,
			MaxPages:       *oaiMaxPages,
			JournalIDs:     jids,
			Client:         cg,
			Solver:         cg,       // C3b-C: 403/468 → Get (tls-client + BrowserSolve) — HANYA bila SolverMode (fallback terakhir)
			Workers:        *workers, // Tahap 1: pool per jurnal (sama dgn -workers sinta)
			RetryDelay:     2 * time.Second,
			CrossrefMailto: "gerry.23164@mhs.unesa.ac.id",
			Logf:           log.Printf,
		})
		log.Printf("stage corpus durasi: %.1fs", time.Since(cStart).Seconds())
		switch {
		case corpusErr != nil:
			log.Printf("stage corpus GAGAL: %v", corpusErr)
			if stageErr == nil {
				stageErr = corpusErr
			}
		case stopflag.Stopped() && !corpusRes.Verified:
			log.Printf("stage corpus DIHENTIKAN (stop diminta): %s", corpusRes.VerifyMsg)
		case !corpusRes.Verified:
			log.Printf("stage corpus BELUM LENGKAP: %s", corpusRes.VerifyMsg)
			log.Printf("resume: hanya jurnal tanpa artikel complete yang diulang — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage corpus belum lengkap: %s", corpusRes.VerifyMsg)
			}
		}
		if corpusRes != nil {
			log.Printf("[RINGKASAN] corpus  : target=%d skip=%d processed=%d partial=%d err=%d no_canonical=%d oai_matik=%d oai_empty=%d no_articles=%d no_issn=%d",
				corpusRes.Target, corpusRes.Skip, corpusRes.Processed, corpusRes.Partial, corpusRes.Err,
				corpusRes.NoCanonical, corpusRes.OAIMatik, corpusRes.OAIEmpty, corpusRes.NoArticles, corpusRes.NoISSN)
			log.Printf("[RINGKASAN] corpus  : articles=%d oai_get=%d crossref_get=%d embargo=%d vol_miss=%d vol_fall=%d",
				corpusRes.ArticlesWritten, corpusRes.OAIGet, corpusRes.CrossrefGET, corpusRes.EmbargoFound,
				corpusRes.FlagVolMiss, corpusRes.FlagVolFall)
			log.Printf("[RINGKASAN] corpus  : oai_total=%d oai_uniq=%d oai_dup=%d oai_partial=%d (R1 — doc 46: uniq<total = defisit kelengkapan, penyebab per jurnal di log OAI PARTIAL)",
				corpusRes.OAITotal, corpusRes.OAIUnique, corpusRes.OAIDup, corpusRes.OAIPartial)
			log.Printf("[RINGKASAN] corpus  : verifikasi %s", corpusRes.VerifyMsg)
		}
		// ── Pass 2 otomatis (doc 43 §5.3: jalan bila pass 1 tuntas — 0 GET) ──
		if corpusErr == nil && !stopflag.Stopped() {
			tfStart := time.Now()
			tfidfRes, tfErr := corpus.RunTFIDF(store, corpus.DefaultKeywordsDir, log.Printf)
			log.Printf("stage corpus pass2 durasi: %.1fs", time.Since(tfStart).Seconds())
			switch {
			case tfErr != nil:
				log.Printf("stage corpus pass2 GAGAL: %v", tfErr)
				if stageErr == nil {
					stageErr = tfErr
				}
			case stopflag.Stopped() && !tfidfRes.Verified:
				log.Printf("stage corpus pass2 DIHENTIKAN (stop diminta): %s", tfidfRes.VerifyMsg)
			case !tfidfRes.Verified:
				log.Printf("stage corpus pass2 BELUM LENGKAP: %s", tfidfRes.VerifyMsg)
				if stageErr == nil {
					stageErr = fmt.Errorf("stage corpus pass2 belum lengkap: %s", tfidfRes.VerifyMsg)
				}
			}
			if tfidfRes != nil {
				log.Printf("[RINGKASAN] tfidf   : docs=%d kandidat=%d tagged=%d no_signal=%d snapshot=v%d reused=%v",
					tfidfRes.Docs, tfidfRes.Candidates, tfidfRes.Tagged, tfidfRes.NoSignal,
					tfidfRes.SnapshotVersion, tfidfRes.SnapshotReused)
			}
		} else if corpusErr == nil {
			log.Println("stage corpus pass2 (tfidf) dilewati — stop diminta")
		}
	} else if stagesInclude(*stages, "corpus") {
		log.Println("stage corpus dilewati — stop diminta")
	} else {
		log.Println("stage corpus tidak diminta (-stages), dilewati")
	}

	// ── Stage toc (Tahap D / S2b — doc 47 §7-D): issue-TOC harvest + audit ──
	// URUTAN: SETELAH volume (butuh journal_volume_stats.issues) & corpus;
	// SEBELUM abstract — baris TOC abstract-NULL = kandidat A5 (satu run
	// `-stages=corpus,toc,abstract` langsung melengkapi abstraknya).
	if stagesInclude(*stages, "toc") && !stopflag.Stopped() {
		tocJids, jerr := parseJournalIDs(*journalIDs)
		if jerr != nil {
			log.Fatalf("GAGAL: %v", jerr)
		}
		scope := fmt.Sprintf("-journal %s", *journalIDs)
		if len(tocJids) == 0 {
			tocJids = defaultTOCJournals // Q-D1: scope default = 21 jid sisa audit 11 Des
			scope = "default 21 jid (audit kelengkapan 11 Des)"
		}
		log.Printf("stage toc: issue-TOC harvest + audit Lampiran B | scope=%s", scope)
		tStart := time.Now()
		tg := garuda.NewClient("toc", *userAgent, *minDelay, *maxDelay)
		tocRes, tocErr := corpus.RunTOCHarvest(store, corpus.StageConfig{
			JournalIDs: tocJids,
			Client:     tg,
			Solver:     tg,       // C3b-C: 403/468 → solver — HANYA bila SolverMode (bawaan getRetry)
			SolverMode: true,     // issue TOC bisa di belakang CF (pola A5 approve 11 Des)
			Workers:    *workers, // pool per jurnal — laju per-host tetap limiter T5
			RetryDelay: 2 * time.Second,
			Logf:       log.Printf,
		})
		log.Printf("stage toc durasi: %.1fs", time.Since(tStart).Seconds())
		switch {
		case tocErr != nil:
			log.Printf("stage toc GAGAL: %v", tocErr)
			if stageErr == nil {
				stageErr = tocErr
			}
		case stopflag.Stopped() && !tocRes.Verified:
			log.Printf("stage toc DIHENTIKAN (stop diminta): %s", tocRes.VerifyMsg)
		case !tocRes.Verified:
			log.Printf("stage toc BELUM LENGKAP: %s", tocRes.VerifyMsg)
			log.Printf("resume: kandidat idempoten (yang sudah ada tak diulang) — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage toc belum lengkap: %s", tocRes.VerifyMsg)
			}
		}
		if tocRes != nil {
			log.Printf("[RINGKASAN] toc    : jid=%d issue=%d ok=%d gagal=%d err=%d",
				tocRes.Journals, tocRes.Issues, tocRes.OK, tocRes.Gagal, tocRes.Err)
			log.Printf("[RINGKASAN] toc    : artikel=%d insert=%d skip_id=%d skip_judul=%d under=%d missing_by_id=%d",
				tocRes.TOCArticles, tocRes.Inserted, tocRes.SkipID, tocRes.SkipTitle,
				tocRes.Under, tocRes.MissingByID)
			log.Printf("[RINGKASAN] toc    : verifikasi %s", tocRes.VerifyMsg)
		}
		// ── Pass 2 otomatis (baris baru = dokumen TF-IDF bertambah — 0 GET) ──
		if tocErr == nil && tocRes != nil && tocRes.Inserted > 0 && !stopflag.Stopped() {
			tfStart := time.Now()
			tfidfRes, tfErr := corpus.RunTFIDF(store, corpus.DefaultKeywordsDir, log.Printf)
			log.Printf("stage toc pass2 durasi: %.1fs", time.Since(tfStart).Seconds())
			switch {
			case tfErr != nil:
				log.Printf("stage toc pass2 GAGAL: %v", tfErr)
				if stageErr == nil {
					stageErr = tfErr
				}
			case stopflag.Stopped() && !tfidfRes.Verified:
				log.Printf("stage toc pass2 DIHENTIKAN (stop diminta): %s", tfidfRes.VerifyMsg)
			case !tfidfRes.Verified:
				log.Printf("stage toc pass2 BELUM LENGKAP: %s", tfidfRes.VerifyMsg)
				if stageErr == nil {
					stageErr = fmt.Errorf("stage toc pass2 belum lengkap: %s", tfidfRes.VerifyMsg)
				}
			}
			if tfidfRes != nil {
				log.Printf("[RINGKASAN] tfidf   : docs=%d kandidat=%d tagged=%d no_signal=%d snapshot=v%d reused=%v",
					tfidfRes.Docs, tfidfRes.Candidates, tfidfRes.Tagged, tfidfRes.NoSignal,
					tfidfRes.SnapshotVersion, tfidfRes.SnapshotReused)
			}
		}
	} else if stagesInclude(*stages, "toc") {
		log.Println("stage toc dilewati — stop diminta")
	} else {
		log.Println("stage toc tidak diminta (-stages), dilewati")
	}

	// ── Stage hostmap (Tahap B1 — approve user 16 Des 2026): perbaiki
	// article_url HOST MATI → padanan hidup (rantai tier substitusi →
	// openalex → browse-toc → oai → site-search → wayback; jejak provenance
	// $.hostfix[]). URUTAN WAJIB: SETELAH toc (baris baru ikut kandidat) &
	// SEBELUM abstract (URL diperbaiki dulu → backfill abstrak bisa mengisi
	// 106 baris gagal host mati).
	if stagesInclude(*stages, "hostmap") && !stopflag.Stopped() {
		log.Printf("stage hostmap: perbaiki article_url host mati → padanan hidup — kandidat = abstract NULL + punya URL + non-oai")
		hmStart := time.Now()
		hg := garuda.NewClient("hostmap", *userAgent, *minDelay, *maxDelay)
		hmRes, hmErr := corpus.RunHostMap(store, corpus.StageConfig{
			Client:     hg,
			Solver:     hg,       // mirror abstract: 403 CF → tls-client + BrowserSolve (jalur normal tetap GetPlain murni)
			SolverMode: true,     // C3b-C (approve 27 Okt) — kandidat landing rawan CF Managed Challenge
			Workers:    *workers, // pool per-JURNAL (kandidat+ISSN+indeks OAI dihitung sekali)
			RetryDelay: 2 * time.Second,
			MaxPages:   *oaiMaxPages, // cap halaman resumption OAI (tier oai-map)
			Logf:       log.Printf,
		}, *hostmapManual)
		log.Printf("stage hostmap durasi: %.1fs", time.Since(hmStart).Seconds())
		switch {
		case hmErr != nil:
			log.Printf("stage hostmap GAGAL: %v", hmErr)
			if stageErr == nil {
				stageErr = hmErr
			}
		case stopflag.Stopped() && !hmRes.Verified:
			log.Printf("stage hostmap DIHENTIKAN (stop diminta): %s", hmRes.VerifyMsg)
		case !hmRes.Verified:
			log.Printf("stage hostmap BELUM LENGKAP: %s", hmRes.VerifyMsg)
			log.Printf("resume: kandidat idempoten (URL sama tak diulang) — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage hostmap belum lengkap: %s", hmRes.VerifyMsg)
			}
		}
		if hmRes != nil {
			log.Printf("[RINGKASAN] hostmap: target=%d hidup=%d substitusi=%d openalex=%d browse=%d oai=%d site_search=%d wayback=%d",
				hmRes.Target, hmRes.Hidup, hmRes.Substitusi, hmRes.OpenAlex, hmRes.Browse, hmRes.OAI, hmRes.SiteSearch, hmRes.Wayback)
			log.Printf("[RINGKASAN] hostmap: notfound=%d tanpa_padanan=%d gagal=%d get=%d",
				hmRes.NotFound, hmRes.TanpaPadanan, hmRes.Gagal, hmRes.GET)
			log.Printf("[RINGKASAN] hostmap: verifikasi %s", hmRes.VerifyMsg)
		}
	} else if stagesInclude(*stages, "hostmap") {
		log.Println("stage hostmap dilewati — stop diminta")
	}

	// ── Stage enrich E1 (spec enrichment §E1 — approve user 17 Des 2026):
	// published_date + deposited_date dari re-parse raw_crossref DUA ROUTE
	// — OFFLINE (tanpa GET; D97: raw = bahan). Idempoten: rerun nilai sama.
	if stagesInclude(*stages, "enrich") && !stopflag.Stopped() {
		log.Printf("stage enrich (E1): published_date+deposited_date — re-parse offline raw_crossref (2 route)")
		eStart := time.Now()
		enRes, enErr := corpus.RunEnrichStage(store, log.Printf)
		log.Printf("stage enrich durasi: %.1fs", time.Since(eStart).Seconds())
		if enErr != nil {
			log.Printf("stage enrich GAGAL: %v", enErr)
			if stageErr == nil {
				stageErr = enErr
			}
		}
		log.Printf("[RINGKASAN] enrich: raw=%d decode_gagal=%d grup=%d grup_unik=%d target=%d update=%d published=%d deposited=%d",
			enRes.RawCrossref, enRes.DecodeGagal, enRes.GrupSelect, enRes.GrupUnik,
			enRes.Target, enRes.Updated, enRes.PublishedSet, enRes.DepositedSet)

		// E2 (spec enrichment §E2 — 17 Des 2026): pdf_url dari Crossref
		// link[] → fallback OAI .pdf — OFFLINE (tanpa GET baru).
		log.Printf("stage enrich (E2): pdf_url — Crossref link[] PDF → OAI URL .pdf (offline)")
		pStart := time.Now()
		pdfRes, pdfErr := corpus.RunEnrichPDFStage(store, log.Printf)
		log.Printf("stage enrich-pdf durasi: %.1fs", time.Since(pStart).Seconds())
		if pdfErr != nil {
			log.Printf("stage enrich-pdf GAGAL: %v", pdfErr)
			if stageErr == nil {
				stageErr = pdfErr
			}
		}
		log.Printf("[RINGKASAN] enrich-pdf: raw=%d raw_oai=%d decode_gagal=%d target=%d update=%d crossref=%d oai=%d",
			pdfRes.RawCrossref, pdfRes.RawOAI, pdfRes.DecodeGagal, pdfRes.Target,
			pdfRes.Updated, pdfRes.CrossrefSet, pdfRes.OaiSet)
	} else if stagesInclude(*stages, "enrich") {
		log.Println("stage enrich dilewati — stop diminta")
	}

	// ── Stage refetch E3 (spec enrichment §E3 — approve user 17 Des 2026):
	// re-fetch Crossref works/{doi} → articles.funding + body ke tabel
	// crossref_works_raw (bahan E4, keputusan user: tabel terpisah).
	// ETIKA: polite pool mailto · delay per-host T5 bawaan client (jangan
	// dimatikan) · resume = GET hanya DOI pending (200/404 selesai).
	if stagesInclude(*stages, "refetch") && !stopflag.Stopped() {
		log.Printf("stage refetch (E3): re-fetch works/{doi} → funding — polite mailto, delay T5 client")
		rfStart := time.Now()
		rg := garuda.NewClient("refetch", *userAgent, *minDelay, *maxDelay)
		rfRes, rfErr := corpus.RunRefetchStage(store, rg, "gerry.23164@mhs.unesa.ac.id", log.Printf)
		log.Printf("stage refetch durasi: %.1fs", time.Since(rfStart).Seconds())
		if rfErr != nil {
			log.Printf("stage refetch GAGAL: %v", rfErr)
			if stageErr == nil {
				stageErr = rfErr
			}
		}
		log.Printf("[RINGKASAN] refetch: pending=%d ok=%d 404=%d gagal=%d retry=%d funding_set=%d funding_kosong=%d",
			rfRes.Pending, rfRes.OK, rfRes.NotFound, rfRes.Gagal, rfRes.Retry,
			rfRes.FundingSet, rfRes.FundingKosong)
	} else if stagesInclude(*stages, "refetch") {
		log.Println("stage refetch dilewati — stop diminta")
	}

	// ── Stage refs E4 (spec enrichment §E4 — 17 Des 2026): daftar rujukan
	// dari re-parse OFFLINE crossref_works_raw (bahan E3 — TANPA GET kedua)
	// → article_references (tutup-ulis, provenance per baris). Fallback
	// OpenAlex menyusul (keputusan skala ditanyakan dgn fakta).
	if stagesInclude(*stages, "refs") && !stopflag.Stopped() {
		log.Printf("stage refs (E4): article_references — re-parse offline crossref_works_raw (tanpa GET)")
		rsStart := time.Now()
		rsRes, rsErr := corpus.RunRefsStage(store, log.Printf)
		log.Printf("stage refs durasi: %.1fs", time.Since(rsStart).Seconds())
		if rsErr != nil {
			log.Printf("stage refs GAGAL: %v", rsErr)
			if stageErr == nil {
				stageErr = rsErr
			}
		}
		log.Printf("[RINGKASAN] refs: raw200=%d skip=%d bahan=%d artikel_refs=%d baris=%d tanpa_artikel=%d decode_gagal=%d",
			rsRes.RawOK, rsRes.RawSkip, rsRes.ArtikelBahan, rsRes.ArtikelRefs,
			rsRes.Baris, rsRes.TanpaArtikel, rsRes.DecodeGagal)
	} else if stagesInclude(*stages, "refs") {
		log.Println("stage refs dilewati — stop diminta")
	}

	// ── Stage orcid O1 (spec enrichment §1(b) — approve user 19 Des 2026):
	// isi article_authors.orcid FILL-IF-EMPTY dari author[] re-parse OFFLINE
	// crossref_works_raw (bahan E3 — TANPA GET kedua, D97). Matching opsi B:
	// whole-group semantik S2 + normalisasi koma "Family, Given" (keputusan
	// user 19 Des — riset: 48.145 baris / +5.909 artikel bila match).
	if stagesInclude(*stages, "orcid") && !stopflag.Stopped() {
		log.Printf("stage orcid (O1): article_authors.orcid — re-parse offline crossref_works_raw (tanpa GET)")
		ocStart := time.Now()
		ocRes, ocErr := corpus.RunOrcidStage(store, log.Printf)
		log.Printf("stage orcid durasi: %.1fs", time.Since(ocStart).Seconds())
		if ocErr != nil {
			log.Printf("stage orcid GAGAL: %v", ocErr)
			if stageErr == nil {
				stageErr = ocErr
			}
		}
		log.Printf("[RINGKASAN] orcid: raw200=%d skip=%d tanpa_penulis=%d tanpa_orcid=%d artikel=%d cocok=%d isi_artikel=%d isi_baris=%d nol_baru=%d tanpa_artikel=%d decode_gagal=%d",
			ocRes.RawOK, ocRes.RawSkip, ocRes.TanpaPenulis, ocRes.TanpaORCID,
			ocRes.Artikel, ocRes.Cocok, ocRes.ArtikelIsi, ocRes.Isi, ocRes.NolBaru,
			ocRes.TanpaArtikel, ocRes.DecodeGagal)
	} else if stagesInclude(*stages, "orcid") {
		log.Println("stage orcid dilewati — stop diminta")
	}

	// ── Stage abstract (A5 — doc 47 §7): backfill abstrak dari landing ──
	// URUTAN WAJIB: SETELAH corpus — upsert corpus menimpa abstract ke NULL
	// (UpsertArticle: abstract_id = excluded.abstract_id) → kandidat A5 hilang
	// bila stage ini jalan sebelum pass corpus.
	if stagesInclude(*stages, "abstract") && !stopflag.Stopped() {
		log.Printf("stage abstract: backfill abstrak dari landing (A5) — kandidat = abstract NULL + punya URL + non-oai")
		aStart := time.Now()
		ag := garuda.NewClient("abstract", *userAgent, *minDelay, *maxDelay)
		abRes, abErr := corpus.RunAbstractBackfill(store, corpus.StageConfig{
			Client:     ag,
			Solver:     ag,       // mirror corpus (E7g: jalur normal tetap GetPlain murni)
			SolverMode: true,     // C3b-C (approve 27 Okt, user setuju 11 Des): 403 CF challenge → tls-client + BrowserSolve; limiter per-host TETAP (garuda.Client.Get → limiterFor.Wait)
			Workers:    *workers, // pool per-baris — laju tetap dijaga limiter per-host di client
			RetryDelay: 2 * time.Second,
			Logf:       log.Printf,
		})
		log.Printf("stage abstract durasi: %.1fs", time.Since(aStart).Seconds())
		switch {
		case abErr != nil:
			log.Printf("stage abstract GAGAL: %v", abErr)
			if stageErr == nil {
				stageErr = abErr
			}
		case stopflag.Stopped() && !abRes.Verified:
			log.Printf("stage abstract DIHENTIKAN (stop diminta): %s", abRes.VerifyMsg)
		case !abRes.Verified:
			log.Printf("stage abstract BELUM LENGKAP: %s", abRes.VerifyMsg)
			log.Printf("resume: kandidat idempoten (yang sudah terisi tak diulang) — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("stage abstract belum lengkap: %s", abRes.VerifyMsg)
			}
		}
		if abRes != nil {
			log.Printf("[RINGKASAN] abstract: target=%d filled=%d sudah_terisi=%d kosong=%d lang_unknown=%d not_found=%d gagal=%d get=%d",
				abRes.Target, abRes.Filled, abRes.SudahTerisi, abRes.Kosong, abRes.LangUnknown, abRes.NotFound, abRes.Gagal, abRes.GET)
			log.Printf("[RINGKASAN] abstract: verifikasi %s", abRes.VerifyMsg)
		}
		// ── Pass 2 otomatis (dokumen TF-IDF bertambah bila ada isi baru — 0 GET) ──
		if abErr == nil && abRes != nil && abRes.Filled > 0 && !stopflag.Stopped() {
			tfStart := time.Now()
			tfidfRes, tfErr := corpus.RunTFIDF(store, corpus.DefaultKeywordsDir, log.Printf)
			log.Printf("stage abstract pass2 durasi: %.1fs", time.Since(tfStart).Seconds())
			switch {
			case tfErr != nil:
				log.Printf("stage abstract pass2 GAGAL: %v", tfErr)
				if stageErr == nil {
					stageErr = tfErr
				}
			case stopflag.Stopped() && !tfidfRes.Verified:
				log.Printf("stage abstract pass2 DIHENTIKAN (stop diminta): %s", tfidfRes.VerifyMsg)
			case !tfidfRes.Verified:
				log.Printf("stage abstract pass2 BELUM LENGKAP: %s", tfidfRes.VerifyMsg)
				if stageErr == nil {
					stageErr = fmt.Errorf("stage abstract pass2 belum lengkap: %s", tfidfRes.VerifyMsg)
				}
			}
			if tfidfRes != nil {
				log.Printf("[RINGKASAN] tfidf   : docs=%d kandidat=%d tagged=%d no_signal=%d snapshot=v%d reused=%v",
					tfidfRes.Docs, tfidfRes.Candidates, tfidfRes.Tagged, tfidfRes.NoSignal,
					tfidfRes.SnapshotVersion, tfidfRes.SnapshotReused)
			}
		}
	} else if stagesInclude(*stages, "abstract") {
		log.Println("stage abstract dilewati — stop diminta")
	}
	if stagesInclude(*stages, "pdf") {
		log.Println("[info] stage pdf = DIBATALKAN (keputusan user 14 Okt 2026: ABORT full-text — doc 43 §1; slot fakenya dialihkan ke keyword extraction, sudah tuntas) — tidak dijalankan: tanpa GET, tanpa data baru")
	}

	// ── S6b (approve user 18 Des 2026 — opsi B): probe-OAI-only ────────
	// Isi journal_source_profile.oai_url (fill-if-empty) utk canonical-ada +
	// oai_url-kosong. HANYA kolom oai_url — TANPA sentuh ojs_status/canonical/
	// fees (karantina #1). Di luar -stages (jalan bila -oai-probe), SETELAH
	// stage yang diminta (profile harus sudah ada).
	if *oaiProbe && store != nil && !stopflag.Stopped() {
		oaiStart := time.Now()
		oaig := garuda.NewClient("oai-probe", *userAgent, *minDelay, *maxDelay)
		oaiRes, oaiErr := ojs.RunOAIProbe(store, ojs.StageConfig{
			Client:     oaig,
			Solver:     oaig,       // 403/468 → tls-client + BrowserSolve (jalur normal GetPlain murni)
			SolverMode: true,
			RetryDelay: 2 * time.Second,
			Logf:       log.Printf,
		})
		log.Printf("probe oai durasi: %.1fs", time.Since(oaiStart).Seconds())
		switch {
		case oaiErr != nil:
			log.Printf("probe oai GAGAL: %v", oaiErr)
			if stageErr == nil {
				stageErr = oaiErr
			}
		case stopflag.Stopped() && !oaiRes.Verified:
			log.Printf("probe oai DIHENTIKAN (stop diminta): %s", oaiRes.VerifyMsg)
		case !oaiRes.Verified:
			log.Printf("probe oai BELUM LENGKAP: %s", oaiRes.VerifyMsg)
			log.Printf("resume: fill-if-empty (yang terisi tak diulang) — jalankan: %s",
				resumeCommand(os.Args, *dbPath))
			if stageErr == nil {
				stageErr = fmt.Errorf("probe oai belum lengkap: %s", oaiRes.VerifyMsg)
			}
		}
		if oaiRes != nil {
			log.Printf("[RINGKASAN] oai-probe: target=%d copied=%d filled=%d no_oai=%d net_err=%d get=%d",
				oaiRes.Target, oaiRes.Copied, oaiRes.Filled, oaiRes.NoOAI, oaiRes.NetErr, oaiRes.OAIGET)
		}
	}

	// ── S4 — label bahasa (spek v2.1 §S4): isi language_detected via CLI
	// langdetect Python (seed=0, aturan N14) — SATU kali di akhir run,
	// fill-only idempoten; label sumber tidak dimigrasi. Mesin mati saat
	// ada kandidat → stageErr (jujur), bukan unknown massal diam-diam.
	if store != nil && !stopflag.Stopped() {
		if nLang, errLang := store.FillLanguageDetected(context.Background()); errLang != nil {
			if stageErr == nil {
				stageErr = errLang
			} else {
				stageErr = fmt.Errorf("%w; S4: %v", stageErr, errLang)
			}
		} else if nLang > 0 {
			log.Printf("[S4] language_detected terisi: %d baris (langdetect seed=0, aturan N14)", nLang)
		} else {
			log.Println("[S4] language_detected: nol baris kosong (idempoten)")
		}
	}

	log.Print(metrics.Default.Report())

	// ── Metrik SELALU ditulis di akhir (termasuk saat stage gagal) ────
	metricsPath := filepath.Join(filepath.Dir(*logPath), "metrics.json")
	payload := map[string]any{
		"run_id": runID,
		"config": map[string]any{
			"stages":            *stages,
			"rank":              *rank,
			"year":              *year,
			"latest-vol":        *latestVol,
			"vol-n":             *volN,
			"workers":           *workers,
			"min-delay":         minDelay.String(),
			"max-delay":         maxDelay.String(),
			"max-pages":         *maxPages,
			"sort":              *sortKey,
			"max-repair-rounds": repairRounds,
			"repair-freeze":     *repairFreeze,
			"alt-sort":          alt,
			"repair-region":     *repairRegion,
			"t0-recheck":        *t0Recheck,
			"recover-katalog":   *recoverKatalog,
			"recover-max-pages": *recoverMaxPages,
			"no-delay":          *noDelay,
			"refresh":           *refresh,
			"base-url":          *baseURL,
			"user-agent":        *userAgent,
		},
		"env": map[string]any{
			"go":      runtime.Version(),
			"os":      runtime.GOOS,
			"arch":    runtime.GOARCH,
			"num_cpu": runtime.NumCPU(),
		},
		"timing": map[string]any{
			"start":        start.Format(time.RFC3339),
			"end":          time.Now().Format(time.RFC3339),
			"duration_sec": time.Since(start).Seconds(),
		},
		"http": metrics.Default.Export(),
	}
	out, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		log.Fatalf("GAGAL: marshal metrik: %v", err)
	}
	if err := os.WriteFile(metricsPath, out, 0644); err != nil {
		log.Fatalf("GAGAL: tulis file metrik: %v", err)
	}
	log.Printf("metrik ditulis: %s", metricsPath)

	// ── Ringkasan akhir (spesifikasi doc 15 Bagian 2) ────────────────
	durasi := time.Since(start)
	log.Print("════════════════ [RINGKASAN] ═══════════════════════════════")
	log.Printf("[RINGKASAN] run-id   : %s | run-key %s | %d workers", runID, runKey, *workers)
	mode := "stage sinta tidak dijalankan"
	if sintaRes != nil {
		mode = "baru (fresh)"
		switch {
		case *refresh:
			mode = "refresh (-refresh, checkpoint di-wipe)"
		case sintaRes.PagesSkipped > 0:
			mode = fmt.Sprintf("lanjutan (%d halaman checkpoint dilewati, bukan gagal)", sintaRes.PagesSkipped)
		}
	}
	log.Printf("[RINGKASAN] mode     : %s", mode)
	if stageDur > 0 {
		log.Printf("[RINGKASAN] durasi   : %.1fs total | stage sinta %.1fs", durasi.Seconds(), stageDur.Seconds())
	} else {
		log.Printf("[RINGKASAN] durasi   : %.1fs total", durasi.Seconds())
	}
	if sintaRes != nil {
		verif := "dilewati"
		switch {
		case sintaRes.Verified:
			verif = "VERIFIED_COMPLETE"
		case strings.HasPrefix(sintaRes.VerifyMsg, "STOPPED"):
			verif = "DIHENTIKAN (stop user)"
		case strings.HasPrefix(sintaRes.VerifyMsg, "GAGAL-FILTER"):
			verif = "GAGAL-FILTER"
		case strings.HasPrefix(sintaRes.VerifyMsg, "INCOMPLETE"):
			verif = "INCOMPLETE"
		case strings.HasPrefix(sintaRes.VerifyMsg, "GAGAL"):
			verif = "GAGAL"
		}
		log.Printf("[RINGKASAN] halaman  : %d/%d tersimpan | %d dilewati | %d gagal",
			sintaRes.PagesSaved, sintaRes.TotalPages, sintaRes.PagesSkipped, sintaRes.PagesFailed)
		log.Printf("[RINGKASAN] jurnal   : %d diproses (baru %d | diperbarui %d | tidak berubah %d) | server umumkan %d | unik %d | verifikasi %s",
			sintaRes.JournalsSaved, sintaRes.JournalsNew, sintaRes.JournalsUpdated, sintaRes.JournalsUnchanged,
			sintaRes.TotalRecords, sintaRes.UniqueIDs, verif)
		if sintaRes.RepairRounds > 0 {
			log.Printf("[RINGKASAN] repair   : %d round, %d halaman di-refetch | berhenti: %s | region %s",
				sintaRes.RepairRounds, sintaRes.RepairPages, sintaRes.RepairStop, *repairRegion)
		}
		if sintaRes.AltRounds > 0 {
			log.Printf("[RINGKASAN] alt-sort : s%d dipakai %d round setelah plateau", alt, sintaRes.AltRounds)
		}
		if sintaRes.T0Recheck != "" {
			log.Printf("[RINGKASAN] t0-recheck: %s", sintaRes.T0Recheck)
		}
		if sintaRes.RecoveryMissing > 0 {
			log.Printf("[RINGKASAN] recovery : %d missing dari katalog → %d partisi, %d halaman, %d ketemu",
				sintaRes.RecoveryMissing, sintaRes.RecoveryPartisi, sintaRes.RecoveryPages, sintaRes.RecoveryFound)
		}
		if !sintaRes.Verified && sintaRes.VerifyMsg != "" {
			log.Printf("[RINGKASAN] verifikasi detail: %s", sintaRes.VerifyMsg)
		}
	} else if !stopflag.Stopped() {
		log.Print("[RINGKASAN] stage sinta : tidak ada hasil (lihat error/GAGAL di atas)")
	}
	if garudaRes != nil {
		h, m := garudaRes.Harvest, garudaRes.Map
		log.Printf("[RINGKASAN] garuda   : target %d | matched %d | not_found %d | ambiguous %d | harvest_error %d | skip %d",
			garudaRes.Target, h.Matched, h.NotFound, h.Ambiguous, h.Errors, h.Skipped)
		log.Printf("[RINGKASAN] garuda   : canonical terisi %d | sync subject %d url %d (beda %d) | view proses %d skip %d not_found %d link %d subject %d print %d error %d",
			m.Filled, garudaRes.SyncSubject, garudaRes.SyncURL, garudaRes.SyncURLBeda,
			garudaRes.ViewProses, garudaRes.ViewSkip, garudaRes.ViewNotFound, garudaRes.ViewLink,
			garudaRes.ViewSubj, garudaRes.ViewPrint, garudaRes.ViewErr)
		verif := "GAGAL"
		switch {
		case garudaRes.Verified:
			verif = "VERIFIED_COMPLETE"
		case strings.HasPrefix(garudaRes.VerifyMsg, "STOPPED"):
			verif = "DIHENTIKAN (stop user)"
		}
		log.Printf("[RINGKASAN] garuda   : verifikasi %s — %s", verif, garudaRes.VerifyMsg)
	} else if stagesInclude(*stages, "garuda") && !stopflag.Stopped() {
		log.Print("[RINGKASAN] garuda   : tidak ada hasil (lihat error/GAGAL di atas)")
	}
	if st, ok := metrics.Default.Export()["sinta"]; ok && st.Requests > 0 {
		log.Printf("[RINGKASAN] http     : %d request | %.2f MB | avg %.0fms p95 %.0fms",
			st.Requests, float64(st.Bytes)/(1024*1024), st.Latency.Avg, st.Latency.P95)
	}
	if st, ok := metrics.Default.Export()["garuda"]; ok && st.Requests > 0 {
		log.Printf("[RINGKASAN] http/garuda: %d request | %.2f MB | avg %.0fms p95 %.0fms",
			st.Requests, float64(st.Bytes)/(1024*1024), st.Latency.Avg, st.Latency.P95)
	}
	log.Printf("[RINGKASAN] output   : %s", *dbPath)
	log.Printf("[RINGKASAN] metrik   : %s", metricsPath)
	log.Print("══════════════════════════════════════════════════════════════")

	// ── Penanda run + exit code jujur (Tahap 2a/2c/2e) ────────────────
	// MarkRunEnd SEBELUM os.Exit (defer tak jalan saat os.Exit) + Close
	// eksplisit supaya WAL ke-checkpoint. status: done bila tuntas;
	// failed bila stageErr/halaman gagal; stopped bila stop user (2e) —
	// urutan & exit code = runEndStatus/exitCodeRun (stop.go, teruji).
	// Jalur log.Fatalf di atas menyisakan "running" — resume aman
	// (idempoten), bukan data korup.
	pagesFailed := 0
	if sintaRes != nil {
		pagesFailed = sintaRes.PagesFailed
	}
	stopped := stopflag.Stopped()
	if store != nil {
		status, detail := runEndStatus(stageErr, stopped, pagesFailed)
		if err := store.MarkRunEnd(status, detail); err != nil {
			log.Printf("[PERINGATAN] run_state akhir tidak terisi: %v", err)
		}
	}
	switch code := exitCodeRun(stageErr, stopped, pagesFailed); code {
	case 0:
		// tuntas — defer store.Close() jalan normal (exit 0)
	case 130:
		// Stop graceful (Tahap 2e): ringkasan singkat + hint resume konkret.
		log.Printf("[STOP] berhenti atas permintaan user — unit terakhir selesai, data aman (checkpoint idempoten, wal ter-checkpoint)")
		log.Printf("[STOP] cek kelengkapan kapan pun: %s -status", filepath.Base(os.Args[0]))
		log.Printf("[STOP] lanjutkan run ini: %s", resumeCommand(os.Args, *dbPath))
		if store != nil {
			store.Close() // defer tak jalan saat os.Exit — checkpoint WAL di sini
		}
		os.Exit(130)
	default: // 1
		// Hint resume (Tahap 2d): cabang exit=1 tadinya tanpa saran —
		// kini command konkret dgn -db terkunci (stage !Verified sudah
		// mencetak hint spesifiknya masing-masing di atas).
		if stageErr != nil {
			log.Printf("resume: perbaiki penyebab error di atas lalu jalankan: %s",
				resumeCommand(os.Args, *dbPath))
		} else {
			log.Printf("resume: checkpoint mengulang hanya %d halaman yang gagal — jalankan: %s",
				pagesFailed, resumeCommand(os.Args, *dbPath))
		}
		if store != nil {
			store.Close() // defer tak jalan saat os.Exit — checkpoint WAL di sini
		}
		os.Exit(code)
	}
}

func validStages(v string) error {
	if v == "all" {
		return nil
	}
	valid := map[string]bool{"sinta": true, "garuda": true, "ojs": true, "volume": true, "corpus": true, "abstract": true, "toc": true, "pdf": true, "hostmap": true, "enrich": true, "refetch": true, "refs": true, "orcid": true}
	seen := map[string]bool{}
	for _, tok := range strings.Split(v, ",") {
		tok = strings.TrimSpace(tok)
		if !valid[tok] {
			return fmt.Errorf("-stages tidak valid: %q (pakai sinta,garuda,ojs,volume,corpus,abstract,toc,hostmap,enrich,refetch,refs,orcid,pdf | all)", tok)
		}
		if seen[tok] {
			return fmt.Errorf("-stages stage %q duplikat", tok)
		}
		seen[tok] = true
	}
	return nil
}

// validRank memvalidasi sintaks -rank. Satu sumber kebenaran = ParseRankSet
// di paket sinta (single | rentang A-B | daftar "1,5" | campuran | all).
func validRank(v string) error {
	if _, err := sinta.ParseRankSet(v); err != nil {
		return fmt.Errorf("-rank tidak valid: %q (pakai A, mis. 2 | A-B, mis. 1-3 | daftar, mis. \"1,5\" | all)", v)
	}
	return nil
}

func validYear(v string) error {
	if v == "latest" || v == "all" {
		return nil
	}
	yearOK := func(s string) (int, bool) {
		if len(s) != 4 {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= 1900 && n <= 2100
	}
	parts := strings.Split(v, "-")
	if len(parts) == 1 {
		if _, ok := yearOK(v); ok {
			return nil
		}
	}
	if len(parts) == 2 {
		a, okA := yearOK(parts[0])
		b, okB := yearOK(parts[1])
		if okA && okB && a <= b {
			return nil
		}
	}
	return fmt.Errorf("-year tidak valid: %q (pakai YYYY-YYYY, mis. 2024-2025 (A <= B) | latest | all)", v)
}

func validLatestVol(v string) error {
	if v == "all" {
		return nil
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 1 {
		return nil
	}
	return fmt.Errorf("-latest-vol tidak valid: %q (pakai angka >= 1 | all)", v)
}

// validVolN memvalidasi -vol-n (scope stage corpus — doc 43 §5.1).
func validVolN(n int) error {
	if n < 1 {
		return fmt.Errorf("-vol-n harus >= 1 (dapat %d) — 1 = volume terakhir, 2 = volume terakhir kedua, dst", n)
	}
	return nil
}

// validOAIMaxPages memvalidasi -oai-max-pages (cap resumption OAI — O-C4).
func validOAIMaxPages(n int) error {
	if n < 1 {
		return fmt.Errorf("-oai-max-pages harus >= 1 (dapat %d) — safety cap halaman OAI", n)
	}
	return nil
}

// defaultTOCJournals = 21 jid sisa audit kelengkapan 11 Des 2026
// (doc 47 §7-D, Q-D1 approve user): 20 jurnal missing≥5 + j9155
// Ulumuna (−266). Scope default stage `toc` bila -journal kosong —
// segarkan daftar ini bila audit ulang Lampiran B berubah hasil.
var defaultTOCJournals = []int64{
	681, 711, 760, 806, 683, 4030, 12529, 20, 783, 2513,
	677, 685, 492, 26, 2546, 859, 4049, 678, 3997, 3602, 9155,
}

// parseJournalIDs memvalidasi -journal (scope corpus — doc 43 §5.7, C6):
// "673,689" → []int64 · "" = tanpa scope (semua). Angka valid ≥ 1; typo
// ditangkap di sini (bukan sunyi) + di stage (ID tak ada = error).
func parseJournalIDs(v string) ([]int64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, nil
	}
	var ids []int64
	for _, tok := range strings.Split(v, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		n, err := strconv.ParseInt(tok, 10, 64)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("-journal tidak valid: %q (pakai daftar ID koma, mis. 673,689)", tok)
		}
		ids = append(ids, n)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("-journal kosong setelah parsing (pakai daftar ID koma, mis. 673,689)")
	}
	return ids, nil
}

func stagesInclude(stages, want string) bool {
	if stages == "all" {
		return true
	}
	for _, tok := range strings.Split(stages, ",") {
		if strings.TrimSpace(tok) == want {
			return true
		}
	}
	return false
}

// resolveFilterForm menerapkan prioritas doc 12: -filter > -query > -rank.
// -query dijalankan lewat GET (tanpa POST/cookie); -rank disusun jadi form POST.
func resolveFilterForm(filterRaw, query, rank string) (string, error) {
	if filterRaw != "" {
		return filterRaw, nil
	}
	if query != "" {
		return "", nil
	}
	return sinta.BuildFilterForm(rank)
}
