package garuda

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sinta-scraper/internal/storage"
	"strconv"
	"strings"
)

// ==== fixture.go — A3b (approve user 3 Des 2026) ==============================
//
// FixtureHomeMap = kandidat "Home Page" dari fixture view-*.html (OFFLINE,
// 0 GET — pola e7gHomeMap cmd/garuda kini terintegrasi ke pipeline stage ojs).
// Mapping garuda_id → journal_id dari ViewLinkRefs (garuda_url tercatat);
// file dengan id tak terpilih Q3 dilewati (pola view-fill).

// reFixtureViewName mencocokkan nama fixture view-{garuda_id}.html (pola
// cmd/garuda reFixtureView — nama file, bukan URL).
var reFixtureViewName = regexp.MustCompile(`^view-(\d+)\.html$`)

// FixtureHomeMap membaca fixture view-*.html lama → map journal_id → home URL.
// Mengembalikan map + jumlah file "tanpa link" (NotFound / parse gagal / baca
// gagal — dihitung jujur, tak fatal utk pipeline). Dir tak ada → map kosong,
// tanpaLink 0, TANPA error (skip halus).
func FixtureHomeMap(store *storage.Store, fixturesDir string) (map[int64]string, int, error) {
	refs, err := store.ViewLinkRefs()
	if err != nil {
		return nil, 0, fmt.Errorf("ViewLinkRefs: %w", err)
	}
	byID := map[int]int64{}
	for _, r := range refs {
		if _, ada := byID[r.GarudaID]; !ada {
			byID[r.GarudaID] = r.JournalID
		}
	}
	matches, err := filepath.Glob(filepath.Join(fixturesDir, "view-*.html"))
	if err != nil {
		return nil, 0, fmt.Errorf("glob view: %w", err)
	}
	out := map[int64]string{}
	tanpaLink := 0
	for _, path := range matches {
		m := reFixtureViewName.FindStringSubmatch(filepath.Base(path))
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		jid, ada := byID[id]
		if !ada {
			continue // id lama tak terpilih Q3 — dilewati (pola view-fill)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			tanpaLink++
			continue
		}
		info, err := ParseViewPage(bytes.NewReader(b))
		if err != nil || info.NotFound || info.HomeURL == "" {
			tanpaLink++
			continue
		}
		out[jid] = strings.TrimSpace(info.HomeURL)
	}
	return out, tanpaLink, nil
}
