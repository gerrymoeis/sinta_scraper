package volume

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- fixture builders (murni, tanpa GET) ----

func crJSON(items ...string) string {
	return `{"message":{"items":[` + strings.Join(items, ",") + `]}}`
}

func art(vol, issue, y, m int) string {
	return `{"volume":"` + itoa(vol) + `","issue":"` + itoa(issue) +
		`","published":{"date-parts":[[` + itoa(y) + `,` + itoa(m) + `,1]]}}`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

const archiveHTML = `
<div class="toc">
 <ul>
  <li><a href="https://j.example.org/index.php/x/issue/view/9">Vol. 11 No. 1 (2025)</a></li>
  <li><a href="https://j.example.org/index.php/x/issue/view/8">Vol. 10 No. 2 (Desember 2024)</a></li>
  <li><a href="https://j.example.org/index.php/x/issue/view/7">Vol. 10 No. 1 (Juni 2024)</a></li>
  <li><a href="https://j.example.org/index.php/x/issue/archive">Archive</a></li>
 </ul>
</div>`

const tocHTML = `
<html><head><title>Vol. 11 No. 1 (2025)</title></head><body>
 <h1>Vol. 11 No. 1 (2025)</h1>
 <a href="https://j.example.org/index.php/x/article/view/101">A</a>
 <a href="https://j.example.org/index.php/x/article/view/102">B</a>
 <a href="https://j.example.org/index.php/x/article/view/102#anchor">B-dup</a>
 <a href="https://j.example.org/index.php/x/article/view/103">C</a>
</body></html>`

// ---- ParseArchiveIssues ----

func TestParseArchiveIssues(t *testing.T) {
	got := ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 3 {
		t.Fatalf("issue count = %d, mau 3 (archive link dibuang)", len(got))
	}
	// Baris terbaru dulu (urutan dokumen).
	if got[0].Vol != 11 || got[0].No != 1 || got[0].Year != 2025 {
		t.Errorf("issue#1 = %+v, mau Vol11 No1 Year2025", got[0])
	}
	if got[1].Month != 12 || got[1].Year != 2024 {
		t.Errorf("issue#2 = %+v, mau Month12 Year2024 (bulan Indonesia)", got[1])
	}
	if !strings.HasSuffix(got[0].IssueURL, "/issue/view/9") {
		t.Errorf("issue_url = %q", got[0].IssueURL)
	}
}

// ---- ParseCrossref ----

func TestParseCrossref(t *testing.T) {
	got := ParseCrossref(crJSON(
		art(10, 2, 2024, 11), art(10, 2, 2024, 12), // min month = 11
		art(10, 1, 2024, 6),
	))
	if got.Rows != 3 {
		t.Fatalf("rows = %d, mau 3", got.Rows)
	}
	ci := got.Issues[[2]int64{10, 2}]
	if ci.Count != 2 || ci.MinMonth != 11 {
		t.Errorf("(10,2) = %+v, mau Count2 MinMonth11 (refine-D min)", ci)
	}
	if got.MaxYear != 2024 {
		t.Errorf("MaxYear = %d, mau 2024", got.MaxYear)
	}
}

// ---- ParseTOC ----

func TestParseTOC(t *testing.T) {
	got := ParseTOC(tocHTML)
	if got.Vol != 11 || got.No != 1 {
		t.Errorf("volno = %d/%d, mau 11/1", got.Vol, got.No)
	}
	if got.ArticleCount != 3 {
		t.Errorf("articles = %d, mau 3 (href dup dide-dup)", got.ArticleCount)
	}
}

// ---- ParseTOC — P1-4 fix 10 Des 2026: hitung ID UNIK per artikel ----
// Review G3: platform (iaescore) pasang 2 anchor per artikel di TOC (judul +
// PDF lanjutan /id/xxx) → dedup URL-mentah = hitung 2× (rasio article_count
// ke nyata 0,00×–3,00×, akar 2,00×). Kunci = digit setelah article/view/.
func TestParseTOC_AnchorGandaPerArtikel(t *testing.T) {
	html := `
 <a href="https://j.example.org/index.php/x/article/view/201">Judul</a>
 <a href="https://j.example.org/index.php/x/article/view/201/9001">PDF</a>
 <a href="https://j.example.org/index.php/x/article/view/201/9002?download=1">PDF2</a>
 <a href="https://j.example.org/index.php/x/article/view/202">Artikel-2</a>
 <a href="https://j.example.org/index.php/x/article/view/202#top">Artikel-2-frag</a>`
	got := ParseTOC(html)
	if got.ArticleCount != 2 {
		t.Errorf("articles = %d, mau 2 (ID unik 201+202 — anchor ganda judul/PDF tak boleh dobel), HTML=%s",
			got.ArticleCount, html)
	}
}

// ---- Compute: gap-A (anchor chain j185-case) ----

func TestComputeGapA_AnchorChainJ185(t *testing.T) {
	// Issue terbaru (Vol11No1, 2025) BELUM ada di Crossref (deposit delay) —
	// tanpa archive-year, anchor = 2024 → window geser mundur. Gap-A fix:
	// anchor = max(Crossref 2024, archive 2025) = 2025.
	in := Input{
		Archive: ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(crJSON(
			art(10, 2, 2024, 12), art(10, 1, 2024, 6),
		)),
		TOC: map[string]int{
			"https://j.example.org/index.php/x/issue/view/9": 3,
			"https://j.example.org/index.php/x/issue/view/8": 2,
			"https://j.example.org/index.php/x/issue/view/7": 1,
		},
	}
	r := Compute(in)
	if r.AnchorYear != 2025 {
		t.Fatalf("anchor = %d, mau 2025 (gap-A: archive-year mengalahkan Crossref)", r.AnchorYear)
	}
	if r.AnchorSource != "archive" {
		t.Errorf("anchor_source = %q, mau archive", r.AnchorSource)
	}
	if r.WindowStart != 2023 || r.WindowEnd != 2025 {
		t.Errorf("window = %d..%d, mau 2023..2025", r.WindowStart, r.WindowEnd)
	}
	// Vol11No1 masuk window dgn TOC count 3.
	if r.WindowIssues < 1 {
		t.Fatalf("window issues = %d, mau ≥1", r.WindowIssues)
	}
	if r.WindowCounted != r.WindowIssues {
		t.Errorf("window counted = %d / %d, mau sama semua", r.WindowCounted, r.WindowIssues)
	}
}

// ---- Compute: gap-B (DOI-tipis j679-case) ----

func TestComputeGapB_CrossrefKosong(t *testing.T) {
	// Crossref 404 total → anchor HARUS dari archive-year; tak ada asumsi.
	in := Input{
		Archive:  ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(`{}`), // kosong
		TOC:      map[string]int{},
	}
	r := Compute(in)
	if r.AnchorYear != 2025 {
		t.Fatalf("anchor = %d, mau 2025 (gap-B: archive-year fallback)", r.AnchorYear)
	}
	if r.AnchorSource != "archive" {
		t.Errorf("anchor_source = %q, mau archive", r.AnchorSource)
	}
	if r.ArtPerVol != 0 || r.IsComplete {
		t.Errorf("D2 = %v / complete=%v — mau 0/false (jujur: tanpa TOC)", r.ArtPerVol, r.IsComplete)
	}
}

func TestComputeGapB_TotalGagal(t *testing.T) {
	// Tanpa archive-year & tanpa Crossref → anchor null, is_complete false,
	// IssuesJSON tetap "[]" VALID (G4 — writer tak menolak).
	r := Compute(Input{Archive: []ArchiveIssue{{IssueURL: "u"}}})
	if r.AnchorYear != 0 || r.IsComplete {
		t.Fatalf("anchor=%d complete=%v — mau 0/false (jujur)", r.AnchorYear, r.IsComplete)
	}
	if r.IssuesJSON != "[]" {
		t.Errorf("IssuesJSON = %q, mau \"[]\" valid (G4)", r.IssuesJSON)
	}
	if err := json.Unmarshal([]byte(r.IssuesJSON), new([]any)); err != nil {
		t.Errorf("IssuesJSON bukan array valid: %v (G4)", err)
	}
}

// ---- G1: early-view Crossref TIDAK menarik anchor ----

func TestComputeG1_EarlyViewAnchor(t *testing.T) {
	// Crossref punya (12,1) dgn tahun 2026 (online-first, issue BELUM di
	// archive). Tanpa G1: anchor global=2026 → window geser. Dgn G1: hanya
	// VI match archive → anchor=2025.
	in := Input{
		Archive: ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 2), art(12, 1, 2026, 1), // (12,1) early-view
		)),
		TOC: map[string]int{
			"https://j.example.org/index.php/x/issue/view/9": 3,
			"https://j.example.org/index.php/x/issue/view/8": 2,
			"https://j.example.org/index.php/x/issue/view/7": 1,
		},
	}
	r := Compute(in)
	if r.AnchorYear != 2025 {
		t.Fatalf("anchor = %d, mau 2025 (G1: early-view 2026 diabaikan utk anchor)", r.AnchorYear)
	}
	if r.WindowEnd != 2025 {
		t.Errorf("window_end = %d, mau 2025", r.WindowEnd)
	}
}

// ---- G2: baris archive Vol=0 tak double-count ----

func TestComputeG2_Vol0AntiDoubleCount(t *testing.T) {
	// Baris archive #1: volno GAGAL parse (Vol=0), tapi year=2025 terbaca.
	// Crossref (11,1) 2025 = issue SAMA → tanpa G2: dihitung 2× (baris
	// archive + crossref-only) → D1 over. Dgn G2: baris Vol=0 tak dihitung
	// WindowIssues; crossref-only (11,1) dihitung 1×.
	archive := []ArchiveIssue{
		{IssueURL: "u1", Vol: 0, No: 0, Year: 2025}, // unparsed volno
		{IssueURL: "u2", Vol: 10, No: 2, Year: 2024},
	}
	in := Input{
		Archive: archive,
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 2), art(10, 2, 2024, 12),
		)),
		TOC: map[string]int{"u2": 2}, // D1: by URL — u1 (Vol=0) & crossref-only (11,1) tanpa URL tak di-TOC
	}
	r := Compute(in)
	if r.UnparsedVI != 1 {
		t.Errorf("unparsed = %d, mau 1 (baris Vol=0)", r.UnparsedVI)
	}
	// Window 2023-2025: (11,1) via crossref-only + (10,2) via archive = 2
	// — BUKAN 3 (tanpa G2, baris archive Vol=0 dgn year 2025 ikut terhitung).
	if r.WindowIssues != 2 {
		t.Errorf("window issues = %d, mau 2 (G2: tanpa double-count)", r.WindowIssues)
	}
}

// ---- G3: early-view tahun sebelumnya tak menurunkan bulan issue ----

func TestParseCrossrefG3_EarlyViewMonth(t *testing.T) {
	// Issue (10,2): artikel utama Des 2024 + artikel early-view Mar 2023.
	// Tanpa G3: MinMonth=3 (salah). Dgn G3: MinMonth dari thn MaxYear (2024)
	// = 12.
	got := ParseCrossref(crJSON(
		art(10, 2, 2024, 12), art(10, 2, 2023, 3),
	))
	ci := got.Issues[[2]int64{10, 2}]
	if ci.MinMonth != 12 {
		t.Errorf("MinMonth = %d, mau 12 (G3: filter early-view thn lalu)", ci.MinMonth)
	}
	if ci.MaxYear != 2024 {
		t.Errorf("MaxYear = %d, mau 2024", ci.MaxYear)
	}
}

// ---- H11: non-OJS (archive nil, Crossref penuh) — 30 jurnal ----

func TestComputeNonOJS_CrossrefOnly(t *testing.T) {
	// Driver non-OJS: Archive=nil — anchor fallback global MaxYear (G1),
	// issue dlm window = crossref-only loop, TOCable=0 → complete=true
	// (retry tak berdaya; driver set source='crossref').
	// D2-fix (1 Des 2026): crossref-only KINI terisi dari Count Crossref
	// (bukan 0) — label count_source=crossref (audit; artikel ber-DOI).
	r := Compute(Input{
		Archive: nil,
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 2), art(10, 2, 2024, 12), art(10, 1, 2024, 6),
		)),
	})
	if r.AnchorYear != 2025 {
		t.Fatalf("anchor = %d, mau 2025 (global fallback utk archive nil)", r.AnchorYear)
	}
	if r.WindowIssues != 3 || r.WindowTOCable != 0 {
		t.Errorf("window issues=%d tocable=%d — mau 3/0 (semua crossref-only)",
			r.WindowIssues, r.WindowTOCable)
	}
	if !r.IsComplete {
		t.Error("is_complete = false — mau true (H18: TOCable=0, retry tak berdaya)")
	}
	if !strings.Contains(r.IssuesJSON, `"count_source":"crossref"`) {
		t.Errorf("issues JSON = %s — mau count_source=crossref (label jujur)", short(r.IssuesJSON))
	}
	// Fix kini jalan: 3 key (11,1)/(10,2)/(10,1) masing-masing 1 item →
	// count=1 → D2 = (1+1+1)/3 = 1 (bukan 0 — data crossref terpakai).
	if r.ArtPerVol < 0.99 || r.ArtPerVol > 1.01 {
		t.Errorf("D2 = %v, mau 1.0 ((1+1+1)/3 — fallback count crossref)", r.ArtPerVol)
	}
}

// ---- D2-fix: fallback count crossref utk TOC 0-hit (kasus A j680) ----

func TestComputeD2FallbackTOC0Hit(t *testing.T) {
	// j680-case: TOC di-GET tapi 0 hit (halaman non-TOC — redirect landing;
	// key ADA = sudah dicek, H18) → count TOC 0 → Crossref Count mengisi dgn
	// label count_source=crossref; TOCVisited TIDAK diubah → WindowCounted/
	// IsComplete identik sebelum-fix (guard anti parsial-permanen drift).
	archive := []ArchiveIssue{
		{IssueURL: "https://j.example.org/issue/view/9", Vol: 11, No: 1, Year: 2025},
	}
	// 4 items utk key (11,1) → Count Crossref = 4 (art() = 1 item/1 key).
	cross4 := ParseCrossref(crJSON(
		art(11, 1, 2025, 6), art(11, 1, 2025, 6),
		art(11, 1, 2025, 6), art(11, 1, 2025, 6)))
	r := Compute(Input{
		Archive:  archive,
		Crossref: cross4,
		TOC:      map[string]int{"https://j.example.org/issue/view/9": 0}, // 0-hit
	})
	if r.ArtPerVol != 4 {
		t.Errorf("D2 = %v, mau 4 (fallback count crossref utk TOC 0-hit)", r.ArtPerVol)
	}
	if r.WindowTOCable != 1 || r.WindowCounted != 1 || !r.IsComplete {
		t.Errorf("tocable=%d counted=%d complete=%v — mau 1/1/true (TOCVisited utuh, anti-drift)",
			r.WindowTOCable, r.WindowCounted, r.IsComplete)
	}
	if !strings.Contains(r.IssuesJSON, `"count_source":"crossref"`) {
		t.Errorf("issues JSON = %s — mau count_source=crossref (label jujur)", short(r.IssuesJSON))
	}
	// TOC = PRIMER: count >0 MENANG di atas count crossref.
	r2 := Compute(Input{
		Archive:  archive,
		Crossref: cross4,
		TOC:      map[string]int{"https://j.example.org/issue/view/9": 7},
	})
	if r2.ArtPerVol != 7 {
		t.Errorf("D2 = %v, mau 7 (TOC primer — count 4 crossref kalah)", r2.ArtPerVol)
	}
	if !strings.Contains(r2.IssuesJSON, `"count_source":"toc"`) {
		t.Errorf("issues JSON = %s — mau count_source=toc", short(r2.IssuesJSON))
	}
}

// ---- H18: crossref-only TIDAK menuntut TOC (anti infinite-retry) ----

func TestComputeH18_CrossrefOnlyAntiRetry(t *testing.T) {
	// Window: (10,2) archive dgn URL + (11,1) crossref-only (tanpa URL —
	// archive baris issue terbaru Vol=0, volno gagal parse → G2 + gap-A
	// archive-year 2025 tarik anchor). Driver TAK BISA TOC utk (11,1) →
	// tanpa H18: counted(1) < issues(2) → parsial FOREVER. Dgn H18:
	// TOCable=1 counted=1 → complete=true.
	archive := []ArchiveIssue{
		{IssueURL: "https://j.example.org/issue/view/9", Vol: 0, No: 0, Year: 2025}, // unparsed
		{IssueURL: "https://j.example.org/issue/view/8", Vol: 10, No: 2, Year: 2024},
	}
	in := Input{
		Archive: archive,
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 2), art(11, 1, 2025, 2), // 2 items → Count (11,1)=2 utk fallback D2
			art(10, 2, 2024, 12),
		)),
		TOC: map[string]int{"https://j.example.org/issue/view/8": 2}, // (11,1) tak bisa di-TOC
	}
	r := Compute(in)
	if r.WindowIssues != 2 || r.WindowTOCable != 1 || r.WindowCounted != 1 {
		t.Fatalf("issues=%d tocable=%d counted=%d — mau 2/1/1",
			r.WindowIssues, r.WindowTOCable, r.WindowCounted)
	}
	if !r.IsComplete {
		t.Error("is_complete = false — mau true (H18: TOCable terpenuhi semua)")
	}
	// D2-fix: (10,2) dari TOC (2) + (11,1) fallback count crossref (2) →
	// rata2 (2+2)/2 = 2 — WindowCounted TIDAK ter-drift (anti parsial-permanen).
	if r.ArtPerVol != 2 {
		t.Errorf("D2 = %v, mau 2 (TOC 2 + fallback crossref 2 / 2 issue)", r.ArtPerVol)
	}
	if !strings.Contains(r.IssuesJSON, `"count_source":"toc"`) ||
		!strings.Contains(r.IssuesJSON, `"count_source":"crossref"`) {
		t.Errorf("issues JSON = %s — mau count_source campuran toc+crossref (label jujur)", short(r.IssuesJSON))
	}
}

// ---- H10: month di luar 1-12 diabaikan ----

func TestParseCrossrefH10_InvalidMonth(t *testing.T) {
	// date-parts dgn month 15 (corrupt) — H10: tak dihitung sbg MinMonth.
	got := ParseCrossref(`{"message":{"items":[
		{"volume":"10","issue":"2","published":{"date-parts":[[2024,15,1]]}}
	]}}`)
	ci := got.Issues[[2]int64{10, 2}]
	if ci.MinMonth != 0 {
		t.Errorf("MinMonth = %d, mau 0 (month 15 invalid — H10)", ci.MinMonth)
	}
	if ci.MaxYear != 2024 {
		t.Errorf("MaxYear = %d, mau 2024", ci.MaxYear)
	}
}

func TestParseArchiveIssuesG6_MultiLine(t *testing.T) {
	html := `<a href="https://j.example.org/index.php/x/issue/view/9">
Vol. 11 No. 1
(2025)
</a>`
	got := ParseArchiveIssues(html, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1 (G6 (?s) multi-line)", len(got))
	}
	if got[0].Vol != 11 || got[0].No != 1 || got[0].Year != 2025 {
		t.Errorf("got %+v — mau Vol11 No1 Year2025 dari teks multi-line", got[0])
	}
}

// ---- C2 (approve user 12 Des 2026): merge tahun-riil hasil diagnosis ----

// TestMergeIssueYears — merge pindahkan year+year_source dari JSON LAMA ke
// BARU HANYA utk issue year=0 di baru (kunci = issue_url; anchor/window TIDAK
// disentuh — merge murni di level issues). year terisi di baru tak pernah
// ditimpa; url kosong/tak ada di lama → dibiarkan 0 (jujur); old rusak →
// baru utuh (nol merge); idempoten (ulang = 0).
func TestMergeIssueYears(t *testing.T) {
	newJ := `[{"vol":30,"no":1,"year":0,"month":0,"article_count":5,"count_source":"toc","issue_url":"https://j.test/i/30","year_source":""},` +
		`{"vol":31,"no":1,"year":2024,"month":3,"article_count":4,"count_source":"toc","issue_url":"https://j.test/i/31","year_source":"archive"},` +
		`{"vol":32,"no":1,"year":0,"month":0,"article_count":0,"issue_url":"https://j.test/i/32","year_source":""}]`
	oldJ := `[{"vol":30,"no":1,"year":2026,"issue_url":"https://j.test/i/30","year_source":"issue_title"},` +
		`{"vol":33,"no":1,"year":2025,"issue_url":"https://j.test/i/33","year_source":"issue_title"}]`

	merged, n := MergeIssueYears(newJ, oldJ)
	if n != 1 {
		t.Fatalf("n = %d — mau 1 (hanya i/30: year0-new + year>0-old)", n)
	}
	byURL := parseIssuesMap(t, merged)
	if y := toIntT(byURL["https://j.test/i/30"]["year"]); y != 2026 {
		t.Errorf("i/30 year = %d — mau 2026 dari old", y)
	}
	if src, _ := byURL["https://j.test/i/30"]["year_source"].(string); src != "issue_title" {
		t.Errorf("i/30 source = %q — mau issue_title dari old", src)
	}
	// year TERISI di new (archive 2024) tak pernah ditimpa old.
	if y := toIntT(byURL["https://j.test/i/31"]["year"]); y != 2024 {
		t.Errorf("i/31 year = %d — mau tetap 2024 (tak ditimpa)", y)
	}
	// year0-new tapi TAK ADA di old → tetap 0 (jujur).
	if y := toIntT(byURL["https://j.test/i/32"]["year"]); y != 0 {
		t.Errorf("i/32 year = %d — mau tetap 0 (tak ada di old)", y)
	}
	// article_count asli utuh (merge tak menyentuh field lain).
	if c := toIntT(byURL["https://j.test/i/30"]["article_count"]); c != 5 {
		t.Errorf("i/30 article_count = %d — mau tetap 5", c)
	}

	// Idempoten: merge ulang dgn new yang SUDAH terisi → 0.
	if _, n2 := MergeIssueYears(merged, oldJ); n2 != 0 {
		t.Errorf("merge ulang = %d — mau 0 (idempoten)", n2)
	}
	// Old rusak / kosong → baru utuh, nol merge (tak panic).
	if got, n3 := MergeIssueYears(newJ, "bukan-json"); n3 != 0 || got != newJ {
		t.Errorf("old rusak = (%q,%d) — mau (new-utuh,0)", got, n3)
	}
	if _, n4 := MergeIssueYears(newJ, ""); n4 != 0 {
		t.Errorf("old kosong = %d — mau 0", n4)
	}
	// Url kosong di new → tak pernah match (anti match ""=="" yang salah).
	emptyNew := `[{"vol":0,"no":0,"year":0,"issue_url":"","year_source":""}]`
	emptyOld := `[{"vol":0,"no":0,"year":2025,"issue_url":"","year_source":"issue_title"}]`
	if _, n5 := MergeIssueYears(emptyNew, emptyOld); n5 != 0 {
		t.Errorf("url kosong = %d — mau 0 (skip, anti false-match)", n5)
	}
}

// parseIssuesMap = decode issues JSON → map per issue_url (test helper).
func parseIssuesMap(t *testing.T, s string) map[string]map[string]any {
	t.Helper()
	var arr []map[string]any
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		t.Fatalf("decode merged: %v", err)
	}
	out := map[string]map[string]any{}
	for _, m := range arr {
		u, _ := m["issue_url"].(string)
		out[u] = m
	}
	return out
}

// toIntT = nilai JSON → int (float64 encoding/json; 0 bila absen).
func toIntT(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	}
	return 0
}

// ---- refine-D: bulan issue = min(bulan artikel) ----

func TestComputeRefineD_MinBulan(t *testing.T) {
	in := Input{
		Archive: ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 3), art(11, 1, 2025, 1), // min = 1
			art(10, 2, 2024, 12), art(10, 1, 2024, 6),
		)),
		TOC: map[string]int{
			"https://j.example.org/index.php/x/issue/view/9": 3,
			"https://j.example.org/index.php/x/issue/view/8": 2,
		},
	}
	r := Compute(in)
	if r.ReleaseMonths == "" {
		t.Fatal("release_months kosong")
	}
	// Window 2023-2025: (11,1) month=1 · (10,2) month=12 · (10,1) month=6 → "1,6,12"
	if r.ReleaseMonths != "1,6,12" {
		t.Errorf("release_months = %q, mau \"1,6,12\" (min-bulan, terurut)", r.ReleaseMonths)
	}
}

// ---- IsComplete parsial (refine-C input) ----

func TestComputeIsCompleteParsial(t *testing.T) {
	// 2 issue dlm window; TOC hanya utk 1 → parsial.
	in := Input{
		Archive: ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(crJSON(
			art(11, 1, 2025, 2), art(10, 2, 2024, 12), art(10, 1, 2024, 6),
		)),
		TOC: map[string]int{"https://j.example.org/index.php/x/issue/view/9": 3}, // (10,2) & (10,1) miss
	}
	r := Compute(in)
	if r.IsComplete {
		t.Error("is_complete = true — mau FALSE (window miss TOC count)")
	}
	if r.WindowCounted >= r.WindowIssues {
		t.Errorf("counted=%d issues=%d — mau counted < issues", r.WindowCounted, r.WindowIssues)
	}
}

// ---- issues JSON nullable jujur ----

func TestComputeIssuesJSONJujur(t *testing.T) {
	r := Compute(Input{
		Archive:  ParseArchiveIssues(archiveHTML, "https://j.example.org/index.php/x/issue/archive"),
		Crossref: ParseCrossref(crJSON(art(11, 1, 2025, 2))),
	})
	var arr []map[string]any
	if err := json.Unmarshal([]byte(r.IssuesJSON), &arr); err != nil {
		t.Fatalf("issues bukan JSON array: %v", err)
	}
	if len(arr) < 3 {
		t.Fatalf("issues len = %d, mau ≥3 (raw all-year)", len(arr))
	}
	// Vol11No1 ada di Crossref → year_source=crossref; sisanya archive.
	if arr[0]["year_source"] != "crossref" {
		t.Errorf("issues[0].year_source = %v, mau crossref", arr[0]["year_source"])
	}
}

// ---- Fix-B (approve 1 Des 2026): anchor terbaik per URL + konteks series ----

// TestParseArchiveIssuesCoverKalahJudul — kartu OJS: cover <a> (img saja, teks
// kosong) muncul SEBELUM judul utk href sama (j6008/j1305-case). Dedupe lama
// first-wins → vol/no/year=0. Fix-B: judul menang (skor) → VI terbaca.
func TestParseArchiveIssuesCoverKalahJudul(t *testing.T) {
	html := `
<div class="card issue-summary">
  <a href="https://j.example.org/index.php/x/issue/view/79">
    <img class="card-img-top" src="https://j.example.org/public/cover79.jpg">
  </a>
  <div class="card-body">
    <h2 class="card-title">
      <a href="https://j.example.org/index.php/x/issue/view/79">VOLUME 9 ISSUE 2, DECEMBER 2026</a>
    </h2>
  </div>
</div>`
	got := ParseArchiveIssues(html, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1 (dedupe per URL)", len(got))
	}
	// K2 (1 Des 2026): seluruh field wajib terbaca — Vol/Year = Fix-B (judul
	// mengalahkan cover <img>), No = reNo pola "ISSUE 2", Month = kunci EN
	// "december". Angka salah = regresi parser.
	if got[0].Vol != 9 || got[0].No != 2 || got[0].Year != 2026 || got[0].Month != 12 {
		t.Errorf("got %+v — mau Vol9 No2 Year2026 Month12", got[0])
	}
	if !strings.Contains(got[0].TextRaw, "VOLUME 9 ISSUE 2") {
		t.Errorf("text_raw = %q — mau teks anchor judul", got[0].TextRaw)
	}
}

// TestParseArchiveIssuesEmpatDigitBukanNo — guard regex reNo: "issue 2020"
// (4 digit) TIDAK boleh jadi no (boundary \d{1,3}\b menolak sisa digit);
// tahun harus tetap terbaca.
func TestParseArchiveIssuesEmpatDigitBukanNo(t *testing.T) {
	html := `<a href="https://j.example.org/index.php/x/issue/view/5">Vol 3, issue 2020 (published December 2020)</a>`
	got := ParseArchiveIssues(html, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1", len(got))
	}
	if got[0].No != 0 {
		t.Errorf("no = %d — mau 0 (\"issue 2020\" bukan nomor issue)", got[0].No)
	}
	if got[0].Year != 2020 || got[0].Month != 12 {
		t.Errorf("year=%d month=%d — mau 2020/12 (December EN)", got[0].Year, got[0].Month)
	}
}

// TestParseArchiveIssuesSeriesSetelahAnchor — VI di <div class="series"> SETELAH
// </a> (sibling dlm h2 — j679/j1305-case): anchor teks polos tanpa konteks →
// year=0 → ANCHOR GAGAL. Fix-B: konteks s/d </h2> ikut dibaca.
func TestParseArchiveIssuesSeriesSetelahAnchor(t *testing.T) {
	html := `
<div class="obj_issue_summary">
  <a class="cover" href="https://j.example.org/index.php/x/issue/view/112">
    <img src="https://j.example.org/public/cover112.jpg" alt="">
  </a>
  <h2>
    <a class="title" href="https://j.example.org/index.php/x/issue/view/112">Acta Medica Indonesiana</a>
    <div class="series">Vol. 58 No. 3 (2026)</div>
  </h2>
</div>`
	got := ParseArchiveIssues(html, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1", len(got))
	}
	if got[0].Vol != 58 || got[0].No != 3 || got[0].Year != 2026 {
		t.Errorf("got %+v — mau Vol58 No3 Year2026 (series setelah anchor terbaca)", got[0])
	}
}

// TestParseArchiveIssuesNavSebelumListing — nav "Current" (issue/view sama)
// muncul SEBELUM listing card (j1278-case): nav tanpa VI + jauh dari </h2>
// (konteks kosong) → skor rendah; listing (judul+VI) menang.
func TestParseArchiveIssuesNavSebelumListing(t *testing.T) {
	nav := `<ul class="nav"><li><a href="https://j.example.org/index.php/x/issue/view/960">Current</a></li>` +
		strings.Repeat(`<li><a href="https://j.example.org/index.php/x/page/view/1">Menu Panjang</a></li>`, 8) +
		`</ul>`
	card := `<div class="card"><h2 class="card-title">` +
		`<a href="https://j.example.org/index.php/x/issue/view/960">Vol. 13 No. 1 (January 2027)</a>` +
		`</h2></div>`
	got := ParseArchiveIssues(nav+card, "https://j.example.org/index.php/x/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1 (nav+listing = 1 URL)", len(got))
	}
	if got[0].Vol != 13 || got[0].No != 1 || got[0].Year != 2027 {
		t.Errorf("got %+v — mau Vol13 No1 Year2027 (listing menang atas nav)", got[0])
	}
}

// ---- C3 (approve user 13 Des 2026): konteks baris archive = batas anchor ----
// Katalog pola G2 hasil recon 13 Des 2026 — 12 fixture halaman archive NYATA
// (testdata/recon, di-fetch 13 Des 2026):
//
//	A    j711   series dlm <h5> sesudah </a> (+ dup skema http nav = vol0 jujur)
//	A'   j10818/j5676 series dlm <h4> sesudah </a>, judul anchor generik
//	B    j760   series SEBELUM anchor dlm <h2> — "Vol.. 13" titik-ganda
//	C    j806   series <div> luar sesudah </a>, heading <h3> (anchor bungkus h3)
//	D    j12529 </h2> tepat sesudah </a>, series <p> di luar heading
//	E    j9155  series tanpa heading sama sekali
//	F    j10841 nol teks vol di halaman (vol0 JUJUR) — thn/bln dari <time>
//	G    j814/j3997 in-press tanpa vol (vol0 jujur)
//	H    j26    angka ROMAWI "Vol. XVII" + "Edisi Khusus" tanpa vol (vol0 jujur)
//	H    j1010  "Vol. 0 No. 0" eksplisit (vol0 jujur — penandaan VALENSI)
//
// Desain C3: konteks = (a) MAJU s/d anchor <a...issue/view> berikutnya (cap
// 500 char) — menangkap series/terbitan sesudah </a>; (b) MUNDUR dari akhir
// heading <h[1-6]> milik-sendiri (heading terakhir setelah </a> issue
// sebelumnya; cap 400 char) — menangkap series sebelum anchor (pola B); teks
// = inner + bwd + fwd (urutan: label-menang). Vol romawi = fallback bila vol
// arab gagal. Bulan = posisi-teks pertama (deterministik; map-order lama
// random bila 2+ nama bulan dalam 1 baris).
func TestParseArchiveIssuesC3_FixtureNyata(t *testing.T) {
	cases := []struct {
		file  string
		total int
		vol0  int
		want  map[string][4]int64 // suffix URL → {vol,no,year,month}; month -1 = lewati
	}{
		{file: "j711-archive.html", total: 26, vol0: 1, want: map[string][4]int64{
			"/issue/view/57": {27, 1, 2027, 3},
		}},
		{file: "j760-archive.html", total: 19, vol0: 1, want: map[string][4]int64{
			"/issue/view/2112": {13, 1, 2027, 12},
			"/issue/view/1409": {0, 0, 2023, 1},
		}},
		{file: "j806-archive.html", total: 25, vol0: 0, want: map[string][4]int64{
			"/issue/view/55": {14, 3, 2026, 12},
		}},
		{file: "j9155-archive.html", total: 26, vol0: 1, want: map[string][4]int64{
			"/issue/view/50": {30, 1, 2026, 6},
			"/issue/view/44": {0, 0, 0, 0},
		}},
		{file: "j10841-archive.html", total: 18, vol0: 18, want: map[string][4]int64{
			"/issue/view/20": {0, 0, 2026, 9},
		}},
		{file: "j12529-archive.html", total: 12, vol0: 0, want: map[string][4]int64{
			"/issue/view/22": {6, 2, 2026, 10},
		}},
		{file: "j10818-archive.html", total: 14, vol0: 0, want: map[string][4]int64{
			"/issue/view/670": {6, 2, 2026, -1},
			"/issue/view/559": {4, 3, 2024, -1},
			"/issue/view/484": {3, 3, 2023, -1},
		}},
		{file: "j814-archive.html", total: 35, vol0: 1, want: map[string][4]int64{
			"/issue/view/14": {0, 0, 2026, -1},
		}},
		{file: "j3997-archive.html", total: 10, vol0: 1, want: map[string][4]int64{
			"/issue/view/2134": {0, 0, 2026, -1},
		}},
		{file: "j26-archive.html", total: 56, vol0: 1, want: map[string][4]int64{
			"/issue/view/1019": {17, 1, 2017, 8},
			"/issue/view/689":  {4, 2, 2005, 1},
			"/issue/view/681":  {5, 1, 2005, 8},
			"/issue/view/2213": {26, 1, 2027, -1},
			"/issue/view/231":  {0, 0, 2010, 12},
		}},
		{file: "j1010-archive.html", total: 25, vol0: 4, want: map[string][4]int64{
			"/issue/view/603":  {0, 0, 2017, 0},
			"/issue/view/2397": {12, 2, 2026, -1},
		}},
		{file: "j5676-archive.html", total: 25, vol0: 0, want: map[string][4]int64{
			"/issue/view/711": {9, 3, 2026, 9},
		}},
	}
	for _, tc := range cases {
		body, err := os.ReadFile(filepath.Join("testdata", "recon", tc.file))
		if err != nil {
			t.Fatalf("%s: baca fixture: %v", tc.file, err)
		}
		got := ParseArchiveIssues(string(body), "https://example.invalid/index.php/x/issue/archive")
		if len(got) != tc.total {
			t.Errorf("%s: total = %d, mau %d", tc.file, len(got), tc.total)
		}
		n0 := 0
		for _, g := range got {
			if g.Vol == 0 {
				n0++
			}
		}
		if n0 != tc.vol0 {
			t.Errorf("%s: vol0 = %d, mau %d (0 = jujur: halaman tak punya teks vol)", tc.file, n0, tc.vol0)
		}
		for suffix, want := range tc.want {
			var row *ArchiveIssue
			for i := range got {
				if strings.HasSuffix(got[i].IssueURL, suffix) {
					row = &got[i]
					break
				}
			}
			if row == nil {
				t.Errorf("%s: baris %s tak ada", tc.file, suffix)
				continue
			}
			if row.Vol != want[0] || row.No != want[1] || row.Year != want[2] {
				t.Errorf("%s %s: vol/no/yr = %d/%d/%d, mau %d/%d/%d (text=%q)",
					tc.file, suffix, row.Vol, row.No, row.Year, want[0], want[1], want[2], row.TextRaw)
			}
			if want[3] >= 0 && row.Month != want[3] {
				t.Errorf("%s %s: month = %d, mau %d (text=%q)",
					tc.file, suffix, row.Month, want[3], row.TextRaw)
			}
		}
	}
}

// TestAbsURLUnescape — sub-C3 (approve user 13 Des 2026): entitas HTML dalam
// href wajib di-decode (standar HTML: nilai atribut SELALU entity-decoded —
// nilai yang dilihat browser). Bukti nyata: j732 (ijbiotech UGM) anchor
// sidebar OJS href="/public/journals/61/&quot;/ijbiotech/issue/view/6064"
// tersimpan LITERAL &quot; → 404. `&amp;` di query = pola umum OJS (di
// nextOffset sudah ada patch ad-hoc ReplaceAll — bukti masalah nyata).
// Fix di SATU tempat = funnel absURL (dipakai ParseArchiveIssues, nextOffset,
// findArchive). `%26...%3B` (percent-encoded) TAK disentuh — UnescapeString
// hanya entitas `&...;`.
func TestAbsURLUnescape(t *testing.T) {
	cases := []struct{ name, base, href, want string }{
		{"quot absolut (j732-case)", "https://j.example.org/index.php/x/issue/archive",
			"https://j.example.org/public/journals/61/&quot;/ijbiotech/issue/view/6064",
			`https://j.example.org/public/journals/61/"/ijbiotech/issue/view/6064`},
		{"amp di query", "https://j.example.org/index.php/x/issue/view/1",
			"https://j.example.org/index.php/x/issue/view/1?offset=2&amp;foo=1",
			"https://j.example.org/index.php/x/issue/view/1?offset=2&foo=1"},
		{"root-relative quot", "https://j.example.org/ijbiotech/issue/archive",
			"/public/journals/61/&quot;/ijbiotech/issue/view/6064",
			`https://j.example.org/public/journals/61/"/ijbiotech/issue/view/6064`},
		{"normal tanpa entitas tak disentuh", "https://j.example.org/a/b/issue/archive",
			"https://j.example.org/a/issue/view/9",
			"https://j.example.org/a/issue/view/9"},
		{"percent-encoded literal TAK diubah", "https://j.example.org/a/issue/archive",
			"https://j.example.org/a/%26quot%3B/issue/view/9",
			"https://j.example.org/a/%26quot%3B/issue/view/9"},
	}
	for _, tc := range cases {
		if got := absURL(tc.base, tc.href); got != tc.want {
			t.Errorf("%s: absURL = %q, mau %q", tc.name, got, tc.want)
		}
	}
}

// TestParseArchiveIssuesUnescapeHref — integrasi: anchor sidebar j732 utuh
// (regex reArchiveHref tak terpotong — &quot; bukan tanda kutip literal)
// → IssueURL hasil decode entitas.
func TestParseArchiveIssuesUnescapeHref(t *testing.T) {
	page := `<div class="issue-summary">
  <a href="/public/journals/61/&quot;/ijbiotech/issue/view/6064">Vol 31, No 3 (2026)</a>
</div>`
	got := ParseArchiveIssues(page, "https://j.example.org/ijbiotech/issue/archive")
	if len(got) != 1 {
		t.Fatalf("count = %d, mau 1", len(got))
	}
	want := `https://j.example.org/public/journals/61/"/ijbiotech/issue/view/6064`
	if got[0].IssueURL != want {
		t.Errorf("issue_url = %q, mau %q", got[0].IssueURL, want)
	}
	if got[0].Vol != 31 || got[0].No != 3 || got[0].Year != 2026 {
		t.Errorf("vol/no/yr = %d/%d/%d, mau 31/3/2026 (%+v)", got[0].Vol, got[0].No, got[0].Year, got[0])
	}
}
