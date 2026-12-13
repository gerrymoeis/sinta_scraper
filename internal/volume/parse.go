// Package volume = logika stage volume (doc 41 §8.1 + §13.7 K6 REVISED +
// gap-A/B + refine-C/D approve 14 Okt). Parser HTML/JSON FUNGSI MURNI (tanpa
// HTTP) — driver stage (nanti) yang GET + memanggil sini. Hybrid per-field
// per-sumber: archive=issue links · Crossref=date/anchor/volno · TOC=D2 count.
package volume

import (
	"encoding/json"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ArchiveIssue = SATU baris issue dari halaman archive OJS (raw, semua tahun).
type ArchiveIssue struct {
	IssueURL string `json:"issue_url"`
	Vol      int64  `json:"vol"`                // nullable di JSON — 0 = tak ter-parse
	No       int64  `json:"no"`                 // nullable
	Year     int64  `json:"year"`               // nullable — dari baris archive (gap-A fallback)
	Month    int64  `json:"month"`              // nullable — 1-12 dari baris archive
	TextRaw  string `json:"text_raw,omitempty"` // teks anchor utk audit
}

// CrossrefIssue = agregat per (vol,issue) dari items Crossref (1 item/artikel).
type CrossrefIssue struct {
	Count    int   // jumlah artikel dgn vol+issue ini
	MinMonth int64 // refine-D: min(bulan date artikel) = bulan rilis issue
	MaxYear  int64 // max tahun date artikel (utk anchor chain gap-A)
}

// CrossrefData = hasil ParseCrossref utk SATU jurnal.
type CrossrefData struct {
	Issues  map[[2]int64]CrossrefIssue
	Rows    int // total items terparsing (audit)
	MaxYear int64
}

// TOCIssue = hasil parse halaman TOC/issue OJS.
type TOCIssue struct {
	Vol          int64
	No           int64
	ArticleCount int
}

var (
	// Baris issue archive: teks anchor link issue/view/<id>. G6: (?s) — anchor
	// multi-line tetap terbaca (non-greedy stop di </a> pertama).
	reArchiveHref = regexp.MustCompile(`(?is)href="([^"]*issue/view/(\d+))"[^>]*>(.*?)</a>`)
	// reVol (C3): `[\s.]*` — titik GANDA ikut dilewati ("Vol.. 13" pola-B
	// j760; lama `\.?\s*` berhenti di titik kedua → vol=0).
	reVol = regexp.MustCompile(`(?i)\bvol(?:ume)?[\s.]*(\d{1,4})`)
	// reVolRoman (C3): fallback angka ROMAWI bila reVol gagal (j26-case
	// "Vol. XVII, No. 1, Agustus 2017"). Hanya dipanggil saat vol arab=0.
	reVolRoman = regexp.MustCompile(`(?i)\bvol(?:ume)?[\s.]*([IVXLCDM]+)\b`)
	// reNo: pola "No."/"Nomor" + "Issue" (K2 fix 1 Des 2026 — j6008-case
	// "VOLUME 9 ISSUE 2, DECEMBER 2026"). \d{1,3}\b menolak 4-digit: teks
	// "issue 2020" TIDAK jadi no (boundary setelah digit ke-4 gagal).
	reNo          = regexp.MustCompile(`(?i)\b(?:no(?:mber|mr)?|issue)\.?\s*(\d{1,3})\b`)
	reYear        = regexp.MustCompile(`\b((?:19|20)\d{2})\b`)
	reTag         = regexp.MustCompile(`<[^>]+>`)
	reSpace       = regexp.MustCompile(`\s+`)
	reHeadingOpen = regexp.MustCompile(`(?i)<h[1-6][^>]*>`) // batas konteks mundur (C3)
	// reAnchorTag (C3): tag <a ... href="...issue/view/<id>..."> UTUH — batas
	// konteks maju (potong SEBELUM anchor berikutnya, termasuk anchor href
	// sama utk cover<->judul) & penanda "anchor issue sebelumnya" (mundur).
	reAnchorTag = regexp.MustCompile(`(?is)<a[^>]*href="[^"]*issue/view/\d+[^"]*"[^>]*>`)
)

// bulanID = kamus bulan (Indonesia + Inggris) utk parse baris archive.
// K2 fix 1 Des 2026: kunci EN hilang = "december"/"dec" (bulan EN lain
// sudah kebetulan sama dgn ID: april/september/november).
var bulanID = map[string]int64{
	"januari": 1, "februari": 2, "maret": 3, "april": 4, "mei": 5,
	"juni": 6, "juli": 7, "agustus": 8, "september": 9, "oktober": 10,
	"november": 11, "desember": 12,
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "jun": 6, "jul": 7,
	"agt": 8, "sep": 9, "okt": 10, "nov": 11, "des": 12,
	"january": 1, "february": 2, "march": 3, "may": 5, "june": 6,
	"july": 7, "august": 8, "october": 10, "december": 12, "dec": 12,
}

// ParseArchiveIssues mengekstrak baris issue dari halaman archive OJS (fungsi
// murni; base = URL archive utk resolusi relatif issue/view/<id>). Vol/no/
// year/month = parser longgar baris teks — nullable (0) bila tak ter-parse
// (jujur; rate-nya di-log driver utk iterasi #1 — gap-A).
// Fix-B (approve 1 Des 2026): per URL dipilih anchor TERBAIK (skor), bukan
// first-wins — template OJS punya 2 anchor utk href sama: cover <img> (teks
// kosong — j679/j1305/j6008-case; dedupe lama simpan yang pertama → vol/no/
// year=0 semua) vs judul.
// C3 (approve 13 Des 2026): konteks baris = MAJU s/d anchor issue/view
// berikutnya (cap 500) + MUNDUR dari heading milik-sendiri (cap 400) — teks
// = inner + bwd + fwd (label-menang; katalog pola G2 di test C3). Vol romawi
// = fallback; bulan = posisi-teks pertama (deterministik).
func ParseArchiveIssues(body, base string) []ArchiveIssue {
	type kandidat struct {
		iss   ArchiveIssue
		score int
	}
	best := map[string]kandidat{}
	var order []string // urutan URL kemunculan pertama (determinisme output)
	for _, m := range reArchiveHref.FindAllStringSubmatchIndex(body, -1) {
		href, inner := body[m[2]:m[3]], body[m[6]:m[7]]
		u := absURL(base, href)
		if strings.Contains(strings.ToLower(u), "issue/archive") {
			continue
		}
		bwd, fwd := issueContext(body, m[0], m[1])
		text := strings.TrimSpace(stripHTML(inner) + " " + stripHTML(bwd) + " " + stripHTML(fwd))
		iss := ArchiveIssue{IssueURL: u, TextRaw: text}
		iss.Vol = firstVol(text)
		iss.No = firstInt(reNo, text)
		if y := firstInt(reYear, text); y != 0 {
			iss.Year = y
		}
		iss.Month = monthFrom(strings.ToLower(text))
		score := 0
		if !strings.Contains(strings.ToLower(inner), "<img") {
			score += 8 // anchor teks-nyata (judul) menang atas cover <img>
		}
		if iss.Year != 0 {
			score += 4
		}
		if iss.Vol != 0 {
			score += 2
		}
		if iss.No != 0 {
			score += 1
		}
		if prev, ok := best[u]; ok {
			if score > prev.score { // skor sama → kandidat PERTAMA menang
				best[u] = kandidat{iss: iss, score: score}
			}
			continue
		}
		best[u] = kandidat{iss: iss, score: score}
		order = append(order, u)
	}
	out := make([]ArchiveIssue, 0, len(order))
	for _, u := range order {
		out = append(out, best[u].iss)
	}
	return out
}

// issueContext (C3 — katalog pola G2 recon 13 Des 2026) = konteks baris
// issue di SEKITAR anchor [start..end] (start = posisi href=, end = sesudah
// </a>):
//
//   - fwd (maju): batas pertama dari (tag <a...issue/view> berikutnya,
//     heading <h[1-6]> berikutnya) dalam 900 char — keduanya menandai awal
//     kartu BARU (series pola-B kartu berikutnya ADA SEBELUM anchor-nya →
//     wajib berhenti di pembungkus, jangan di anchor saja). Tanpa keduanya
//     dalam 900 → cap konservatif 500. Menangkap series/terbitan SESUDAH
//     </a> (pola A/A'/C/D/E) + <time> (pola F).
//   - bwd (mundur): dari akhir heading <h[1-6]> milik-SENDIRI (heading
//     terakhir SETELAH </a> anchor issue sebelumnya — milik kartu ini) s/d
//     SEBELUM tag <a pembuka anchor ini (start=href; potong di "<" agar
//     tag utuh ke-strip — tanpa ini "class=...summary..." bocor jadi teks).
//     Tanpa heading begitu → bwd kosong (nol bocor kartu sebelumnya).
//     Menangkap series SEBELUM anchor (pola B — j760 "Vol.. 13").
//
// Tanpa </h2>-segera (Fix-B lama): pola C/D/E justru punya heading berbeda
// (h3/h5/tanpa heading) → konteks lama kosong = blind spot G2.
func issueContext(body string, start, end int) (bwd, fwd string) {
	// maju: batas = awal kartu berikutnya (anchor issue / heading), cap 900.
	lim := end + 900
	if lim > len(body) {
		lim = len(body)
	}
	if end < lim {
		seg := body[end:lim]
		cut := -1
		if loc := reAnchorTag.FindStringIndex(seg); loc != nil {
			cut = loc[0]
		}
		if loc := reHeadingOpen.FindStringIndex(seg); loc != nil && (cut < 0 || loc[0] < cut) {
			cut = loc[0]
		}
		if cut >= 0 {
			lim = end + cut
		} else if end+500 < lim {
			lim = end + 500 // tak ada pembatas kartu dlm 900 → jarak jauh = cap
		}
		fwd = body[end:lim]
	}
	// mundur: heading terakhir SETELAH akhir anchor issue sebelumnya.
	prevEnd := 0
	if ms := reArchiveHref.FindAllStringSubmatchIndex(body[:start], -1); len(ms) > 0 {
		prevEnd = ms[len(ms)-1][1] // sesudah </a> anchor issue sebelumnya
	}
	headEnd := -1
	for _, loc := range reHeadingOpen.FindAllStringIndex(body[prevEnd:start], -1) {
		headEnd = prevEnd + loc[1] // ambil yang TERAKHIR (milik kartu ini)
	}
	if headEnd >= 0 {
		// berhenti SEBELUM tag <a pembuka anchor ini (start = posisi href=;
		// "<" terakhir sebelumnya = pembuka <a — antara <a dan href tak ada
		// "<" lain).
		lo := start - 200
		if lo < 0 {
			lo = 0
		}
		if i := strings.LastIndex(body[lo:start], "<"); i >= 0 {
			start = lo + i
		}
		if cap400 := start - 400; headEnd < cap400 {
			headEnd = cap400
		}
		if headEnd < start {
			bwd = body[headEnd:start]
		}
	}
	return bwd, fwd
}

// ParseCrossref mengekstrak agregat (vol,issue) dari response Crossref works
// (items rows≤1000 — pola probep4: volume/issue/published date-parts per
// artikel; fungsi murni, tanpa HTTP). G3: MinMonth dihitung dari artikel
// dgn year == MaxYear issue — early-view tahun sebelumnya TIDAK menurunkan
// bulan rilis issue.
func ParseCrossref(body string) CrossrefData {
	var payload struct {
		Message struct {
			Items []struct {
				Volume  json.RawMessage `json:"volume"`
				Issue   json.RawMessage `json:"issue"`
				Publish struct {
					DateParts [][]int64 `json:"date-parts"`
				} `json:"published"`
			} `json:"items"`
		} `json:"message"`
	}
	out := CrossrefData{Issues: map[[2]int64]CrossrefIssue{}}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return out
	}
	// Tahap 1: kumpul (year→bulan) per issue + MaxYear global.
	ym := map[[2]int64]map[int64][]int64{}
	for _, it := range payload.Message.Items {
		vol := jsonInt64(it.Volume)
		no := jsonInt64(it.Issue)
		if vol == 0 || no == 0 {
			continue
		}
		key := [2]int64{vol, no}
		if ym[key] == nil {
			ym[key] = map[int64][]int64{}
		}
		for _, dp := range it.Publish.DateParts {
			if len(dp) < 1 || dp[0] == 0 {
				continue
			}
			year := dp[0]
			var month int64
			if len(dp) >= 2 {
				month = dp[1]
			}
			ym[key][year] = append(ym[key][year], month)
			if year > out.MaxYear {
				out.MaxYear = year
			}
		}
	}
	// Tahap 2: MaxYear = max tahun; MinMonth = min bulan artikel thn MaxYear (G3).
	for key, byYear := range ym {
		agg := CrossrefIssue{}
		for year := range byYear {
			if year > agg.MaxYear {
				agg.MaxYear = year
			}
			agg.Count += len(byYear[year])
		}
		for _, m := range byYear[agg.MaxYear] {
			if m >= 1 && m <= 12 && (agg.MinMonth == 0 || m < agg.MinMonth) { // H10: guard 1-12
				agg.MinMonth = m
			}
		}
		out.Issues[key] = agg
	}
	out.Rows = len(payload.Message.Items)
	return out
}

// ParseTOC mengekstrak vol/no + jumlah artikel unik dari halaman TOC/issue
// OJS (parser longgar P4-repair: teks Vol X No Y dari title/h1/h2; artikel =
// href article/view unik — pola teruji 10/10 probep4b).
// P1-4 fix (approve 10 Des 2026 — review G3): kunci dedup = ID UNIK digit
// setelah `article/view/` — platform (iaescore) memasang 2 anchor per artikel
// (judul + PDF lanjutan /id/xxx) sehingga dedup URL-mentah menghitung 2×
// (rasio article_count ke nyata 0,00×–3,00×, akar 2,00×). href tanpa pola ID
// (theme beda) → fallback URL mentah strip fragment/query (jujur, perilaku
// lama).
func ParseTOC(body string) TOCIssue {
	var out TOCIssue
	text := stripHTML(body)
	out.Vol = firstInt(reVol, text)
	out.No = firstInt(reNo, text)
	seen := map[string]bool{}
	for _, m := range reTOCArticle.FindAllStringSubmatch(body, -1) {
		k := m[1]
		if i := strings.IndexAny(k, "#?"); i >= 0 {
			k = k[:i] // strip fragment/query utk kunci dedup
		}
		if id := reArticleID.FindStringSubmatch(k); id != nil {
			k = "id:" + id[1] // ID unik — anchor ganda jadi 1 artikel
		}
		if !seen[k] {
			seen[k] = true
			out.ArticleCount++
		}
	}
	return out
}

var reTOCArticle = regexp.MustCompile(`(?i)href="([^"]*article/view/\d+[^"]*)"`)

// reArticleID = digit setelah article/view/ (kunci unik P1-4 — di dalam URL
// yang SUDAH lewat reTOCArticle, jadi selalu match utk theme standar OJS).
var reArticleID = regexp.MustCompile(`article/view/(\d+)`)

// ---- helper ----

func stripHTML(s string) string {
	s = reTag.ReplaceAllString(s, " ")
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

func firstInt(re *regexp.Regexp, s string) int64 {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	for _, g := range m[1:] {
		if g == "" {
			continue
		}
		n, err := strconv.ParseInt(g, 10, 64)
		if err == nil {
			return n
		}
	}
	return 0
}

// firstVol (C3): vol arab dulu; GAGAL → fallback angka ROMAWI (j26-case
// "Vol. XVII" → 17). "Vol. 0" (j1010 eksplisit) → arab 0 → roman tak match
// → 0 (tetap jujur). Hasil romawi di-cap ≤999 (di luar = aneh → 0 jujur).
func firstVol(s string) int64 {
	if n := firstInt(reVol, s); n != 0 {
		return n
	}
	m := reVolRoman.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	return romanToInt(m[1])
}

// romanToInt = angka ROMAWI → int64 (algoritma kanan-ke-kiri; I<V<X<L<C<D<M).
// HURUF BESAR-kan dulu (reVolRoman (?i) bisa match huruf kecil).
func romanToInt(s string) int64 {
	s = strings.ToUpper(s)
	vals := map[byte]int64{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100, 'D': 500, 'M': 1000}
	var total, prev int64
	for i := len(s) - 1; i >= 0; i-- {
		v, ok := vals[s[i]]
		if !ok {
			return 0
		}
		if v < prev {
			total -= v
		} else {
			total += v
			prev = v
		}
	}
	if total <= 0 || total > 999 {
		return 0
	}
	return total
}

// monthFrom (C3): bulan dari posisi-teks PALING AWAL — map-order Go random
// (lama: `for k := range bulanID` + break = bulan NONDETERMINISTIK bila 1
// baris memuat ≥2 nama bulan; C3 menambah konteks fwd → mungkin 2 nama).
// Alias dgn bulan sama ("des"/"desember") → nilai identik, tie aman.
func monthFrom(low string) int64 {
	best, bestPos := int64(0), -1
	for k, mn := range bulanID {
		if p := strings.Index(low, k); p >= 0 && (bestPos < 0 || p < bestPos) {
			best, bestPos = mn, p
		}
	}
	return best
}

// absURL: href absolut → pakai; "/x" → origin(base)+x; relatif → dirname(base)+x.
// (P4 buktikan href archive utamanya absolut — fallback utk theme lain.)
// Sub-C3 (approve user 13 Des 2026): entitas HTML di-decode DULU (standar
// HTML — nilai atribut = hasil decode; j732-case `&quot;` literal di href
// sidebar OJS → 404). Satu funnel utk semua pemanggil (ParseArchiveIssues,
// nextOffset, findArchive); `&amp;` query ikut beres — patch ad-hoc
// ReplaceAll di nextOffset jadi subsumed. `%..` (percent-encoding) tak
// disentuh — html.UnescapeString hanya entitas `&...;`.
func absURL(base, href string) string {
	href = html.UnescapeString(href)
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	origin := base
	if n := schemeLen(base); n > 0 {
		rest := base[n:]
		if i := strings.Index(rest, "/"); i >= 0 {
			origin = base[:n+i]
		} else {
			origin = base
		}
	}
	if strings.HasPrefix(href, "/") {
		return origin + href
	}
	dir := base
	if i := strings.LastIndex(base, "/"); i > schemeLen(base) {
		dir = base[:i]
	}
	return dir + "/" + href
}

func schemeLen(u string) int {
	if strings.HasPrefix(u, "https://") {
		return 8
	}
	if strings.HasPrefix(u, "http://") {
		return 7
	}
	return 0
}

// urlHost = host URL (skema dilepas, potong singga /?#) — perbandingan host
// case-insensitive utk Fix-A nextOffset: link offset lintas-host DITOLAK.
func urlHost(u string) string {
	rest := u
	if n := schemeLen(u); n > 0 {
		rest = u[n:]
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.ToLower(rest)
}

func jsonInt64(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	return 0
}

// sortedVI mengembalikan pasang (vol,no) terurut (determinisme test/log).
func sortedVI(m map[[2]int64]CrossrefIssue) [][2]int64 {
	out := make([][2]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}
