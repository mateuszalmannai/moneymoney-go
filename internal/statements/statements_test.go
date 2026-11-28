package statements

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const tinyPDF = "%PDF-1.5\n1 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n" +
	"2 0 obj\n<< /Type /Page /Resources << /Font << /F1 1 0 R >> >> /Contents 3 0 R >>\nendobj\n" +
	"3 0 obj\n<< /Length 30 >>\nstream\nBT /F1 12 Tf (Hi) Tj ET\nendstream\nendobj\n"

func setup(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv(EnvVar, base)
	ing := filepath.Join(base, "ING")
	must(t, os.Mkdir(ing, 0o755))
	must(t, os.WriteFile(filepath.Join(ing, "2026-01.pdf"), []byte(tinyPDF), 0o644))
	must(t, os.WriteFile(filepath.Join(ing, "notes.txt"), []byte("x"), 0o644))
	old := filepath.Join(ing, "2025-01.pdf")
	must(t, os.WriteFile(old, []byte(tinyPDF), 0o644))
	past := time.Now().Add(-400 * 24 * time.Hour)
	must(t, os.Chtimes(old, past, past))
	must(t, os.Mkdir(filepath.Join(base, "N26"), 0o755))
	return base
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func names(entries []Entry) string {
	var n []string
	for _, e := range entries {
		n = append(n, e.Name)
	}
	return strings.Join(n, ",")
}

func TestListNewestFirst(t *testing.T) {
	setup(t)
	out, err := List("", "", "")
	must(t, err)
	if names(out) != "2026-01.pdf,notes.txt,2025-01.pdf" || out[0].Account != "ING" || out[0].Size != int64(len(tinyPDF)) {
		t.Fatalf("%+v", out)
	}
}

func TestListFiltersAccountAndSince(t *testing.T) {
	setup(t)
	if out, _ := List("", "ing", ""); len(out) != 3 {
		t.Fatal("case-insensitive account")
	}
	if out, _ := List("", "nope", ""); len(out) != 0 {
		t.Fatal("unknown account")
	}
	out, _ := List("", "", time.Now().AddDate(0, -1, 0).Format("2006-01-02"))
	if names(out) != "2026-01.pdf,notes.txt" {
		t.Fatal(names(out))
	}
	if _, err := List("", "", "yesterday"); err == nil || !strings.Contains(err.Error(), "YYYY-MM-DD") {
		t.Fatal(err)
	}
}

func TestListMissingDefaultDirIsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvVar, "")
	out, err := List("", "", "")
	if err != nil || len(out) != 0 {
		t.Fatal(out, err)
	}
}

func TestListMissingCustomDirIsAnError(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")
	t.Setenv(EnvVar, absent)
	if _, err := List("", "", ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal("env folder:", err)
	}
	t.Setenv(EnvVar, "")
	if _, err := List(absent, "", ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal("dir argument:", err)
	}
}

func TestDirArgumentBeatsEnv(t *testing.T) {
	base := setup(t)
	t.Setenv(EnvVar, filepath.Join(t.TempDir(), "absent"))
	out, err := List(base, "", "")
	must(t, err)
	if len(out) != 3 {
		t.Fatal(names(out))
	}
	st, err := Get(base, "ING", "2026-01.pdf", DefaultMaxChars)
	must(t, err)
	if st.Text == "" {
		t.Fatalf("%+v", st)
	}
}

func TestBaseDirOrder(t *testing.T) {
	t.Setenv(EnvVar, "/env")
	if d, custom := BaseDir("/flag"); d != "/flag" || !custom {
		t.Fatal(d, custom)
	}
	if d, custom := BaseDir(""); d != "/env" || !custom {
		t.Fatal(d, custom)
	}
	t.Setenv(EnvVar, "")
	if d, custom := BaseDir(""); d != DefaultDir() || custom {
		t.Fatal(d, custom)
	}
}

func TestGetReadsTextAndTruncates(t *testing.T) {
	setup(t)
	st, err := Get("", "ING", "2026-01.pdf", DefaultMaxChars)
	must(t, err)
	if st.Text != "Hi" || st.Extraction != "full" || st.TextTruncated {
		t.Fatalf("%+v", st)
	}
	st, _ = Get("", "ING", "2026-01.pdf", 1)
	if st.Text != "H" || !st.TextTruncated {
		t.Fatalf("%+v", st)
	}
	if _, err := Get("", "ING", "2026-01.pdf", 0); err == nil {
		t.Fatal("max chars 0")
	}
}

func TestGetNonPDFHasNoText(t *testing.T) {
	setup(t)
	st, err := Get("", "ING", "notes.txt", DefaultMaxChars)
	if err != nil || st.Extraction != "unavailable" || st.Text != "" {
		t.Fatal(st, err)
	}
}

func TestGetRejectsTraversalAndMissing(t *testing.T) {
	base := setup(t)
	for _, p := range [][2]string{{"..", "x.pdf"}, {"ING", "../../x.pdf"}, {"", ""}} {
		if _, err := Get("", p[0], p[1], 10); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("%v: %v", p, err)
		}
	}
	if _, err := Get("", "ING", "absent.pdf", 10); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.pdf")
	must(t, os.WriteFile(outside, []byte(tinyPDF), 0o644))
	must(t, os.Symlink(outside, filepath.Join(base, "ING", "link.pdf")))
	if _, err := Get("", "ING", "link.pdf", 10); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("symlink escape: %v", err)
	}
}
