package storage

// ==== refs.go — E4 (spec enrichment §E4 — 17 Des 2026) ====
//
// Tabel baru article_references: daftar rujukan per artikel (kolom sesuai
// spek + source = provenance per baris). Bahan E4 = re-parse OFFLINE
// crossref_works_raw (hasil fetch E3 — TANPA GET kedua, D97) dulu; fallback
// OpenAlex menyusul (keputusan skala ditanyakan dgn fakta).
//
// Idempoten (spek E4.3): TUTUP baris lama per artikel sebelum tulis ulang
// dalam SATU transaksi → run ulang = jumlah identik, tak pernah menggandakan.

import (
	"database/sql"
	"fmt"
)

// Provenance per baris (spek E4.2 — wajib dicatat).
const (
	SourceCrossref = "crossref"
	SourceOpenAlex = "openalex"
)

// RefRow = 1 baris rujukan (kolom spek E4). "" = NULL jujur (sumber tak
// punya field itu — bukan string kosong).
type RefRow struct {
	RefIndex     int64
	Unstructured string
	DOI          string
	Author       string
	Year         string
	Title        string
}

// ReplaceArticleRefs = TUTUP semua baris lama (jid,rid) → tulis ulang daftar
// dalam SATU transaksi (rollback bila gagal di tengah → baris lama utuh).
// source = provenance per baris. Return = baris ditulis (0 = tutup saja).
func (s *Store) ReplaceArticleRefs(journalID int64, recordID, source string, refs []RefRow) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() // no-op setelah commit sukses
	if _, err := tx.Exec(`DELETE FROM article_references
		WHERE journal_id = ? AND record_id = ?`, journalID, recordID); err != nil {
		return 0, fmt.Errorf("tutup lama j%d %s: %w", journalID, recordID, err)
	}
	stmt, err := tx.Prepare(`INSERT INTO article_references
		(journal_id, record_id, ref_index, unstructured, doi, author, year, title, source)
		VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, r := range refs {
		if _, err := stmt.Exec(journalID, recordID, r.RefIndex,
			r.Unstructured, r.DOI, r.Author, r.Year, r.Title, source); err != nil {
			return 0, fmt.Errorf("insert ref j%d %s #%d: %w",
				journalID, recordID, r.RefIndex, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(refs)), nil
}

// ArticleRefs = baca daftar rujukan 1 artikel (urut ref_index) — test +
// verifikasi 10 sampel pasca-run.
func (s *Store) ArticleRefs(journalID int64, recordID string) ([]RefRow, error) {
	rows, err := s.db.Query(`SELECT ref_index, COALESCE(unstructured,''),
		COALESCE(doi,''), COALESCE(author,''), COALESCE(year,''), COALESCE(title,'')
		FROM article_references
		WHERE journal_id = ? AND record_id = ? ORDER BY ref_index`,
		journalID, recordID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RefRow{}
	for rows.Next() {
		var r RefRow
		if err := rows.Scan(&r.RefIndex, &r.Unstructured, &r.DOI,
			&r.Author, &r.Year, &r.Title); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ScanCrossrefWorksRaw = streaming baca baris crossref_works_raw (urut doi).
// Body ter-decode PER BARIS utk status 200 (gzip+base64); status lain → body
// nil (jujur: memang tak ada body). Decode gagal → dilewati & dihitung.
// Dipakai E4: re-parse reference[] OFFLINE (TANPA GET).
func (s *Store) ScanCrossrefWorksRaw(fn func(doi string, httpStatus int, body []byte) error) (decodeGagal int, err error) {
	rows, err := s.db.Query(`SELECT doi, http_status, body_gzip
		FROM crossref_works_raw ORDER BY doi`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var doi string
		var status int
		var enc sql.NullString
		if err := rows.Scan(&doi, &status, &enc); err != nil {
			return decodeGagal, err
		}
		var body []byte
		if status == 200 && enc.Valid && enc.String != "" {
			b, derr := ungzipB64(enc.String)
			if derr != nil {
				decodeGagal++
				continue // dilewati jujur — tercatat di report
			}
			body = b
		}
		if err := fn(doi, status, body); err != nil {
			return decodeGagal, err
		}
	}
	return decodeGagal, rows.Err()
}

// ArtikelRef = pasangan (jurnal, record) pemilik DOI — bahan E4.
type ArtikelRef struct {
	JournalID int64
	RecordID  string
}

// ArtikelByDOI = pemilik 1 DOI — gantungkan hasil parse ke artikelnya.
// DOI unik di korpus (fakta probe 17 Des: 0 kembar) TAPI kode tak
// asumsikan: multi-baris = replace tiap artikel pemilik.
func (s *Store) ArtikelByDOI(doi string) ([]ArtikelRef, error) {
	rows, err := s.db.Query(`SELECT journal_id, record_id FROM articles
		WHERE COALESCE(doi, '') <> '' AND LOWER(TRIM(doi)) = ?`, doi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArtikelRef{}
	for rows.Next() {
		var a ArtikelRef
		if err := rows.Scan(&a.JournalID, &a.RecordID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
