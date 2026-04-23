package gtfs

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// parsedGobRetain is how many gtfs_parsed_v2_*.gob.gz files to keep
// on disk after a successful save. Older files are deleted. Parsed
// GTFS gobs are ~75 MB each and accumulate one per day, so on the
// Raspberry Pi's SD card they fill the disk quickly if not pruned.
const parsedGobRetain = 2

func ParsedCacheDir() string {
	cacheDir := os.Getenv("GTFS_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "wabus-gtfs-cache")
	}
	return cacheDir
}

func DataFingerprint(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func parsedCachePath(cacheDir, fingerprint string) string {
	return filepath.Join(cacheDir, fmt.Sprintf("gtfs_parsed_v2_%s.gob.gz", fingerprint))
}

func LoadParsedResult(cacheDir, fingerprint string) (*ParseResult, string, error) {
	path := parsedCachePath(cacheDir, fingerprint)
	f, err := os.Open(path)
	if err != nil {
		return nil, path, err
	}
	defer f.Close()

	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, path, err
	}
	defer zr.Close()

	var result ParseResult
	if err := gob.NewDecoder(zr).Decode(&result); err != nil {
		return nil, path, err
	}

	if result.Routes == nil || result.Stops == nil {
		return nil, path, fmt.Errorf("parsed cache is incomplete")
	}

	return &result, path, nil
}

func SaveParsedResult(cacheDir, fingerprint string, result *ParseResult) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}

	path := parsedCachePath(cacheDir, fingerprint)
	tmpPath := path + ".tmp"

	f, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}

	zw, err := gzip.NewWriterLevel(f, gzip.BestSpeed)
	if err != nil {
		f.Close()
		return "", err
	}

	encErr := gob.NewEncoder(zw).Encode(result)
	closeErr := zw.Close()
	fileCloseErr := f.Close()
	if encErr != nil {
		_ = os.Remove(tmpPath)
		return "", encErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}
	if fileCloseErr != nil {
		_ = os.Remove(tmpPath)
		return "", fileCloseErr
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}

	pruneParsedCache(cacheDir, path, parsedGobRetain)

	return path, nil
}

// pruneParsedCache deletes stale gtfs_parsed_v2_*.gob.gz files and
// stale .tmp orphans from aborted writes. It keeps the `keep` newest
// complete files (by mtime) plus the one just saved (`keepPath`),
// which is passed explicitly so a clock skew can't evict it.
func pruneParsedCache(cacheDir, keepPath string, keep int) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}

	type candidate struct {
		path  string
		mtime int64
	}
	var gobs []candidate

	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(cacheDir, name)

		if strings.HasSuffix(name, ".gob.gz.tmp") {
			_ = os.Remove(full)
			continue
		}
		if !strings.HasPrefix(name, "gtfs_parsed_v2_") || !strings.HasSuffix(name, ".gob.gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		gobs = append(gobs, candidate{path: full, mtime: info.ModTime().UnixNano()})
	}

	sort.Slice(gobs, func(i, j int) bool { return gobs[i].mtime > gobs[j].mtime })

	kept := 0
	for _, g := range gobs {
		if g.path == keepPath {
			continue
		}
		if kept < keep-1 {
			kept++
			continue
		}
		_ = os.Remove(g.path)
	}
}
