package corpus

// ==== apimerge.go — API-merge sbg PRIMER pengganti OAI (doc 43 §5.3 —
// C3b opsi A, di-approve user 27 Okt 2026) ====
//
// Rantai fallback bila OAI gagal (WAF 403/468, 404, DNS mati):
//
//	OAI ──gagal──> Crossref primer (1 GET, sort=published desc)
//	                └─kosong──> DOAJ (1 GET, last_updated desc)
//	                        └─kosong──> OAIMatik (antrean landing/solver — C3b
//	                                    tahap berikut; jujur tanpa baris)
//
// KUNCI DESAIN: adapter Crossref/DOAJ → []OAIRecord, sehingga pipeline
// YANG SAMA dipakai penuh tanpa cabang: FilterOwnRecords (netral — source
// = nama jurnal) · FilterLatestVolume (vol dari citation rekonstruksi
// "…, Vol(16), Iss(2)" → ParseCitationVol) · deriveArticle (lisensi §5.5
// tetap dari works — 1 GET Crossref primer diparse DUA fungsi:
// ParseCrossrefPrimera utk artikel + ParseCrossrefWorks utk license/subject).
//
// Fakta verifikasi 27 Okt (j1099 IJAL, 820 items): sort=published desc
// bekerja (5 teratas = 2026) · 99,9% ada vol/iss · 0 tanpa URL/DOI ·
// 41 tanpa judul (dilewati — derive wajib judul) · 153 tanpa abstrak
// (nullable jujur). Route /journals/{issn}/works MENOLAK select
// `language` (400 validation-failure — pola G10) → bahasa dideteksi
// dari teks (DetectLanguage) · DOAJ `year` = STRING (bukan number) +
// `sort=last_updated:desc` valid 200 · ISSN DOAJ WAJIB format dash
// (tanpa dash = total 0 SILENT — fakta probe).

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"sinta-scraper/internal/rawstage"
	"sinta-scraper/internal/storage"
)

// crossrefPrimeraURL = 1 GET Crossref sbg sumber PRIMER: urut terbitan
// TERBARU (sort=published&order=desc — menjamin volume terakhir masuk
// rows=1000 utk jurnal besar; tanpa sort = urut relevansi → vol terakhir
// bisa terlempar). TANPA `select` (review data C3 P1-2 — approve 10 Des
// 2026): `reference-count` DITOLAK select route ini (400 — fakta probe;
// `author`/`is-referenced-by-count` valid tapi tak berguna sebagian) →
// ambil semua field (payload ~1,9×, 1 GET identik — #1 > #3). CATATAN G10
// lama tetap berlaku utk kasus select: field invalid = 400 silent.
func crossrefPrimeraURL(issn, mailto string) string {
	u := fmt.Sprintf("https://api.crossref.org/journals/%s/works?rows=1000&sort=published&order=desc",
		strings.TrimSpace(issn))
	if mailto != "" {
		u += "&mailto=" + strings.TrimSpace(mailto)
	}
	return u
}

// doajArticlesURL = 1 GET DOAJ sbg fallback kedua. ISSN WAJIB dash
// (NNNN-NNNN) — tanpa dash total=0 tanpa error (fakta probe 27 Okt) →
// sisipkan di sini (caller mengirim polos, pola Crossref).
func doajArticlesURL(issn string) string {
	s := strings.ReplaceAll(strings.TrimSpace(issn), "-", "")
	if len(s) == 8 {
		s = s[:4] + "-" + s[4:]
	}
	// pageSize=100 = cap DOAJ; urut last_updated desc → rilis terbaru dulu
	// (vol terakhir paling mungkin masuk halaman-1).
	return "https://doaj.org/api/search/articles/issn:" + s + "?pageSize=100&sort=last_updated:desc"
}

// ---- adapter Crossref → OAIRecord ----

// crPrimeraEnv = envelope works?sort=published (TANPA select — lihat
// crossrefPrimeraURL; field penuh termasuk author + counts P1).
type crPrimeraEnv struct {
	Message struct {
		TotalItems int `json:"total-results"`
		Items      []struct {
			DOI      string   `json:"DOI"`
			Title    []string `json:"title"`
			Abstract string   `json:"abstract"`
			Issued   struct {
				DateParts [][]int `json:"date-parts"`
			} `json:"issued"`
			Volume         string   `json:"volume"`
			Issue          string   `json:"issue"`
			Page           string   `json:"page"` // S1: halaman (spec v2.1 — raw, parse di derive)
			URL            string   `json:"URL"`
			ContainerTitle []string `json:"container-title"`
			Subject        []string `json:"subject"`
			License        []struct {
				URL string `json:"URL"`
			} `json:"license"`
			Publisher string `json:"publisher"`
			// P1-1/2 (review data C3 — 10 Des 2026): penulis + sitasi.
			Author              []crAuthor `json:"author"`
			ReferenceCount      *int       `json:"reference-count"`
			IsReferencedByCount *int       `json:"is-referenced-by-count"`
		} `json:"items"`
	} `json:"message"`
}

// crAffiliation = 1 entri affiliation[] Crossref (S2 — spec v2.1, kontrak
// 14 Des 2026). Nama tipe eksplisit (bukan struct anonim) supaya literal
// test & pembacaan JSON sama persis: affiliation[].name.
type crAffiliation struct {
	Name string `json:"name"`
}

// crAuthor = 1 penulis dlm author[] Crossref (P1-1 — review data C3 G1;
// S2 menambah affiliation + ORCID). CATATAN jujur: DUA parser (works di
// crossref.go & primera di file ini) memakai SATU struct ini — tak ada
// duplikat literal (baris "Lokasi" spesifikasi keliru; koreksi tercatat
// di laporan tahap).
type crAuthor struct {
	Given  string `json:"given"`
	Family string `json:"family"`
	// S2: afiliasi + ORCID per penulis — key JSON persis deposit Crossref
	// (affiliation[].name · ORCID). Bisa kosong/absen → "" (jujur).
	Affiliation []crAffiliation `json:"affiliation"`
	ORCID       string          `json:"ORCID"`
}

// crAuthorMeta = author[] → (names, affs, orcids) SEJAJAR — SATU loop utk
// ketiganya (S2): penulis tanpa nama dilewati di KETIGA array (alaran
// alignment — pos i di satu array = penulis yg sama di array lain);
// afiliasi = entri pertama yg punya nama (Crossref boleh multi — ambil
// satu, bukan gabungan karangan); ORCID strip prefix https://orcid.org/
// (nilai tanpa prefix dipertahankan). Menggantikan crAuthorNames (kedua
// pemanggil pindah ke sini — nama output identik, P1 lama utuh).
func crAuthorMeta(auth []crAuthor) (names, affs, orcids []string) {
	names = make([]string, 0, len(auth))
	affs = make([]string, 0, len(auth))
	orcids = make([]string, 0, len(auth))
	for _, a := range auth {
		n := strings.TrimSpace(strings.TrimSpace(a.Given) + " " + strings.TrimSpace(a.Family))
		if n == "" {
			continue
		}
		aff := ""
		for _, x := range a.Affiliation {
			if v := strings.TrimSpace(x.Name); v != "" {
				aff = v
				break
			}
		}
		names = append(names, n)
		affs = append(affs, aff)
		orcids = append(orcids,
			strings.TrimPrefix(strings.TrimSpace(a.ORCID), "https://orcid.org/"))
	}
	return names, affs, orcids
}

// intPtr64 = *int (JSON optional) → *int64 (kolom DB): nil → nil (jujur
// "tak tersedia"); 0 → 0 (angka NYATA, bukan absen).
func intPtr64(p *int) *int64 {
	if p == nil {
		return nil
	}
	v := int64(*p)
	return &v
}

// ParseCrossrefPrimera = body works → []OAIRecord (fungsi murni). Item
// tanpa judul ATAU tanpa DOI+URL dilewati (deriveArticle wajib keduanya —
// jujur: 41/820 tanpa judul pada fakta IJAL). Urutan respons dipertahankan
// (sort published desc = deterministik).
func ParseCrossrefPrimera(body []byte) ([]OAIRecord, error) {
	var env crPrimeraEnv
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("crossref-primera: body bukan JSON valid: %w", err)
	}
	out := make([]OAIRecord, 0, len(env.Message.Items))
	for _, it := range env.Message.Items {
		title := strings.TrimSpace(strings.Join(it.Title, " "))
		if title == "" {
			continue // tanpa judul — tak layak derive (jujur)
		}
		doi := strings.ToLower(strings.TrimSpace(it.DOI))
		landing := strings.TrimSpace(it.URL)
		if doi == "" && landing == "" {
			continue // tanpa identitas — record_id & article_url wajib (jujur)
		}
		ids := make([]string, 0, 2)
		if landing != "" {
			ids = append(ids, landing)
		}
		if doi != "" {
			ids = append(ids, "doi:"+doi)
		}
		// P1-1/2: penulis "Given Family" + sitasi (NULL bila tak ada —
		// pointer dari JSON optional; 0 = angka nyata Crossref).
		// S1+S2 (spec v2.1): halaman + meta penulis ikut terbawa — afiliasi/
		// ORCID sejajar Creators (SATU loop crAuthorMeta).
		names, affs, orcids := crAuthorMeta(it.Author)
		rec := OAIRecord{
			// record_id deterministik per jurnal; OAI mati → identifier
			// asli memang tak tersedia (provenance "api" di deriveArticle).
			Identifier:     "crossref:" + firstNonEmpty(doi, landing),
			Title:          title,
			Subjects:       it.Subject,
			Identifiers:    ids,
			Source:         crCitation(it.ContainerTitle, it.Volume, it.Issue),
			Publishers:     pubSlice(it.Publisher),
			Creators:       names,
			Page:           it.Page,
			CreatorAffs:    affs,
			CreatorOrcids:  orcids,
			CitationCount:  intPtr64(it.IsReferencedByCount),
			ReferenceCount: intPtr64(it.ReferenceCount),
		}
		if a := stripJATS(it.Abstract); a != "" {
			rec.Descriptions = []string{a}
		}
		if d := crDate(it.Issued.DateParts); d != "" {
			rec.Dates = []string{d}
		}
		for _, lic := range it.License {
			if lic.URL != "" {
				rec.Rights = []string{lic.URL} // §5.5 turunan: licenseFromOAI utk OAI mati
				break
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// crossrefAuthorMeta = meta penulis Crossref utk merge S2 (spec v2.1):
// prioritas works (index DOI — route ISSN & fallback API-merge sama-sama
// terparse dari body dgn field penuh); miss + origin=crossref → meta
// record (primera; kasus URL-only tanpa DOI yg dilewati peta works);
// selain itu → nol meta. ok=false = nol isi aff/orcid → caller nol tulis
// (jujur — bukan 0 palsu). Array tak sejajar dgn names Dibuang (jaminan
// crAuthorMeta; literal lama ≠ pasangan aman ditebak).
func crossrefAuthorMeta(rec OAIRecord, works CrossrefWorks, doi, origin string) (names, insts, orcids []string, ok bool) {
	if ci, hit := works.Items[strings.ToLower(strings.TrimSpace(doi))]; hit {
		names, insts, orcids = ci.Authors, ci.AuthorAffs, ci.AuthorOrcids
	} else if origin == storage.ArticleSourceCrossref {
		names, insts, orcids = rec.Creators, rec.CreatorAffs, rec.CreatorOrcids
	} else {
		return nil, nil, nil, false
	}
	if len(names) == 0 {
		return nil, nil, nil, false
	}
	if len(insts) != len(names) {
		insts = nil
	}
	if len(orcids) != len(names) {
		orcids = nil
	}
	for _, v := range insts {
		if v != "" {
			ok = true
			break
		}
	}
	if !ok {
		for _, v := range orcids {
			if v != "" {
				ok = true
				break
			}
		}
	}
	if !ok {
		return nil, nil, nil, false
	}
	return names, insts, orcids, true
}

// crCitation = rekonstruksi citation OJS dari container-title + vol/iss
// ("Indonesian Journal of Applied Linguistics, Vol(16), Iss(2)") —
// format persis dc:source → ParseCitationVol & FilterOwnRecords bekerja
// tanpa perubahan. Tanpa vol → nama saja (vol=0 → FilterLatestVolume
// fallback tahun — pola vol_fallback yang sudah jujur).
func crCitation(container []string, vol, iss string) string {
	var b strings.Builder
	if len(container) > 0 {
		b.WriteString(strings.TrimSpace(container[0]))
	}
	if v := strings.TrimSpace(vol); v != "" {
		fmt.Fprintf(&b, ", Vol(%s)", v)
	}
	if n := strings.TrimSpace(iss); n != "" {
		fmt.Fprintf(&b, ", Iss(%s)", n)
	}
	return b.String()
}

// crDate = date-parts → dc:date ("2026-10-23" | "2026-10" | "2026").
// Nilai di luar rentang wajar dibuang (RecordYear baca tahunnya saja).
func crDate(parts [][]int) string {
	if len(parts) == 0 || len(parts[0]) == 0 {
		return ""
	}
	p := parts[0]
	y := p[0]
	if y < 1900 || y > 2100 {
		return ""
	}
	switch {
	case len(p) >= 3 && p[1] >= 1 && p[1] <= 12 && p[2] >= 1 && p[2] <= 31:
		return fmt.Sprintf("%04d-%02d-%02d", y, p[1], p[2])
	case len(p) >= 2 && p[1] >= 1 && p[1] <= 12:
		return fmt.Sprintf("%04d-%02d", y, p[1])
	default:
		return strconv.Itoa(y)
	}
}

func pubSlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{strings.TrimSpace(s)}
}

// ---- adapter DOAJ → OAIRecord ----

// doajEnv = envelope /api/search/articles (v4). Year = `any` karena fakta
// probe 27 Okt: DOAJ mengirim year sebagai STRING ("2021") — JSON number
// pasti gagal unmarshal.
type doajEnv struct {
	Total   int `json:"total"`
	Results []struct {
		ID      string `json:"id"`
		Bibjson struct {
			Title      string `json:"title"`
			Abstract   string `json:"abstract"`
			Year       any    `json:"year"`
			DOI        string `json:"doi"`
			Language   string `json:"language"`
			Identifier []struct {
				ID   string `json:"id"`
				Type string `json:"type"`
			} `json:"identifier"`
			Link []struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"link"`
			Journal struct {
				Title  string `json:"title"`
				Volume string `json:"volume"`
				Issue  string `json:"issue"`
			} `json:"journal"`
			Subject []struct {
				Term string `json:"term"`
			} `json:"subject"`
			// P1-1 (10 Des 2026): penulis DOAJ (bibjson.author[].name).
			Author []struct {
				Name string `json:"name"`
			} `json:"author"`
			License struct {
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"license"`
		} `json:"bibjson"`
	} `json:"results"`
}

// ParseDOAJArticles = body DOAJ → []OAIRecord (fungsi murni). Item tanpa
// judul ATAU tanpa (link|doi|id) dilewati — pola Crossref di atas.
func ParseDOAJArticles(body []byte) ([]OAIRecord, error) {
	var env doajEnv
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("doaj: body bukan JSON valid: %w", err)
	}
	out := make([]OAIRecord, 0, len(env.Results))
	for _, r := range env.Results {
		b := r.Bibjson
		title := strings.TrimSpace(b.Title)
		if title == "" {
			continue
		}
		ids := make([]string, 0, 3)
		for _, l := range b.Link {
			if u := strings.TrimSpace(l.URL); u != "" {
				ids = append(ids, u)
				break
			}
		}
		doi := strings.ToLower(strings.TrimSpace(b.DOI))
		if doi == "" {
			for _, idf := range b.Identifier {
				if strings.EqualFold(idf.Type, "doi") {
					doi = strings.ToLower(strings.TrimSpace(idf.ID))
					break
				}
			}
		}
		if doi != "" {
			ids = append(ids, "doi:"+doi)
		}
		// record_id: id DOAJ (global unik) — fallback doi/link bila id kosong.
		recID := firstNonEmpty(strings.TrimSpace(r.ID), doi)
		if recID == "" {
			if len(ids) > 0 {
				recID = ids[0]
			} else {
				continue // tanpa identitas sama sekali — lewat (jujur)
			}
		}
		rec := OAIRecord{
			Identifier:  "doaj:" + recID,
			Title:       title,
			Subjects:    termsOf(b.Subject),
			Identifiers: ids,
			Source:      crCitation([]string{b.Journal.Title}, b.Journal.Volume, b.Journal.Issue),
			Publishers:  pubSlice(b.Journal.Title),
		}
		// P1-1: penulis DOAJ bila ada (10 artikel — 0 GET tambahan).
		for _, a := range b.Author {
			if n := strings.TrimSpace(a.Name); n != "" {
				rec.Creators = append(rec.Creators, n)
			}
		}
		if a := strings.TrimSpace(b.Abstract); a != "" {
			rec.Descriptions = []string{a} // DOAJ = teks polos (tanpa JATS)
		}
		if y := anyYear(b.Year); y != "" {
			rec.Dates = []string{y}
		}
		if l := strings.TrimSpace(b.License.URL); l != "" {
			rec.Rights = []string{l}
		}
		if lg := strings.TrimSpace(b.Language); lg != "" {
			rec.Languages = []string{lg}
		}
		out = append(out, rec)
	}
	return out, nil
}

func termsOf(subs []struct {
	Term string `json:"term"`
}) []string {
	var out []string
	for _, s := range subs {
		if t := strings.TrimSpace(s.Term); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// anyYear = year fleksibel DOAJ (string "2021" / number 2021 / null).
// Rentang wajar dibuang (RecordYear hanya butuh yyyy).
func anyYear(v any) string {
	var n int
	switch t := v.(type) {
	case string:
		n, _ = strconv.Atoi(strings.TrimSpace(t))
	case float64:
		n = int(t)
	case json.Number:
		n, _ = strconv.Atoi(t.String())
	default:
		return ""
	}
	if n < 1900 || n > 2100 {
		return ""
	}
	return strconv.Itoa(n)
}

// ---- rantai fallback ----

// fetchAPIFallback = C3b opsi A: Crossref primer → DOAJ (murni GET; tanpa
// tulis). Return (records, works, src, err). works = pelengkap lisensi
// §5.5 (hanya Crossref — DOAJ datang tanpa index per-DOI; lisensi DOAJ
// masuk via rec.Rights). err = keduanya gagal/kosong → caller OAI MATI
// (antrean landing/solver).
func fetchAPIFallback(cfg StageConfig, rep *StageReport, t *storage.CorpusTarget,
	now time.Time) ([]OAIRecord, CrossrefWorks, string, error) {

	// Fix-B1 (approve user 3 Des 2026 — telusur3 jurnal OAI mati): kandidat
	// ISSN berurutan pola Fix-D volume (issnList — print dulu, lalu e-ISSN,
	// dedup). j4748-case: print 25473132 → Crossref 404 padahal e-ISSN
	// 25493167 → 200 (66 artikel produksi hilang di run fresh 3 Des karena
	// firstNonEmpty mengunci print yg 404 — e-ISSN tak pernah dicoba).
	// GET tambahan HANYA bila kandidat sebelumnya gagal; normal (print hidup)
	// tetap 1 GET persis pola lama.
	issns := issnKandidat(t)
	if len(issns) == 0 {
		return nil, CrossrefWorks{}, "", fmt.Errorf("API-merge butuh ISSN (j%d %q tanpa ISSN)", t.ID, t.Name)
	}
	errZero := fmt.Errorf("0 record layak derive")

	// 1) Crossref primer — sukses bila ≥1 record layak derive.
	var crParts []string
	for i, issn := range issns {
		u := crossrefPrimeraURL(issn, cfg.CrossrefMailto)
		body, st, _, err := getRetry(cfg, u, "")
		rep.CrossrefGET++
		switch {
		case err != nil:
			crParts = append(crParts, fmt.Sprintf("st=%d/%v", st, err))
		case st != 200:
			crParts = append(crParts, fmt.Sprintf("st=%d/%v", st, nil))
		default:
			// S5 (spec v2.1 §S5): body mentah Crossref-primera → raw_crossref
			// per item SEBELUM parse. Route DOAJ TANPA staging (keputusan user
			// A 15 Des 2026: hanya 3 tabel spek — batas cakupan jujur).
			rawstage.SimpanCrossref(cfg.Store, cfg.JournalID, u, body, cfg.Logf)
			recs, perr := ParseCrossrefPrimera(body)
			switch {
			case perr != nil:
				crParts = append(crParts, fmt.Sprintf("st=%d/%v", st, perr))
			case len(recs) > 0:
				// 1 GET, 2 guna: body yang sama diparse utk artikel + lisensi.
				works, _ := ParseCrossrefWorks(body, now) // gagal parse lisensi ≠ fatal (lisensi = pelengkap)
				return recs, works, storage.ArticleSourceCrossref, nil
			default:
				crParts = append(crParts, fmt.Sprintf("st=%d/%v", st, errZero))
			}
		}
		if cfg.Logf != nil && i+1 < len(issns) {
			cfg.Logf("[corpus] j%d: crossref issn=%s %s — coba ISSN berikut (Fix-B1)",
				t.ID, issn, crParts[len(crParts)-1])
		}
	}

	// 2) DOAJ — pola sama per kandidat (ISSN DOAJ wajib dash — doajArticlesURL).
	var djParts []string
	for i, issn := range issns {
		body2, st2, _, err2 := getRetry(cfg, doajArticlesURL(issn), "")
		rep.DoajGET++
		switch {
		case err2 != nil:
			djParts = append(djParts, fmt.Sprintf("st=%d/%v", st2, err2))
		case st2 != 200:
			djParts = append(djParts, fmt.Sprintf("st=%d/%v", st2, nil))
		default:
			recs, perr := ParseDOAJArticles(body2)
			switch {
			case perr != nil:
				djParts = append(djParts, fmt.Sprintf("st=%d/%v", st2, perr))
			case len(recs) > 0:
				return recs, CrossrefWorks{}, storage.ArticleSourceDOAJ, nil
			default:
				djParts = append(djParts, fmt.Sprintf("st=%d/%v", st2, errZero))
			}
		}
		if cfg.Logf != nil && i+1 < len(issns) {
			cfg.Logf("[corpus] j%d: doaj issn=%s %s — coba ISSN berikut (Fix-B1)",
				t.ID, issn, djParts[len(djParts)-1])
		}
	}

	// Ringkasan jujur tiap percobaan (1 kandidat = format identik pola lama:
	// "crossref st=404/<nil> · doaj st=404/<nil>"; multi-kandidat disambung
	// " | " urut print → e-ISSN).
	return nil, CrossrefWorks{}, "", fmt.Errorf("crossref %s · doaj %s",
		strings.Join(crParts, " | "), strings.Join(djParts, " | "))
}

// issnKandidat = kandidat ISSN API-merge: print dulu, lalu e-ISSN, bersih
// tanda hubung + dedup bila identik (pola persis volume.issnList Fix-D).
func issnKandidat(t *storage.CorpusTarget) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range []string{t.ISSN, t.EISSN} {
		s := strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
