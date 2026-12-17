package storage

// ==== enrich.go — stage enrich E1/E2 (spec enrichment §E1 — 17 Des 2026) ====
//
// Enrichment menambah KOLOM, bukan baris (38.872 artikel tetap — verifikasi
// akhir spek §2.4). Bahan = re-parse raw_* OFFLINE (D97: tanpa GET) +
// kolom via addIncColumns (pola ALTER idempoten — db lama & db baru sama).
//
// E1: articles.published_date (tanggal terbit, prioritas Crossref
// published-print→online→published→issued) + articles.deposited_date
// (created.date-time = tanggal DEPOSIT — bukan received_date: tanggal
// terima redaksi TIDAK ADA di Crossref/OAI, fakta probe 17 Des 2026).

import (
	"database/sql"
	"fmt"
)

// ArticleDateUpdate = 1 baris update 2 kolom tanggal E1. "" = NULL (jujur —
// sumber tak punya nilai, bukan string kosong).
type ArticleDateUpdate struct {
	JournalID int64
	RecordID  string
	Published string
	Deposited string
}

// UpdateArticleDates = tulis batch 2 kolom per (journal_id, record_id) —
// kunci UNIQUE articles → pasti 1 baris per entri. Satu transaksi per batch:
// gagal di tengah → rollback (nol baris jujur). Idempoten: rerun nilai sama.
func (s *Store) UpdateArticleDates(up []ArticleDateUpdate) (int64, error) {
	if len(up) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() // no-op setelah commit sukses
	stmt, err := tx.Prepare(`UPDATE articles
		SET published_date = ?, deposited_date = ?
		WHERE journal_id = ? AND record_id = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var total int64
	for _, u := range up {
		res, err := stmt.Exec(nullKosong(u.Published), nullKosong(u.Deposited),
			u.JournalID, u.RecordID)
		if err != nil {
			return 0, fmt.Errorf("articles j%d %s: %w", u.JournalID, u.RecordID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		total += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

// ArticleTanggal = baca 2 kolom enrich utk 1 artikel (NULL → "" jujur) —
// pemakaian: test paket corpus + verifikasi sampel pasca-run.
func (s *Store) ArticleTanggal(journalID int64, recordID string) (published, deposited string, err error) {
	var pub, dep sql.NullString
	if err := s.db.QueryRow(
		`SELECT published_date, deposited_date FROM articles
		 WHERE journal_id = ? AND record_id = ?`, journalID, recordID,
	).Scan(&pub, &dep); err != nil {
		return "", "", err
	}
	return pub.String, dep.String, nil
}

// ==== E2 (spec enrichment §E2 — 17 Des 2026): pdf_url ==== //

// ArticlePDFUpdate = 1 baris update kolom E2 (pdf_url). "" = NULL (jujur —
// sumber tak punya PDF, bukan string kosong).
type ArticlePDFUpdate struct {
	JournalID int64
	RecordID  string
	PDFURL    string
}

// UpdateArticlePDFs = tulis batch pdf_url per (journal_id, record_id) —
// pola UpdateArticleDates: satu transaksi per batch, kunci UNIQUE → 1 baris
// per entri, "" → NULL, idempoten rerun. article_url TIDAK disentuh
// (spek §E2.2 — UPDATE hanya menyebut pdf_url).
func (s *Store) UpdateArticlePDFs(up []ArticlePDFUpdate) (int64, error) {
	if len(up) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() // no-op setelah commit sukses
	stmt, err := tx.Prepare(`UPDATE articles SET pdf_url = ?
		WHERE journal_id = ? AND record_id = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var total int64
	for _, u := range up {
		res, err := stmt.Exec(nullKosong(u.PDFURL), u.JournalID, u.RecordID)
		if err != nil {
			return 0, fmt.Errorf("articles j%d %s: %w", u.JournalID, u.RecordID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		total += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

// ArticlePdfURL = baca kolom pdf_url 1 artikel (NULL → "" jujur) — pemakaian:
// test paket corpus + verifikasi sampel pasca-run.
func (s *Store) ArticlePdfURL(journalID int64, recordID string) (string, error) {
	var v sql.NullString
	if err := s.db.QueryRow(
		`SELECT pdf_url FROM articles WHERE journal_id = ? AND record_id = ?`,
		journalID, recordID,
	).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}

// ScanRawOAI = streaming baca SEMUA baris raw_oai (semua jurnal; urut
// journal_id, record_id, fetched_at → riwayat per record kronologis).
// Pola ScanRawCrossref: body ter-decode gzip+base64 PER BARIS; decode gagal
// → dilewati & dihitung (jujur), error I/O query tetap error.
func (s *Store) ScanRawOAI(fn func(journalID int64, recordID, fetchedAt string, body []byte) error) (decodeGagal int, err error) {
	rows, err := s.db.Query(`SELECT journal_id, record_id, fetched_at, body
		FROM raw_oai ORDER BY journal_id, record_id, fetched_at`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid int64
		var rid, ts, enc string
		if err := rows.Scan(&jid, &rid, &ts, &enc); err != nil {
			return decodeGagal, err
		}
		body, derr := ungzipB64(enc)
		if derr != nil {
			decodeGagal++
			continue // dilewati jujur — tercatat di report
		}
		if err := fn(jid, rid, ts, body); err != nil {
			return decodeGagal, err
		}
	}
	return decodeGagal, rows.Err()
}

// EnrichTarget = baris artikel utk stage enrich (E1 tanggal · E2 pdf).
// Volume/Issue pakai NullInt64: SQL NULL ≠ 0 — grup route select butuh
// pembedaan jujur (0 bisa angka asli, NULL = gagal parse citation).
type EnrichTarget struct {
	ID        int64
	JournalID int64
	RecordID  string
	DOI       string // "" = null
	VolumeNo  sql.NullInt64
	IssueNo   sql.NullInt64
}

// EnrichTargets = SEMUA baris articles (id, kunci unik, doi, vol/iss) —
// satu query (bukan N+1 per jurnal) karena stage enrich butuh seluruh korpus.
func (s *Store) EnrichTargets() ([]EnrichTarget, error) {
	rows, err := s.db.Query(`SELECT id, journal_id, record_id,
		COALESCE(doi, ''), volume_no, issue_no FROM articles`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EnrichTarget{}
	for rows.Next() {
		var e EnrichTarget
		if err := rows.Scan(&e.ID, &e.JournalID, &e.RecordID, &e.DOI,
			&e.VolumeNo, &e.IssueNo); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ScanRawCrossref = streaming baca SEMUA baris raw_crossref (semua jurnal;
// urut journal_id, record_id, fetched_at → riwayat per record kronologis).
// Body ter-decode gzip+base64 PER BARIS (streaming — bukan load semua:
// 208 rb baris ≈ 1 GiB terdecode bila dikejar ke memori sekaligus).
// Decode gagal → baris DILEWATI & dihitung (return decodeGagal) tanpa
// menggugurkan scan — kegagalan I/O query tetap error (jujur dua-duanya).
func (s *Store) ScanRawCrossref(fn func(journalID int64, recordID, fetchedAt string, body []byte) error) (decodeGagal int, err error) {
	rows, err := s.db.Query(`SELECT journal_id, record_id, fetched_at, body
		FROM raw_crossref ORDER BY journal_id, record_id, fetched_at`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var jid int64
		var rid, ts, enc string
		if err := rows.Scan(&jid, &rid, &ts, &enc); err != nil {
			return decodeGagal, err
		}
		body, derr := ungzipB64(enc)
		if derr != nil {
			decodeGagal++
			continue // dilewati jujur — tercatat di report, bukan sunyi
		}
		if err := fn(jid, rid, ts, body); err != nil {
			return decodeGagal, err
		}
	}
	return decodeGagal, rows.Err()
}
