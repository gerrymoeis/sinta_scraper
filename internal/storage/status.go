package storage

// ==== status.go — Tahap 2a (C resume adaptif): penanda run + laporan 0 GET ====
//
// Dua hal kecil yang membuat resume adaptif jujur tanpa satu GET pun:
//
//  1. run_state — SATU baris (id=1) per DB: status running|done|failed|
//     stopped + stages/rank/run_id/waktu/detail. Ini satu-satunya cara
//     menilai kelengkapan run dari luar tanpa GET, karena total halaman
//     server TIDAK PERNAH disimpan di DB (checkpoint sinta hanya berisi
//     halaman yang SELESAI — kosong bisa berarti "belum jalan" atau
//     "sudah tuntas", tak bisa dibedakan secara jujur).
//     Tanpa penanda (db lama) = (nil, nil) → status "unknown" yang jujur;
//     auto-detect memilih resume (aman: idempoten + self-healing sekali
//     lalu penanda terisi lewat Open biasa).
//
//  2. StatusReport — angka progres per stage HANYA dari query yang sudah
//     teruji (HarvestTargetsRank · CompletedPages · CountMatchStatus ·
//     ViewTargets · OjsTargets · VolumeTargets · CorpusTargets) + RunState.
//     NOL GET by design — dipakai flag -status.
//
// OpenRO = mode=ro TANPA pragmas dan TANPA eksekusi schema: baca murni,
// file tidak dimutasi sama sekali (pola CatalogAffIDsFile).

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"time"
)

// RunState = isi tabel run_state (penanda run TERAKHIR di DB ini).
type RunState struct {
	Status     string // running|done|failed|stopped
	RunID      string
	Stages     string
	Rank       string
	StartedAt  string // RFC3339 UTC
	FinishedAt string // "" selama running
	Detail     string // pesan verifikasi/kegagalan (jujur)
}

// StatusReport = ringkasan progres per stage utk flag -status (0 GET).
type StatusReport struct {
	Journals          int // harvest target scope rank
	SintaPages        int // halaman checkpoint sinta (runKey)
	GarudaMatched     int // match_status terisi (keputusan jujur)
	GarudaTarget      int // = Journals — tiap jurnal wajib keputusan
	GarudaViewDone    int // flag VIEW_DONE
	GarudaViewTarget  int // matched dgn garuda_id
	OjsResolved       int // flag SOURCE_RESOLVED
	OjsTarget         int
	VolComplete       int // journal_volume_stats is_complete=1
	VolTarget         int
	CorpusComplete    int // articles is_complete=1
	CorpusTarget      int
	CorpusOAIMeasured int       // journals.oai_partial IS NOT NULL (OAI terjangkau + sinyal total/noRecordsMatch)
	CorpusOAIPartial  int       // oai_partial=1 (defisit terbukti — sinyal R1/R2/R3)
	Run               *RunState // nil = db lama tanpa penanda
}

// OpenRO membuka db HANYA utk baca (flag -status): mode=ro tanpa pragmas
// WAL dan tanpa eksekusi schema — file TIDAK dimutasi (pola
// CatalogAffIDsFile). Error bila file tidak ada.
func OpenRO(path string) (*Store, error) {
	uri := "file:" + filepath.ToSlash(path) + "?mode=ro"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, fmt.Errorf("buka db (read-only): %w", err)
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db}, nil
}

// MarkRunStart menandai run BARU: satu baris id=1 ditimpa penuh (penanda =
// "run terakhir", bukan riwayat). Dipanggil tepat setelah storage.Open,
// sebelum stage apa pun.
func (s *Store) MarkRunStart(runID, stages, rank string) error {
	_, err := s.db.Exec(`
		INSERT INTO run_state
			(id, status, run_id, stages, rank, started_at, finished_at, detail)
		VALUES (1, 'running', ?, ?, ?, ?, '', '')
		ON CONFLICT(id) DO UPDATE SET
			status      = 'running',
			run_id      = excluded.run_id,
			stages      = excluded.stages,
			rank        = excluded.rank,
			started_at  = excluded.started_at,
			finished_at = '',
			detail      = ''`,
		runID, stages, rank, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("run_state: mulai run: %w", err)
	}
	return nil
}

// MarkRunEnd menutup penanda dgn status final + detail. WAJIB dipanggil
// SEBELUM os.Exit (defer tidak jalan saat os.Exit) dan juga di jalur
// log.Fatalf bila memungkinkan. Baris belum pernah ada (defensif) → insert
// supaya penanda tidak pernah tersangkut "running" tanpa akhir.
func (s *Store) MarkRunEnd(status, detail string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(`
		UPDATE run_state SET status = ?, finished_at = ?, detail = ? WHERE id = 1`,
		status, now, detail)
	if err != nil {
		return fmt.Errorf("run_state: akhiri run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.db.Exec(`
			INSERT INTO run_state
				(id, status, run_id, stages, rank, started_at, finished_at, detail)
			VALUES (1, ?, '', '', '', '', ?, ?)`,
			status, now, detail); err != nil {
			return fmt.Errorf("run_state: akhiri run (insert): %w", err)
		}
	}
	return nil
}

// RunState = baris penanda; (nil, nil) bila tabel tidak ada (db lama —
// status "unknown" yang jujur, bukan error) atau barisnya belum pernah
// ditulis.
func (s *Store) RunState() (*RunState, error) {
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'run_state'`,
	).Scan(&n); err != nil {
		return nil, fmt.Errorf("run_state: cek tabel: %w", err)
	}
	if n == 0 {
		return nil, nil
	}
	rs := &RunState{}
	err := s.db.QueryRow(`
		SELECT status, run_id, stages, rank, started_at, finished_at, detail
		FROM run_state WHERE id = 1`,
	).Scan(&rs.Status, &rs.RunID, &rs.Stages, &rs.Rank,
		&rs.StartedAt, &rs.FinishedAt, &rs.Detail)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("run_state: baca: %w", err)
	}
	return rs, nil
}

// StatusReport = angka progres per stage untuk scope ranks + checkpoint
// runKey — HANYA query yang sudah teruji, NOL GET (design2b -status).
func (s *Store) StatusReport(ranks []int, runKey string) (*StatusReport, error) {
	rep := &StatusReport{}

	targets, err := s.HarvestTargetsRank(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: target harvest: %w", err)
	}
	rep.Journals = len(targets)
	rep.GarudaTarget = rep.Journals

	pages, err := s.CompletedPages(runKey)
	if err != nil {
		return nil, fmt.Errorf("status: checkpoint sinta: %w", err)
	}
	rep.SintaPages = len(pages)

	matched, err := s.CountMatchStatus(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: match garuda: %w", err)
	}
	rep.GarudaMatched = matched

	views, err := s.ViewTargets(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: view garuda: %w", err)
	}
	rep.GarudaViewTarget = len(views)
	for _, v := range views {
		if v.ViewDone {
			rep.GarudaViewDone++
		}
	}

	ojs, err := s.OjsTargets(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: target ojs: %w", err)
	}
	rep.OjsTarget = len(ojs)
	for _, t := range ojs {
		if t.Resolved {
			rep.OjsResolved++
		}
	}

	vols, err := s.VolumeTargets(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: target volume: %w", err)
	}
	rep.VolTarget = len(vols)
	for _, v := range vols {
		if v.Complete {
			rep.VolComplete++
		}
	}

	corpus, err := s.CorpusTargets(ranks)
	if err != nil {
		return nil, fmt.Errorf("status: target corpus: %w", err)
	}
	rep.CorpusTarget = len(corpus)
	for _, c := range corpus {
		if c.Complete {
			rep.CorpusComplete++
		}
		if c.OAIMeasured {
			rep.CorpusOAIMeasured++
			if c.OAIPartial {
				rep.CorpusOAIPartial++
			}
		}
	}

	run, err := s.RunState()
	if err != nil {
		return nil, err
	}
	rep.Run = run
	return rep, nil
}
