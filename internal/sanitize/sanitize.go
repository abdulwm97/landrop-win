package sanitize

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxFilenameRunes = 200
	maxExtRunes      = 32
	maxCollisions    = 10000
)

var reservedWindowsNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SanitizeFilename strips path traversal components, control characters, invalid Windows
// filename characters, trailing dots/spaces, and neutralizes reserved Windows device names.
func SanitizeFilename(raw string) string {
	normalized := strings.ReplaceAll(raw, `\`, `/`)
	base := path.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "upload"
	}

	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		// Strip ASCII control chars and DEL.
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}

	cleaned := strings.TrimSpace(b.String())
	cleaned = strings.TrimRight(cleaned, ". ")
	cleaned = strings.TrimLeft(cleaned, " ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "upload"
	}

	cleaned = neutralizeReservedName(cleaned)
	cleaned = capLength(cleaned, maxFilenameRunes)

	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" {
		return "upload"
	}
	return neutralizeReservedName(cleaned)
}

func neutralizeReservedName(name string) string {
	prefix := name
	if idx := strings.IndexByte(name, '.'); idx >= 0 {
		prefix = name[:idx]
	}
	prefix = strings.TrimRight(prefix, " ")
	if reservedWindowsNames[strings.ToUpper(prefix)] {
		return "_" + name
	}
	return name
}

func capLength(name string, limit int) string {
	if utf8.RuneCountInString(name) <= limit {
		return name
	}
	ext := path.Ext(name)
	extRunes := []rune(ext)
	if len(extRunes) > maxExtRunes || len(extRunes) >= limit {
		runes := []rune(name)
		return string(runes[:limit])
	}
	stem := strings.TrimSuffix(name, ext)
	stemRunes := []rune(stem)
	maxStem := limit - len(extRunes)
	if len(stemRunes) > maxStem {
		stemRunes = stemRunes[:maxStem]
	}
	return string(stemRunes) + ext
}

// IsSafeSubpath reports whether targetPath resides strictly inside baseDir.
func IsSafeSubpath(baseDir, targetPath string) bool {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	sep := string(filepath.Separator)
	return !strings.HasPrefix(rel, ".."+sep)
}

// CreateUniqueFile sanitizes rawName, ensures dir exists, and atomically creates a new file
// inside dir with auto-incremented suffixes (photo_1.jpg, photo_2.jpg, ...) on collision.
func CreateUniqueFile(dir, rawName string) (*os.File, string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", fmt.Errorf("create receive dir: %w", err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", fmt.Errorf("resolve receive dir: %w", err)
	}

	safeName := SanitizeFilename(rawName)
	ext := filepath.Ext(safeName)
	stem := strings.TrimSuffix(safeName, ext)

	for i := 0; i <= maxCollisions; i++ {
		candidateName := safeName
		if i > 0 {
			suffix := fmt.Sprintf("_%d", i)
			maxStemLen := maxFilenameRunes - utf8.RuneCountInString(ext) - len(suffix)
			s := stem
			if maxStemLen > 0 && utf8.RuneCountInString(s) > maxStemLen {
				s = string([]rune(s)[:maxStemLen])
			}
			candidateName = neutralizeReservedName(s + suffix + ext)
		}

		fullPath := filepath.Join(absDir, candidateName)
		if !IsSafeSubpath(absDir, fullPath) {
			return nil, "", errors.New("unsafe target path")
		}

		f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return f, candidateName, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", fmt.Errorf("open file %q: %w", candidateName, err)
		}
	}

	return nil, "", fmt.Errorf("too many filename collisions for %q", safeName)
}
