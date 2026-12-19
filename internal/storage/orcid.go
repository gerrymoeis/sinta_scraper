package storage

// ==== orcid.go — O1 (spec enrichment §1(b) — approve user 19 Des 2026) ====
//
// Isi article_authors.orcid FILL-IF-EMPTY dari author[] Crossref (bahan E3,
// crossref_works_raw — OFFLINE, NOL GET; D97: raw = bahan). Matching = OPSI B
// (keputusan user 19 Des 2026): whole-group semantik S2 (jumlah baris ≡
// metaNames · urut pos ≡ urut nama · trim+EqualFold) DENGAN ekstensi format
// koma deterministik: nama OAI "Family, Given" dicoba juga sebagai "Given
// Family" (HANYA bila tepat 1 koma dgn kedua bagian non-kosong).
//
// BUKAN menebak urutan: pairing tetap kunci NAMA dalam grup utuh (urutan
// wajib cocok juga). HANYA kolom orcid — affiliation DI LUAR cakupan
// keputusan (tak disentuh). Idempoten: nilai lama tak pernah ditimpa.

import (
	"fmt"
	"strings"
)

// normNamaKoma = "Family, Given" → "Given Family" — format sitasi OAI vs
// Crossref, deterministik (bukan tebakan identitas). Selain tepat 1 koma
// dgn kedua bagian non-kosong → nama dikembalikan apa adanya (dipakai
// pembanding mentah juga — lihat namaCocok).
func normNamaKoma(s string) string {
	s = strings.TrimSpace(s)
	if strings.Count(s, ",") != 1 {
		return s
	}
	fam, giv, _ := strings.Cut(s, ",")
	fam, giv = strings.TrimSpace(fam), strings.TrimSpace(giv)
	if fam == "" || giv == "" {
		return s
	}
	return giv + " " + fam
}

// namaCocok = EqualFold persis ATAU cocok setelah normalisasi koma (sisi
// nama DB saja — nama meta Crossref selalu "Given Family" dari crAuthorMeta).
func namaCocok(db, meta string) bool {
	meta = strings.TrimSpace(meta)
	if strings.EqualFold(strings.TrimSpace(db), meta) {
		return true
	}
	return strings.EqualFold(normNamaKoma(db), meta)
}

// UpdateAuthorOrcids = isi orcid KOSONG per pos pada grup source yg MATCH
// penuh (opsi B). Return = (jumlah baris BARU terisi, adaGrupCocok, error).
//
// Aturan (semantik S2 dijaga utuh):
//  1. metaNames & orcids WAJIB sejajar (len sama, non-kosong) — selain itu
//     skip jujur (tak nebak urutan);
//  2. per source: jumlah baris ≡ len(metaNames) DAN urut pos ≡ urut nama
//     (namaCocok — mentah atau norm koma) → grup layak; selain itu lewati;
//  3. isi = COALESCE-style fill-if-empty: HANYA baris dgn orcid kosong/NULL;
//     nilai lama tak pernah ditimpa; sumber "" utk 1 pos → pos dilewati.
func (s *Store) UpdateAuthorOrcids(journalID int64, recordID string,
	metaNames, orcids []string) (isi int64, cocok bool, err error) {
	if len(metaNames) == 0 || len(metaNames) != len(orcids) {
		return 0, false, nil // meta tak utuh → skip jujur (tak nebak urutan)
	}
	rows, err := s.db.Query(`
		SELECT source, pos, name FROM article_authors
		WHERE journal_id = ? AND record_id = ? ORDER BY source, pos`,
		journalID, recordID)
	if err != nil {
		return 0, false, fmt.Errorf("article_authors: baca j%d %s: %w",
			journalID, recordID, err)
	}
	type baris struct {
		source string
		pos    int
		name   string
	}
	perSource := map[string][]baris{}
	sumber := []string{} // urut kemunculan (determinisme)
	for rows.Next() {
		var b baris
		if err := rows.Scan(&b.source, &b.pos, &b.name); err != nil {
			rows.Close()
			return 0, false, fmt.Errorf("article_authors: scan j%d %s: %w",
				journalID, recordID, err)
		}
		if _, ada := perSource[b.source]; !ada {
			sumber = append(sumber, b.source)
		}
		perSource[b.source] = append(perSource[b.source], b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("article_authors: iter j%d %s: %w",
			journalID, recordID, err)
	}

	for _, src := range sumber {
		list := perSource[src]
		if len(list) != len(metaNames) {
			continue // jumlah beda → urutan tak bisa dipastikan
		}
		match := true
		for i, b := range list {
			if !namaCocok(b.name, metaNames[i]) {
				match = false
				break
			}
		}
		if !match {
			continue // nama tak cocok → grup dilewati (jujur, bukan salah isi)
		}
		cocok = true
		for i, b := range list {
			v := strings.TrimSpace(orcids[i])
			if v == "" {
				continue // sumber tanpa orcid utk pos ini → jujur dilewati
			}
			res, err := s.db.Exec(`
				UPDATE article_authors SET orcid = ?
				WHERE journal_id = ? AND record_id = ? AND source = ? AND pos = ?
				  AND COALESCE(orcid, '') = ''`,
				v, journalID, recordID, b.source, b.pos)
			if err != nil {
				return isi, cocok, fmt.Errorf(
					"article_authors: isi orcid j%d %s pos %d: %w",
					journalID, recordID, b.pos, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return isi, cocok, fmt.Errorf(
					"article_authors: rows j%d %s: %w", journalID, recordID, err)
			}
			isi += n // hanya baris KOSONG yg ter-hit (fill-if-empty jujur)
		}
	}
	return isi, cocok, nil
}
