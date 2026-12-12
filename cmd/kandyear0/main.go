// Program kandyear0: Opsi B (approve user 12 Des 2026) — DIAGNOSIS
// read-only 212 issue year=0 (placeholder di journal_volume_stats.issues).
// GET halaman issue → tahun riil dari <title> (parser 6C) → klasifikasi
// dampak thd window jurnal:
//
//	dalam_window  = ancaman #1: is_complete bisa klaim palsu + issue tak
//	                pernah jadi target tocTargets (stage.go:578 skip year=0);
//	luar_window   = arsip lama — dampak nol (terbukti, bukan asumsi);
//	tanpa_tahun   = halaman issue memang tanpa tahun di <title>;
//	http_err      = st≠200 / transport (jujur — apa adanya).
//
// Mode -apply (C2 — approve user 12 Des 2026): tulis tahun-riil thn>0 ke
// issues[] via storage.SetIssueYear (nol-timpa, idempoten) — guard rerun
// stage volume via volume.MergeIssueYears. Default TANPA -apply =
// diagnosis read-only, TANPA menulis apa pun. Delay per-host [1s..3s]
// etika T5 (limiter garuda.Client; GetPlain tanpa retry). Backup db
// dijalankan eksekutor SEBELUM run -apply (pola 8A/11B/6C).
// Alat sekali pakai; BUKAN bagian dari pipeline (-stages).
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"sinta-scraper/internal/garuda"
	"sinta-scraper/internal/storage"
	"sinta-scraper/internal/volume"
)

// klasifikasi = dampak tahun-riil thn thd window jurnal (thn=0 → parser
// gagal; batas ws/we termasuk dalam).
func klasifikasi(thn int, ws, we int64) string {
	switch {
	case thn == 0:
		return "tanpa_tahun"
	case int64(thn) >= ws && int64(thn) <= we:
		return "dalam_window"
	default:
		return "luar_window"
	}
}

func main() {
	dbPath := flag.String("db", "data/sinta-r1-20261209-freshC3.db", "path db kerja")
	apply := flag.Bool("apply", false,
		"C2: tulis tahun-riil thn>0 ke issues[] (nol-timpa) — default: diagnosis read-only")
	flag.Parse()

	store, err := storage.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "buka db: %v\n", err)
		os.Exit(1)
	}
	defer store.Close()

	targets, err := store.Year0IssueTargets()
	if err != nil {
		fmt.Fprintf(os.Stderr, "target: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("== KANDYEAR0 diagnosis year=0 issue — target = %d issue ==\n", len(targets))
	if len(targets) == 0 {
		fmt.Println("nol target (tak ada year=0) — selesai")
		return
	}

	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 sinta-scraper/0.1 (riset-akademik; gerry.23164@mhs.unesa.ac.id)"
	c := garuda.NewClient("kandyear0", ua, time.Second, 3*time.Second)

	byKat := map[string]int{}
	applied := 0 // C2: jumlah issue benar-benar tertulis (nol-timpa)
	for _, t := range targets {
		if t.IssueURL == "" {
			byKat["tanpa_url"]++
			fmt.Printf("[tanpa_url] j%d vol%dno%d → issue_url absen (jujur — lewati GET)\n",
				t.JournalID, t.Vol, t.No)
			continue
		}
		body, st, _, err := c.GetPlain(t.IssueURL, "")
		thn := 0
		if err == nil && st == 200 {
			thn = volume.YearFromIssueTitle(volume.PageTitle(string(body)))
		}
		kat := "http_err"
		if err == nil && st == 200 {
			kat = klasifikasi(thn, t.WindowStart, t.WindowEnd)
		}
		byKat[kat]++
		note := ""
		if *apply && thn > 0 {
			n, err := store.SetIssueYear(t.JournalID, t.IssueURL, thn)
			if err != nil {
				fmt.Fprintf(os.Stderr, "apply j%d %s: %v\n", t.JournalID, t.IssueURL, err)
				os.Exit(1)
			}
			applied += n
			if n > 0 {
				note = fmt.Sprintf(" [C2 terisi=%d]", n)
			}
		}
		fmt.Printf("[%s] j%d vol%dno%d window=[%d..%d] → %d (st=%d err=%v)%s %s\n",
			kat, t.JournalID, t.Vol, t.No, t.WindowStart, t.WindowEnd, thn, st, err, note, t.IssueURL)
	}

	// ── ringkasan (audit jujur) ──────────────────────────────────────────
	// Map access Go = 0 bila kunci absen (tak perlu helper).
	mode := "nol tulis DB"
	if *apply {
		mode = fmt.Sprintf("C2 apply: %d issue tertulis (nol-timpa)", applied)
	}
	fmt.Printf("== RINGKASAN (%s) ==\n", mode)
	fmt.Printf("total=%d dalam_window=%d luar_window=%d tanpa_tahun=%d http_err=%d tanpa_url=%d\n",
		len(targets), byKat["dalam_window"], byKat["luar_window"],
		byKat["tanpa_tahun"], byKat["http_err"], byKat["tanpa_url"])
	if byKat["dalam_window"] > 0 {
		fmt.Println("CATATAN: dalam_window > 0 → ancaman is_complete TERKONFIRMASI (putusan C2)")
	} else {
		fmt.Println("CATATAN: dalam_window = 0 → asumsi 'year0 = arsip lama' TERBUKTI (putusan A)")
	}
}
