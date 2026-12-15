#!/usr/bin/env python3
"""Deteksi bahasa BATCH utk S4 scraper_v2 (spek v2.1 §S4 — aturan N14).

Dipanggil Go (internal/langdet Deteksi — SATU kali per run, file stdin/stdout):
    python scripts/langdetect_batch.py < input.jsonl > output.jsonl

Kontrak:
    input  : JSONL {"k":<int>, "t":"<teks>"} per baris (k = indeks urut)
    output : JSONL {"k":<int>, "l":"<label>"} per baris (l="" bila deteksi
             gagal utk teks itu — exception per-teks BUKAN exit error)

Mesin: langdetect 1.0.9 + DetectorFactory.seed = 0 → DETERMINISTIK,
identik dgn metode N14 freeze korpus 14 Des 2026 (BUKAN reimplementasi Go).
Noise/diagnostic ke STDERR (Go hanya baca file stdout).
Exit: 0 = batch selesai; 1 = mesin tak siap (import gagal) — nol baris output.
"""
import json
import sys


def main() -> int:
    try:
        from langdetect import DetectorFactory, detect
        from langdetect.lang_detect_exception import LangDetectException
    except ImportError as e:
        sys.stderr.write(f"langdetect tak terpasang: {e}\n")
        return 1
    DetectorFactory.seed = 0  # deterministik — identik N14 (jangan diubah)

    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except ValueError as e:
            sys.stderr.write(f"baris input tak valid: {e}\n")
            continue
        k = obj.get("k")
        t = obj.get("t", "")
        label = ""
        try:
            label = detect(t)
        except LangDetectException:
            label = ""  # teks kosong/spasi — jujur gagal, bukan tebakan
        except Exception as e:  # satu baris gagal tak boleh merusak batch
            sys.stderr.write(f"k={k}: {type(e).__name__}: {e}\n")
            label = ""
        sys.stdout.write(json.dumps({"k": k, "l": label}, ensure_ascii=True) + "\n")
    sys.stdout.flush()
    return 0


if __name__ == "__main__":
    sys.exit(main())
