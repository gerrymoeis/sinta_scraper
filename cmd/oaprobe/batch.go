package main

// ==== batch.go — mode PRODUCTION -batch N (R1 approve user 28 Nov 2026) ====
//
// SATU PERINTAH → jalan sendiri s/d target habis, TANPA verifikasi manual:
//
//	for {
//	  load target unknown (query ulang tiap putaran — id yg sudah di-apply
//	    keluar dari set secara alami)
//	  − filter "done" (dari artefak batch lama yg SUDAH final — pola
//	    tulis .tmp → APPLY → rename; file final = bukti selesai)
//	  − proses ≤ N artikel → tulis artefak-putaran .tmp → APPLY otomatis
//	    → rename .final  (bila crash di tengah: .tmp diabaikan putaran
//	    berikut → re-probe idempoten — TIDAK PERNAH kehilangan hasil
//	    sebagian sebagai "sudah selesai")
//	  → putaran berikutnya
//	}  → verifikasi bawaan: distribusi OA + sisa target dicetak di akhir
//
// Anti-loop terhadap hasil unknown (403-WAF dsb): id probed-unknown tetap
// "unknown" di DB, MASUK daftar done via artefak final → tak dipilih ulang.
// Restart proses: daftar done dibaca ulang dari artefak → lanjut tepat di
// sisa, bukan ulang dari nol (kehilangan max = putaran yang sedang jalan).
//
// Mode WAF (-retry-waf): skip = waf.probed (status KINI per id, note TERAKHIR
// menang — lihat wafState). Kandidat yg masih gagal diulang TEPAT 1× tiap run
// (in-memory probed mengakhiri run) → solusi fix solver benar-benar terpakai,
// tanpa loop.
//
// Log: arahkan stdout/stderr ke folder project (data/runs/…) — BUKAN
// Temp OS (fakta 28 Nov: Temp ikut terhapus saat server restart).

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// runBatched = driver mode batch (lihat header file). Self-terminating:
// berhenti saat tak ada lagi target fresh, pagu habis (jujur), atau error.
// waf (mode fase-2b, nil = non-WAF) = filter kandidat 403/468 yg belum
// pernah di-probe jalur solver (idempoten sendiri — lihat wafState).
func runBatched(db *sql.DB, phase string, batch int, outBase string,
	subset map[int64]bool, waf *wafState, delay time.Duration, pagu int) error {

	done, next, err := loadDone(outBase)
	if err != nil {
		return fmt.Errorf("baca artefak lama: %w", err)
	}
	p := &prober{c: newProbeClient(delay), pagu: pagu, waf: waf != nil}

	log.Printf("[oaprobe] MODE BATCH: phase=%s · batch=%d · waf-kandidat=%d · done-dari-artefak=%d · lanjut putaran #%d",
		phase, batch, len(wafCand(waf)), len(done), next)
	for round := next; ; round++ {
		targets, err := loadTargets(db, phase, subset)
		if err != nil {
			return fmt.Errorf("load target putaran %d: %w", round, err)
		}
		targets = filterWAFIDs(targets, waf)
		// idempoten: mode WAF pakai waf.probed; mode biasa pakai done umum.
		skip := done
		if waf != nil {
			skip = waf.probed
		}
		fresh := make([]target, 0, len(targets))
		for i := range targets {
			if !skip[targets[i].id] {
				fresh = append(fresh, targets[i])
			}
		}
		if len(fresh) == 0 {
			log.Print("[oaprobe] target habis — semua unknown tersisa sudah pernah diprobe (jujur)")
			break
		}
		chunk := fresh
		if len(chunk) > batch {
			chunk = chunk[:batch]
		}
		if p.paguHit {
			log.Printf("[oaprobe] PAGU HABIS — stop jujur; sisa %d target. Jalankan ULANG perintah sama untuk lanjut (done dibaca dari artefak).", len(fresh))
			break
		}

		results := make([]res, 0, len(chunk))
		for i := range chunk {
			if p.paguHit {
				break
			}
			r := p.probe(&chunk[i])
			if p.paguHit {
				// Pagu habis DI TENGAH artikel ini → hasilnya TAK LENGKAP:
				// jangan masuk done (artefak) — biarkan diprobe ulang di
				// run berikutnya (jujur; validitas #1 dijaga).
				log.Printf("[oaprobe] artikel %d tak lengkap (pagu habis saat probe) — TAK ditulis, diprobe ulang putaran/run berikut", r.ArticleID)
				break
			}
			results = append(results, r)
		}
		if len(results) == 0 {
			break
		}

		art := batchPath(outBase, round)
		tmp := art + ".tmp"
		b, err := json.MarshalIndent(results, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal artefak putaran %d: %w", round, err)
		}
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			return fmt.Errorf("tulis %s: %w", tmp, err)
		}
		if err := runApply(db, tmp); err != nil {
			return fmt.Errorf("apply putaran %d: %w", round, err)
		}
		if err := os.Rename(tmp, art); err != nil {
			return fmt.Errorf("rename artefak putaran %d: %w", round, err)
		}
		for _, r := range results {
			done[r.ArticleID] = true
			if waf != nil {
				waf.probed[r.ArticleID] = true // idempoten mode WAF (in-memory)
			}
		}
		log.Printf("[oaprobe] putaran %d: %d artikel diprobe → %s (GET kumulatif %d)",
			round, len(results), art, p.gets)
	}

	printFinal(db)
	return nil
}

// loadDone = id artikel pada artefak batch FINAL (tanpa .tmp) → set done +
// nomor putaran lanjutan (max indeks + 1 — putaran lama tak ditimpa).
func loadDone(outBase string) (map[int64]bool, int, error) {
	base := strings.TrimSuffix(outBase, ".json")
	files, err := filepath.Glob(base + "-batch*.json")
	if err != nil {
		return nil, 0, err
	}
	done := map[int64]bool{}
	maxN := 0
	for _, f := range files {
		// indeks = angka antara "batch" dan ".json" (urut 001, 002, …)
		mid := filepath.Base(f)
		mid = strings.TrimSuffix(strings.TrimPrefix(mid, filepath.Base(base)+"-batch"), ".json")
		n := 0
		fmt.Sscanf(mid, "%d", &n)
		if n > maxN {
			maxN = n
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, 0, err
		}
		var rs []res
		if err := json.Unmarshal(raw, &rs); err != nil {
			return nil, 0, fmt.Errorf("%s: %w", f, err)
		}
		for _, r := range rs {
			done[r.ArticleID] = true
		}
	}
	return done, maxN + 1, nil
}

// batchPath = artefak per putaran: out → out-batch001.json, dst.
func batchPath(outBase string, n int) string {
	base := strings.TrimSuffix(outBase, ".json")
	return fmt.Sprintf("%s-batch%03d.json", base, n)
}

// wafState = mode fase-2b/lanjut — status KINI per id dari artefak (NOTE
// TERAKHIR menang, lihat loadWAFState):
//
//	cand   = halaman view BELUM PERNAH terbaca (403/468, solver gagal,
//	         error jaringan) → masih layak diulang lewat solver.
//	probed = halaman view TERBACA & diperiksa jujur (keputusan apa pun,
//	         termasuk "tanpa pointer" dgn view 200) → JANGAN diulang.
//
// Idempoten mode WAF = probed (bukan done umum — kandidat memang semua
// sudah ada di done fase-2). Anti-loop DALAM satu run = waf.probed in-memory
// diisi sesudah tiap putaran (runBatched) — jadi satu run = tepat 1× ulang
// per kandidat, "target habis" mengakhiri run dengan jujur.
type wafState struct {
	cand   map[int64]bool
	probed map[int64]bool
}

// loadWAFState = baca artefak batch FINAL (.tmp diabaikan, urut nomor
// putaran) → kandidat + id yg sudah tuntas (lihat wafState).
//
// PERBAIKAN 30 Nov 2026 (approve user — doc 44 §5): dulu sifat diambil dari
// GABUNGAN semua putaran (note ≠ "view HTTP 403/468" apa pun → probed).
// Akibatnya kandidat yg SUDAH pernah dicoba TAPI GAGAL (note
// "…(hybrid): status 403", "…solver gagal: solve timeout") ikut masuk probed
// → tersaring keluar → "target habis", tak pernah bisa diulang walau
// solutornya sudah diperbaiki (fakta: 673 id unknown terkunci begitu).
// Kini NOTE TERAKHIR per id yg menang: masih gagal → tetap cand (boleh
// diulang) · sudah beres → probed.
func loadWAFState(outBase string) (*wafState, error) {
	base := strings.TrimSuffix(outBase, ".json")
	files, err := filepath.Glob(base + "-batch*.json")
	if err != nil {
		return nil, err
	}
	// Urut nomor putaran (lebih tinggi = lebih baru) — BUKAN alfabetis,
	// supaya putaran ≥1000 tetap benar.
	sort.Slice(files, func(i, j int) bool { return batchNum(files[i]) < batchNum(files[j]) })

	latest := map[int64]string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var rs []res
		if err := json.Unmarshal(raw, &rs); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		for _, r := range rs {
			latest[r.ArticleID] = r.Note // putaran lebih tinggi → menimpa hasil lama
		}
	}

	w := &wafState{cand: map[int64]bool{}, probed: map[int64]bool{}}
	for id, note := range latest {
		if wafFailure(note) {
			w.cand[id] = true
		} else {
			w.probed[id] = true
		}
	}
	return w, nil
}

// batchNum = nomor putaran dari path artefak ("…-batch007.json" → 7;
// 0 bila tak ada) — dipakai utk mengurutkan putaran secara numerik.
func batchNum(path string) int {
	mid := filepath.Base(path)
	if i := strings.Index(mid, "-batch"); i >= 0 {
		mid = mid[i+len("-batch"):]
	}
	mid = strings.TrimSuffix(mid, ".json")
	n := 0
	fmt.Sscanf(mid, "%d", &n)
	return n
}

// wafFailure = note menandakan halaman view TIDAK PERNAH terbaca → masih
// layak diulang. Dari vokabular otoritatif probe.go (r.Note hanya 4 bentuk):
//
//	"view: <err>"    → GET tak pernah 200: 403/468 jalur hybrid, solver
//	                    gagal (timeout/browser mati), atau error jaringan.
//	"view HTTP 403/468" → status WAF apa adanya (jalur tanpa error).
//
// Selain itu TIDAK diulang: "" (keputusan tercapai) & "tanpa pointer" dgn
// view 200 = halaman terbaca & diperiksa jujur; "view HTTP 404/500" dsb =
// status jujur BUKAN masalah WAF (mis. DOI salah-register) → mode ini hanya
// mengulang gangguan WAF/solve (jangan buang-buang GET — #2 Performa).
func wafFailure(note string) bool {
	if note == "view HTTP 403" || note == "view HTTP 468" {
		return true
	}
	return strings.HasPrefix(note, "view: ")
}

// filterWAFIDs = saring target ke kandidat WAF yg halamannya belum pernah
// terbaca (nil = tanpa filter — mode biasa).
func filterWAFIDs(targets []target, w *wafState) []target {
	if w == nil {
		return targets
	}
	out := make([]target, 0, len(w.cand))
	for i := range targets {
		if w.cand[targets[i].id] && !w.probed[targets[i].id] {
			out = append(out, targets[i])
		}
	}
	return out
}

// wafCand = jumlah kandidat utk log (nil = mode biasa → 0).
func wafCand(w *wafState) map[int64]bool {
	if w == nil {
		return map[int64]bool{}
	}
	return w.cand
}

// printFinal = VERIFIKASI BAWAAN mode production: distribusi OA akhir +
// sisa target (tanpa query manual / AI — operator cukup baca baris ini).
func printFinal(db *sql.DB) {
	rows, err := db.Query(`SELECT oa_status, COUNT(*) FROM articles GROUP BY oa_status ORDER BY 2 DESC`)
	if err != nil {
		log.Printf("[oaprobe] verifikasi akhir GAGAL: %v", err)
		return
	}
	defer rows.Close()
	var sb strings.Builder
	sb.WriteString("VERIFIKASI AKHIR: distribusi OA =")
	for rows.Next() {
		var s string
		var n int
		if rows.Scan(&s, &n) == nil {
			fmt.Fprintf(&sb, " %s=%d", s, n)
		}
	}
	log.Print(sb.String())
}
