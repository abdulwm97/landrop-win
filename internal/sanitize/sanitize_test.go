package sanitize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilename(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"../../etc/passwd", "passwd"},
		{`..\Windows\System32\cmd.exe`, "cmd.exe"},
		{"", "upload"},
		{"   ", "upload"},
		{".", "upload"},
		{"..", "upload"},
		{"CON", "_CON"},
		{"con.txt", "_con.txt"},
		{"nul.txt", "_nul.txt"},
		{"COM1.tar.gz", "_COM1.tar.gz"},
		{"lpt9", "_lpt9"},
		{"AUX", "_AUX"},
		{"PRN.log", "_PRN.log"},
		{"hello\x00\x1fworld\x7f.txt", "helloworld.txt"},
		{`bad<name>:with"chars|here?*.jpg`, "bad_name__with_chars_here__.jpg"},
		{"trailing...   ", "trailing"},
		{"photo.jpg", "photo.jpg"},
		{"my holiday pic.HEIC", "my holiday pic.HEIC"},
	}

	for _, tc := range cases {
		got := SanitizeFilename(tc.input)
		if got != tc.want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestSanitizeFilenameLongNamePreservesExt(t *testing.T) {
	longName := strings.Repeat("a", 260) + ".mp4"
	got := SanitizeFilename(longName)
	if !strings.HasSuffix(got, ".mp4") {
		t.Fatalf("expected .mp4 extension preserved, got %q", got)
	}
	if utf8.RuneCountInString(got) > maxFilenameRunes {
		t.Fatalf("expected <= %d runes, got %d", maxFilenameRunes, utf8.RuneCountInString(got))
	}
}

func TestCreateUniqueFileCollisions(t *testing.T) {
	dir := t.TempDir()

	wantNames := []string{"photo.jpg", "photo_1.jpg", "photo_2.jpg"}
	for _, want := range wantNames {
		f, got, err := CreateUniqueFile(dir, "../../photo.jpg")
		if err != nil {
			t.Fatalf("CreateUniqueFile failed: %v", err)
		}
		_ = f.Close()
		if got != want {
			t.Fatalf("got filename %q, want %q", got, want)
		}
		if _, err := os.Stat(filepath.Join(dir, got)); err != nil {
			t.Fatalf("expected file %q to exist: %v", got, err)
		}
	}
}

func TestIsSafeSubpath(t *testing.T) {
	base := t.TempDir()
	if !IsSafeSubpath(base, filepath.Join(base, "file.txt")) {
		t.Fatalf("expected child file to be safe")
	}
	if IsSafeSubpath(base, base) {
		t.Fatalf("expected base dir itself not to be treated as child file")
	}
	if IsSafeSubpath(base, filepath.Join(base, "..", "escape.txt")) {
		t.Fatalf("expected traversal path to be rejected")
	}
}
