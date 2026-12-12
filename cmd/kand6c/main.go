// Program kand6c: Tahap 6C (approve user 12 Des 2026) — isi articles.year
// yang NULL (946 baris · 7 jurnal · 88 halaman issue unik) TANPA
// penghapusan/filter (9A: tambah, jangan kurangi). Sumber berlapis jujur:
//   - lapis-1 <title> HALAMAN ISSUE (88 GET unik — tahun pola OJS
//     "Vol. X No. Y (2024)" / Millah "Januari 2004");
//   - lapis-2 meta citation_* date LANDING ARTIKEL (GET per artikel sisa —
//     kasus TASJ: issue login-wall, landing publik);
//   - lapis-3 TWIN judul-sama (0 GET — bila jaringan mati; dicatat
//     terpisah agar asal tahun tetap teraudit).
//
// Guard: UpdateArticleYear = UPDATE ... WHERE year IS NULL (nol timpa —
// keputusan user "lengkapi hanya yang NULL"; idempoten: ulang = 0 baris).
// Delay per-host [1s..3s] etika T5 dihormati limiter garuda.Client
// (GetPlain tanpa retry — status apa pun dilaporkan apa adanya). Backup db
// dijalankan eksekutor SEBELUM program (pola 8A/11B). Alat sekali pakai;
// BUKAN bagian dari pipeline (-stages).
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

func main() {
	dbPath := flag.String("db", "data/sinta-r1-20261209-freshC3.db", "path db kerja")
	flag.Parse()

	store, err := storage.Open(*dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "buka db: %v\n", err)
		os.Exit(1)
	}
	defer store.Close()

	targets, err := store.YearNullTargets()
	if err != nil {
		fmt.Fprintf(os.Stderr, "target: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("== KAND6C isi year NULL — target = %d artikel ==\n", len(targets))
	if len(targets) == 0 {
		fmt.Println("nol target (sudah terisi semua / idempoten) — selesai")
		return
	}

	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36 sinta-scraper/0.1 (riset-akademik; gerry.23164@mhs.unesa.ac.id)"
	c := garuda.NewClient("kand6c", ua, time.Second, 3*time.Second)

	// Kelompokkan per URL issue (urutan kemunculan pertama — determinisme
	// log & GET: 1 GET unik menutup semua artikel se-issue).
	type grup struct {
		items []storage.YearTarget
	}
	urut := []string{}
	byToc := map[string]*grup{}
	for _, t := range targets {
		g, ok := byToc[t.Toc]
		if !ok {
			g = &grup{}
			byToc[t.Toc] = g
			urut = append(urut, t.Toc)
		}
		g.items = append(g.items, t)
	}

	filled := map[int64]string{} // id artikel → sumber tahun (audit)

	// ── lapis-1: GET halaman issue → tahun dari <title> ──────────────────
	fmt.Printf("-- lapis-1: %d halaman issue unik --\n", len(urut))
	for _, toc := range urut {
		g := byToc[toc]
		body, st, _, err := c.GetPlain(toc, "")
		thn := 0
		if err == nil && st == 200 {
			thn = volume.YearFromIssueTitle(volume.PageTitle(string(body)))
		}
		if thn == 0 {
			fmt.Printf("[issue] j%d %s → TAK TERBACA (st=%d err=%v) → lapis-2\n",
				g.items[0].JournalID, toc, st, err)
			continue
		}
		n := 0
		for _, t := range g.items {
			m, err := store.UpdateArticleYear(t.ID, thn)
			if err != nil {
				fmt.Fprintf(os.Stderr, "tulis year id=%d: %v\n", t.ID, err)
				os.Exit(1)
			}
			if m > 0 {
				filled[t.ID] = "issue_title"
				n++
			}
		}
		fmt.Printf("[issue] j%d %s → %d (%d artikel terisi, st=%d)\n",
			g.items[0].JournalID, toc, thn, n, st)
	}

	// ── lapis-2: landing artikel sisa → meta citation_* date ─────────────
	sisa := []storage.YearTarget{}
	for _, t := range targets {
		if _, ok := filled[t.ID]; !ok {
			sisa = append(sisa, t)
		}
	}
	fmt.Printf("-- lapis-2: %d artikel sisa → landing --\n", len(sisa))
	for _, t := range sisa {
		body, st, _, err := c.GetPlain(t.ArticleURL, "")
		thn := 0
		if err == nil && st == 200 {
			thn = volume.YearFromLanding(body)
		}
		if thn == 0 {
			fmt.Printf("[landing] id=%d j%d %s → TAK TERBACA (st=%d err=%v) → lapis-3\n",
				t.ID, t.JournalID, t.ArticleURL, st, err)
			continue
		}
		m, err := store.UpdateArticleYear(t.ID, thn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tulis year id=%d: %v\n", t.ID, err)
			os.Exit(1)
		}
		if m > 0 {
			filled[t.ID] = "landing_citation"
			fmt.Printf("[landing] id=%d j%d → %d (st=%d)\n", t.ID, t.JournalID, thn, st)
		}
	}

	// ── lapis-3: twin judul-sama (0 GET — jaringan mati) ─────────────────
	for _, t := range targets {
		if _, ok := filled[t.ID]; ok {
			continue
		}
		y := t.TwinYear
		if y < 1900 || y > 2030 {
			continue // tanpa twin wajar → sisa jujur (antrean verifikasi)
		}
		m, err := store.UpdateArticleYear(t.ID, y)
		if err != nil {
			fmt.Fprintf(os.Stderr, "tulis year id=%d: %v\n", t.ID, err)
			os.Exit(1)
		}
		if m > 0 {
			filled[t.ID] = "twin_judul"
			fmt.Printf("[twin] id=%d j%d → %d (judul-sama, 0 GET)\n", t.ID, t.JournalID, y)
		}
	}

	// ── ringkasan per sumber (audit jujur) ───────────────────────────────
	bySrc := map[string]int{}
	for _, s := range filled {
		bySrc[s]++
	}
	fmt.Printf("== RINGKASAN 6C ==\n")
	fmt.Printf("issue_title=%d landing_citation=%d twin_judul=%d terisi=%d sisa_NULL=%d (dari %d)\n",
		bySrc["issue_title"], bySrc["landing_citation"], bySrc["twin_judul"],
		len(filled), len(targets)-len(filled), len(targets))
}
