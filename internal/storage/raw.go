package storage

// ==== raw.go — tabel staging raw_* (S5, spesifikasi v2.1 §S5) ====
//
// Jaring pengaman D97: body mentah SEBELUM diparse disimpan per record →
// gagal parse / ada bug parser → re-parse dari raw TANPA re-scrape.
//
// Kunci KOMPOSIT (journal_id, record_id, fetched_at) = APPEND-ONLY (keputusan
// user A, 15 Des 2026): rerun menambah baris riwayat, tak pernah menimpa —
// dua route Crossref (works field-penuh vs volume select-tipis) utk jurnal+
// DOI sama tidak saling menghapus. Konsumen re-parse = baris TERBARU per
// record_id (SELECT urut fetched_at → entri terakhir).
//
// body = gzip+base64 (opsi spek "teks atau gzip+base64") → skala run penuh
// (puluhan ribu record × KB) tetap wajar di disk; decode = byte-identik.
// Sengaja TANPA FK ke journals: staging = jaring pengaman — baris mentah
// boleh tersimpan walau tulis jurnal gagal (tak ikut rapuh).

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io"
	"time"
)

// RawEntry = 1 record mentah utk disimpan (kunci + byte asli respons).
type RawEntry struct {
	RecordID string
	Body     []byte
}

// RawRow = baris baca dari raw_* (body sudah di-decode gzip+base64).
type RawRow struct {
	RecordID  string
	FetchedAt string // RFC3339Nano UTC — urut leksikografis = kronologis
	Body      []byte
}

// gzipB64 = encode body mentah → kolom TEXT (gzip dulu, lalu base64).
func gzipB64(b []byte) (string, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write(b); err != nil {
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// ungzipB64 = decode kolom → byte mentah. Gagal = error jujur (re-parse butuh
// byte PERSIS — decode parsial dari data rusak = salah penuh, bukan bahan).
func ungzipB64(s string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("base64: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("gzip header: %w", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("gzip decode: %w", err)
	}
	return out, nil
}

// saveRaw = INSERT append-only ke tabel staging. `table` HANYA dari konstanta
// internal (tiga fungsi publik di bawah — bukan input pengguna). Satu
// transaksi per batch: gagal di tengah → rollback → nol baris (return 0 jujur,
// err membawa penyebab). Caller mencatat kegagalan lalu fetch TETAP jalan —
// jaring pengaman tak boleh menggugurkan data primer.
func (s *Store) saveRaw(table string, journalID int64, ents []RawEntry, now time.Time) (int, error) {
	if len(ents) == 0 {
		return 0, nil
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() // no-op setelah commit sukses
	stmt, err := tx.Prepare(`INSERT INTO ` + table +
		` (journal_id, record_id, fetched_at, body) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, e := range ents {
		enc, err := gzipB64(e.Body)
		if err != nil {
			return 0, fmt.Errorf("%s j%d %s: gzip: %w", table, journalID, e.RecordID, err)
		}
		if _, err := stmt.Exec(journalID, e.RecordID, ts, enc); err != nil {
			return 0, fmt.Errorf("%s j%d %s: %w", table, journalID, e.RecordID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ents), nil
}

// SaveRawOAI = simpan batch record OAI (record_id = identifier header).
func (s *Store) SaveRawOAI(journalID int64, ents []RawEntry, now time.Time) (int, error) {
	return s.saveRaw("raw_oai", journalID, ents, now)
}

// SaveRawCrossref = simpan batch item Crossref (record_id = doi|url|reqURL#idx).
func (s *Store) SaveRawCrossref(journalID int64, ents []RawEntry, now time.Time) (int, error) {
	return s.saveRaw("raw_crossref", journalID, ents, now)
}

// SaveRawTOC = simpan 1 halaman TOC issue (record_id = URL issue).
func (s *Store) SaveRawTOC(journalID int64, issueURL string, body []byte, now time.Time) (int, error) {
	return s.saveRaw("raw_toc", journalID, []RawEntry{{RecordID: issueURL, Body: body}}, now)
}

// rawRows = baca semua baris staging per jurnal — urut (record_id, fetched_at)
// → riwayat per record berurutan; konsumen re-parse mengambil yang TERBARU.
func (s *Store) rawRows(table string, journalID int64) ([]RawRow, error) {
	rows, err := s.db.Query(`SELECT record_id, fetched_at, body FROM `+table+
		` WHERE journal_id = ? ORDER BY record_id, fetched_at`, journalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RawRow{}
	for rows.Next() {
		var r RawRow
		var enc string
		if err := rows.Scan(&r.RecordID, &r.FetchedAt, &enc); err != nil {
			return nil, err
		}
		body, err := ungzipB64(enc)
		if err != nil {
			return nil, fmt.Errorf("%s j%d %s (%s): %w",
				table, journalID, r.RecordID, r.FetchedAt, err)
		}
		r.Body = body
		out = append(out, r)
	}
	return out, rows.Err()
}

// RawOAI / RawCrossref / RawTOC = pembaca per tabel (test + konsumen freeze v2).
func (s *Store) RawOAI(journalID int64) ([]RawRow, error) {
	return s.rawRows("raw_oai", journalID)
}

func (s *Store) RawCrossref(journalID int64) ([]RawRow, error) {
	return s.rawRows("raw_crossref", journalID)
}

func (s *Store) RawTOC(journalID int64) ([]RawRow, error) {
	return s.rawRows("raw_toc", journalID)
}
