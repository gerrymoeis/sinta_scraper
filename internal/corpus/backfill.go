package corpus

// ==== backfill.go — Tahap A5 (doc 47 §7): BACKFILL ABSTRAK dari LANDING ====
//
// Masalah (review data C3, Q4): 1.428 artikel non-oai tanpa abstrak — A1 10
// Des 2026 membuktikan PARSER BENAR (kontrol positif) dan sebagian BISA
// dilengkapi dari DOM landing (fakta probe: j689 ijtech — meta description
// berisi abstrak penuh; j688 IJEEI — halaman arsip TANPA abstract, j896
// ijog — host DNS mati).
//
// Alur per baris kandidat (AbstractBackfillTargets — kedua abstract NULL +
// punya URL + source != oai):
//
//	GET doi.org/… (getRetry: 1 retry transien + limiter per-host T5 bawaan
//	PlainGetter — delay ETIKA TAK DIUBAH) → ekstrak 3 lapis → ratioLang →
//	kolom → UpdateArticleAbstract (guard NULL — tak pernah menimpa).
//
// Ekstrak berlapis — ambang per RISIKO sumber (validitas #1):
//
//	R1 meta citation_abstract ≥150  — sumber spesifik OJS3 (HighWire)
//	R2 DOM #abstract/class abstract ≥150 + strip label "Abstract:" —
//	    container spesifik (heading-only kasus ijtech → ditolak ambang)
//	R3 meta name="description" ≥200 + akhir kalimat + GERBANG IDENTITAS
//	    (judul halaman ≡ judul artikel) — sumber GENERIK: slogan situs
//	    (fakta j688: 155 char) & halaman arsip wajib tertolak; og:description
//	    SENGAJA diabaikan (rawan truncate OJS3 = isi parsial → data salah).
//
// Klasifikasi jujur: Filled · Kosong (200 tanpa kandidat lolos) · LangUnknown
// (ratio bahasa tak pasti → dilepas) · NotFound (404/410 terminal) · Gagal
// (network/429/5xx habis retry, ATAU 403/468 yang tetap non-200 setelah jalur
// solver C3b-C — SolverMode aktif utk stage ini, approve user 11 Des: probe
// membuktikan 403 = CF Managed Challenge "Cf-Mitigated: challenge"; jalur
// normal tetap GetPlain murni, limiter per-host utuh) → exit 1, rerun idempoten.
//
// URUTAN WAJIB: upsert corpus menimpa abstract ke NULL (UpsertArticle —
// abstract_id = excluded.abstract_id) → stage ini dijalankan SETELAH semua
// pass corpus (doc 47 §7).

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"sinta-scraper/internal/storage"
)

const (
	// absMinSpesifik = ambang R1/R2 (sumber spesifik tepercaya): buang
	// label/kosong — editorial <150 char memang sengaja tak diisi (Q4).
	absMinSpesifik = 150
	// absMinGenerik = ambang R3 (sumber generik): slogan situs fakta j688
	// = 155 char — wajib tertolak di bawah 200.
	absMinGenerik = 200
)

var (
	// reTagLike = tag HTML literal di dalam konten atribut (template) —
	// stricter dari reHTMLTag: `<` wajib diikuti huruf agar teks "x<y z>"
	// tak ikut terpotong.
	reTagLike = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	// reLabelAbs = label section bawaan template ("Abstract <teks>" /
	// "Abstrak: <teks>") di awal teks DOM — HANYA di strip bila diikuti
	// spasi (heading murni "Abstract" tetap ditolak ambang, bukan diakali).
	reLabelAbs = regexp.MustCompile(`(?i)^(abstract|abstrak|ringkasan|summary)\b[:.\-]?\s+`)
	// reAbstractToken = token class yang MEMUAT kata "abstract" dengan batas
	// spasi/`-`/`_`/tepi — pola template OJS3 "article-abstract" (fakta jpi
	// 9752 12 Des: <div class="article-abstract"> berisi abstrak penuh tapi
	// token PERSIS "abstract" tak match → R2 melewatkan kandidat valid).
	// Batas di kedua sisi menahan "abstracts"/"abstractx" agar tak ikut
	// cocok; kandidat tetap wajib ≥150 + terpanjang menang.
	reAbstractToken = regexp.MustCompile(`(?i)(^|[\s_-])abstract($|[\s_-])`)
)

// AbstractReport = ringkasan jujur stage A5 (log + verifikasi exit code).
type AbstractReport struct {
	Target      int // kandidat saat snapshot awal (filter NULL+URL+non-oai)
	Filled      int // baris terisi OLEH RUN INI (UPDATE kena 1)
	SudahTerisi int // baris terisi pihak lain sejak snapshot (single-writer → 0; jujur utk verifikasi)
	Kosong      int // st=200 tapi nol kandidat lolos aturan (sumber memang kosong / bukan halaman artikel)
	LangUnknown int // kandidat ada tapi ratio bahasa tak pasti → dilepas (jujur)
	NotFound    int // 404/410 — URL/DOI mati (terminal; pola DOI rusak §8.3)
	Gagal       int // network/403/429/5xx habis retry → rerun wajib (exit 1)
	GET         int // panggilan getRetry (pola LandingGET — retry transien tercatat di metrik HTTP global)
	Verified    bool
	VerifyMsg   string
}

// RunAbstractBackfill = orkestrator A5. Error hanya kegagalan fatal
// (query target / tulis DB / client kosong); kegagalan per-baris masuk
// report. Pool worker pola corpus: laju tetap dijaga limiter per-host di
// dalam PlainGetter; tulis DB single-writer (storage.SetMaxOpenConns(1)).
func RunAbstractBackfill(store *storage.Store, cfg StageConfig) (*AbstractReport, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if cfg.Client == nil {
		return nil, fmt.Errorf("abstract: StageConfig.Client wajib (PlainGetter)")
	}
	targets, err := store.AbstractBackfillTargets()
	if err != nil {
		return nil, err
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}
	rep := &AbstractReport{Target: len(targets)}

	jobs := make(chan storage.AbstractTarget)
	hasil := make(chan abHasil, len(targets)) // buffer penuh → drain bebas blokir
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				hasil <- abstractOne(cfg, store, t, logf)
			}
		}()
	}
	go func() {
		for _, t := range targets {
			jobs <- t
		}
		close(jobs)
	}()
	go func() {
		wg.Wait()
		close(hasil)
	}()

	var firstErr error
	for h := range hasil {
		rep.Filled += h.filled
		rep.SudahTerisi += h.sudahTerisi
		rep.Kosong += h.kosong
		rep.LangUnknown += h.langUnknown
		rep.NotFound += h.notFound
		rep.Gagal += h.gagal
		rep.GET += h.get
		if h.err != nil && firstErr == nil {
			firstErr = h.err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}

	// Verifikasi: sisa kandidat (panggilan ULANG — idempoten) wajib ==
	// target − filled − sudah_terisi. Selisih = tulisan di luar run ini
	// (atau bug) → jujur false.
	sisa, err := store.AbstractBackfillTargets()
	if err != nil {
		return nil, err
	}
	akun := rep.Target - rep.Filled - rep.SudahTerisi
	rep.Verified = rep.Gagal == 0 && len(sisa) == akun
	rep.VerifyMsg = fmt.Sprintf("target=%d filled=%d sudah_terisi=%d kosong=%d lang_unknown=%d not_found=%d gagal=%d get=%d sisa=%d",
		rep.Target, rep.Filled, rep.SudahTerisi, rep.Kosong, rep.LangUnknown, rep.NotFound, rep.Gagal, rep.GET, len(sisa))
	switch {
	case rep.Gagal > 0:
		rep.VerifyMsg += " — BELUM LENGKAP: gagal>0 (network/HTTP non-200 habis retry) → rerun wajib"
	case len(sisa) != akun:
		rep.VerifyMsg += fmt.Sprintf(" — BELUM LENGKAP: sisa(%d) != target−filled(%d) → ada tulisan di luar run ini", len(sisa), akun)
	default:
		rep.VerifyMsg += " — VERIFIED"
	}
	return rep, nil
}

// abHasil = kontribusi 1 baris (diakumulasi koordinator tanpa lock —
// channel menjamin happen-before; pola merge corpus).
type abHasil struct {
	filled, sudahTerisi, kosong, langUnknown, notFound, gagal, get int
	err                                                            error // tulis DB gagal → fatal
}

// abstractOne = GET + ekstrak + bahasa + tulis SATU baris kandidat.
func abstractOne(cfg StageConfig, store *storage.Store, t storage.AbstractTarget, logf func(string, ...any)) abHasil {
	var h abHasil
	// Trim — fakta j492 11 Des 2026: 85 article_url "  https://…" sudah
	// tersimpan (akar kini di-trim saat insert TOC) dan insert idempoten
	// TAK pernah menimpa URL lama → fetch wajib tahan URL berspasi.
	// t by-value → trim lokal aman; log ikut menampilkan URL bersih.
	t.ArticleURL = strings.TrimSpace(t.ArticleURL)
	body, st, _, err := getRetry(cfg, t.ArticleURL, "")
	h.get = 1
	switch {
	case err != nil:
		h.gagal = 1
		logf("[abstract] j%d id=%d GAGAL GET %s: %v (rerun wajib)", t.JournalID, t.ID, t.ArticleURL, err)
		return h
	case st == 404 || st == 410:
		h.notFound = 1
		logf("[abstract] j%d id=%d NOT FOUND st=%d — %s (terminal: URL/DOI mati)", t.JournalID, t.ID, st, t.ArticleURL)
		return h
	case st != 200:
		h.gagal = 1
		logf("[abstract] j%d id=%d GAGAL st=%d — %s (rerun wajib)", t.JournalID, t.ID, st, t.ArticleURL)
		return h
	}

	// Parse body SATU KALI: (a) meta incremental P2-10/12 SEBELUM jalur
	// "kosong" — artikel tanpa abstrak punya citation_firstpage, jadi ikut
	// terisi dari GET yang memang terjadi (nol GET tambahan); (b) ekstrak
	// abstrak R1→R2→R3. perr != nil → text tetap "" → jalur "kosong"
	// (perilaku lama extractLandingAbstract).
	doc, perr := html.Parse(bytes.NewReader(body))
	var text, src string
	if perr == nil {
		if merr := simpanMetaLanding(store, doc, t, logf); merr != nil {
			h.err = merr
			return h
		}
		text, src = extractLandingAbstractDoc(doc, t.Title)
	}
	if text == "" {
		h.kosong = 1
		logf("[abstract] j%d id=%d st=200 tanpa kandidat lolos aturan — %s", t.JournalID, t.ID, t.ArticleURL)
		return h
	}

	var absID, absEN string
	switch ratioLang(text) {
	case LanguageID:
		absID = text
	case LanguageEN:
		absEN = text
	default:
		h.langUnknown = 1
		logf("[abstract] j%d id=%d kandidat %d hrf DILEPAS (bahasa tak pasti) — %s", t.JournalID, t.ID, len(text), t.ArticleURL)
		return h
	}

	n, uerr := store.UpdateArticleAbstract(t.ID, absID, absEN)
	if uerr != nil {
		h.err = fmt.Errorf("abstract: tulis id=%d: %w", t.ID, uerr)
		return h
	}
	if n == 1 {
		h.filled = 1
		kolom := "abstract_en"
		if absID != "" {
			kolom = "abstract_id"
		}
		logf("[abstract] j%d id=%d terisi %s src=%s (%d hrf)", t.JournalID, t.ID, kolom, src, len(text))
	} else {
		h.sudahTerisi = 1
		logf("[abstract] j%d id=%d sudah terisi di luar run ini — dilewati (idempoten)", t.JournalID, t.ID)
	}
	return h
}

// ---- Ekstrak 3 lapis (R1 → R2 → R3) ----

// extractLandingAbstract = halaman landing → (teks, sumber). "" = tak ada
// kandidat lolos aturan (jujur — caller menghitung Kosong). judulArtikel =
// kolom articles.title utk gerbang identitas R3.
func extractLandingAbstract(body []byte, judulArtikel string) (string, string) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", ""
	}
	return extractLandingAbstractDoc(doc, judulArtikel)
}

// extractLandingAbstractDoc = inti R1→R2→R3 dari doc SUDAH di-parse —
// dipakai abstractOne: parse body SATU KALI utk abstrak + meta
// incremental P2-10/12 (boros parse dobel = sia-sia).
func extractLandingAbstractDoc(doc *html.Node, judulArtikel string) (string, string) {
	// R1: meta citation_abstract — sumber spesifik, tanpa gerbang identitas.
	if t := normAbsText(metaContent(doc, "citation_abstract")); len(t) >= absMinSpesifik {
		return t, "citation_abstract"
	}
	// R2: DOM #abstract / class token "abstract" — container spesifik.
	if t := domAbstractText(doc); len(t) >= absMinSpesifik {
		return t, "dom_abstract"
	}
	// R3: meta name="description" — generik: ambang + akhir kalimat +
	// gerbang identitas (halaman arsip/slogan pasti tertolak).
	if t := normAbsText(metaContent(doc, "description")); len(t) >= absMinGenerik &&
		akhirKalimat(t) && judulCocok(pageTitle(doc), judulArtikel) {
		return t, "meta_description"
	}
	return "", ""
}

// walkHTML = DFS pre-order terapkan f ke tiap node (pola findFirst sinta,
// lokal agar paket corpus tetap berdiri sendiri).
func walkHTML(n *html.Node, f func(*html.Node)) {
	f(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkHTML(c, f)
	}
}

// metaContent = isi attr content meta pertama dgn name/property persis
// (case-insensitive). urutan attr bebas (content sebelum name = sah).
func metaContent(doc *html.Node, name string) string {
	var out string
	walkHTML(doc, func(n *html.Node) {
		if out != "" || n.Type != html.ElementNode || n.Data != "meta" {
			return
		}
		var nm, content string
		for _, a := range n.Attr {
			switch strings.ToLower(a.Key) {
			case "name", "property":
				nm = strings.ToLower(a.Val)
			case "content":
				content = a.Val
			}
		}
		if nm == name && content != "" {
			out = content
		}
	})
	return out
}

// pageTitle = identitas halaman utk gerbang R3 — prioritas meta spesifik →
// generik → tag <title> (semua sudah di-decode parser).
func pageTitle(doc *html.Node) string {
	for _, key := range []string{"citation_title", "og:title", "title"} {
		if t := metaContent(doc, key); t != "" {
			return t
		}
	}
	var out string
	walkHTML(doc, func(n *html.Node) {
		if out == "" && n.Type == html.ElementNode && n.Data == "title" {
			out = nodeText(n)
		}
	})
	return out
}

// metaContentAll = SEMUA content meta dgn name/property persis (case-
// insensitive, urut kemunculan dokumen) — utk meta BERULANG (citation_author
// dst). Kandidat kosong (content="") dilewati (pola metaContent).
func metaContentAll(doc *html.Node, name string) []string {
	var out []string
	walkHTML(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "meta" {
			return
		}
		var nm, content string
		for _, a := range n.Attr {
			switch strings.ToLower(a.Key) {
			case "name", "property":
				nm = strings.ToLower(a.Val)
			case "content":
				content = a.Val
			}
		}
		if nm == name && content != "" {
			out = append(out, strings.TrimSpace(content))
		}
	})
	return out
}

// extractLandingPages = meta citation_firstpage/lastpage (OJS3) →
// (first, last). "" = tak ada (jujur — caller hanya menulis bila terisi;
// COALESCE nol timpa di storage).
func extractLandingPages(doc *html.Node) (string, string) {
	return metaContent(doc, "citation_firstpage"), metaContent(doc, "citation_lastpage")
}

// extractAuthorMeta = meta citation_author + citation_author_institution
// (urut kemunculan masing-masing) → (names, insts). insts bisa lebih
// pendek/kosong (institution tak selalu dicetak utk tiap penulis) —
// VERIFIKASI jumlah & urutan = tugas storage UpdateAuthorAffiliations,
// bukan tebakan di sini.
func extractAuthorMeta(doc *html.Node) (names, insts []string) {
	return metaContentAll(doc, "citation_author"),
		metaContentAll(doc, "citation_author_institution")
}

// simpanMetaLanding = incremental P2-10/12 (opsi A — approve user 12 Des
// 2026): simpan halaman + afiliasi dari landing yang SUDAH di-GET (nol GET
// tambahan; re-fetch massal ditolak). Idempoten (COALESCE nol timpa);
// afiliasi hanya bila verifikasi urutan nama lolos di storage. Error tulis
// DB → kembalikan (caller memutuskan fatal — pola tulis A5).
func simpanMetaLanding(store *storage.Store, doc *html.Node, t storage.AbstractTarget, logf func(string, ...any)) error {
	first, last := extractLandingPages(doc)
	names, insts := extractAuthorMeta(doc)
	if first == "" && last == "" && len(insts) == 0 {
		return nil // nol meta → nol tulis (log tetap bersih)
	}
	if _, err := store.UpdateArticlePages(t.ID, first, last); err != nil {
		return fmt.Errorf("abstract meta: halaman id=%d: %w", t.ID, err)
	}
	nAff := 0
	if len(insts) > 0 {
		// orcids=nil: jalur OJS (citation_author_institution) tak punya
		// orcid → param S2 dilepas (perilaku P2-10/12 identik).
		n, err := store.UpdateAuthorAffiliations(t.ID, names, insts, nil)
		if err != nil {
			return fmt.Errorf("abstract meta: afiliasi id=%d: %w", t.ID, err)
		}
		nAff = int(n)
	}
	logf("[abstract] j%d id=%d meta: pages %s-%s · aff %d terisi — %s",
		t.JournalID, t.ID, first, last, nAff, t.ArticleURL)
	return nil
}

// domAbstractText = teks elemen dgn id="abstract" ATAU token class yang
// memuat "abstract" (persis: "abstract" · "item abstract" · pola OJS3
// "article-abstract" — fakta jpi 9752) — kandidat TERPANJANG menang
// (halaman bisa punya dua blok; heading-only kecil kalah dari blok isi).
// Label section template di-strip.
func domAbstractText(doc *html.Node) string {
	best := ""
	walkHTML(doc, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		ketemu := getAttrLocal(n, "id") == "abstract" ||
			reAbstractToken.MatchString(getAttrLocal(n, "class"))
		if !ketemu {
			return
		}
		t := reLabelAbs.ReplaceAllString(normAbsText(nodeText(n)), "")
		if len(t) > len(best) {
			best = t
		}
	})
	return best
}

func getAttrLocal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// hasClassToken = token class PERSIS (bukan substring — pola byClass sinta:
// "col-md" vs "col-md-4" hidup berdampingan).
func hasClassToken(class, token string) bool {
	for _, c := range strings.Fields(class) {
		if c == token {
			return true
		}
	}
	return false
}

// nodeText = seluruh teks subtree, whitespace collapse (pola textOf sinta)
// + SPASI antar elemen blok (`</h2><p>` → "Abstract Penelitian…" — tanpa
// ini label section menyatu dgn isi dan regex label gagal mencocokkan).
func nodeText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && blockTags[strings.ToLower(n.Data)] {
			sb.WriteByte(' ')
		}
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(sb.String()), " ")
}

// blockTags = elemen blok yang pemisahnya WAJIB jadi spasi di nodeText.
var blockTags = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "section": true,
	"article": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "tr": true, "td": true, "th": true,
}

// normAbsText = rapihkan kandidat: tag literal di atribut → strip (entity
// sudah di-decode parser), whitespace collapse, buang ekor tak terlihat
// (trimInvisibleTail — lihat fungsinya utk fakta mojibake jpi 9752).
func normAbsText(s string) string {
	s = strings.TrimSpace(s)
	if reTagLike.MatchString(s) {
		s = stripHTML(s)
	}
	return trimInvisibleTail(strings.Join(strings.Fields(s), " "))
}

// trimInvisibleTail = buang karakter tak terlihat di EKOR teks: whitespace
// unicode (NBSP U+00A0 = IsSpace), kontrol, format (Cf: ZWSP/SHY/BOM), dan
// U+00C2 'Â' — penanda mojibake TERBUKTI (fakta jpi 9752: meta description
// berakhir ".Â<NBSP>" = byte UTF-8 NBSP pernah di-decode Latin-1 → gerbang
// akhirKalimat menolak abstrak valid walau 3 syarat R3 lain terpenuhi;
// 39 baris abstract_en di DB juga berakhiran 'Â' = artefak, bukan teks
// ilmiah EN/ID). HANYA ekor — 'Â'/NBSP di tengah teks tak tersentuh
// (2.782 abstract mengandung NBSP tengah = sah).
func trimInvisibleTail(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == 'Â' {
			s = s[:len(s)-size]
			continue
		}
		break
	}
	return s
}

// akhirKalimat = gerbang anti-truncate R3: wajib berakhir tanda kalimat;
// "..." / "…" = tanda potong → DITOLAK (isi parsial = data salah).
func akhirKalimat(t string) bool {
	t = strings.TrimRight(t, `"'’”)]`)
	if strings.HasSuffix(t, "...") || strings.HasSuffix(t, "…") {
		return false
	}
	return strings.HasSuffix(t, ".") || strings.HasSuffix(t, "!") || strings.HasSuffix(t, "?")
}

// judulCocok = gerbang identitas R3: judul halaman ≡ judul artikel
// (normalisasi lower+alnum+spasi tunggal; kontain dua arah — <title> sering
// "Judul : Nama Jurnal"). Sisi pendek <12 char = kecocokan trivial → tolak.
func judulCocok(halaman, artikel string) bool {
	norm := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(stripNonAlnum(s))), " ")
	}
	a, h := norm(artikel), norm(halaman)
	if len(a) < 12 || len(h) < 12 {
		return false
	}
	return strings.Contains(h, a) || strings.Contains(a, h)
}
