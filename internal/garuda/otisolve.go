package garuda

// Probe A (approve user 4 Okt 2026 — doc 35 §6, laporan "pure-Go lintas-OS"):
// solver challenge Cloudflare murni-Go, TANPA Python/nodriver — chromedp
// menjalankan browser Chromium ADAPTIF bawaan-OS (approve #4: Chrome bila ada,
// lalu Edge, lalu Chromium; bila tak ada = error jujur) dgn:
//   - daftar flag MIRROR nodriver (fakta nodriver/core/config.py:116-129,174-200)
//   - TANPA --enable-automation (pembeda chromedp-gagal 2× vs nodriver-sukses;
//     flag itu hanya ada di chromedp.DefaultExecAllocatorOptions — TIDAK kita pakai)
//   - port debug SPESIFIK (≠0) + transport PORT+WS via remote.WebSocket —
//     fakta MDN/Chromium issue 40685960: port=0 / pipe → navigator.webdriver
//     =true (widget Turnstile tolak mount); port spesifik = false. Inilah
//     pembeda chromedp-gagal vs nodriver-sukses (probe 4 Okt), BUKAN flag
//   - headed (nodriver headless = GAGAL, headed = SOLVED — doc 34 §6c)
//   - strategi tunggu mirror solve_cf.py (judul bersih + settle 1,5 dtk)
// BrowserSolve = drop-in solverFunc (kontrak identik runSolver: cookie, ua, err)
// — integrasi ke Hybrid = satu baris bila probe menang.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	remote "github.com/chromedp/chromedp/remote"
)

const (
	solveTimeout = 45 * time.Second // nodriver solve = 7,5 s; 45 s = margin 6×
	browserEnv   = "SINTA_BROWSER"  // override path browser (utk probe ronde 2)
)

// FindBrowser = browser Chromium ADAPTIF (approve user 4 Okt #4: "kalau ada
// chrome boleh chrome, kalau hanya ada edge ya edge, kalau bisa chromium ya
// chromium; tak ada = jujur bilang tidak bisa"). Env SINTA_BROWSER (path
// absolut) menang bila di-set. Error memuat daftar kandidat yg dicek.
func FindBrowser() (string, error) {
	if p := os.Getenv(browserEnv); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%q tidak bisa diakses: %w", browserEnv, p, err)
		}
		return p, nil
	}
	var checked []string
	for _, cand := range browserCandidates(runtime.GOOS) {
		checked = append(checked, cand)
		if filepath.IsAbs(cand) || strings.ContainsAny(cand, `/\`) {
			if _, err := os.Stat(cand); err == nil {
				return cand, nil
			}
			continue
		}
		if p, err := exec.LookPath(cand); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("browser Chromium (Chrome/Edge/Chromium) tak ditemukan utk GOOS=%s — dicek: %s; install salah satu atau set %s=<path> (tanpa browser Chromium, solve challenge = TIDAK BISA)",
		runtime.GOOS, strings.Join(checked, ", "), browserEnv)
}

// browserCandidates = kandidat path/nama per GOOS, urut ADAPTIF (approve #4):
// **Chrome → Edge → Chromium** per OS (siapa pun yg ada dipakai; dua-duanya
// Chromium + CDP). Safari & Firefox mustahil — tak punya CDP (fakta doc 35 §6).
func browserCandidates(goos string) []string {
	switch goos {
	case "windows":
		var chrome, edge []string
		for _, env := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "PROGRAMW6432", "LOCALAPPDATA"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			chrome = append(chrome, filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"))
			edge = append(edge, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
		chrome = append(chrome, "chrome.exe")
		edge = append(edge, "msedge.exe")
		return append(chrome, append(edge, "chromium.exe", "chromium")...)
	case "darwin":
		home := os.Getenv("HOME")
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
			filepath.Join(home, "Applications", "Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"),
			filepath.Join(home, "Applications", "Chromium.app", "Contents", "MacOS", "Chromium"),
		}
	default: // linux, *bsd, dll
		return []string{
			"google-chrome", "google-chrome-stable", "google-chrome-beta", "google-chrome-unstable",
			"microsoft-edge", "microsoft-edge-stable",
			"chromium", "chromium-browser",
		}
	}
}

// otiFlag = satu flag peluncuran. Value "" = switch polos (--nama);
// Value terisi = --nama=nilai.
type otiFlag struct {
	Name  string
	Value string
}

// otiFlags = MIRROR PERSIS nodriver Config._default_browser_args + __call__
// (fakta config.py:116-129,174-200; nodriver mengurutkan argumen — urutan di
// sini bebas). TIDAK ada --enable-automation & --headless di sini — dua-duanya
// sinyal deteksi / membuat gagal (doc 34 §6c baris 4-7).
func otiFlags() []otiFlag {
	return []otiFlag{
		{Name: "remote-allow-origins", Value: "*"},
		{Name: "no-first-run"},
		{Name: "no-service-autorun"},
		{Name: "no-default-browser-check"},
		{Name: "homepage", Value: "about:blank"},
		{Name: "no-pings"},
		{Name: "password-store", Value: "basic"},
		{Name: "disable-infobars"},
		{Name: "disable-breakpad"},
		{Name: "disable-dev-shm-usage"},
		{Name: "disable-session-crashed-bubble"},
		{Name: "disable-search-engine-choice-screen"},
		{Name: "disable-features", Value: "IsolateOrigins,site-per-process"},
	}
}

// otiAllocOpts = opsi chromedp: ExecPath browser + flag mirror nodriver +
// remote.WebSocket + port debug SPESIFIK (≠0). FAKTA KUNCI (MDN + Chromium
// issue 40685960): --remote-debugging-port=0 / --remote-debugging-pipe MEMBUAT
// navigator.webdriver=true; port spesifik = false — itulah pembeda kenapa
// nodriver (port acak spesifik) lolos & chromedp default (pipe/port-0) gagal
// (fakta probe 4 Okt: wd true/true/false). TANPA chromedp.DefaultExecAllocatorOptions
// (yg memasang enable-automation + headless).
func otiAllocOpts(execPath string) ([]chromedp.ExecAllocatorOption, error) {
	port, err := freeDebugPort()
	if err != nil {
		return nil, fmt.Errorf("port debug: %w", err)
	}
	opts := []chromedp.ExecAllocatorOption{
		chromedp.ExecPath(execPath),
		remote.WebSocket,
		chromedp.Flag("remote-debugging-port", port),
	}
	for _, f := range otiFlags() {
		if f.Value == "" {
			opts = append(opts, chromedp.Flag(f.Name, true))
		} else {
			opts = append(opts, chromedp.Flag(f.Name, f.Value))
		}
	}
	return opts, nil
}

// freeDebugPort = port TCP bebas 127.0.0.1 (paritas nodriver util.free_port).
// WAJIB spesifik ≠ 0 — lihat otiAllocOpts. Risiko race port dicuri diterima
// (nodriver pun sama).
func freeDebugPort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}

// BrowserSolve = solve challenge Cloudflare 1 URL via browser bawaan-OS →
// cookie (semua cookie host target, header "k=v; k2=v2") + UA browser sungguhan.
// Gagal = error (kontrak identik runSolver — drop-in solverFunc).
func BrowserSolve(rawURL string) (string, string, error) {
	exe, err := FindBrowser()
	if err != nil {
		return "", "", err
	}
	allocOpts, err := otiAllocOpts(exe)
	if err != nil {
		return "", "", err
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	ctx, cancel := context.WithTimeout(browserCtx, solveTimeout)
	defer cancel()

	host := hostOf(rawURL)
	diag := os.Getenv("SINTA_OTI_DIAG") != ""
	var cookie, title string
	var cleanAt time.Time
	tick := 0
	wait := chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		for {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("solve timeout %s (%s) — judul terakhir: %q", host, err, title)
			}
			tick++
			// cookie cf_clearance = kebenaran mutlak (python: baca via CDP juga)
			res, err := cdp.Call(ctx, t, network.GetCookies, network.GetCookiesParams{})
			if err == nil {
				if s := joinCookies(res.Cookies, host); s != "" {
					cookie = s
					return nil
				}
			}
			// mirror solve_cf.py: judul bersih ("just a moment" hilang) +
			// settle 1,5 dtk → baca cookie final
			if s, terr := chromedp.Evaluate[string](`document.title`)(ctx, t); terr == nil {
				title = s
			}
			challenged := strings.Contains(strings.ToLower(title), "just a moment")
			if title != "" && !challenged {
				if cleanAt.IsZero() {
					cleanAt = time.Now()
				}
				if time.Since(cleanAt) >= 1500*time.Millisecond {
					if res, err := cdp.Call(ctx, t, network.GetCookies, network.GetCookiesParams{}); err == nil {
						cookie = joinCookies(res.Cookies, host)
					}
					return nil
				}
			} else {
				cleanAt = time.Time{}
			}
			if diag && (tick%3 == 0 || tick%15 == 0) {
				if s, derr := chromedp.Evaluate[string](`JSON.stringify({t:document.title,v:document.visibilityState,f:document.hasFocus(),wd:navigator.webdriver,fr:window.frames.length})`)(ctx, t); derr == nil {
					fmt.Fprintf(os.Stderr, "otidiag t=%ds %s\n", tick*400/1000, s)
				}
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("solve timeout %s (%s) — judul terakhir: %q", host, ctx.Err(), title)
			case <-time.After(400 * time.Millisecond):
			}
		}
	})
	// navigasi (1 GET — reload pasca-solve ikut dihitung server) + tunggu cookie
	if err := chromedp.Do(ctx, chromedp.Navigate(rawURL), wait); err != nil {
		return "", "", err
	}
	ua, err := chromedp.Run(ctx, chromedp.Evaluate[string](`navigator.userAgent`))
	if err != nil {
		ua = ""
	}
	return cookie, ua, nil
}

// settleWait = jeda tenang setelah halaman dinyatakan bersih (mirror
// solve_cf.py: settle 1,5 dtk sebelum membaca cookie/body final).
const settleWait = 1500 * time.Millisecond

// docResp = 1 tangkapan respons dokumen utama (CDP Network.responseReceived).
type docResp struct {
	id     network.RequestID
	status int
	url    string
	mime   string
}

// matikanRuntimeConsole = matikan domain Runtime CDP (runtime.Disable).
//
// PERLU KELAS SafeLine 468 (fakta 29 Nov 2026 — lihat belajar/current/44 §5):
// chromedp memanggil runtime.Enable (chromedp.go:580) → Chrome WAJIB
// menserialisasi argumen console.* ke event Runtime.consoleAPICalled →
// console.table(50 objek × 500 key) melonjak dari 0.3 ms jadi 34-45 ms →
// performanceChecker milik devtools-detector AEPKILL
// (tablePrintTime > maxPrintTime*10) = TRUE → DevtoolsDetector broadcast
// isOpen → check-27 skor 100 → guard O().score>=100 → "Debugging Detected".
// Terukur: Chrome TANPA CDP (visible) table 0.3 vs log 0.1 = false; dengan
// CDP table 45.4 vs log 0.4 = true. Jadi FALSE POSITIVE akibat alat kita
// sendiri — DevTools memang tak terbuka.
//
// Setelah dimatikan: console.table kembali 0.1 ms (secepat browser biasa) →
// skor <100 → verify lolos (terbukti bodysmoke: judul artikel asli, tanpa
// "Debugging Detected").
//
// WAJIB dipanggil SESUDAH dokumen terbentuk: runtime.Enable chromedp terjadi
// saat attachTarget, dan executionContextCreated dokumen hanya tercatat selama
// Runtime aktif → bila dimatikan SEBELUM navigasi, execContexts kosong →
// ensureFrame() gagal → chromedp.Click timeout (teruji 29 Nov).
// Setelah dokumen jadi, mematikan Runtime TIDAK menghapus map execContexts
// (event berhenti, isi map tetap) → Click tetap jalan. Evaluate tetap aman
// karena chromedp tak mengisi ExecutionContextID (eval.go) → pakai context
// default. Network domain terpisah → event & GetResponseBody tetap jalan.
func matikanRuntimeConsole(ctx context.Context, t *chromedp.Target) error {
	_, err := cdp.Call(ctx, t, cdpruntime.Disable, cdp.Empty{})
	return err
}

// masihChallenge = body masih halaman ujian SafeLine, BUKAN artikel.
// Penanda: <title id="slg-title"> (ada di HTML statis halaman challenge) dan
// #slg-box (dibuat challenge.js) — keduanya tak ada di halaman artikel OJS.
//
// PERLU karena navigasi terakhir ke artikel TANPA event Network.responseReceived
// (teramati 29 Nov: sesudah verify, reload ke artikel tak mengirim event
// Document → `doc` menunjuk halaman decrypt basi → body CDP = challenge walau
// DOM sudah artikel). Pada titik ready, DOM sudah terbukti bersih (title
// terisi & #slg-box hilang) → body DOM dipakai sbg gantinya.
func masihChallenge(b []byte) bool {
	return bytes.Contains(b, []byte(`id="slg-title"`)) ||
		bytes.Contains(b, []byte(`id="slg-box"`)) ||
		bytes.Contains(b, []byte("Dynamic Decrypting"))
}

// BrowserBody = GET 1 URL PENUH lewat browser bawaan-OS, lalu membaca ISI
// RESPON DOKUMEN ASLI via CDP → (status, body, URL final).
//
// Dipakai Hybrid sbg LANGKAH TERAKHIR bila HTTP+cookie tetap challenge —
// kelas SafeLine 468 (fakta 29 Nov): sl-session sudah ada SEBELUM solve jadi
// BrowserSolve cepat kembali dgn cookie mentah → confirm 468 terus. Beda dgn
// BrowserSolve, fungsi ini TIDAK berhenti saat cookie ada; ia menunggu judul
// halaman benar-benar bersih (challenge.js SafeLine location.reload() setelah
// solve → dokumen BARU = halaman asli), baru membaca body via
// network.GetResponseBody (bytes apa adanya — HTML maupun %PDF).
//
// SafeLine mode "Confirm You Are Human" menunggu KLIK pada #sl-check (elemen
// dibuat challenge.js — tak ada di HTML mentah; fakta bodysmoke 29 Nov: judul
// kosong 45 dtk). Klik memakai chromedp.Click = Input.dispatchMouseEvent
// CDP ASLI (mousePressed + mouseReleased di pusat elemen — chromedp
// MouseClickXY TANPA mouseMoved; keduanya tetap isTrusted=true krn event
// datang dari pipeline input browser, dan challenge.js memang menuntut
// isTrustedInputEvent) dgn cooldown, bukan .click() sintetis JS. Faktanya
// cukup: run 30 Nov 91,6% konversi tanpa gerak mouse tambahan.
//
// Jujur bila gagal: body CDP ter-evict → pakai DOM dgn STATUS jaringan
// (bukan mengarang 200); tak ada tangkapan dokumen → error.
func BrowserBody(rawURL string) (int, []byte, string, error) {
	exe, err := FindBrowser()
	if err != nil {
		return 0, nil, "", err
	}
	allocOpts, err := otiAllocOpts(exe)
	if err != nil {
		return 0, nil, "", err
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	ctx, cancel := context.WithTimeout(browserCtx, solveTimeout)
	defer cancel()

	// Langganan event SEBELUM navigasi — dok. chromedp v0.19: "subscription
	// starts when Events returns" (pengganti ListenTarget) sehingga tangkapan
	// Network.responseReceived pertama tak kelewat.
	events := chromedp.Events(ctx, network.ResponseReceived)
	// Diagnosa (SINTA_OTI_DIAG): konsol browser — menunjukkan kenapa challenge
	// tak pernah selesai (script gagal dimuat / verify ditolak / dsb).
	if os.Getenv("SINTA_OTI_DIAG") != "" {
		msgs := chromedp.Console(ctx)
		go func() {
			for m, err := range msgs {
				if err != nil {
					return
				}
				fmt.Fprintf(os.Stderr, "oticonsole %s: %.300s\n", m.Type, m.Text)
			}
		}()
	}
	var (
		mu  sync.Mutex
		doc *docResp // respons dokumen TERAKHIR (post-reload = halaman asli)
	)
	go func() {
		for ev, err := range events {
			if err != nil {
				if os.Getenv("SINTA_OTI_DIAG") != "" {
					fmt.Fprintf(os.Stderr, "otidiag events EXIT: %v\n", err)
				}
				return
			}
			if ev.Type != network.ResourceTypeDocument || ev.Response == nil {
				continue
			}
			if u := ev.Response.URL; u == "" || u == "about:blank" {
				continue
			}
			mu.Lock()
			doc = &docResp{id: ev.RequestID, status: int(ev.Response.Status), url: ev.Response.URL, mime: ev.Response.MimeType}
			d := doc
			mu.Unlock()
			if os.Getenv("SINTA_OTI_DIAG") != "" {
				fmt.Fprintf(os.Stderr, "otidiag doc-update status=%d mime=%s url=%.100s\n", d.status, d.mime, d.url)
			}
		}
	}()

	// Network.enable wajib sebelum Navigate — tanpa itu event tak dikirim.
	enable := chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, network.Enable, network.EnableParams{})
		return err
	})

	var (
		st    int
		body  []byte
		final string
		title string
	)
	cleanAt := time.Time{}   // kapan halaman terakhir dinyatakan bersih
	lastClick := time.Time{} // cooldown klik #sl-check (SafeLine)
	rtOff := false           // Runtime CDP sudah dimatikan? (sekali saja)
	tick := 0
	diag := os.Getenv("SINTA_OTI_DIAG") != ""
	wait := chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		for {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("baca body timeout %s — judul terakhir: %q", err, title)
			}
			tick++
			// Matikan domain Runtime CDP TEPAT SEKALI, di iterasi pertama.
			// Tanpa ini performanceChecker devtools-detector melihat
			// console.table lambat (45 ms vs 0.1 ms) → skor 100 → verify
			// SafeLine selalu "Debugging Detected" (lihat matikanRuntimeConsole).
			// Aman di sini: Navigate sudah menunggu load → executionContextCreated
			// dokumen sudah tercatat → map execContexts terisi → Click nanti jalan.
			if !rtOff {
				if err := matikanRuntimeConsole(ctx, t); err == nil {
					rtOff = true
					// Tahan klik pertama: detect loop (500 ms) butuh 1-2 putaran
					// dgn console cepat agar skor turun <100 sebelum #sl-check diklik.
					lastClick = time.Now()
					if diag {
						fmt.Fprintf(os.Stderr, "otidiag runtime.disable (performanceChecker netral) t=%ds\n", tick*400/1000)
					}
				} else if diag {
					fmt.Fprintf(os.Stderr, "otidiag runtime.disable GAGAL: %v\n", err)
				}
			}
			if s, terr := chromedp.Evaluate[string](`document.title`)(ctx, t); terr == nil {
				title = s
			}
			// Panel challenge SafeLine (#slg-box) = penanda "masih di halaman
			// ujian" — cookie TIDAK dipakai sbg penanda (sl-session sudah ada
			// sebelum solve; itulah akar kegagalan otismoke utk kelas ini).
			slg := false
			if b, berr := chromedp.Evaluate[bool](`!!document.getElementById("slg-box")`)(ctx, t); berr == nil {
				slg = b
			}
			// SafeLine "Confirm You Are Human": panel terbuka tapi TAK pernah
			// selesai sendiri — tombol #sl-check (dibuat challenge.js) menunggu
			// klik manusia. Klik sekali dgn cooldown 4 dtk (verify → reload
			// ~2-3 dtk; bila gagal tombol "Confirm" muncul lagi → klik ulang).
			if slg && time.Since(lastClick) >= 4*time.Second {
				if vis, verr := chromedp.Evaluate[bool](`(function(){var b=document.getElementById("sl-check");return !!b&&b.offsetParent!==null})()`)(ctx, t); verr == nil && vis {
					if _, cerr := chromedp.Click("#sl-check")(ctx, t); cerr == nil {
						lastClick = time.Now()
						if diag {
							fmt.Fprintf(os.Stderr, "otidiag klik #sl-check t=%ds\n", tick*400/1000)
						}
					} else if diag {
						fmt.Fprintf(os.Stderr, "otidiag klik #sl-check GAGAL: %v\n", cerr)
					}
				}
			}
			ready := title != "" && !slg && !strings.Contains(strings.ToLower(title), "just a moment")
			if ready {
				if cleanAt.IsZero() {
					cleanAt = time.Now()
				}
				if time.Since(cleanAt) >= settleWait {
					mu.Lock()
					d := doc
					mu.Unlock()
					if d == nil {
						return fmt.Errorf("baca body: tangkapan respons dokumen kosong (Network.enable?)")
					}
					res, gerr := cdp.Call(ctx, t, network.GetResponseBody, network.GetResponseBodyParams{RequestID: d.id})
					if gerr == nil && len(res.Body) > 0 && !masihChallenge(res.Body) {
						st, body, final = d.status, res.Body, d.url
						return nil
					}
					// Body CDP ter-evict ATAU masih halaman challenge basi
					// (navigasi akhir tanpa event → lihat masihChallenge) →
					// ambil DOM yang pada titik ready sudah = artikel.
					// Status tetap milik jaringan (tak dikarang).
					html, herr := chromedp.Evaluate[string](`document.documentElement.outerHTML`)(ctx, t)
					if herr != nil || html == "" {
						return fmt.Errorf("baca body: CDP (%v) & DOM (%v) sama-sama gagal", gerr, herr)
					}
					st, body, final = d.status, []byte(html), d.url
					if diag {
						fmt.Fprintf(os.Stderr, "otidiag body-CDP dipakai? err=%v challenge=%v → DOM %d B\n",
							gerr, gerr == nil && masihChallenge(res.Body), len(html))
					}
					return nil
				}
			} else {
				cleanAt = time.Time{}
			}
			if diag && tick%15 == 0 {
				probe, _ := chromedp.Evaluate[string](`JSON.stringify({rs:document.readyState,sc:document.scripts.length,safe:(typeof window.SafeLineChallenge),txt:((document.body&&document.body.innerText)||"").replace(/\s+/g," ").slice(0,140)})`)(ctx, t)
				// SKORP: ukur tiap check challenge.js (score>=100 = on-debug).
				skorp, _ := chromedp.Evaluate[string](`JSON.stringify({
					attrWebdriver: !!document.documentElement.getAttribute("webdriver"),
					attrSelenium: !!document.documentElement.getAttribute("selenium"),
					attrDriver: !!document.documentElement.getAttribute("driver"),
					navWebdriver: !!navigator.webdriver,
					winWebdriver: !!window.webdriver,
					cdcCount: Object.getOwnPropertyNames(window).filter(function(e){return /^([a-z]){3}_.*_(Array|Promise|Symbol|JSON|Object|Proxy)$/.test(e)}).length,
					sequentum: (window.external&&window.external.toString&&window.external.toString().indexOf("Sequentum")>=0),
					chromeObj: !!window.chrome,
					loadTimes: !!(window.chrome&&window.chrome.loadTimes),
					runtime: !!(window.chrome&&window.chrome.runtime),
					notif: (typeof window.Notification),
					plugins: (navigator.plugins?navigator.plugins.length:-1),
					ua: navigator.userAgent
				})`)(ctx, t)
				fmt.Fprintf(os.Stderr, "otidiag body t=%ds title=%q slg=%v %s\n", tick*400/1000, title, slg, probe)
				fmt.Fprintf(os.Stderr, "otiskor %s\n", skorp)
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("baca body timeout %s — judul terakhir: %q", ctx.Err(), title)
			case <-time.After(400 * time.Millisecond):
			}
		}
	})

	if err := chromedp.Do(ctx, enable, chromedp.Navigate(rawURL), wait); err != nil {
		return 0, nil, "", err
	}
	if diag {
		fmt.Fprintf(os.Stderr, "otidiag body OK status=%d mime=%s final=%s title=%q %d B\n", st, func() string {
			mu.Lock()
			defer mu.Unlock()
			if doc == nil {
				return "?"
			}
			return doc.mime
		}(), final, title, len(body))
	}
	return st, body, final, nil
}

// joinCookies = saring cookie milik host target → string header Cookie.
// Domain ".joiv.org" (titik depan) match "joiv.org"; cookie host lain dibuang.
func joinCookies(cks []*network.Cookie, host string) string {
	var parts []string
	for _, c := range cks {
		d := strings.TrimPrefix(c.Domain, ".")
		if d == "" || (d != host && !strings.HasSuffix(host, "."+d)) {
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// WAFConfirm = GET konfirmasi probe: tls-client (profil Chrome_152) dgn
// cookie+UA hasil BrowserSolve — ekivalen bukti doc 34 §6b baris 8/9
// ("tls-client + cookie = 200"). Dipakai -otismoke.
func WAFConfirm(rawURL, cookie, ua string) (int, []byte, error) {
	f, err := newTLSFetcher()
	if err != nil {
		return 0, nil, err
	}
	st, body, _, err := f.get(rawURL, DefaultReferer, ua, cookie)
	return st, body, err
}

// kontrak: BrowserSolve drop-in pengganti runSolver bila probe menang.
var _ solverFunc = BrowserSolve
