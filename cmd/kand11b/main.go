// Program kand11b: Tahap 11B (approve user 12 Des 2026) — tulis 3 kandidat
// journal_urls BARU dari bukti redirect resmi / meta-refresh, agar resolve
// stage ojs bisa menuntaskan jurnal yang kandidat lamanya basi:
//   - j667/j832: journals.itb.ac.id → journal-itb.org (redirect 301 resmi
//     dari host jurnal sendiri — bukti migrasi domain ITB);
//   - j688: homepage www.ijeei.org = meta-refresh 56 B ke ./aims.html
//     (200, 13.549 B, title = nama jurnal persis).
//
// Verifikasi GET via garuda.Client.GetPlain (jalur representatif pipeline;
// delay per-host [1s..3s] etika T5). TULIS HANYA bila semua target 200;
// selain itu exit 1 tanpa menyentuh db (pola opsic: gagal verify = jangan
// tulis). source = "official" (whitelist provenance — bukti berasal dari
// host jurnal sendiri, BUKAN garuda/sinta/doaj/openalex). Baris lama
// DIBIARKAN (riwayat utuh — nol penghapusan). Tulis idempoten
// (UpsertJournalURL ON CONFLICT; waktu tetap → ulang = 0). Backup db
// dijalankan eksekutor SEBELUM program (pola opsic). Alat sekali pakai;
// BUKAN bagian dari pipeline (-stages).
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"sinta-scraper/internal/garuda"
	"sinta-scraper/internal/storage"
)

// target = 1 kandidat baru: id jurnal + URL hasil bukti redirect/meta-refresh.
type target struct {
	jid int
	url string
}

var targets = []target{
	{667, "https://journal-itb.org/jmfs"},
	{832, "https://journal-itb.org/jrcp"},
	{688, "https://www.ijeei.org/aims.html"},
}

func intPtr(v int) *int { return &v }

func main() {
	dbPath := flag.String("db", "data/sinta-r1-20261209-freshC3.db", "path db kerja")
	flag.Parse()

	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 sinta-scraper/0.1 (riset-akademik; gerry.23164@mhs.unesa.ac.id)"
	c := garuda.NewClient("kand11b", ua, time.Second, 3*time.Second)

	fmt.Printf("== KAND11B verify + tulis %d kandidat baru ==\n", len(targets))

	// ---- 1. VERIFY — GET (200 = layak tulis) -------------------------------
	type hasil struct {
		status int
		final  string
	}
	oks := make([]hasil, 0, len(targets))
	gagal := false
	for _, t := range targets {
		body, st, final, err := c.GetPlain(t.url, "")
		fmt.Printf("verify j%d %s → status=%d bytes=%d final=%q err=%v\n",
			t.jid, t.url, st, len(body), final, err)
		if err != nil || st != 200 {
			gagal = true
			continue
		}
		oks = append(oks, hasil{status: st, final: final})
	}
	if gagal {
		fmt.Fprintln(os.Stderr, "VERIFY GAGAL (status ≠ 200 / err) — TIDAK MENULIS apa pun; lihat fakta di atas")
		os.Exit(1)
	}

	// ---- 2. TULIS idempoten (waktu tetap → ulang = 0) ---------------------
	store, err := storage.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "buka db: %v\n", err)
		os.Exit(1)
	}
	defer store.Close()

	now := time.Now().UTC().Format(time.RFC3339)
	n := 0
	for i, t := range targets {
		final := oks[i].final
		if final == "" {
			final = t.url
		}
		m, err := store.UpsertJournalURL(int64(t.jid), t.url, "ojs", "official",
			intPtr(oks[i].status), final, now)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tulis j%d: %v\n", t.jid, err)
			os.Exit(1)
		}
		n += int(m)
	}
	fmt.Printf("journal_urls berubah = %d baris (idempoten: ulang = 0)\n", n)
}
