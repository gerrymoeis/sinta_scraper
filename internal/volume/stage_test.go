package volume

import (
	"path/filepath"
	"reflect"
	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
	"strings"
	"sync"
	"testing"
)

// ==== stage_test.go — driver Tahap 3 (fake PlainGetter — mock DB+HTML, tanpa
// jaringan; urutan revisi approve user 14 Okt 2026) ====
//
// 4 kasus: OJS happy (archive paginasi + Crossref H17 + TOC window) Â·
// non-OJS (Crossref derive) Â· archive WAF 403 (parsial jujur) Â· resume skip.

// fakeGetter = PlainGetter tiruan pola ojs.stage_test (map URL â†’ resp);
// seq = urutan respons utk URL (429 lalu 200 — uji retry transien);
// hits = pola GET per URL (diisi bila map disiapkan — uji equivalensi
// serial-vs-paralel Tahap 2; non-thread-safe → pakai syncGetter).
type fakeGetter struct {
	responses map[string]fakeResp
	seq       map[string][]fakeResp
	seqIdx    map[string]int
	gets      int
	hits      map[string]int
}

type fakeResp struct {
	body   []byte
	status int
	final  string
	err    error
}

func (f *fakeGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	f.gets++
	if f.hits != nil {
		f.hits[rawURL]++
	}
	if f.seq != nil {
		if arr, ok := f.seq[rawURL]; ok {
			if f.seqIdx == nil {
				f.seqIdx = map[string]int{}
			}
			i := f.seqIdx[rawURL]
			if i < len(arr) {
				f.seqIdx[rawURL] = i + 1
				r := arr[i]
				return r.body, r.status, r.final, r.err
			}
			r := arr[len(arr)-1] // habis â†’ terakhir diulang
			return r.body, r.status, r.final, r.err
		}
	}
	r, ok := f.responses[rawURL]
	if !ok {
		return nil, 404, rawURL, nil
	}
	return r.body, r.status, r.final, r.err
}

// syncGetter = fakeGetter + mutex: gets/hits/seqIdx non-thread-safe → wajib
// dibungkus saat mock dipakai pool paralel (Tahap 2) — hitungan GET tetap
// utuh, urutan kebebasan worker tak mengubahnya (pola Tahap 1 corpus).
type syncGetter struct {
	mu sync.Mutex
	g  *fakeGetter
}

func (s *syncGetter) GetPlain(rawURL, referer string) ([]byte, int, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.g.GetPlain(rawURL, referer)
}

// seedVolume = jurnal + profil sumber (platform+canonical — input VolumeTargets).
func seedVolume(t *testing.T, st *storage.Store, id int64, platform, canonical, issn string) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: int(id), Name: "Jurnal Test", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	if err := st.UpsertSourceProfile(storage.SourceProfile{
		JournalID: id, Platform: platform, Evidence: "open-journal-systems",
		Confidence: "high", CanonicalURL: canonical,
	}); err != nil {
		t.Fatalf("UpsertSourceProfile: %v", err)
	}
	if issn != "" {
		if _, err := st.UpdateJournalsE7(id, "print_issn", issn); err != nil {
			t.Fatalf("set issn: %v", err)
		}
	}
}

// homeDgnArchive = halaman home OJS dgn link archive absolut.
func homeDgnArchive(base string) []byte {
	return []byte(`<html><body><a href="` + base + `/issue/archive">Archive</a>
` + strings.Repeat("teks home yang cukup panjang. ", 30) + `</body></html>`)
}

// archivePage = halaman archive dgn baris issue (url, teks) + (opsional) offset.
func archivePage(base string, issues [][2]string, offsetNext string) []byte {
	var b strings.Builder
	b.WriteString(`<html><body><ul>`)
	for _, u := range issues {
		b.WriteString(`<li><a href="` + u[0] + `">` + u[1] + `</a></li>`)
	}
	b.WriteString(`</ul>`)
	if offsetNext != "" {
		b.WriteString(`<a href="` + base + `/issue/archive?offset=` + offsetNext + `">Next</a>`)
	}
	b.WriteString(`</body></html>`)
	return []byte(b.String())
}

// tocPage = halaman TOC dgn n artikel unik.
func tocPage(n int) []byte {
	var b strings.Builder
	b.WriteString(`<html><head><title>Vol. 12 No. 1</title></head><body>`)
	for i := 0; i < n; i++ {
		b.WriteString(`<a href="https://x.test/article/view/` + itoaT(100+i) + `">Art</a>`)
	}
	b.WriteString(`</body></html>`)
	return []byte(b.String())
}

// crossrefBody = works items dgn VI+date (pola probep4 select).
func crossrefBody(items ...string) []byte {
	return []byte(`{"message":{"items":[` + strings.Join(items, ",") + `]}}`)
}

func crItem(vol, issue, y, m int) string {
	return `{"volume":"` + itoaT(vol) + `","issue":"` + itoaT(issue) +
		`","published":{"date-parts":[[` + itoaT(y) + `,` + itoaT(m) + `,1]]}}`
}

func itoaT(n int) string {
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

func crossrefURL(issn string) string {
	return "https://api.crossref.org/journals/" + issn +
		"/works?rows=1000&sort=published&order=desc&select=volume,issue,published"
}

// TestStageVolumeStopGraceful — Tahap 2e: (a) stop saat awal stage → gate
// loop di unit ke-0 → STOPPED tanpa GET; (b) stop dipicu di log target →
// unit ke-0 tak diproses → STOPPED "setelah 0/N".
func TestStageVolumeStopGraceful(t *testing.T) {
	t.Run("sebelum mulai", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		stopflag.Request()
		st, err := storage.Open(filepath.Join(t.TempDir(), "stop.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		seedVolume(t, st, 1, "open-journal-systems", "https://j1.test", "")

		f := &fakeGetter{responses: map[string]fakeResp{}}
		rep, err := RunVolumeStage(st, StageConfig{Client: f, RetryDelay: 0})
		if err != nil {
			t.Fatalf("RunVolumeStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if rep.Processed != 0 {
			t.Errorf("Processed = %d — unit ke-0 tak boleh diproses", rep.Processed)
		}
		if f.gets != 0 {
			t.Errorf("GET = %d — mau 0", f.gets)
		}
	})

	t.Run("di tengah", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		st, err := storage.Open(filepath.Join(t.TempDir(), "stop2.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		seedVolume(t, st, 1, "open-journal-systems", "https://j1.test", "")

		f := &fakeGetter{responses: map[string]fakeResp{}}
		logf := func(format string, args ...any) {
			if strings.Contains(format, "[volume] target =") {
				stopflag.Request()
			}
		}
		rep, err := RunVolumeStage(st, StageConfig{Client: f, RetryDelay: 0, Logf: logf})
		if err != nil {
			t.Fatalf("RunVolumeStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.Contains(rep.VerifyMsg, "setelah 0/") {
			t.Errorf("VerifyMsg = %q — mau menyebut 0 unit diproses", rep.VerifyMsg)
		}
		if f.gets != 0 {
			t.Errorf("GET = %d — mau 0", f.gets)
		}
	})

	t.Run("paralel sebelum mulai", func(t *testing.T) {
		stopflag.Reset()
		defer stopflag.Reset()
		stopflag.Request()
		st, err := storage.Open(filepath.Join(t.TempDir(), "stop3.db"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		seedVolume(t, st, 1, "open-journal-systems", "https://j1.test", "")

		f := &fakeGetter{responses: map[string]fakeResp{}}
		rep, err := RunVolumeStage(st, StageConfig{Client: f, RetryDelay: 0, Workers: 4})
		if err != nil {
			t.Fatalf("RunVolumeStage: %v", err)
		}
		if rep.Verified {
			t.Error("Verified = true saat stop")
		}
		if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
			t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
		}
		if rep.Processed != 0 {
			t.Errorf("Processed = %d — unit ke-0 tak boleh diproses", rep.Processed)
		}
		if f.gets != 0 {
			t.Errorf("GET = %d — mau 0 (dispatcher berhenti sebelum antre)", f.gets)
		}
	})
}

// ── Fixtures test paralel (Tahap 2): 4 jurnal campur ──

// seedVolumeParalel = 4 jurnal campur utk equivalensi serial-vs-paralel:
// j1 OJS happy (archive 2 hal + crossref + TOC 3) · j2 non-OJS crossref ·
// j3 OJS tanpa kanonik (NoCanonical — 0 GET) · j4 non-OJS tanpa ISSN (NoISSN).
func seedVolumeParalel(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "par.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	seedVolume(t, st, 1, "ojs", "https://j1.test/index.php/j1", "1234-5678")
	seedVolume(t, st, 2, "custom", "https://j2.test/", "8765-4321")
	seedVolume(t, st, 3, "ojs", "", "")
	seedVolume(t, st, 4, "custom", "https://j4.test/", "")
	return st
}

// volumeParMock = respons mock utk seedVolumeParalel (8 URL GET).
func volumeParMock() map[string]fakeResp {
	base := "https://j1.test/index.php/j1"
	return map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 12 No. 1 (Maret 2025)"},
				{base + "/issue/view/1", "Vol. 11 No. 2 (September 2024)"},
			}, "6"),
			status: 200, final: base + "/issue/archive",
		},
		base + "/issue/archive?offset=6": {
			body:   archivePage(base, [][2]string{{base + "/issue/view/0", "Vol. 11 No. 1 (Maret 2024)"}}, ""),
			status: 200, final: base + "/issue/archive?offset=6",
		},
		crossrefURL("12345678"): {
			body: crossrefBody(
				crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 4),
				crItem(11, 2, 2024, 9), crItem(11, 2, 2024, 9),
				crItem(11, 1, 2024, 3), crItem(11, 1, 2024, 3),
			),
			status: 200, final: crossrefURL("12345678"),
		},
		base + "/issue/view/2": {body: tocPage(3), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1": {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
		base + "/issue/view/0": {body: tocPage(2), status: 200, final: base + "/issue/view/0"},
		crossrefURL("87654321"): {
			body: crossrefBody(
				crItem(5, 2, 2025, 6), crItem(5, 2, 2025, 6),
				crItem(5, 1, 2024, 6),
			),
			status: 200, final: crossrefURL("87654321"),
		},
	}
}

// TestStageVolumeParalel — Tahap 2: pool worker menghasilkan report · pola
// GET · dan tulis DB IDENTIK dgn serial (skala #1 validitas). Bukti paralelisme
// tak mengubah hasil; jalankan dgn `go test -race` utk membuktikan aman-konkuren.
func TestStageVolumeParalel(t *testing.T) {
	stSerial := seedVolumeParalel(t)
	stPar := seedVolumeParalel(t)
	gS := &fakeGetter{responses: volumeParMock(), hits: map[string]int{}}
	gP := &fakeGetter{responses: volumeParMock(), hits: map[string]int{}}

	repS, err := RunVolumeStage(stSerial, StageConfig{Client: gS, RetryDelay: 0}) // Workers=0 → serial
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	repP, err := RunVolumeStage(stPar, StageConfig{Client: &syncGetter{g: gP}, RetryDelay: 0, Workers: 4})
	if err != nil {
		t.Fatalf("paralel: %v", err)
	}
	if !reflect.DeepEqual(repS, repP) {
		t.Errorf("report paralel ≠ serial:\n serial  =%+v\n paralel =%+v", *repS, *repP)
	}
	// Nilai absolut serial (paralel = serial via DeepEqual di atas):
	// 4 jurnal → 2 processed (j1 ojs + j2 crossref), 1 nocanon, 1 noissn,
	// drift 0 (Σ kategori = target),8 GET (1 home + 2 archive + 2 crossref + 3 TOC).
	if repS.Target != 4 || repS.Skip != 0 || repS.NoCanonical != 1 || repS.NoISSN != 1 ||
		repS.Processed != 2 || repS.Partial != 0 || repS.Err != 0 ||
		repS.ArchiveGET != 2 || repS.CrossrefGET != 2 || repS.TOCGET != 3 || !repS.Verified {
		t.Errorf("serial report = %+v — mau target=4 nocanon=1 noissn=1 processed=2 archiveGET=2 crossrefGET=2 tocGET=3 verified=true",
			*repS)
	}
	if !reflect.DeepEqual(gS.hits, gP.hits) {
		t.Errorf("pola GET paralel ≠ serial:\n serial  =%v\n paralel =%v", gS.hits, gP.hits)
	}
	if gS.gets != 8 || gP.gets != 8 {
		t.Errorf("GET serial/paralel = %d/%d — mau 8/8", gS.gets, gP.gets)
	}
	// Tulis DB identik: j1/j2 baris sama; j3/j4 TANPA baris (0 GET, jujur).
	for _, id := range []int64{1, 2, 3, 4} {
		vS, okS, errS := stSerial.VolumeStats(id)
		vP, okP, errP := stPar.VolumeStats(id)
		if errS != nil || errP != nil || okS != okP {
			t.Errorf("j%d VolumeStats err serial/paralel = %v/%v ok = %v/%v", id, errS, errP, okS, okP)
			continue
		}
		if id == 3 || id == 4 {
			if okS {
				t.Errorf("j%d — mau TANPA baris (canonical/ISSN kosong)", id)
			}
			continue
		}
		if !okS || !reflect.DeepEqual(vS, vP) {
			t.Errorf("j%d baris serial ≠ paralel:\n serial  =%+v\n paralel =%+v", id, vS, vP)
		}
	}
}

// TestStageVolumeHappyOJS — archive 2 halaman (offset) + Crossref H17 +
// TOC 3 issue window â†’ baris lengkap, complete=true, Verified=true.
func TestStageVolumeHappyOJS(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j1.test/index.php/j1"
	seedVolume(t, st, 1, "ojs", base, "1234-5678")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 12 No. 1 (Maret 2025)"},
				{base + "/issue/view/1", "Vol. 11 No. 2 (September 2024)"},
			}, "6"),
			status: 200, final: base + "/issue/archive",
		},
		base + "/issue/archive?offset=6": {
			body:   archivePage(base, [][2]string{{base + "/issue/view/0", "Vol. 11 No. 1 (Maret 2024)"}}, ""),
			status: 200, final: base + "/issue/archive?offset=6",
		},
		crossrefURL("12345678"): {
			body: crossrefBody(
				crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 4),
				crItem(11, 2, 2024, 9), crItem(11, 2, 2024, 9),
				crItem(11, 1, 2024, 3), crItem(11, 1, 2024, 3),
			),
			status: 200, final: crossrefURL("12345678"),
		},
		base + "/issue/view/2": {body: tocPage(3), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1": {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
		base + "/issue/view/0": {body: tocPage(2), status: 200, final: base + "/issue/view/0"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if !rep.Verified {
		t.Fatalf("Verified=false: %s", rep.VerifyMsg)
	}
	if rep.Processed != 1 || rep.ArchiveGET != 2 || rep.TOCGET != 3 || rep.CrossrefGET != 1 {
		t.Errorf("processed=%d archiveGET=%d tocGET=%d crossrefGET=%d — mau 1/2/3/1",
			rep.Processed, rep.ArchiveGET, rep.TOCGET, rep.CrossrefGET)
	}

	v, ok, err := st.VolumeStats(1)
	if err != nil || !ok {
		t.Fatalf("VolumeStats: %v ok=%v", err, ok)
	}
	if v.Source != "ojs" || !v.IsComplete {
		t.Errorf("source=%q complete=%v — mau ojs/true", v.Source, v.IsComplete)
	}
	if v.AnchorYear != 2025 || v.WindowStart != 2023 || v.WindowEnd != 2025 {
		t.Errorf("anchor=%d window=%d-%d — mau 2025/2023/2025", v.AnchorYear, v.WindowStart, v.WindowEnd)
	}
	// Resume: run ke-2 = skip + 0 GET.
	getsBefore := g.gets
	rep2, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if rep2.Skip != 1 || g.gets != getsBefore {
		t.Errorf("run2 skip=%d gets=%d (before=%d) — mau skip=1 tanpa GET", rep2.Skip, g.gets, getsBefore)
	}
}

// TestStageVolumeNonOJS — platform custom: tanpa archive/TOC, Crossref derive,
// source='crossref' (approve user 14 Okt).
func TestStageVolumeNonOJS(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedVolume(t, st, 2, "custom", "https://j2.test/", "8765-4321")

	g := &fakeGetter{responses: map[string]fakeResp{
		crossrefURL("87654321"): {
			body: crossrefBody(
				crItem(5, 2, 2025, 6), crItem(5, 2, 2025, 6),
				crItem(5, 1, 2024, 6),
			),
			status: 200, final: crossrefURL("87654321"),
		},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || g.gets != 1 {
		t.Errorf("processed=%d gets=%d — mau 1/1 (crossref saja)", rep.Processed, g.gets)
	}
	v, ok, _ := st.VolumeStats(2)
	if !ok || v.Source != "crossref" || v.AnchorYear != 2025 {
		t.Errorf("got ok=%v source=%q anchor=%d — mau true/crossref/2025", ok, v.Source, v.AnchorYear)
	}
}

// TestStageVolumeArchiveWAF — archive 403: parsial jujur (is_complete=0),
// anchor crossref-only fallback, Verified=false (resume retry).
func TestStageVolumeArchiveWAF(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j3.test/index.php/j3"
	seedVolume(t, st, 3, "ojs", base, "1111-2222")

	g := &fakeGetter{responses: map[string]fakeResp{
		base:                    {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {body: []byte("forbidden"), status: 403, final: base + "/issue/archive"},
		crossrefURL("11112222"): {
			body:   crossrefBody(crItem(7, 1, 2025, 1), crItem(6, 2, 2024, 7)),
			status: 200, final: crossrefURL("11112222"),
		},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Partial != 1 || rep.Verified {
		t.Errorf("partial=%d verified=%v — mau 1/false (archive 403 parsial)", rep.Partial, rep.Verified)
	}
	v, ok, _ := st.VolumeStats(3)
	if !ok || v.IsComplete {
		t.Errorf("ok=%v complete=%v — mau true/false (baris tersimpan parsial)", ok, v.IsComplete)
	}
	if v.AnchorYear != 2025 {
		t.Errorf("anchor=%d — mau 2025 (crossref global fallback)", v.AnchorYear)
	}
}

// TestStageVolumeTOCArticleless — TOC GET 200 tapi 0 artikel (template beda /
// issue kosong): key tetap dlm map (H18 "sudah dicek") â†’ complete=true,
// bukan parsial FOREVER (Gap-A review integrasi).
func TestStageVolumeTOCArticleless(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j5.test/index.php/j5"
	seedVolume(t, st, 5, "ojs", base, "9999-0000")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/9", "Vol. 3 No. 1 (2025)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("99990000"): {
			body:   crossrefBody(crItem(3, 1, 2025, 2), crItem(3, 1, 2025, 2)),
			status: 200, final: crossrefURL("99990000"),
		},
		base + "/issue/view/9": {body: tocPage(0), status: 200, final: base + "/issue/view/9"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 {
		t.Errorf("processed=%d partial=%d — mau 1/0 (TOC 0-artikel = sudah dicek)", rep.Processed, rep.Partial)
	}
	v, ok, _ := st.VolumeStats(5)
	if !ok || !v.IsComplete {
		t.Errorf("ok=%v complete=%v — mau true (H18: TOCable terpenuhi)", ok, v.IsComplete)
	}
	// D2-fix (1 Des 2026): TOC 0-hit → fallback count Crossref (2 items utk
	// vol3no1 → count=2) — D2 kini 2 dgn label count_source=crossref, bukan
	// 0 (data tersedia jangan dibuang; label jujur di IssuesJSON).
	if v.ArticlesPerVolumeAvg != 2 {
		t.Errorf("D2 = %v — mau 2 (fallback count crossref utk TOC 0-hit)", v.ArticlesPerVolumeAvg)
	}
	if !strings.Contains(v.IssuesJSON, `"count_source":"crossref"`) {
		t.Errorf("issues JSON = %s — mau count_source=crossref (label jujur)", v.IssuesJSON)
	}
}

// TestStageVolumeCrossref429Retry — Crossref 429 (rate-limit transien) lalu
// 200: getRetry menangani (Gap-B review integrasi) — processed=1, bukan parsial.
func TestStageVolumeCrossref429Retry(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j6.test/index.php/j6"
	seedVolume(t, st, 6, "ojs", base, "5555-6666")

	g := &fakeGetter{
		responses: map[string]fakeResp{
			base: {body: homeDgnArchive(base), status: 200, final: base},
			base + "/issue/archive": {
				body: archivePage(base, [][2]string{
					{base + "/issue/view/3", "Vol. 2 No. 1 (2025)"},
				}, ""),
				status: 200, final: base + "/issue/archive",
			},
			base + "/issue/view/3": {body: tocPage(2), status: 200, final: base + "/issue/view/3"},
		},
		seq: map[string][]fakeResp{
			crossrefURL("55556666"): {
				{status: 429, final: crossrefURL("55556666")}, // attempt 1
				{body: crossrefBody(crItem(2, 1, 2025, 1)), status: 200,
					final: crossrefURL("55556666")}, // retry
			},
		},
	}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 {
		t.Errorf("processed=%d partial=%d — mau 1/0 (429 transien tertangani retry)", rep.Processed, rep.Partial)
	}
	// Rep menghitung PEMANGGILAN (per jurnal/URL — pola stage); attempt
	// retry internal tak dihitung (GET attempt riil = f.gets utk URL tsb).
	if rep.CrossrefGET != 1 {
		t.Errorf("crossrefGET=%d — mau 1 (panggilan getCrossref; attempt 429+200 dlm getRetry)", rep.CrossrefGET)
	}
	if got := g.gets; got < 5 {
		t.Errorf("gets=%d — mau ≥5 (home+archive+toc+crossref 429+crossref 200)", got)
	}
}

// TestStageVolumeTOC404Permanent — TOC GET 404 permanen (issue dihapus):
// tandai sudah-dicek (Gap-D) → complete=true, bukan parsial FOREVER.
func TestStageVolumeTOC404Permanent(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j7.test/index.php/j7"
	seedVolume(t, st, 7, "ojs", base, "7777-8888")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 4 No. 1 (2025)"},
				{base + "/issue/view/1", "Vol. 3 No. 2 (2024)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("77778888"): {
			body:   crossrefBody(crItem(4, 1, 2025, 3), crItem(3, 2, 2024, 9)),
			status: 200, final: crossrefURL("77778888"),
		},
		base + "/issue/view/2": {body: tocPage(2), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1": {body: []byte("Not Found"), status: 404, final: base + "/issue/view/1"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 {
		t.Errorf("processed=%d partial=%d — mau 1/0 (404 permanen = sudah-dicek)", rep.Processed, rep.Partial)
	}
	v, ok, _ := st.VolumeStats(7)
	if !ok || !v.IsComplete {
		t.Errorf("ok=%v complete=%v — mau true (Gap-D: 404 permanen tak menuntut retry)", ok, v.IsComplete)
	}
}

// TestStageVolumeWindowBulanan — 14 issue dlm window (> cap lama 12):
// semua ter-TOC dgn DefaultMaxTOC=40 (Gap-C) → complete=true, D2 rata2
// semua issue (bukan parsial FOREVER spt dgn cap 12).
func TestStageVolumeWindowBulanan(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j8.test/index.php/j8"
	seedVolume(t, st, 8, "ojs", base, "3333-4444")

	const n = 14 // > 12 (cap lama) — jurnal bulanan mini utk bukti cap 40
	var issues [][2]string
	crItems := make([]string, 0, n)
	for i := 0; i < n; i++ {
		u := base + "/issue/view/" + itoaT(100+i)
		issues = append(issues, [2]string{u, "Vol. " + itoaT(i+1) + " No. 1 (2025)"})
		crItems = append(crItems, crItem(i+1, 1, 2025, 1+(i%12)))
	}
	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, issues, ""), status: 200, final: base + "/issue/archive",
		},
		crossrefURL("33334444"): {
			body:   crossrefBody(crItems...),
			status: 200, final: crossrefURL("33334444"),
		},
	}}
	for i := 0; i < n; i++ {
		u := base + "/issue/view/" + itoaT(100+i)
		g.responses[u] = fakeResp{body: tocPage(5), status: 200, final: u}
	}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 {
		t.Errorf("processed=%d partial=%d — mau 1/0 (14 issue < cap 40)", rep.Processed, rep.Partial)
	}
	if rep.TOCGET != n {
		t.Errorf("tocGET=%d — mau %d (SEMUA issue window ter-TOC)", rep.TOCGET, n)
	}
	v, ok, _ := st.VolumeStats(8)
	if !ok || !v.IsComplete {
		t.Errorf("ok=%v complete=%v — mau true (Gap-C: cap 40 muat window bulanan)", ok, v.IsComplete)
	}
	if v.ArticlesPerVolumeAvg != 5 {
		t.Errorf("D2 = %v — mau 5 (rata2 semua %d issue)", v.ArticlesPerVolumeAvg, n)
	}
}

// TestStageVolumeOJSNoISSN — OJS tanpa ISSN: crossref MUSTAHIL (Gap-E) →
// TANPA set parsial; archive+TOC lengkap → complete=true, 0 crossref GET.
func TestStageVolumeOJSNoISSN(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j9.test/index.php/j9"
	seedVolume(t, st, 9, "ojs", base, "") // tanpa ISSN

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/5", "Vol. 2 No. 1 (2025)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		base + "/issue/view/5": {body: tocPage(3), status: 200, final: base + "/issue/view/5"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 || rep.CrossrefGET != 0 {
		t.Errorf("processed=%d partial=%d crossrefGET=%d — mau 1/0/0 (Gap-E: tanpa ISSN = mustahil, bukan parsial)",
			rep.Processed, rep.Partial, rep.CrossrefGET)
	}
	v, ok, _ := st.VolumeStats(9)
	if !ok || !v.IsComplete || v.Source != "ojs" {
		t.Errorf("ok=%v complete=%v source=%q — mau true/true/ojs", ok, v.IsComplete, v.Source)
	}
	if v.ArticlesPerVolumeAvg != 3 {
		t.Errorf("D2 = %v — mau 3 (TOC archive saja)", v.ArticlesPerVolumeAvg)
	}
}

// TestStageVolumeVol0SkipTOC — baris archive Vol=0 (volno gagal parse) dgn
// URL: TOC TIDAK di-GET (di luar WindowIssues G2 — Minor-1) → tocGET hanya
// utk issue VI valid.
func TestStageVolumeVol0SkipTOC(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://ja.test/index.php/ja"
	seedVolume(t, st, 10, "ojs", base, "1212-3434")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/7", "Vol. 5 No. 1 (2025)"}, // VI valid
				{base + "/issue/view/6", "Desember 2025"},       // Vol=0 (parse gagal)
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("12123434"): {
			body:   crossrefBody(crItem(5, 1, 2025, 3)),
			status: 200, final: crossrefURL("12123434"),
		},
		base + "/issue/view/7": {body: tocPage(2), status: 200, final: base + "/issue/view/7"},
		// view/6 sengaja TIDAK disediakan — bila GET, fakeGetter balas 404
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.TOCGET != 1 {
		t.Errorf("tocGET=%d — mau 1 (Vol=0 di-skip — Minor-1)", rep.TOCGET)
	}
	if rep.Processed != 1 || rep.Partial != 0 {
		t.Errorf("processed=%d partial=%d — mau 1/0", rep.Processed, rep.Partial)
	}
}

// ==== Fix A/B1/D/E/A1 (approve 1 Des 2026 — run volume penuh 16 kegagalan) ====

// TestNextOffsetHostFilter — link offset LINTAS-HOST (scopus.com dlm badan OJS
// — j1710-case) ditolak; offset se-host tetap dipilih.
func TestNextOffsetHostFilter(t *testing.T) {
	current := "https://j.example.org/index.php/x/issue/archive"
	// Hanya lintas-host → "" (fetch page-2 scopus = parsial palsu).
	bodyScopus := `<a href="https://scopus.com/action/showCitFormats?doi=10.1016%2Fj.ijh.2020.01.001&amp;offset=1">Scopus</a>`
	if got := nextOffset(bodyScopus, current); got != "" {
		t.Errorf("nextOffset = %q — mau \"\" (offset lintas-host ditolak)", got)
	}
	// Kandidat se-host menang meski lintas-host ikut ada di badan halaman.
	bodyCampur := bodyScopus +
		`<a href="https://j.example.org/index.php/x/issue/archive?offset=10">Next</a>`
	if got := nextOffset(bodyCampur, current); got != current+"?offset=10" {
		t.Errorf("nextOffset = %q — mau offset se-host", got)
	}
}

// TestStageVolumeCrossrefFallbackEISSN — Fix-D: print 404 permanen → fallback
// e-ISSN 200 (j4957-case: 20891790→404, 26228645→139 rows) → processed,
// 2 crossref GET, tanpa parsial.
func TestStageVolumeCrossrefFallbackEISSN(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedVolume(t, st, 11, "custom", "https://j11.test/", "2089-1790")
	if _, err := st.UpdateJournalsE7(11, "electronic_issn", "2622-8645"); err != nil {
		t.Fatalf("set e-issn: %v", err)
	}

	g := &fakeGetter{responses: map[string]fakeResp{
		crossrefURL("20891790"): {body: []byte("Not Found"), status: 404, final: crossrefURL("20891790")},
		crossrefURL("26228645"): {
			body:   crossrefBody(crItem(3, 1, 2025, 6), crItem(3, 1, 2025, 6)),
			status: 200, final: crossrefURL("26228645"),
		},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.CrossrefGET != 2 || !rep.Verified {
		t.Errorf("processed=%d crossrefGET=%d verified=%v — mau 1/2/true (fallback e-ISSN)",
			rep.Processed, rep.CrossrefGET, rep.Verified)
	}
	v, ok, _ := st.VolumeStats(11)
	if !ok || v.Source != "crossref" || v.AnchorYear != 2025 {
		t.Errorf("ok=%v source=%q anchor=%d — mau true/crossref/2025", ok, v.Source, v.AnchorYear)
	}
}

// TestStageVolumeHome403CrossrefOnly — Fix-A1: home 403 PERMENEN (WAF —
// j1614-case, solver hybrid sudah gagal) → archive dilewati, crossref-only
// derive + provenance home_status=403 → complete, source=crossref, 0 archive
// GET; transien (status=0 — j16/j681-case) TETAP Err rerun.
func TestStageVolumeHome403CrossrefOnly(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j12.test/index.php/j12"
	seedVolume(t, st, 12, "ojs", base, "2442-3084")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: []byte("forbidden"), status: 403, final: base},
		crossrefURL("24423084"): {
			body: crossrefBody(
				crItem(7, 2, 2026, 5), crItem(7, 1, 2026, 1), crItem(6, 2, 2025, 8)),
			status: 200, final: crossrefURL("24423084"),
		},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 || rep.Err != 0 || !rep.Verified {
		t.Errorf("processed=%d partial=%d err=%d verified=%v — mau 1/0/0/true (A1: 403 permanen)",
			rep.Processed, rep.Partial, rep.Err, rep.Verified)
	}
	if g.gets != 2 {
		t.Errorf("gets=%d — mau 2 (home + crossref; TANPA archive/TOC GET)", g.gets)
	}
	v, ok, _ := st.VolumeStats(12)
	if !ok || v.Source != "crossref" || !v.IsComplete || v.AnchorYear != 2026 {
		t.Errorf("ok=%v source=%q complete=%v anchor=%d — mau true/crossref/true/2026",
			ok, v.Source, v.IsComplete, v.AnchorYear)
	}
	if !strings.Contains(v.ProvenanceJSON, `"home_status":403`) {
		t.Errorf("provenance = %s — mau home_status=403 (jujur)", v.ProvenanceJSON)
	}
}

// TestStageVolumeHome0TetapErr — home status=0 (transien jaringan — j16/j681
// -case) TETAP Err rerun; bukan crossref-only (bukan fakta permanen).
func TestStageVolumeHome0TetapErr(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j15.test/index.php/j15"
	seedVolume(t, st, 15, "ojs", base, "0852-0682")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: nil, status: 0, final: base, err: errJaringanTiruan{}},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Err != 1 || rep.Processed != 0 || rep.Verified {
		t.Errorf("err=%d processed=%d verified=%v — mau 1/0/false (transien = rerun)",
			rep.Err, rep.Processed, rep.Verified)
	}
}

// errJaringanTiruan = error jaringan tiruan utk uji jalur transien (status=0).
type errJaringanTiruan struct{}

func (errJaringanTiruan) Error() string { return "network tiruan" }

// TestStageVolumeNonOJSCrossref404Permanen — Fix-B1: non-OJS + ISSN tak
// terdaftar di Crossref (404 permanen — j687-case) → kategori jujur NoISSN
// (0 Err, tanpa baris), VERIFIED=true.
func TestStageVolumeNonOJSCrossref404Permanen(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedVolume(t, st, 13, "wordpress", "https://j13.test/", "1410-7767")

	g := &fakeGetter{responses: map[string]fakeResp{
		crossrefURL("14107767"): {body: []byte("Not Found"), status: 404, final: crossrefURL("14107767")},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.NoISSN != 1 || rep.Err != 0 || rep.Processed != 0 || !rep.Verified {
		t.Errorf("noISSN=%d err=%d processed=%d verified=%v — mau 1/0/0/true (B1: jujur)",
			rep.NoISSN, rep.Err, rep.Processed, rep.Verified)
	}
	if _, ok, _ := st.VolumeStats(13); ok {
		t.Error("baris volume stats ADA — mau TIDAK ADA (NoISSN: 0 GET tulis)")
	}
}

// TestStageVolumeCrossref404PermanenOJS — Fix-E: OJS dgn archive+TOC lengkap
// tapi Crossref 404 permanen (j679-case: print=e=23382732) → TIDAK parsial →
// complete=true; provenance crossref_ok=false jujur.
func TestStageVolumeCrossref404PermanenOJS(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j14.test/index.php/j14"
	seedVolume(t, st, 14, "ojs", base, "2338-2732")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 58 No. 3 (2026)"},
				{base + "/issue/view/1", "Vol. 58 No. 2 (2026)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("23382732"): {body: []byte("Not Found"), status: 404, final: crossrefURL("23382732")},
		base + "/issue/view/2":  {body: tocPage(2), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1":  {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Processed != 1 || rep.Partial != 0 || !rep.Verified {
		t.Errorf("processed=%d partial=%d verified=%v — mau 1/0/true (404 permanen ≠ parsial)",
			rep.Processed, rep.Partial, rep.Verified)
	}
	v, ok, _ := st.VolumeStats(14)
	if !ok || !v.IsComplete {
		t.Errorf("ok=%v complete=%v — mau true (archive+TOC dasar completeness)", ok, v.IsComplete)
	}
	if !strings.Contains(v.ProvenanceJSON, `"crossref_ok":false`) {
		t.Errorf("provenance = %s — mau crossref_ok=false (jujur)", v.ProvenanceJSON)
	}
}

// TestStageVolumeScopeJournalIDs — flag -journal utk volume: target DI-SARING
// sebelum rep.Target (drift-check stageVerify tetap cocok), jurnal di luar
// scope TAK disentuh (0 GET, tanpa baris); scope ID tak ada = error target
// kosong (bukan jalan penuh 261).
func TestStageVolumeScopeJournalIDs(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j21.test/index.php/j21"
	seedVolume(t, st, 21, "ojs", base, "2089-1790")
	seedVolume(t, st, 22, "custom", "https://j22.test/", "1410-2331")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/1", "Vol. 3 No. 1 (2025)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		base + "/issue/view/1": {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
		crossrefURL("20891790"): {
			body:   crossrefBody(crItem(3, 1, 2025, 2)),
			status: 200, final: crossrefURL("20891790"),
		},
	}}

	rep, err := RunVolumeStage(st, StageConfig{
		Client: g, RetryDelay: 0, JournalIDs: []int64{21}, Refresh: true,
	})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if rep.Target != 1 || rep.Processed != 1 || !rep.Verified {
		t.Errorf("target=%d processed=%d verified=%v — mau 1/1/true (scope -journal)",
			rep.Target, rep.Processed, rep.Verified)
	}
	// GET hanya utk j21: home + archive + crossref + TOC (j22 = 0).
	if rep.ArchiveGET != 1 || rep.CrossrefGET != 1 || rep.TOCGET != 1 {
		t.Errorf("archive=%d crossref=%d toc=%d — mau 1/1/1 (hanya j21)",
			rep.ArchiveGET, rep.CrossrefGET, rep.TOCGET)
	}
	if _, ok, _ := st.VolumeStats(22); ok {
		t.Error("j22 punya baris volume — mau TIDAK ADA (di luar scope -journal)")
	}
	// Scope ID tak ada di DB → error eksplisit (target kosong), bukan run penuh.
	if _, err := RunVolumeStage(st, StageConfig{
		Client: g, RetryDelay: 0, JournalIDs: []int64{999},
	}); err == nil {
		t.Error("scope ID 999 tak ada — mau error target kosong")
	}
}

// TestStageVolumeUnknownIkutOJS — S6 (keputusan user 15 Des 2026): platform
// "unknown" dgn canonical ikut jalur OJS (home → archive → TOC), BUKAN
// crossref-only — akar blocker issue_url (stage.go lama: platform≠ojs →
// archive GET tak pernah dicoba). Gagal jalur OJS → crossref-only jujur
// (perilaku lama tetap, lihat Fix-A1).
func TestStageVolumeUnknownIkutOJS(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j9.test/index.php/j9"
	seedVolume(t, st, 9, "unknown", base, "9999-8888")

	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 12 No. 1 (Maret 2025)"},
				{base + "/issue/view/1", "Vol. 11 No. 2 (September 2024)"},
			}, "6"),
			status: 200, final: base + "/issue/archive",
		},
		base + "/issue/archive?offset=6": {
			body:   archivePage(base, [][2]string{{base + "/issue/view/0", "Vol. 11 No. 1 (Maret 2024)"}}, ""),
			status: 200, final: base + "/issue/archive?offset=6",
		},
		crossrefURL("99998888"): {
			body: crossrefBody(
				crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 4),
				crItem(11, 2, 2024, 9), crItem(11, 2, 2024, 9),
				crItem(11, 1, 2024, 3), crItem(11, 1, 2024, 3),
			),
			status: 200, final: crossrefURL("99998888"),
		},
		base + "/issue/view/2": {body: tocPage(3), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1": {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
		base + "/issue/view/0": {body: tocPage(2), status: 200, final: base + "/issue/view/0"},
	}}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if !rep.Verified {
		t.Fatalf("Verified=false: %s", rep.VerifyMsg)
	}
	if rep.Processed != 1 || rep.ArchiveGET != 2 || rep.TOCGET != 3 || rep.CrossrefGET != 1 {
		t.Errorf("processed=%d archiveGET=%d tocGET=%d crossrefGET=%d — mau 1/2/3/1 (unknown ikut jalur OJS)",
			rep.Processed, rep.ArchiveGET, rep.TOCGET, rep.CrossrefGET)
	}
	v, ok, _ := st.VolumeStats(9)
	if !ok || v.Source != "ojs" || !strings.Contains(v.IssuesJSON, "/issue/view/") {
		t.Errorf("ok=%v source=%q issue_url terisi=%v — mau true/ojs/true (URL issue hanya dari archive)",
			ok, v.Source, strings.Contains(v.IssuesJSON, "/issue/view/"))
	}
}

// TestStageVolumeResumeWindowTanpaIssueURL — S6 (keputusan user 15 Des 2026):
// aturan resume BARU: is_complete=1 TAPI window tanpa SATUPUN issue_url →
// layak proses ulang (bukti 32-blocker: jalur crossref-only tak pernah
// mengisi issue_url); complete DENGAN issue_url tetap skip (aturan lama utuh).
func TestStageVolumeResumeWindowTanpaIssueURL(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://jr.test/index.php/jr"
	seedVolume(t, st, 7, "unknown", base, "7777-6666")

	// Baris lengkap DENGAN issue_url → skip + 0 GET (aturan lama utuh).
	if err := st.UpsertVolumeStats(storage.VolumeStatsRow{
		JournalID: 7, AnchorYear: 2025, WindowStart: 2023, WindowEnd: 2025,
		IssuesJSON:     `[{"vol":12,"no":1,"year":2025,"issue_url":"https://jr.test/issue/view/2"}]`,
		Source:         "ojs",
		IsComplete:     true,
		ProvenanceJSON: `{"uji":"s6"}`,
	}); err != nil {
		t.Fatalf("seed complete+issue_url: %v", err)
	}
	g := &fakeGetter{responses: map[string]fakeResp{
		base: {body: homeDgnArchive(base), status: 200, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 12 No. 1 (Maret 2025)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("77776666"): {
			body:   crossrefBody(crItem(12, 1, 2025, 3), crItem(12, 1, 2025, 3)),
			status: 200, final: crossrefURL("77776666"),
		},
		base + "/issue/view/2": {body: tocPage(3), status: 200, final: base + "/issue/view/2"},
	}}
	rep1, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	if rep1.Skip != 1 || g.gets != 0 {
		t.Errorf("run1 skip=%d gets=%d — mau 1/0 (complete + issue_url = skip)", rep1.Skip, g.gets)
	}

	// Baris lengkap TANPA issue_url (pola crossref-only — 32-blocker) →
	// PROSES ULANG walau is_complete=1.
	if err := st.UpsertVolumeStats(storage.VolumeStatsRow{
		JournalID: 7, AnchorYear: 2025, WindowStart: 2023, WindowEnd: 2025,
		IssuesJSON:     `[{"vol":12,"no":1,"year":2025}]`,
		Source:         "crossref",
		IsComplete:     true,
		ProvenanceJSON: `{"uji":"s6"}`,
	}); err != nil {
		t.Fatalf("seed complete-tanpa-issue_url: %v", err)
	}
	getsBefore := g.gets
	rep2, err := RunVolumeStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("run2: %v", err)
	}
	if rep2.Skip != 0 || g.gets <= getsBefore {
		t.Errorf("run2 skip=%d gets=%d (before=%d) — mau skip=0 + GET (window tanpa issue_url = layak proses ulang)",
			rep2.Skip, g.gets, getsBefore)
	}
}
