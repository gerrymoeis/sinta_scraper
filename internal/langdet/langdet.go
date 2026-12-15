// Package langdet = pelabelan bahasa S4 (spek v2.1 §S4): mesin deteksi =
// langdetect Python 1.0.9 via CLI scripts/langdetect_batch.py dengan
// DetectorFactory.seed=0 — METODE IDENTIK N14 freeze, bukan reimplementasi
// Go (implementasi ulang tidak dijamin menghasilkan label sama). Package ini
// hanya: (1) memilih kandidat teks (>50 char), (2) menjalankan CLI sekali
// per batch, (2) menggabungkan hasil per aturan N14 (butir 3 spek).
package langdet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"
)

// MinChar = ambang kandidat teks (spek butir 4: <50 char → unknown, jadi
// teks sepanjang itu tak perlu dideteksi — label asal tetap tak dimigrasi).
const MinChar = 50

// Slot = hasil deteksi satu kandidat teks per baris.
type Slot struct {
	Ada   bool   // teks lolos filter >50 char (kandidat terbentuk)
	Label string // hasil detect Python; "" = deteksi gagal/exception
}

// Lolos = pengecekan kandidat: trim dulu baru ukur rune (whitespace tak
// dihitung — spek butir 4 pakai ">50 char" pada teks nyata).
func Lolos(teks string) bool {
	return utf8.RuneCountInString(strings.TrimSpace(teks)) > MinChar
}

// Kandidat memilih teks yang akan dikirim ke mesin deteksi, urut tetap:
// abstrak EN (bila lolos), abstrak ID (bila lolos), lalu judul — judul ikut
// HANYA bila nol abstrak terbentuk (aturan N14: "gagal/pendek → judul";
// kasus edge "kedua abstrak lolos tapi detect keduanya gagal" praktis nol
// karena teks >50 char non-kosong tak memicu exception — terdokumentasi di
// FillLanguageDetected).
func Kandidat(en, id, judul string) []string {
	var out []string
	if Lolos(en) {
		out = append(out, en)
	}
	if Lolos(id) {
		out = append(out, id)
	}
	if len(out) == 0 && Lolos(judul) {
		out = append(out, judul)
	}
	return out
}

// Combine menyatukan label hasil deteksi per aturan N14 (spek butir 3):
//
//	kedua abstrak terdeteksi → {en,id} = mixed; sama = nilai itu; selainnya other;
//	hanya satu abstrak    → nilai itu (di luar en/id → other);
//	nol abstrak valid     → judul (di luar en/id → other);
//	benar-benar gagal     → unknown.
//
// Slot dengan Ada=false (teks <50/absen) atau Label="" (detect exception)
// gugur dari perhitungan.
func Combine(en, id, judul Slot) string {
	var labs []string
	if en.Ada && en.Label != "" {
		labs = append(labs, en.Label)
	}
	if id.Ada && id.Label != "" {
		labs = append(labs, id.Label)
	}
	if len(labs) == 0 && judul.Ada && judul.Label != "" {
		labs = append(labs, judul.Label)
	}
	switch len(labs) {
	case 0:
		return "unknown"
	case 1:
		return norm(labs[0])
	}
	a, b := labs[0], labs[1]
	if (a == "en" && b == "id") || (a == "id" && b == "en") {
		return "mixed"
	}
	if a == b {
		return norm(a)
	}
	return "other"
}

// norm = hanya en/id yang sah sebagai label tunggal; lainnya → other.
func norm(l string) string {
	if l == "en" || l == "id" {
		return l
	}
	return "other"
}

// TeksBatch = satu baris input batch deteksi (k = indeks urut teks).
type TeksBatch struct {
	K int    `json:"k"`
	T string `json:"t"`
}

// HasilBatch = satu baris output batch (L = ""; bila deteksi per-teks gagal).
type HasilBatch struct {
	K int    `json:"k"`
	L string `json:"l"`
}

// Deteksi menjalankan CLI langdetect SATU KALI utk seluruh batch (pola
// runSolver hybrid.go: file sementara stdin/stdout — hindari deadlock pipe).
// Return label per teks sesuai urut; "" = deteksi gagal utk teks itu (bukan
// error global). Error = mesin mati (python/script tak ada, exit≠0, I/O,
// kontrak output rusak) — pemanggil memutuskan, jangan menulis unknown
// massal diam-diam.
func Deteksi(ctx context.Context, python, script string, teks []string) ([]string, error) {
	if len(teks) == 0 {
		return nil, nil
	}
	in, err := os.CreateTemp("", "langdet-in-*.jsonl")
	if err != nil {
		return nil, fmt.Errorf("buat file input batch: %w", err)
	}
	defer os.Remove(in.Name())
	enc := json.NewEncoder(in)
	for i, t := range teks {
		if err := enc.Encode(TeksBatch{K: i, T: t}); err != nil {
			in.Close()
			return nil, fmt.Errorf("tulis input batch: %w", err)
		}
	}
	if err := in.Close(); err != nil {
		return nil, fmt.Errorf("tutup input batch: %w", err)
	}
	out, err := os.CreateTemp("", "langdet-out-*.jsonl")
	if err != nil {
		return nil, fmt.Errorf("buat file output batch: %w", err)
	}
	defer os.Remove(out.Name())

	fIn, err := os.Open(in.Name())
	if err != nil {
		return nil, fmt.Errorf("buka input batch: %w", err)
	}
	defer fIn.Close()

	cmd := exec.CommandContext(ctx, python, script)
	cmd.Stdin = fIn
	cmd.Stdout = out
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if runErr := cmd.Run(); runErr != nil {
		out.Close()
		return nil, fmt.Errorf("jalankan %s %s: %w (stderr: %s)",
			python, script, runErr, truncS(errb.String(), 300))
	}
	if err := out.Close(); err != nil {
		return nil, fmt.Errorf("tutup output batch: %w", err)
	}

	fOut, err := os.Open(out.Name())
	if err != nil {
		return nil, fmt.Errorf("buka output batch: %w", err)
	}
	defer fOut.Close()
	labels := make([]string, len(teks))
	lihat := make([]bool, len(teks))
	dec := json.NewDecoder(fOut)
	for {
		var h HasilBatch
		if err := dec.Decode(&h); err != nil {
			if err.Error() == "EOF" {
				break
			}
			return nil, fmt.Errorf("parse output batch: %w", err)
		}
		if h.K < 0 || h.K >= len(teks) {
			return nil, fmt.Errorf("output batch: indeks %d di luar rentang 0..%d", h.K, len(teks)-1)
		}
		labels[h.K] = h.L
		lihat[h.K] = true
	}
	for i, ok := range lihat {
		if !ok {
			return nil, fmt.Errorf("output batch: baris ke-%d tak dikembalikan (kontrak rusak)", i)
		}
	}
	return labels, nil
}

func truncS(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
