package storage

import (
	"context"
	"fmt"
	"log"
	"os"
	"sinta-scraper/internal/langdet"
)

// rencana = satu baris yang menunggu label (fill-only).
type rencana struct {
	rec                 string
	enOK, idOK, judulOK bool
}

// FillLanguageDetected = S4 (spek v2.1 §S4): isi articles.language_detected
// untuk baris yang masih kosong — FILL-ONLY IDEMPOTEN (rerun = nol tulis),
// label sumber `language` TIDAK disentuh (raw fidelity). Mesin deteksi =
// CLI langdetect Python 1.0.9 seed=0 (aturan N14) — dipanggil SATU batch
// di akhir run oleh orkestrator.
//
// Env: SINTA_PYTHON (default "python"), SINTA_LANGDET (default
// "scripts/langdetect_batch.py") — pola runSolver hybrid.go.
//
// Kejujuran error: bila mesin deteksi mati saat ADA kandidat → ERROR (bukan
// menulis unknown massal diam-diam). Nol kandidat (semua teks <50 char) →
// unknown langsung tanpa Python (aturan butir 4 — nol dependensi ekstra).
//
// Catatan edge (dokumentasi jujur): kasus "kedua abstrak >50 tapi detect
// keduanya exception" jatuh ke unknown — judul sengaja TIDAK dikirim saat
// ada abstrak (hemat #2/#3; exception utk teks >50 non-kosong praktis nol).
func (s *Store) FillLanguageDetected(ctx context.Context) (int, error) {
	rows, err := s.db.Query(`
		SELECT record_id, COALESCE(title,''), COALESCE(abstract_en,''), COALESCE(abstract_id,'')
		FROM articles
		WHERE language_detected IS NULL OR language_detected = ''`)
	if err != nil {
		return 0, fmt.Errorf("S4: baca baris kosong: %w", err)
	}
	defer rows.Close()

	type baris struct{ rec, judul, en, id string }
	var perlu []baris
	for rows.Next() {
		var b baris
		if err := rows.Scan(&b.rec, &b.judul, &b.en, &b.id); err != nil {
			return 0, fmt.Errorf("S4: scan baris: %w", err)
		}
		perlu = append(perlu, b)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("S4: iterasi baris: %w", err)
	}
	if len(perlu) == 0 {
		return 0, nil // idempoten — tak ada yang perlu diisi
	}

	// Rencana kandidat per baris + kumpulan teks utk SATU batch deteksi.
	// Pemetaan teks (Kandidat urut tetap): EN di-attach iff enOK; ID iff
	// idOK; judul iff keduanya tak ada (fallback "gagal/pendek → judul").
	var (
		plan []rencana
		teks []string
		nKos int // baris tanpa kandidat → unknown langsung tanpa Python
	)
	for _, b := range perlu {
		r := rencana{
			rec:  b.rec,
			enOK: langdet.Lolos(b.en),
			idOK: langdet.Lolos(b.id),
		}
		if !r.enOK && !r.idOK {
			r.judulOK = langdet.Lolos(b.judul)
		}
		switch {
		case r.enOK:
			teks = append(teks, b.en)
			if r.idOK {
				teks = append(teks, b.id)
			}
		case r.idOK:
			teks = append(teks, b.id)
		case r.judulOK:
			teks = append(teks, b.judul)
		default:
			nKos++
		}
		plan = append(plan, r)
	}

	// Nol kandidat di seluruh baris → unknown langsung (tak perlu Python).
	if len(teks) == 0 {
		n, err := s.tulisLanguageDetected(plan, func(rencana) string { return "unknown" })
		if err == nil && nKos > 0 {
			log.Printf("[S4] %d baris <50 char → unknown tanpa Python", nKos)
		}
		return n, err
	}

	python := os.Getenv("SINTA_PYTHON")
	if python == "" {
		python = "python"
	}
	script := os.Getenv("SINTA_LANGDET")
	if script == "" {
		script = "scripts/langdetect_batch.py"
	}
	labels, err := langdet.Deteksi(ctx, python, script, teks)
	if err != nil {
		return 0, fmt.Errorf("S4: mesin deteksi mati (nol tulis — jangan unknown diam-diam): %w", err)
	}

	// Sebar label sesuai urutan attach → Combine aturan N14.
	i := 0
	hasil := make(map[string]string, len(plan))
	for _, r := range plan {
		var lEn, lId, lJ string
		if r.enOK {
			lEn = labels[i]
			i++
		}
		if r.idOK {
			lId = labels[i]
			i++
		}
		if !r.enOK && !r.idOK && r.judulOK {
			lJ = labels[i]
			i++
		}
		hasil[r.rec] = langdet.Combine(
			langdet.Slot{Ada: r.enOK, Label: lEn},
			langdet.Slot{Ada: r.idOK, Label: lId},
			langdet.Slot{Ada: r.judulOK, Label: lJ},
		)
	}
	if i != len(labels) {
		return 0, fmt.Errorf("S4: kontrak batch tak selaras (%d/%d terpakai)", i, len(labels))
	}

	n, err := s.tulisLanguageDetected(plan, func(r rencana) string { return hasil[r.rec] })
	if err == nil && nKos > 0 {
		log.Printf("[S4] %d baris <50 char → unknown tanpa Python", nKos)
	}
	return n, err
}

// tulisLanguageDetected = UPDATE batch fill-only (tx) — hanya baris yang
// masih kosong (WHERE ganda: idempoten walau race tipis).
func (s *Store) tulisLanguageDetected(plan []rencana, label func(rencana) string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("S4: mulai tx: %w", err)
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(
		`UPDATE articles SET language_detected = ?
		 WHERE record_id = ? AND (language_detected IS NULL OR language_detected = '')`)
	if err != nil {
		return 0, fmt.Errorf("S4: siap stmt: %w", err)
	}
	defer stmt.Close()
	n := 0
	for _, r := range plan {
		res, err := stmt.Exec(label(r), r.rec)
		if err != nil {
			return 0, fmt.Errorf("S4: update %s: %w", r.rec, err)
		}
		if c, _ := res.RowsAffected(); c > 0 {
			n++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("S4: commit: %w", err)
	}
	return n, nil
}
