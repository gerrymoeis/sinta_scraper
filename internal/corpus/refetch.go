package corpus

// ==== refetch.go — stage refetch E3 (spec enrichment §E3 — 17 Des 2026) ====
//
// RE-FETCH Crossref works/{doi} utk 37.253 artikel ber-DOI →
// articles.funding (message.funder[]). SATU fetch per DOI utk E3+E4
// (keputusan user 17 Des): body mentah disimpan di tabel TERPISAH
// crossref_works_raw → E4 re-parse OFFLINE (tak GET dua kali).
//
// Etika (spek E3.4): polite pool mailto di URL · delay per-host T5 bawaan
// garuda client (api.crossref.org = [0,5..1,0]s — TANPA mematikan) ·
// volume GET dicatat di log. Idempoten: resume = GET hanya DOI pending
// (200/404 selesai) + funding NOL-TIMPA (sekali terisi final).
//
// Jujur soal ekspektasi (spek E3.5): funder jarang ada di deposit OJS →
// pengembalian kecil (puluhan %) — laporkan apa adanya.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"sinta-scraper/internal/storage"
)

// funderOut = 1 entri funder — format keputusan (17 Des 2026): JSON array
// ringkas; field disimpan apa adanya Crossref (DOI → "doi" huruf kecil).
type funderOut struct {
	Name  string   `json:"name"`
	DOI   string   `json:"doi,omitempty"`
	Award []string `json:"award,omitempty"`
}

// parseFunder = body works/{doi} → JSON ringkas funder[] ("", bila kosong/
// rusak — jujur, NULL bukan "[]").
func parseFunder(body []byte) string {
	var env struct {
		Message struct {
			Funder []struct {
				Name  string   `json:"name"`
				DOI   string   `json:"DOI"`
				Award []string `json:"award"`
			} `json:"funder"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return "" // body bukan JSON → jujur kosong
	}
	out := make([]funderOut, 0, len(env.Message.Funder))
	for _, f := range env.Message.Funder {
		nama := strings.TrimSpace(f.Name)
		if nama == "" {
			continue // tanpa nama = tak berguna utk sitasi — jujur dilewati
		}
		out = append(out, funderOut{Name: nama, DOI: strings.TrimSpace(f.DOI), Award: f.Award})
	}
	if len(out) == 0 {
		return ""
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "" // mustahil dgn struct polos — jujur kosong
	}
	return string(b)
}

// refetchURL = 1 GET works/{doi} — slash DOI dibiarkan (route Crossref
// menerimanya); polite pool via query mailto (kosong → URL polos).
func refetchURL(doi, mailto string) string {
	u := "https://api.crossref.org/works/" + doi
	if m := strings.TrimSpace(mailto); m != "" {
		u += "?mailto=" + url.QueryEscape(m)
	}
	return u
}

// transient = layak retry 1× (spek: pagu GET terkontrol per percobaan):
// error jaringan / status 0 / 429 / 5xx. 404/4xx lain = keputusan final.
func transient(status int, err error) bool {
	return err != nil || status == 0 || status == 429 || status >= 500
}

// RefetchReport = ringkasan jujur run (log [RINGKASAN] main.go).
type RefetchReport struct {
	Pending       int // DOI menunggu fetch di awal run (resume)
	OK            int // 200 → body tersimpan + funding diproses
	NotFound      int // 404 permanen → selesai tanpa body
	Gagal         int // non-200/404 setelah retry 1× (jujur — diulang run berikut)
	Retry         int // percobaan ulang transien
	FundingSet    int // artikel dpt funding BARU (nol-timpa: 0 bila sudah terisi)
	FundingKosong int // 200 tapi funder[] kosong (jujur — deposit memang tanpa dana)
}

// RunRefetchStage = E3: GET works/{doi} utk DOI pending → simpan body ke
// crossref_works_raw + isi articles.funding (nol-timpa). Urutan per DOI:
// funding DULU → baru simpan raw (crash di tengah → GET ulang di run
// berikut, nol-timpa; tak ada hasil fetch yang hilang).
func RunRefetchStage(st *storage.Store, client PlainGetter, mailto string, logf func(string, ...any)) (RefetchReport, error) {
	var rep RefetchReport

	pending, err := st.RefetchPending()
	if err != nil {
		return rep, fmt.Errorf("baca pending: %w", err)
	}
	rep.Pending = len(pending)
	if logf != nil {
		logf("[refetch] pending=%d · mailto=%q · delay T5 client bawaan (jangan dimatikan)",
			rep.Pending, mailto)
	}

	for i, doi := range pending {
		u := refetchURL(doi, mailto)
		body, status, _, err := client.GetPlain(u, "")
		if transient(status, err) {
			rep.Retry++ // retry 1× transien — pagu 2 GET per DOI
			body, status, _, err = client.GetPlain(u, "")
		}
		now := time.Now()
		switch {
		case err != nil:
			rep.Gagal++
			if e := st.SaveCrossrefWorksRaw(doi, 0, nil, err.Error(), now); e != nil {
				return rep, fmt.Errorf("simpan status error %s: %w", doi, e)
			}
		case status == 0:
			rep.Gagal++
			if e := st.SaveCrossrefWorksRaw(doi, 0, nil, "status 0 tanpa body", now); e != nil {
				return rep, fmt.Errorf("simpan status 0 %s: %w", doi, e)
			}
		case status == 200:
			rep.OK++
			// funding DULU (nol-timpa) → baru simpan body (lihat doc atas)
			if f := parseFunder(body); f == "" {
				rep.FundingKosong++
			} else {
				n, e := st.UpdateFundingByDOI(doi, f)
				if e != nil {
					return rep, fmt.Errorf("tulis funding %s: %w", doi, e)
				}
				rep.FundingSet += int(n)
			}
			if e := st.SaveCrossrefWorksRaw(doi, 200, body, "", now); e != nil {
				return rep, fmt.Errorf("simpan body %s: %w", doi, e)
			}
		case status == 404:
			rep.NotFound++ // permanen — baris 404 menggagalkan fetch ulang
			if e := st.SaveCrossrefWorksRaw(doi, 404, nil, "", now); e != nil {
				return rep, fmt.Errorf("simpan 404 %s: %w", doi, e)
			}
		default: // 4xx/5xx lain setelah retry → jujur, diulang run berikut
			rep.Gagal++
			if e := st.SaveCrossrefWorksRaw(doi, status, nil,
				fmt.Sprintf("HTTP %d setelah retry", status), now); e != nil {
				return rep, fmt.Errorf("simpan HTTP %d %s: %w", status, doi, e)
			}
		}
		if logf != nil && (i+1)%1000 == 0 {
			logf("[refetch] %d/%d · ok=%d 404=%d gagal=%d funding=%d",
				i+1, len(pending), rep.OK, rep.NotFound, rep.Gagal, rep.FundingSet)
		}
	}

	if logf != nil {
		logf("[refetch] selesai: pending=%d ok=%d 404=%d gagal=%d retry=%d funding_set=%d funding_kosong=%d",
			rep.Pending, rep.OK, rep.NotFound, rep.Gagal, rep.Retry,
			rep.FundingSet, rep.FundingKosong)
	}
	return rep, nil
}
