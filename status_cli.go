package main

// ==== status_cli.go — Tahap 2b: flag -status (C resume adaptif) ====
//
// Laporan progres TANPA SATU GET PUN dan TANPA membuat artefak run baru:
// handler dipanggil tepat setelah flag.Parse(), SEBELUM setup log (folder/
// file log tidak dibuat, metrics tidak ditulis, run_id tidak dipakai).
//
// Sumber angka = storage.StatusReport (query yang sudah teruji + run_state).
// Kandidat auto-detect = latestRunDB: `sinta-r<rankKey>-<ts…>.db` terbaru
// per mtime — nama -db eksplisit bertanggal ikut kandidat; .bak & nama
// bebas tanpa tanggal tertolak. Keputusan resume-vs-run-baru (2c) membaca
// run_state dari kandidat yang sama.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// latestRunDB = kandidat auto-detect: file <dir>/sinta-r<rankKey>-<ts>…
// TERBARU utk rank ini — urut MTIME (bukan nama: nama -db eksplisit seperti
// sinta-r1-20261203-freshA3.db di luar pola auto-name B1 tapi sah & terbaru).
// Kelayakan: wajib `sinta-r<rank>-` + token tanggal 8 digit + berakhiran .db
// → backup (*.bak, *.preX.bak.db) & nama bebas tanpa tanggal
// (sinta-r1-source.db) tetap tertolak. ok=false bila tak ada kandidat/dir
// hilang.
func latestRunDB(dir, rank string) (string, bool) {
	rankKey := strings.NewReplacer(",", "-", " ", "").Replace(rank)
	re := regexp.MustCompile(`^sinta-r` + regexp.QuoteMeta(rankKey) + `-\d{8}.*\.db$`)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false // data/ belum ada = memang belum ada run
	}
	best := ""
	var bestMod time.Time
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !re.MatchString(name) || strings.Contains(name, ".bak") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		mod := info.ModTime()
		// mtime terbaru menang; seri → nama (deterministik).
		if best == "" || mod.After(bestMod) || (mod.Equal(bestMod) && name > best) {
			best, bestMod = name, mod
		}
	}
	if best == "" {
		return "", false
	}
	return filepath.Join(dir, best), true
}

// formatStatus = cetak laporan + saran resume (murni, tanpa I/O — diuji
// langsung). Saran jujur per kondisi run_state:
//   - done           → auto-detect bikin run BARU; lanjut db ini = -db eksplisit
//   - running/failed/stopped → RESUME (idempoten, hanya sisa yang diulang)
//   - tanpa penanda  → db lama: RESUME (self-healing: penanda terisi 1× lalu jujur)
func formatStatus(path, source string, rep *storage.StatusReport) string {
	var b strings.Builder
	b.WriteString("=========== STATUS ===========\n")
	fmt.Fprintf(&b, "db        = %s (%s)\n", path, source)
	switch {
	case rep.Run == nil:
		b.WriteString("run       = TANPA PENANDA (db lama — status unknown)\n")
	default:
		fin := rep.Run.FinishedAt
		if fin == "" {
			fin = "-"
		}
		fmt.Fprintf(&b, "run       = %s (run_id=%s stages=%s rank=%s mulai=%s selesai=%s)\n",
			rep.Run.Status, rep.Run.RunID, rep.Run.Stages, rep.Run.Rank,
			rep.Run.StartedAt, fin)
		if rep.Run.Detail != "" {
			fmt.Fprintf(&b, "detail    = %s\n", rep.Run.Detail)
		}
	}
	fmt.Fprintf(&b, "jurnal    = %d (scope rank)\n", rep.Journals)
	fmt.Fprintf(&b, "sinta     = %d halaman checkpoint (total halaman TIDAK disimpan di DB — kelengkapan = run_state)\n",
		rep.SintaPages)
	fmt.Fprintf(&b, "garuda    = match %d/%d | view %d/%d\n",
		rep.GarudaMatched, rep.GarudaTarget, rep.GarudaViewDone, rep.GarudaViewTarget)
	fmt.Fprintf(&b, "ojs       = resolved %d/%d\n", rep.OjsResolved, rep.OjsTarget)
	fmt.Fprintf(&b, "volume    = complete %d/%d\n", rep.VolComplete, rep.VolTarget)
	fmt.Fprintf(&b, "corpus    = complete %d/%d\n", rep.CorpusComplete, rep.CorpusTarget)
	fmt.Fprintf(&b, "oai       = partial %d/%d terukur (defisit record — kolom journals.oai_partial; NULL=tak diukur)\n",
		rep.CorpusOAIPartial, rep.CorpusOAIMeasured)

	var saran string
	switch {
	case rep.Run == nil:
		saran = "db lama tanpa penanda → auto-detect akan RESUME db ini (idempoten; penanda terisi otomatis)"
	case rep.Run.Status == "done":
		saran = "run TUNTAS → auto-detect akan membuat run BARU; untuk melanjutkan db ini jalankan dgn -db " + path
	default: // running | failed | stopped
		saran = fmt.Sprintf("run %s → auto-detect akan RESUME db ini; jalankan command yang sama", rep.Run.Status)
	}
	fmt.Fprintf(&b, "saran     = %s\n", saran)
	return b.String()
}

// resumeCommand = saran command utk RINGKASAN resume (Tahap 2d): os.Args
// dipertahankan utuh + -db dijamin ada — value lama DIGANTI (bentuk "-db x"
// & "-db=x") supaya user tinggal copy-paste; path berspasi dikutip.
// -db eksplisit di sini mengunci DB yang benar (auto-detect memilih
// kandidat TERBARU — bisa berpindah bila ada run baru di antaranya).
func resumeCommand(args []string, dbPath string) string {
	quoted := dbPath
	if strings.ContainsAny(dbPath, " \t") {
		quoted = `"` + dbPath + `"`
	}
	out := make([]string, 0, len(args)+2)
	replaced := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-db" || a == "--db":
			if i+1 < len(args) {
				i++ // buang value lama
			}
			out = append(out, "-db", quoted)
			replaced = true
		case strings.HasPrefix(a, "-db=") || strings.HasPrefix(a, "--db="):
			out = append(out, "-db="+quoted)
			replaced = true
		default:
			out = append(out, a)
		}
	}
	if !replaced {
		out = append(out, "-db", quoted)
	}
	return strings.Join(out, " ")
}

// runStatus = handler -status: resolve db (-db eksplisit > auto-detect
// terbaru) → OpenRO (0 GET, tanpa DDL) → StatusReport → cetak. Exit:
// 0 = laporan tuntas atau memang belum ada kandidat; 1 = path/query gagal.
// dir = folder kandidat auto-detect ("data" dari main).
func runStatus(out, errOut io.Writer, dir, explicitDB, rank, filterRaw, query string) int {
	ranks, err := sinta.ParseRankSet(rank)
	if err != nil {
		fmt.Fprintf(errOut, "GAGAL: -rank: %v\n", err)
		return 1
	}
	path, source := explicitDB, "-db eksplisit"
	if path == "" {
		p, ok := latestRunDB(dir, rank)
		if !ok {
			fmt.Fprintf(out, "STATUS: belum ada db run untuk rank %q di %s — tidak ada yang dilaporkan\n",
				rank, dir)
			return 0
		}
		path, source = p, "auto-detect terbaru"
	} else if _, err := os.Stat(path); err != nil {
		fmt.Fprintf(errOut, "GAGAL: -db %q tidak bisa dibuka: %v\n", path, err)
		return 1
	}

	st, err := storage.OpenRO(path)
	if err != nil {
		fmt.Fprintf(errOut, "GAGAL: buka db read-only: %v\n", err)
		return 1
	}
	defer st.Close()

	runKey := sinta.RunKeyFor(filterRaw, query, rank)
	rep, err := st.StatusReport(ranks, runKey)
	if err != nil {
		fmt.Fprintf(errOut, "GAGAL: baca status %s: %v\n", path, err)
		return 1
	}
	fmt.Fprint(out, formatStatus(path, source, rep))
	return 0
}
