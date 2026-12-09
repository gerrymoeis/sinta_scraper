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
// F1 (doc 46 §7): alasan TERMINAL partisi selalu tercatat (partDiag — pagu
// window/GET · split habis depth/granularitas · tuntas · gagal) + usage
// window/GET terpakai → verdict tak pernah menyalahkan server bila partisi
// berhenti lebih awal (bukti C2: 10 dari 22 partial berhenti di pagu tapi
// dituduh "server kehilangan record").
//
// Keputusan desain: server TAK mendukung format tanggal (badGranularity) →
// ABORT jujur (bukan hardcode rentang aman): window pertama gagal → seluruh
// partisi berhenti, langkah-1 dipertahankan. Ditolak: hardcode rentang aman
// (tebakan tanpa bukti — #1), tanpa pagu (biaya tak terbatas — #3).

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// oaiPartRootFrom = batas kiri window root partisi (tahun awal OAI —
	// record sebelum 1900 mustahil; from/until opsional server: rentang
	// penuh = from=1900-01-01 sampai Now).
	oaiPartRootFrom = "1900-01-01"
)

// PAGU partisi per jurnal — VAR (bukan const) supaya test bisa menyetel pagu
// kecil (repo tanpa t.Parallel → global aman antar test; production tak
// pernah menulis). Nilai default = keputusan desain R3 (biaya terkendali).
var (
	// partMaxWindow = pagu window partisi per jurnal (belah 2 sampai kedalaman
	// 6 = 127 window melebihi pagu). TAK dinaikkan F2: bukti smoke F1 9 Des —
	// window maks terpakai cuma 37/64 (nol jurnal mentok window).
	partMaxWindow = 64
	// partMaxDepth = pagu kedalaman belah (jaring pengaman urutan: rantai
	// kiri-tunggal 2×depth window < partMaxWindow pada depth 20). TAK
	// dinaikkan F2: nol jurnal mentok depth di smoke F1.
	partMaxDepth = 20
	// partMaxGet = pagu GET partisi per jurnal — menahan kasus server yang
	// TAK memfilter from/until (window identik terus → pemborosan dibatasi).
	// F2 (96→192, bukti smoke F1 9 Des): 12 dari 18 partial mentok pagu GET
	// 96 dengan window masih 5–37/64 → GET = satu-satunya pagu yang mengikat;
	// jurnal normal root+2 anak ≈ 3-7 window ≈ puluhan GET tetap jauh di
	// bawah pagu ini (yang bayar hanya jurnal defisit yang partition-nya
	// belum selesai, maks +96 GET/jurnal).
	partMaxGet = 192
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
// Field cap*/ *Hit (F1) = jejak terminal jujur utk diagnosis penyebab.
type partState struct {
	seen     map[string]bool
	dup      int
	windows  int
	get0     int   // rep.OAIGet saat partisi mulai (pagu GET)
	err      error // abort pertama (window error non-noRecordsMatch)
	capped   bool  // pagu window/GET tercapai → berhenti jujur
	capWin   bool  // F1: pagu WINDOW tercapai
	capGet   bool  // F1: pagu GET tercapai
	depthHit int   // F1: window defisit mentok partMaxDepth (tak bisa belah)
	grainHit int   // F1: window defisit rentang ≤1 hari (tak bisa belah)
}

// partDiag = diagnosis jujur terminal partisi SATU jurnal (F1 — doc 46 §7):
// alasan terminal (why — netral, TANPA klaim server) + biaya terpakai.
// why=alasan dasar; klaim server-loss HANYA lewat penyebabKurang() saat
// tuntas (seluruh window dijawab server).
type partDiag struct {
	why    string // alasan terminal (netral)
	tuntas bool   // partisi habis dieksplorasi → klaim server-loss sah
	win    int    // window partisi terpakai
	get    int    // GET partisi terpakai (rep.OAIGet - get0)
}

// diag = rangkum keadaan akhir partisi jadi penyebab terminal + usage.
// Urutan switch = prioritas penjelasan: gagal > pagu > split habis > tuntas.
func (st *partState) diag(gets int) partDiag {
	d := partDiag{win: st.windows, get: gets}
	switch {
	case st.err != nil:
		d.why = fmt.Sprintf("partisi gagal: %v", st.err)
	case st.capWin && st.capGet:
		d.why = fmt.Sprintf("berhenti di pagu window %d + GET %d (sisa window tak dikunjungi)", partMaxWindow, partMaxGet)
	case st.capWin:
		d.why = fmt.Sprintf("berhenti di pagu window %d (sisa window tak dikunjungi)", partMaxWindow)
	case st.capGet:
		d.why = fmt.Sprintf("berhenti di pagu GET %d (sisa window tak dikunjungi)", partMaxGet)
	case st.depthHit > 0 || st.grainHit > 0:
		var b []string
		if st.depthHit > 0 {
			b = append(b, fmt.Sprintf("%d window mentok depth %d", st.depthHit, partMaxDepth))
		}
		if st.grainHit > 0 {
			b = append(b, fmt.Sprintf("%d window rentang ≤1 hari tak bisa belah", st.grainHit))
		}
		d.why = "split habis: " + strings.Join(b, " · ")
	default:
		d.why = "partisi tuntas (seluruh window dijawab server)"
		d.tuntas = true
	}
	return d
}

// penyebabKurang = penyebab utk verdict MASIH KURANG / OAI PARTIAL. Klaim
// "server kehilangan record" HANYA bila tuntas: seluruh window sudah dijawab
// server (tak ada pagu/depth/grain/gagal) → sisa defisit ada di sisi server.
func (d partDiag) penyebabKurang() string {
	if d.tuntas {
		return d.why + " — sisa defisit = server kehilangan record / angka server tak konsisten"
	}
	return d.why
}

// partitionAdaptif = entry R3: panggil setelah langkah-1 defisit. Return
// (record baru utk union, dup internal partisi, diagnosis terminal, error
// abort). Pemanggil melakukan union + verifikasi — interface kecil supaya
// fetchListRecords tetap jadi satu-satunya pemilik stats akhir.
func partitionAdaptif(cfg StageConfig, rep *StageReport, oaiBase string) ([]OAIRecord, int, partDiag, error) {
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
	d := st.diag(rep.OAIGet - st.get0)
	if cfg.Logf != nil {
		// F1: SATU baris diagnosis selalu tercatat (bukan hanya saat pagu) —
		// alasan terminal + usage window/GET, sebelum baris verdict.
		cfg.Logf("[corpus] R3 partisi: %s — %d window · %d GET terpakai", d.why, d.win, d.get)
	}
	return recs, st.dup, d, st.err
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
		// F1: catat MANA pagu yang memotong (window/GET/duanya) — penyebab
		// jujur utk verdict, bukan "server kehilangan record".
		st.capWin = st.windows >= partMaxWindow
		st.capGet = rep.OAIGet-st.get0 >= partMaxGet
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
	// F1: alasan TAK-bisa-belah DICATAT (grain/depth) — terminal jangan senyap;
	// window sehat/kosong = berhenti normal (tak dicatat, bukan penyebab).
	if wstats.Total > 0 && int64(wstats.Unique) < wstats.Total {
		mid := midpointDate(from, until)
		switch {
		case st.capped:
			// pagu sudah kecatat di capWin/capGet — jangan terhitung sbg
			// terminal lain (defensive; capped tak pernah terjadi di sini).
		case mid == "":
			st.grainHit++ // rentang ≤1 hari: belah lagi = leaf celangak (#1)
		case depth >= partMaxDepth:
			st.depthHit++ // mentok pagu depth — jujur tercatat (F1)
		default:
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
