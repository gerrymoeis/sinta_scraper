package corpus

// ==== partition_test.go — R3 (doc 46 §6): partisi from/until ADAPTIF ====
//
// Kontrak yang diuji:
//  1. Jurnal SEHAT (langkah-1 tanpa defisit) = partisi TAK PERNAH dipanggil
//     → 0 GET tambahan (biaya identik hari ini).
//  2. Defisit → partisi memulihkan record yang hilang (union) → LENGKAP
//     TERBUKTI (unique == completeListSize).
//  3. Belah 2 = OVERLAP di midpoint (bukan celah) — gap = record hilang.
//  4. Server tak mendukung tanggal (badGranularity) → abort jujur, hasil
//     langkah-1 dipertahankan (tak pernah lebih buruk).
//  5. F1 (doc 46 §7): alasan terminal partisi TERCATAT & BEDA jujur — pagu
//     window · pagu GET · split habis (depth/granularitas) · tuntas — verdict
//     TAK PERNAH menyalahkan server saat partisi berhenti di pagu/depth
//     (bukti C2: 10 dari 22 partial berhenti di pagu tapi dituduh server).
//  6. Klaim "server kehilangan record" HANYA pada tuntas (seluruh window
//     dijawab server — sisa defisit ada di sisi server).

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// oaiRec = 1 record OAI minimal (id unik) — cukup utk dedupe/union (driver
// derive tidak diuji di sini).
func oaiRec(id string) string {
	return `<record><header><identifier>` + id + `</identifier></header>
      <metadata><oai_dc:dc xmlns:oai_dc="http://www.openarchives.org/OAI/2.0/oai_dc/" xmlns:dc="http://purl.org/dc/elements/1.1/">
        <dc:title>Artikel ` + id + `</dc:title><dc:date>2025-01-01</dc:date>
        <dc:identifier>https://j1.test/a/` + id + `</dc:identifier>
        <dc:source>Jurnal Gizi, Vol(12), Iss(1)</dc:source>
      </oai_dc:dc></metadata></record>`
}

func oaiWrap(inner string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/"><ListRecords>` + inner + `</ListRecords></OAI-PMH>`
}

func oaiErrXML(code string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/"><error code="` + code + `">date format not supported</error></OAI-PMH>`
}

const (
	partBase = "https://j1.test/index.php/j1/oai"
	partNow  = "2026-10-14" // corpusCfg.Now fixture
)

// partRootURL = URL window root (from=1900-01-01 until=cfg.Now) — dipakai
// test utk menyiapkan mock & memastikan partisi benar-benar dipanggil.
func partRootURL() string {
	return partBase + "?verb=ListRecords&metadataPrefix=oai_dc&from=" + oaiPartRootFrom + "&until=" + partNow
}

// partSeed1 = langkah-1 dgn DEFISIT: total server 4, unik 3 (A dup di
// halaman 2 = pola tumpang-tindih server), → Partial=true.
var partSeedP1 = oaiWrap(oaiRec("oai:j1.test:A") + oaiRec("oai:j1.test:B") +
	`<resumptionToken cursor="0" completeListSize="4">hal2</resumptionToken>`)

var partSeedP2 = oaiWrap(oaiRec("oai:j1.test:C") + oaiRec("oai:j1.test:A")) // A ULANG (server overlap)

// partSeedComplete = langkah-1 SEHAT: total 4, unik 4 (A,B + C,D).
var partSeedCompleteP2 = oaiWrap(oaiRec("oai:j1.test:C") + oaiRec("oai:j1.test:D"))

// TestPartitionSehatNolBiaya — jurnal sehat: partisi TAK dipanggil (0 GET
// tambahan, tanpa log R3). Biaya R3 = identik R1 utk mayoritas jurnal.
func TestPartitionSehatNolBiaya(t *testing.T) {
	m := &mockGetter{}
	m.set(oaiJ1, partSeedP1, 200)
	m.set(oaiJ1p2, partSeedCompleteP2, 200) // A,B + C,D = unik 4 = total 4

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	recs, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if len(recs) != 4 {
		t.Fatalf("sehat: recs=%d stats=%+v — mau 4 record", len(recs), stats)
	}
	if stats.Unique != 4 || stats.Total != 4 || stats.Partial {
		t.Errorf("sehat unique/total/partial = %d/%d/%v — mau 4/4/false", stats.Unique, stats.Total, stats.Partial)
	}
	if rep.OAIGet != 2 {
		t.Errorf("OAIGet = %d — mau 2 (TANPA GET partisi)", rep.OAIGet)
	}
	if m.hits[partRootURL()] != 0 {
		t.Errorf("GET window root = %d — mau 0 (sehat tak dipartisi)", m.hits[partRootURL()])
	}
	for _, l := range logs {
		if strings.Contains(l, "R3") {
			t.Errorf("log R3 tak boleh muncul utk jurnal sehat: %q", l)
		}
	}
}

// TestPartitionUnionLengkap — defisit → window root memulihkan record hilang
// (D) via UNION → unique == total → LENGKAP TERBUKTI. Langkah-1 tetap utuh
// (A,B,C) — union hanya menambah.
func TestPartitionUnionLengkap(t *testing.T) {
	// Window root: SATU halaman penuh A,B,C,D (tanpa token — pola probe §A.6:
	// window kecil = 1 query, nol duplikat).
	rootOK := oaiWrap(oaiRec("oai:j1.test:A") + oaiRec("oai:j1.test:B") +
		oaiRec("oai:j1.test:C") + oaiRec("oai:j1.test:D"))

	m := &mockGetter{}
	m.set(oaiJ1, partSeedP1, 200)   // langkah-1: A,B + total 4
	m.set(oaiJ1p2, partSeedP2, 200) // langkah-1: C + A(dup) → unik 3 → DEFISIT
	m.set(partRootURL(), rootOK, 200)

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	recs, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if len(recs) != 4 {
		t.Errorf("record = %d — mau 4 (A,B,C dari langkah-1 + D dari partisi)", len(recs))
	}
	if stats.Unique != 4 || stats.Total != 4 || stats.Partial {
		t.Errorf("unique/total/partial = %d/%d/%v — mau 4/4/false (LENGKAP)", stats.Unique, stats.Total, stats.Partial)
	}
	if stats.Dup != 1 {
		t.Errorf("dup = %d — mau 1 (A tumpang-tindih langkah-1 tetap terhitung)", stats.Dup)
	}
	if rep.OAIGet != 3 {
		t.Errorf("OAIGet = %d — mau 3 (2 langkah-1 + 1 window root)", rep.OAIGet)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "LENGKAP TERBUKTI") {
		t.Errorf("log harus menyebut LENGKAP TERBUKTI:\n%s", joined)
	}
}

// TestPartitionBelahOverlap — window root masih defisit → belah 2 dgn
// OVERLAP di midpoint (leaf1.until == leaf2.from — TANPA celah), union
// pulih → LENGKAP. Window = root + 2 leaf.
func TestPartitionBelahOverlap(t *testing.T) {
	mid := midpointDate(oaiPartRootFrom, partNow)

	// Root: rantai 2 halaman, defisit (total 4, unik 3) → memicu belah.
	rootP1 := oaiWrap(oaiRec("oai:j1.test:A") + oaiRec("oai:j1.test:B") +
		`<resumptionToken cursor="0" completeListSize="4">w2</resumptionToken>`)
	rootP2 := oaiWrap(oaiRec("oai:j1.test:C"))
	// Leaf: masing-masing 1 halaman penuh (tak defisit → berhenti).
	leaf1 := oaiWrap(oaiRec("oai:j1.test:A") + oaiRec("oai:j1.test:B"))
	leaf2 := oaiWrap(oaiRec("oai:j1.test:C") + oaiRec("oai:j1.test:D"))

	leaf1URL := partBase + "?verb=ListRecords&metadataPrefix=oai_dc&from=" + oaiPartRootFrom + "&until=" + mid
	leaf2URL := partBase + "?verb=ListRecords&metadataPrefix=oai_dc&from=" + mid + "&until=" + partNow

	m := &mockGetter{}
	m.set(oaiJ1, partSeedP1, 200)
	m.set(oaiJ1p2, partSeedP2, 200)
	m.set(partRootURL(), rootP1, 200)
	m.set(partBase+"?verb=ListRecords&resumptionToken=w2", rootP2, 200)
	m.set(leaf1URL, leaf1, 200)
	m.set(leaf2URL, leaf2, 200)

	// Kontrak overlap: batas kanan leaf1 = batas kiri leaf2 (midpoint sama) —
	// CELAH berarti record hilang (melanggar #1).
	if !strings.HasSuffix(leaf1URL, "&until="+mid) || !strings.Contains(leaf2URL, "&from="+mid+"&") {
		t.Fatalf("fixture leaf tak overlap di mid=%q:\n leaf1=%s\n leaf2=%s", mid, leaf1URL, leaf2URL)
	}

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	recs, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if len(recs) != 4 || stats.Partial || stats.Unique != 4 {
		t.Errorf("recs=%d unique=%d partial=%v — mau 4/4/false (belah pulihkan D)", len(recs), stats.Unique, stats.Partial)
	}
	// OAIGet: 2 langkah-1 + 2 root + 2 leaf = 6.
	if rep.OAIGet != 6 {
		t.Errorf("OAIGet = %d — mau 6 (2 langkah-1 + root 2 + leaf 2)", rep.OAIGet)
	}
	if m.hits[leaf1URL] != 1 || m.hits[leaf2URL] != 1 {
		t.Errorf("GET leaf1/leaf2 = %d/%d — mau 1/1", m.hits[leaf1URL], m.hits[leaf2URL])
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "LENGKAP TERBUKTI") {
		t.Errorf("log harus LENGKAP TERBUKTI:\n%s", joined)
	}
}

// TestPartitionBadGranularityFallback — server menolak format tanggal →
// abort jujur, hasil langkah-1 DIPERTAHANKAN (unik 3, partial tetap true),
// log menyebut GAGAL. Tak pernah lebih buruk dari tanpa R3.
func TestPartitionBadGranularityFallback(t *testing.T) {
	m := &mockGetter{}
	m.set(oaiJ1, partSeedP1, 200)
	m.set(oaiJ1p2, partSeedP2, 200)
	m.set(partRootURL(), oaiErrXML("badGranularity"), 200)

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	recs, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("partition gagal tak boleh menggugurkan langkah-1: %v", err)
	}
	if len(recs) != 3 || stats.Unique != 3 || !stats.Partial {
		t.Errorf("recs=%d unique=%d partial=%v — mau 3/3/true (langkah-1 utuh)", len(recs), stats.Unique, stats.Partial)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "R3 partisi GAGAL") || !strings.Contains(joined, "badGranularity") {
		t.Errorf("log harus jujur menyebut GAGAL + badGranularity:\n%s", joined)
	}
}

// ==== F1 (doc 46 §7): diagnosis terminal partisi ====

// winDefisit = satu halaman window DEFISIT: unik len(ids) < total len(ids)+1
// (resumptionToken completeListSize TANPA teks → Total terbaca, Token="" →
// rantai berhenti dalam 1 GET).
func winDefisit(ids ...string) string {
	recs := ""
	for _, id := range ids {
		recs += oaiRec("oai:j1.test:" + id)
	}
	return oaiWrap(recs + fmt.Sprintf(`<resumptionToken completeListSize="%d"></resumptionToken>`, len(ids)+1))
}

// winSehat = satu halaman window TANPA defisit (tak ada token = jawaban
// lengkap per protokol OAI → Total=0 → gugus defisit tak memicu belah).
func winSehat(ids ...string) string {
	recs := ""
	for _, id := range ids {
		recs += oaiRec("oai:j1.test:" + id)
	}
	return oaiWrap(recs)
}

// winURL = URL window partisi [from,until] (pola oaiListURL).
func winURL(from, until string) string {
	return partBase + "?verb=ListRecords&metadataPrefix=oai_dc&from=" + from + "&until=" + until
}

// seedPartisiDefisit = langkah-1 dgn defisit (total 4, unik 3) → fetchListRecords
// memicu partisi R3.
func seedPartisiDefisit(m *mockGetter) {
	m.set(oaiJ1, partSeedP1, 200)
	m.set(oaiJ1p2, partSeedP2, 200)
}

// TestPartitionPaguWindowJujur — pagu WINDOW tercapai → penyebab "berhenti
// di pagu window" + usage tercatat; TANPA tuduhan "server kehilangan record"
// (partisi belum selesai menjelajah — C2: 10 dari 22 partial begini).
func TestPartitionPaguWindowJujur(t *testing.T) {
	simpan := partMaxWindow
	partMaxWindow = 2
	defer func() { partMaxWindow = simpan }()

	m := &mockGetter{}
	seedPartisiDefisit(m)
	mid := midpointDate(oaiPartRootFrom, partNow)
	m.set(partRootURL(), winDefisit("A", "B", "C"), 200)              // root defisit → belah
	m.set(winURL(oaiPartRootFrom, mid), winSehat("A", "B", "C"), 200) // anak kiri (anak kanan tak terjangkau pagu)

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	recs, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if len(recs) != 3 || !stats.Partial {
		t.Errorf("recs=%d partial=%v — mau 3/true (union 3 < total 4)", len(recs), stats.Partial)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "berhenti di pagu window 2") {
		t.Errorf("penyebab pagu window harus tercatat:\n%s", joined)
	}
	if !strings.Contains(joined, "MASIH KURANG — penyebab: berhenti di pagu window 2") {
		t.Errorf("verdict MASIH KURANG harus menyebut penyebab pagu:\n%s", joined)
	}
	if !strings.Contains(joined, "2 window · 2 GET terpakai") {
		t.Errorf("usage window/GET harus tercatat:\n%s", joined)
	}
	if strings.Contains(joined, "server kehilangan") {
		t.Errorf("pagu BUKAN bukti server-loss — jangan klaim server kehilangan:\n%s", joined)
	}
}

// TestPartitionPaguGETJujur — pagu GET tercapai → penyebab "berhenti di pagu
// GET" (jangan disamakan dgn pagu window).
func TestPartitionPaguGETJujur(t *testing.T) {
	simpan := partMaxGet
	partMaxGet = 1
	defer func() { partMaxGet = simpan }()

	m := &mockGetter{}
	seedPartisiDefisit(m)
	m.set(partRootURL(), winDefisit("A", "B", "C"), 200) // 1 GET → pagu di anak

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	_, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if !stats.Partial {
		t.Errorf("partial=false — mau true (union 3 < total 4)")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "berhenti di pagu GET 1") {
		t.Errorf("penyebab pagu GET harus tercatat:\n%s", joined)
	}
	if !strings.Contains(joined, "1 window · 1 GET terpakai") {
		t.Errorf("usage harus tercatat (1 window root · 1 GET):\n%s", joined)
	}
	if strings.Contains(joined, "server kehilangan") {
		t.Errorf("pagu GET BUKAN bukti server-loss:\n%s", joined)
	}
}

// TestPartitionDepthHabisJujur — defisit mentok pagu depth → "split habis"
// (depth tercatat), TANPA tuduhan server (partisi belum tuntas).
func TestPartitionDepthHabisJujur(t *testing.T) {
	simpan := partMaxDepth
	partMaxDepth = 1
	defer func() { partMaxDepth = simpan }()

	m := &mockGetter{}
	seedPartisiDefisit(m)
	mid := midpointDate(oaiPartRootFrom, partNow)
	m.set(partRootURL(), winDefisit("A", "B", "C"), 200)      // root defisit → belah (depth 0)
	m.set(winURL(oaiPartRootFrom, mid), winDefisit("A"), 200) // kiri defisit → depth 1 ≥ 1 → mentok
	m.set(winURL(mid, partNow), winSehat("B", "C"), 200)      // kanan sehat

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	_, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if !stats.Partial {
		t.Errorf("partial=false — mau true (union 3 < total 4)")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "split habis: 1 window mentok depth 1") {
		t.Errorf("terminal depth harus tercatat:\n%s", joined)
	}
	if strings.Contains(joined, "server kehilangan") {
		t.Errorf("depth habis BUKAN bukti server-loss:\n%s", joined)
	}
}

// TestPartitionGrainHabisJujur — rantai defisit kiri terus-menerus sampai
// rentang ≤1 hari (midpointDate → "") → terminal granularitas tercatat;
// pagu window/GET tak tercapai (≈33 window < 64).
func TestPartitionGrainHabisJujur(t *testing.T) {
	m := &mockGetter{}
	seedPartisiDefisit(m)
	m.set(partRootURL(), winDefisit("A"), 200)
	from, until := oaiPartRootFrom, partNow
	for i := 0; i < 40; i++ {
		mid := midpointDate(from, until)
		if mid == "" {
			break // window [from,until] defisit (fixture iterasi sebelumnya) → grain
		}
		m.set(winURL(from, mid), winDefisit("A"), 200)     // kiri: defisit → belah lagi
		m.set(winURL(mid, until), winSehat("A", "B"), 200) // kanan: sehat → berhenti
		until = mid                                        // rantai menyusuri KIRI: from tetap 1900, until menyusut
	}

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	_, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if !stats.Partial {
		t.Errorf("partial=false — mau true (union 3 < total 4)")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "split habis: 1 window rentang ≤1 hari tak bisa belah") {
		t.Errorf("terminal granularitas harus tercatat:\n%s", joined)
	}
	if strings.Contains(joined, "server kehilangan") {
		t.Errorf("granularitas habis BUKAN bukti server-loss:\n%s", joined)
	}
}

// TestPartitionTuntasKlaimServer — seluruh window DIJAWAB server (tak kena
// pagu/depth/grain) tapi union < total → klaim "server kehilangan record"
// SAH (angka server tak konsisten dgn jawabannya sendiri).
func TestPartitionTuntasKlaimServer(t *testing.T) {
	m := &mockGetter{}
	seedPartisiDefisit(m)
	mid := midpointDate(oaiPartRootFrom, partNow)
	m.set(partRootURL(), winDefisit("A", "B", "C"), 200)         // root defisit → belah
	m.set(winURL(oaiPartRootFrom, mid), winSehat("A", "B"), 200) // kiri sehat
	m.set(winURL(mid, partNow), winSehat("B", "C"), 200)         // kanan sehat → tuntas

	rep := &StageReport{}
	var logs []string
	cfg := corpusCfg(m)
	cfg.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	_, stats, err := fetchListRecords(cfg, rep, partBase)
	if err != nil {
		t.Fatalf("fetchListRecords: %v", err)
	}
	if !stats.Partial {
		t.Errorf("partial=false — mau true (union 3 < total 4)")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "partisi tuntas (seluruh window dijawab server) — sisa defisit = server kehilangan record") {
		t.Errorf("tuntas + kurang = klaim server-loss SAH harus tercatat:\n%s", joined)
	}
}

// TestPartDiagKombinasi — unit murni: kombinasi pagu ganda (window+GET) dan
// error window → penyebab benar, tanpa klaim server.
func TestPartDiagKombinasi(t *testing.T) {
	// pagu ganda
	st := &partState{windows: partMaxWindow, capWin: true, capGet: true}
	d := st.diag(partMaxGet)
	if !strings.Contains(d.why, "pagu window") || !strings.Contains(d.why, "GET") {
		t.Errorf("pagu ganda: why=%q — harus menyebut window DAN GET", d.why)
	}
	if strings.Contains(d.penyebabKurang(), "server kehilangan") {
		t.Errorf("pagu ganda tak boleh klaim server: %q", d.penyebabKurang())
	}
	// error window (GAGAL) → error asli ikut jujur, tanpa klaim server
	st = &partState{err: errors.New("GET x status=0 err=boom")}
	d = st.diag(3)
	if !strings.Contains(d.why, "partisi gagal") || !strings.Contains(d.why, "boom") {
		t.Errorf("gagal: why=%q — harus menyebut 'partisi gagal' + error asli", d.why)
	}
	if strings.Contains(d.penyebabKurang(), "server kehilangan") {
		t.Errorf("gagal tak boleh klaim server: %q", d.penyebabKurang())
	}
	if d.win != 0 || d.get != 3 {
		t.Errorf("usage win/get = %d/%d — mau 0/3", d.win, d.get)
	}
}

// ==== F2 (doc 46 §7): pagu GET 96→192 — kontrak default berbasis bukti ====

// TestPartDefaultCapsF2 — penjaga keputusan pagu DEFAULT partisi:
//   - partMaxGet 192 (DINAIKKAN dari 96): bukti smoke F1 9 Des (22 jurnal
//     defisit C2) — 12 dari 18 partial mentok PAGU GET, nol mentok window;
//   - partMaxWindow 64 TAK disentuh: bukti — window maks terpakai cuma 37/64
//     (naikkan tanpa bukti = spekulasi, langgar skala #1);
//   - partMaxDepth 20 TAK disentuh: nol jurnal mentok depth di smoke F1.
//
// Kembalikan nilai lama / naikkan window tanpa bukti baru → GATE merah.
func TestPartDefaultCapsF2(t *testing.T) {
	if partMaxGet != 192 {
		t.Errorf("partMaxGet = %d — kontrak F2: 192 (bukti smoke F1: 12/18 partial mentok pagu GET 96; window maks terpakai 37/64)", partMaxGet)
	}
	if partMaxWindow != 64 {
		t.Errorf("partMaxWindow = %d — kontrak F2: 64 TAK disentuh (nol jurnal mentok window di smoke F1)", partMaxWindow)
	}
	if partMaxDepth != 20 {
		t.Errorf("partMaxDepth = %d — kontrak F2: 20 TAK disentuh (nol jurnal mentok depth di smoke F1)", partMaxDepth)
	}
}
