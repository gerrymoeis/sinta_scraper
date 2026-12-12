package volume

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// ── Tahap 6C (approve user 12 Des 2026): parser TAHUN halaman issue OJS +
// fallback landing (fungsi murni tanpa HTTP — driver cmd/kand6c yang GET).
// Sumber year 946 baris NULL: lapis-1 <title> issue · lapis-2 meta
// citation_* date landing (kasus TASJ login-wall). ──

// batas tahun wajar — di luar rentang dianggap TAK TERBACA (jujur, bukan
// nebak): 1900 (jurnal tertua) .. 2030 (des 2026 + margin terbit mendatang).
const (
	tahunMin = 1900
	tahunMax = 2030
)

var (
	// reTitleTag = tag <title> halaman (konten multi-line — (?s)).
	reTitleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	// reParenYear = tahun dlm kurung — pola OJS standar "Vol. 24 No. 2 (2024)".
	reParenYear = regexp.MustCompile(`\(((?:19|20)\d{2})\)`)
	// reMetaTag = tag <meta ...> apa adanya (self-closing aman — berhenti di >).
	reMetaTag = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	// reAttrName/reAttrContent = atribut dgn kutip ganda; prefiks (?:^|\s)
	// menolak kecocokan di tengah nama atribut lain ("item-name=").
	reAttrName    = regexp.MustCompile(`(?:^|\s)name\s*=\s*"([^"]*)"`)
	reAttrContent = regexp.MustCompile(`(?:^|\s)content\s*=\s*"([^"]*)"`)
)

// PageTitle = teks <title> halaman HTML (tag dilepas, spasi dirapikan —
// stripHTML); "" bila tag absen.
func PageTitle(body string) string {
	m := reTitleTag.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return stripHTML(m[1])
}

// YearFromIssueTitle = tahun terbit issue dari judul halaman issue OJS.
// 2 lapis (jujur — pola nyata di lapangan, uji web 15/16):
//  1. tahun dlm kurung PERTAMA — pola OJS "Vol. 24 No. 2 (2024): Judul"
//     (sinyal posisi kuat: tahun kurung = tahun issue, walau judul
//     memuat tahun lain);
//  2. tahun UNIK di seluruh judul — menangkap pola Millah "Vol. III,
//     No. 2, Januari 2004" & "Millah 2004 Edisi…"; >1 tahun BERBEDA →
//     ambigu: 0 (jangan nebak — jatuh ke lapis-2 citation_date landing).
//
// Kandidat di luar [1900..2030] dilewati; nihil terbaca → 0.
func YearFromIssueTitle(title string) int {
	t := strings.TrimSpace(title)
	if t == "" {
		return 0
	}
	if m := reParenYear.FindStringSubmatch(t); m != nil {
		if y := tahunSane(m[1]); y != 0 {
			return y
		}
	}
	sane := map[int]bool{}
	for _, s := range reYear.FindAllString(t, -1) {
		if y := tahunSane(s); y != 0 {
			sane[y] = true
		}
	}
	if len(sane) == 1 {
		for y := range sane {
			return y
		}
	}
	return 0
}

// YearFromLanding = tahun dari meta tanggal publikasi halaman landing OJS
// (fallback lapis-2 — kasus TASJ: issue login-wall, landing publik dgn
// citation_date "2019/07/23"). Whitelist urut citation_date →
// citation_publication_date → citation_online_date (HighWire/OJS); urutan
// atribut name/content bebas; konten "2019/07/23" | "2019-07-23" | "2019"
// → tahun pertama wajar; nihil → 0 (jujur).
func YearFromLanding(body []byte) int {
	found := map[string]string{}
	for _, tag := range reMetaTag.FindAllString(string(body), -1) {
		n := reAttrName.FindStringSubmatch(tag)
		c := reAttrContent.FindStringSubmatch(tag)
		if n == nil || c == nil {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(n[1]))
		if _, ok := found[key]; !ok { // kemunculan pertama menang
			found[key] = c[1]
		}
	}
	for _, key := range []string{"citation_date", "citation_publication_date", "citation_online_date"} {
		v, ok := found[key]
		if !ok {
			continue
		}
		for _, s := range reYear.FindAllString(v, -1) {
			if y := tahunSane(s); y != 0 {
				return y
			}
		}
	}
	return 0
}

// tahunSane = parse string → tahun; err/di luar [1900..2030] → 0.
func tahunSane(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < tahunMin || n > tahunMax {
		return 0
	}
	return n
}

// ── C2 (approve user 12 Des 2026): merge tahun-riil hasil diagnosis ──

// MergeIssueYears = pindahkan year + year_source dari JSON LAMA (hasil
// apply diagnosis kandyear0 -apply) ke JSON BARU (hasil Compute rerun
// stage volume) HANYA utk issue year=0 di baru — kunci issue_url.
// Guard: anchor/window TIDAK disentuh (merge murni level issues → rerun
// stage volume tak mengembalikan placeholder · tahun terisi di baru tak
// pernah ditimpa · url kosong di-skip anti false-match ""=="" · old
// kosong/rusak → baru utuh nol-merge, jujur). Idempoten: ulang = 0.
// Return JSON merged + jumlah issue terisi.
func MergeIssueYears(newJSON, oldJSON string) (string, int) {
	if newJSON == "" || oldJSON == "" {
		return newJSON, 0
	}
	newI, err1 := decodeIssueMaps(newJSON)
	oldI, err2 := decodeIssueMaps(oldJSON)
	if err1 != nil || err2 != nil {
		return newJSON, 0
	}
	// Index old: issue_url → issue (year>0 saja — hasil resolve sah).
	byURL := map[string]map[string]any{}
	for _, o := range oldI {
		u, _ := o["issue_url"].(string)
		if u == "" {
			continue
		}
		if numInt(o["year"]) > 0 {
			byURL[u] = o
		}
	}
	n := 0
	for _, m := range newI {
		if numInt(m["year"]) != 0 {
			continue // year terisi → jangan ditimpa
		}
		u, _ := m["issue_url"].(string)
		if u == "" {
			continue
		}
		o, ok := byURL[u]
		if !ok {
			continue
		}
		m["year"] = o["year"] // json.Number utuh — tanpa re-parse float
		if src, ok := o["year_source"].(string); ok && src != "" {
			m["year_source"] = src
		}
		n++
	}
	if n == 0 {
		return newJSON, 0
	}
	b, err := json.Marshal(newI)
	if err != nil {
		return newJSON, 0
	}
	return string(b), n
}

// decodeIssueMaps = parse issues JSON dgn json.Number (angka utuh — encode
// ulang tanpa notasi ilmiah); gagal → err (caller nol-merge, jujur).
func decodeIssueMaps(s string) ([]map[string]any, error) {
	var out []map[string]any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// numInt = nilai JSON (json.Number/float64) → int; tipe lain → 0.
func numInt(v any) int {
	switch x := v.(type) {
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case float64:
		return int(x)
	}
	return 0
}
