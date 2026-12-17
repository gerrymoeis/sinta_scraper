package storage

// ==== refetch.go — E3 (spec enrichment §E3 — 17 Des 2026) ====
//
// Tabel TERPISAH crossref_works_raw (keputusan user 17 Des 2026): bahan
// re-fetch works/{doi} — jangan menumpuk di raw_crossref supaya hasil
// verifikasi E1/E2 (re-parse raw lama) tetap STABIL walau data baru masuk.
// Tabel ini sekaligus: penanda resume (200/404 = selesai, sisanya diulang) +
// rincian GET jujur (verif E3b) + bahan re-parse OFFLINE untuk E4.
//
// articles.funding (kolom, addIncColumns): JSON ringkas funder[] — keputusan
// format: JSON array [{"name","doi","award"}] (dicatat di commit E3).
// Nol-timpa KETAT: sekali terisi tak pernah berubah (guard WHERE kosong).

import (
	"database/sql"
	"fmt"
	"time"
)

// SaveCrossrefWorksRaw = upsert 1 baris hasil fetch works/{doi} (kunci doi =
// PK → TERBARU menang; resume: status 200/404 = selesai, lainnya diulang).
// body (gzip+base64) hanya disimpan utk 200 — 404/error = jujur tanpa body;
// errMsg = pesan error jaringan (NULL bila sukses/404).
func (s *Store) SaveCrossrefWorksRaw(doi string, httpStatus int, body []byte, errMsg string, now time.Time) error {
	enc := ""
	if httpStatus == 200 && len(body) > 0 {
		e, err := gzipB64(body)
		if err != nil {
			return fmt.Errorf("gzip body %s: %w", doi, err)
		}
		enc = e
	}
	_, err := s.db.Exec(`INSERT INTO crossref_works_raw
		(doi, http_status, body_gzip, err, fetched_at)
		VALUES (?, ?, NULLIF(?, ''), NULLIF(?, ''), ?)
		ON CONFLICT(doi) DO UPDATE SET
			http_status = excluded.http_status,
			body_gzip   = excluded.body_gzip,
			err         = excluded.err,
			fetched_at  = excluded.fetched_at`,
		doi, httpStatus, enc, errMsg, now.UTC().Format(time.RFC3339Nano))
	return err
}

// RefetchPending = DOI yang BELUM selesai: belum ada baris ATAU baris
// terakhir statusnya bukan 200/404 (error jaringan → diulang; 404 permanen
// → skip; 200 → skip). Urut deterministik (run ulang = urutan sama).
func (s *Store) RefetchPending() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT LOWER(TRIM(doi)) FROM articles
		WHERE COALESCE(doi, '') <> ''
		  AND LOWER(TRIM(doi)) NOT IN (
		  	SELECT doi FROM crossref_works_raw WHERE http_status IN (200, 404))
		ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateFundingByDOI = tulis funding utk SEMUA artikel ber-DOI tsb —
// NOL-TIMPA KETAT: hanya baris yang masih NULL/kosong (sekali terisi final;
// koreksi manual = urusan terpisah). "" → NULL (jujur). Return = baris
// benar-benar terisi baru (0 = sudah terisi / tanpa artikel / "").
func (s *Store) UpdateFundingByDOI(doi, funding string) (int64, error) {
	res, err := s.db.Exec(`UPDATE articles
		SET funding = NULLIF(?, '')
		WHERE LOWER(TRIM(doi)) = ?
		  AND (funding IS NULL OR funding = '')`,
		funding, doi)
	if err != nil {
		return 0, fmt.Errorf("funding %s: %w", doi, err)
	}
	return res.RowsAffected()
}

// ArticleFunding = baca kolom funding 1 artikel (NULL → "" jujur) — test +
// verifikasi sampel 15 pasca-run.
func (s *Store) ArticleFunding(journalID int64, recordID string) (string, error) {
	var v sql.NullString
	if err := s.db.QueryRow(
		`SELECT funding FROM articles WHERE journal_id = ? AND record_id = ?`,
		journalID, recordID,
	).Scan(&v); err != nil {
		return "", err
	}
	return v.String, nil
}
