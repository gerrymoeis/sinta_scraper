package corpus

// ==== partition.go — R3 (doc 46 §6): partisi from/until ADAPTIF ====
//
// Masalah: server OAI tertentu non-deterministik pada rentang penuh — rantai
// resumption saling tindih (dup) dan/atau berhenti sebelum completeListSize
// tercapai → Unique < Total = defisit (bukti probe j690: 3051/4482; j3539
// 23% hilang). Jurnal SEHAT (tanpa defisit) TIDAK menyentuh file ini (0 GET
// tambahan — biaya R3 nol untuk mayoritas).
//
// Strategi (skala #1 Validitas dulu, #3/#4 menyusul):
//   1. Belum-2 dulu: coba ulang rentang penuh (window root) SEKALI — server
//      non-deterministik bisa pulih pada percobaan ulang (union menampung).
//   2. Window root masih defisit → BELAH 2 pada midpoint tanggal dengan
//      OVERLAP (leaf1.until == leaf2.from == mid — CELAH = record hilang =
//      melanggar #1; overlap = duplikat, dibuang dedupe).
//   3. Rekursi per window (defisit window → belah lagi) dengan pagu:
//      partMaxWindow window · partMaxDepth kedalaman · partMaxGet GET
//      (pagu GET menahan kasus server TAK memfilter from/until — tiap window
//      identik → pemborosan dibatasi, log jujur "pau tercapai").
//   4. Union hasil partisi ke langkah-1 (dedupe global) — union hanya
//      MENAMBAH → jaring pengaman: partisi gagal sekalipun hasil akhir tak
//      pernah lebih buruk dari tanpa R3.
//   5. Verifikasi jujur: unik akhir vs server total → LENGKAP TERBUKTI /
//      MASIH KURANG / GAGAL (log selalu menyebut status).
//
// Keputusan desain: server TAK mendukung format tanggal (badGranularity) →
// ABORT jujur (bukan hardcode rentang aman): window pertama gagal → seluruh
// partisi berhenti, langkah-1 dipertahankan. Ditolak: hardcode rentang aman
// (tebakan tanpa bukti — #1), tanpa pagu (biaya tak terbatas — #3).

import (
	"errors"
	"time"
)

const (
	// oaiPartRootFrom = batas kiri window root partisi (tahun awal OAI —
	// record sebelum 1900 mustahil; from/until opsional server: rentang
	// penuh = from=1900-01-01 sampai Now).
	oaiPartRootFrom = "1900-01-01"
	// partMaxWindow = pagu window partisi per jurnal (belah 2 sampai kedalaman
	// 6 = 127 window melebihi pagu → pagu pengendali utama).
	partMaxWindow = 64
	// partMaxDepth = pagu kedalaman belah (jaring pengaman urutan: rantai
	// kiri-tunggal 2×depth window < partMaxWindow pada depth 20).
	partMaxDepth = 20
	// partMaxGet = pagu GET partisi per jurnal — menahan kasus server yang
	// TAK memfilter from/until (window identik terus → 64 window × rantai
	// penuh = pemborosan). Jurnal normal: root+2 anak ≈ 3-7 window ≈ puluhan
	// GET jauh di bawah pagu ini.
	partMaxGet = 96
)

// oaiListURL = URL halaman-1 ListRecords. from/until hanya bila diisi →
// URL langkah-1 ("" ) PERSIS identik dengan perilaku lama (fixture mock test
// R1/R2 tetap cocok); window partisi menambah &from=&until=.
func oaiListURL(base, from, until string) string {
	u := base + "?verb=ListRecords&metadataPrefix=oai_dc"
	if from != "" {
		u += "&from=" + from
	}
	if until != "" {
		u += "&until=" + until
	}
	return u
}

// midpointDate = tanggal tengah [from, until] (format YYYY-MM-DD) utk belah-2.
// OVERLAP: kedua leaf menyertakan midpoint (leaf1=[from,mid] · leaf2=[mid,until])
// — celah tanggal = record hilang = melanggar #1; overlap = duplikat, dibuang
// dedupe (biaya nol).
// Return "" = tak bisa belah (format tanggal rusak ATAU rentang ≤ 1 hari —
// belah lagi = leaf kiri kosong/celangak) → caller berhenti, verifikasi jujur.
func midpointDate(from, until string) string {
	f, err1 := time.Parse("2006-01-02", from)
	u, err2 := time.Parse("2006-01-02", until)
	if err1 != nil || err2 != nil || !u.After(f) {
		return ""
	}
	mid := f.Add(u.Sub(f) / 2).Format("2006-01-02")
	if mid == from || mid == until {
		return "" // rentang terlalu kecil utk 2 leaf berbeda
	}
	return mid
}

// partState = keadaan rekursi partisi SATU jurnal: dedupe lintas-window
// (partSeen — overlap midpoint by design), dup internal rantai, pagu, dan
// error abort pertama (window gagal total → berhenti, bukan senyap).
type partState struct {
	seen    map[string]bool
	dup     int
	windows int
	get0    int   // rep.OAIGet saat partisi mulai (pagu GET)
	err     error // abort pertama (window error non-noRecordsMatch)
	capped  bool  // pagu window/GET tercapai → berhenti jujur
}

// partitionAdaptif = entry R3: panggil setelah langkah-1 defisit. Return
// (record baru utk union, dup internal partisi, error abort). Pemanggil
// melakukan union + verifikasi — interface kecil supaya fetchListRecords
// tetap jadi satu-satunya pemilik stats akhir.
func partitionAdaptif(cfg StageConfig, rep *StageReport, oaiBase string) ([]OAIRecord, int, error) {
	until := cfg.Now
	if until.IsZero() {
		until = time.Now() // konvensi StageConfig.Now (stage.go:170)
	}
	if cfg.Logf != nil {
		cfg.Logf("[corpus] R3 partisi: defisit terdeteksi → bagi from/until %s..%s (pagu %d window · %d GET)",
			oaiPartRootFrom, until.Format("2006-01-02"), partMaxWindow, partMaxGet)
	}
	st := &partState{
		seen: make(map[string]bool),
		get0: rep.OAIGet,
	}
	recs := partitionRentang(cfg, rep, oaiBase, oaiPartRootFrom, until.Format("2006-01-02"), 0, st)
	if cfg.Logf != nil && st.capped {
		cfg.Logf("[corpus] R3: pagu tercapai (%d window / %d GET) → berhenti (sisa window tak dikunjungi)",
			partMaxWindow, partMaxGet)
	}
	return recs, st.dup, st.err
}

// partitionRentang = rekursi satu window [from, until]:
//   - fetch window (rantai resumption sendiri, cap MaxPages) → dedupe dgn
//     partSeen (overlap antar-window = by design, tak dihitung sbg bug server);
//   - window defisit (Total>0 && Unique<Total) → belah 2 di midpoint, rekursi,
//     hasil = (out sendiri) + anak-kiri + anak-anak (out ikut: record window
//     ini boleh saja belum ada di langkah-1 — buang = risiko hilang, #1);
//   - window sehat / tak bisa belah / pagu → berhenti, return apa adanya.
//
// Error window (bukan noRecordsMatch) = abort seluruh partisi (st.err) —
// badGranularity (server tak terima tanggal) langsung ketahuan di window
// pertama tanpa membakar pagu.
func partitionRentang(cfg StageConfig, rep *StageReport, oaiBase, from, until string, depth int, st *partState) []OAIRecord {
	if st.err != nil || st.capped {
		return nil
	}
	if st.windows >= partMaxWindow || rep.OAIGet-st.get0 >= partMaxGet {
		st.capped = true
		return nil
	}
	st.windows++
	recs, wstats, _, werr := fetchWindow(cfg, rep, oaiBase, from, until)
	if werr != nil {
		if !errors.Is(werr, errOAINoRecords) {
			st.err = werr // window gagal total → abort jujur (bukan senyap)
			return nil
		}
		recs, wstats = nil, oaiStats{} // noRecordsMatch = window kosong (wajar)
	}
	out := make([]OAIRecord, 0, len(recs))
	for _, r := range recs {
		if r.Identifier != "" {
			if st.seen[r.Identifier] {
				st.dup++ // overlap antar-window (by design) — jujur tercatat
				continue
			}
			st.seen[r.Identifier] = true
		}
		out = append(out, r)
	}
	// defisit → belah 2 (overlap midpoint), asal pagu/depth/rentang mengizinkan.
	if wstats.Total > 0 && int64(wstats.Unique) < wstats.Total {
		mid := midpointDate(from, until)
		if mid != "" && depth < partMaxDepth && !st.capped {
			if cfg.Logf != nil {
				cfg.Logf("[corpus] R3: window %s..%s defisit (unik %d < total %d) → belah di %s",
					from, until, wstats.Unique, wstats.Total, mid)
			}
			left := partitionRentang(cfg, rep, oaiBase, from, mid, depth+1, st)
			right := partitionRentang(cfg, rep, oaiBase, mid, until, depth+1, st)
			out = append(out, left...)
			out = append(out, right...)
		}
	}
	return out
}
