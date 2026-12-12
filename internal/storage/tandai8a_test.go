package storage

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestTandaiNoAbstractMassal — eksekusi SEKALI JALAN Tahap 8A: tandai
// id hasil kategori "tanpa kandidat lolos aturan" pass-7 (st=200,
// halaman utuh, extractor fix-10A menolak = TERBUKTI tanpa abstrak).
// Env: REAL_DB + MARK_IDS (csv id). Id GAGAL/NOT FOUND TIDAK dikirim
// caller (tak terverifikasi → jangan ditandai — jujur). File sementara
// — TIDAK permanen (pola diag REAL_DB 10A).
func TestTandaiNoAbstractMassal(t *testing.T) {
	dbPath, csv := os.Getenv("REAL_DB"), os.Getenv("MARK_IDS")
	if dbPath == "" || csv == "" {
		t.Skip("REAL_DB/MARK_IDS belum diset — lewati")
	}
	var ids []int64
	for _, s := range strings.Split(csv, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("parse id %q: %v", s, err)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		t.Fatalf("MARK_IDS kosong")
	}
	// Open (write) = migrasi addIncColumns (abstract_status) di DB asli —
	// pola TestMigrasiDBAsli (terbukti aman; ALTER additive).
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	n, err := st.MarkNoAbstract(ids)
	if err != nil {
		t.Fatalf("MarkNoAbstract: %v", err)
	}
	// Verifikasi: jumlah tertanda == jumlah id unik (guard tak memotong
	// yang seharusnya lolos — semua dikirim = st=200 kosong).
	var tertanda int
	if err := st.db.QueryRow(
		`SELECT COUNT(*) FROM articles WHERE abstract_status = 'no_abstract'`,
	).Scan(&tertanda); err != nil {
		t.Fatalf("hitung tertanda: %v", err)
	}
	t.Logf("MarkNoAbstract: input=%d tertanda_run=%d total_db=%d", len(ids), n, tertanda)
	if int64(len(ids)) != n {
		t.Errorf("tertanda_run=%d ≠ input=%d — ada id yang tak lolos guard (cek: ber-abstrak/sudah bertanda/id salah)", n, len(ids))
	}
	// Sisa target A5 (post-tandai) — bahan laporan (bukan kegagalan).
	targets, err := st.AbstractBackfillTargets()
	if err != nil {
		t.Fatalf("targets: %v", err)
	}
	t.Logf("sisa target A5 post-tandai = %d (harus = GAGAL/NOT pass-7 yang tak ditandai)", len(targets))
}
