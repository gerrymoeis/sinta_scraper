package storage

// ==== pages.go — incremental P2-10/12 (opsi A, approve user 12 Des 2026) ====
//
// Kolom page_first/page_last (articles) + affiliation (article_authors)
// sudah ada via migrasi addIncColumns; file ini = TULIS & BACA.
//
// Prinsip (skala #1 Validitas):
//   - SEMUA tulis COALESCE = NOL TIMPA — data lama tak pernah tertimpa;
//   - afiliasi TAK PERNAH ditebak: meta landing hanya membawa urutan nama
//     halaman → baris diisi BILA urut name source ≡ urut nama halaman
//     (trim + EqualFold); jumlah institution ≠ jumlah nama = SKIP jujur;
//   - isi INCREMENTAL: sumber = meta dari GET landing yang memang terjadi
//     (nol GET massal — re-fetch ditolak approve12 Des).

import (
	"database/sql"
	"fmt"
	"strings"
)

// UpdateArticlePages = isi halaman artikel bila kolom masih NULL (COALESCE
// per kolom — nol timpa; argumen "" → NULL via nilIfEmpty: jujur, bukan
// string kosong). Return baris kena WHERE (bukan bukti berubah — caller
// memakai nilai untuk log/verifikasi).
func (s *Store) UpdateArticlePages(id int64, first, last string) (int64, error) {
	res, err := s.db.Exec(`
		UPDATE articles
		SET page_first = COALESCE(page_first, ?), page_last = COALESCE(page_last, ?)
		WHERE id = ?`,
		nilIfEmpty(first), nilIfEmpty(last), id)
	if err != nil {
		return 0, fmt.Errorf("articles: update halaman id %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("articles: update halaman id %d rows: %w", id, err)
	}
	return n, nil
}

// UpdateAuthorAffiliations = isi afiliasi penulis per pos TANPA menebak
// urutan. Syarat (semua wajib — #1):
//  1. len(metaNames) == len(insts) — meta berpasangan (institution yang
//     tak dicetak utk sebagian penulis → seluruh artikel SKIP);
//  2. tiap source di tabel diverifikasi: urutan name (sort by pos) ≡ urut
//     nama halaman (trim + EqualFold per baris) — COCOK → isi affiliation
//     per pos (COALESCE nol timpa);
//  3. nol sumber cocok / nol baris → SKIP (return 0, bukan error — jujur:
//     memang tak ada dasar memasangkan).
//
// S2 (spec v2.1 — kontrak 14 Des 2026): param ke-4 orcids — kolom orcid
// diisi per pos yg sama, COALESCE nol timpa (isi lama menang), HANYA bila
// len(orcids) == len(metaNames); pemanggil lama OJS (citation_author_
// institution tanpa orcid) pass nil → orcid TAK DISENTUH (nol perubahan
// perilaku P2-10/12). "" → NULL via nilIfEmpty (jujur — bukan "" di DB).
//
// Return = jumlah baris terisi.
func (s *Store) UpdateAuthorAffiliations(articleID int64, metaNames, insts, orcids []string) (int64, error) {
	if len(metaNames) == 0 || len(metaNames) != len(insts) {
		return 0, nil // meta tak utuh → skip jujur (tak nebak urutan)
	}
	if len(orcids) != len(metaNames) {
		orcids = nil // orcid tak sejajar → lepas (jujur: aff tetap, orcid nol)
	}
	var jid int64
	var rec string
	if err := s.db.QueryRow(
		`SELECT journal_id, record_id FROM articles WHERE id = ?`, articleID,
	).Scan(&jid, &rec); err != nil {
		if err == sql.ErrNoRows {
			return 0, nil // id tak ada → skip (jujur)
		}
		return 0, fmt.Errorf("articles: cari identitas id %d: %w", articleID, err)
	}

	rows, err := s.db.Query(`
		SELECT source, pos, name FROM article_authors
		WHERE journal_id = ? AND record_id = ? ORDER BY source, pos`, jid, rec)
	if err != nil {
		return 0, fmt.Errorf("article_authors: baca id %d: %w", articleID, err)
	}
	type baris struct {
		source string
		pos    int
		name   string
	}
	perSource := map[string][]baris{}
	sumber := []string{} // urut kemunculan (determinisme log/kandidat)
	for rows.Next() {
		var b baris
		if err := rows.Scan(&b.source, &b.pos, &b.name); err != nil {
			rows.Close()
			return 0, fmt.Errorf("article_authors: scan id %d: %w", articleID, err)
		}
		if _, ada := perSource[b.source]; !ada {
			sumber = append(sumber, b.source)
		}
		perSource[b.source] = append(perSource[b.source], b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("article_authors: iter id %d: %w", articleID, err)
	}

	var total int64
	for _, src := range sumber {
		list := perSource[src]
		if len(list) != len(metaNames) {
			continue // jumlah beda → urutan tak bisa dipastikan
		}
		cocok := true
		for i, b := range list {
			if !strings.EqualFold(strings.TrimSpace(b.name), strings.TrimSpace(metaNames[i])) {
				cocok = false
				break
			}
		}
		if !cocok {
			continue
		}
		for i, b := range list {
			var orcid any // nil saat path OJS (orcids=nil) → COALESCE nol ubah
			if orcids != nil {
				orcid = nilIfEmpty(orcids[i])
			}
			res, err := s.db.Exec(`
				UPDATE article_authors
				SET affiliation = COALESCE(affiliation, ?), orcid = COALESCE(orcid, ?)
				WHERE journal_id = ? AND record_id = ? AND source = ? AND pos = ?`,
				nilIfEmpty(insts[i]), orcid, jid, rec, b.source, b.pos)
			if err != nil {
				return total, fmt.Errorf("article_authors: update aff id %d pos %d: %w", articleID, b.pos, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return total, fmt.Errorf("article_authors: update aff id %d rows: %w", articleID, err)
			}
			total += n
		}
	}
	return total, nil
}

// ArticlePages = baca halaman artikel (verifikasi pasca-run & test) —
// "" = NULL (jujur: belum pernah ter-GET meta).
func (s *Store) ArticlePages(journalID int64, recordID string) (first, last string, err error) {
	err = s.db.QueryRow(`
		SELECT COALESCE(page_first, ''), COALESCE(page_last, '')
		FROM articles WHERE journal_id = ? AND record_id = ?`,
		journalID, recordID).Scan(&first, &last)
	if err != nil && err != sql.ErrNoRows {
		return "", "", fmt.Errorf("articles: baca halaman j%d %s: %w", journalID, recordID, err)
	}
	if err == sql.ErrNoRows {
		return "", "", fmt.Errorf("articles: baca halaman j%d %s: baris tak ada", journalID, recordID)
	}
	return first, last, nil
}

// AuthorAffiliations = baca afiliasi per pos (urut pos; NULL → "" — jujur).
func (s *Store) AuthorAffiliations(journalID int64, recordID string) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT COALESCE(affiliation, '') FROM article_authors
		WHERE journal_id = ? AND record_id = ? ORDER BY pos`, journalID, recordID)
	if err != nil {
		return nil, fmt.Errorf("article_authors: baca aff j%d %s: %w", journalID, recordID, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var aff string
		if err := rows.Scan(&aff); err != nil {
			return nil, fmt.Errorf("article_authors: scan aff j%d %s: %w", journalID, recordID, err)
		}
		out = append(out, aff)
	}
	return out, rows.Err()
}

// AuthorOrcids = orcid penulis per pos (urut pos; NULL → "" — jujur) —
// pasangan AuthorAffiliations utk verifikasi S2 (spec v2.1).
func (s *Store) AuthorOrcids(journalID int64, recordID string) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT COALESCE(orcid, '') FROM article_authors
		WHERE journal_id = ? AND record_id = ? ORDER BY pos`, journalID, recordID)
	if err != nil {
		return nil, fmt.Errorf("article_authors: baca orcid j%d %s: %w", journalID, recordID, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return nil, fmt.Errorf("article_authors: scan orcid j%d %s: %w", journalID, recordID, err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
