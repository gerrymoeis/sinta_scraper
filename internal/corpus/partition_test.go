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

import (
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
