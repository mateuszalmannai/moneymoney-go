// Package statements reads the electronic bank statements MoneyMoney
// downloads into .../MoneyMoney/Statements/<account>/. There is no
// AppleScript API for them, so the files are read directly, read-only.
package statements

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mateuszalmannai/moneymoney-go/internal/pdftext"
)

// EnvVar overrides the statements folder when no folder is passed in.
const EnvVar = "MONEYMONEY_STATEMENTS_DIR"

// DefaultMaxChars caps the text returned by Get.
const DefaultMaxChars = 8000

// DefaultDir is the folder where MoneyMoney itself keeps statements.
func DefaultDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Containers", "com.moneymoney-app.retail", "Data",
		"Library", "Application Support", "MoneyMoney", "Statements")
}

// BaseDir is the folder holding one subfolder per account: dir if given,
// else $MONEYMONEY_STATEMENTS_DIR, else MoneyMoney's own folder. custom
// reports whether the folder was chosen by the user.
func BaseDir(dir string) (base string, custom bool) {
	if dir != "" {
		return dir, true
	}
	if env := os.Getenv(EnvVar); env != "" {
		return env, true
	}
	return DefaultDir(), false
}

// Entry describes one statement file.
type Entry struct {
	Account  string `json:"account"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"` // local date of the file's mtime
	path     string
}

func entry(account, path string, info os.FileInfo) Entry {
	return Entry{
		Account: account, Name: filepath.Base(path), Size: info.Size(),
		Modified: info.ModTime().Local().Format("2006-01-02"), path: path,
	}
}

// List returns statement files under dir (see BaseDir), newest first.
// account matches a folder name case-insensitively; since (YYYY-MM-DD) keeps
// files modified on or after it.
func List(dir, account, since string) ([]Entry, error) {
	if since != "" {
		if _, err := time.Parse("2006-01-02", since); err != nil {
			return nil, fmt.Errorf("since must be YYYY-MM-DD, got %q", since)
		}
	}
	base, custom := BaseDir(dir)
	found := []Entry{}
	folders, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		if custom {
			return nil, fmt.Errorf("statements folder not found: %s", base)
		}
		return found, nil // MoneyMoney has not downloaded any statements
	}
	if err != nil {
		return nil, fmt.Errorf("could not list statements: %v%s", err, permissionHint(err))
	}
	for _, folder := range folders {
		sub := filepath.Join(base, folder.Name())
		if info, err := os.Stat(sub); err != nil || !info.IsDir() {
			continue
		}
		if account != "" && !strings.EqualFold(folder.Name(), account) {
			continue
		}
		files, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, f := range files {
			path := filepath.Join(sub, f.Name())
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			e := entry(folder.Name(), path, info)
			if since != "" && e.Modified < since {
				continue
			}
			found = append(found, e)
		}
	}
	sort.SliceStable(found, func(a, b int) bool {
		if found[a].Modified != found[b].Modified {
			return found[a].Modified > found[b].Modified
		}
		return found[a].Name < found[b].Name
	})
	return found, nil
}

// Statement is one statement with its extracted text.
type Statement struct {
	Entry
	Text          string `json:"text"`
	TextTruncated bool   `json:"text_truncated"`
	Extraction    string `json:"extraction"` // full, partial or unavailable
}

// permissionHint explains macOS's app-container protection, which blocks
// reading MoneyMoney's folder from other apps.
func permissionHint(err error) string {
	if !errors.Is(err, fs.ErrPermission) {
		return ""
	}
	return " (macOS protects MoneyMoney's folder from other apps: copy the statements into a folder of your own, " +
		"one subfolder per account, and pass it with --dir or MONEYMONEY_STATEMENTS_DIR; or give the app " +
		"running this command Full Disk Access, which also opens every other protected location to it)"
}

// safeExtract turns a crash on a malformed PDF into an error.
func safeExtract(raw []byte) (res pdftext.Extraction, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("could not parse statement PDF: %v", r)
		}
	}()
	return pdftext.Extract(raw), nil
}

func within(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Get reads one statement under dir (see BaseDir) and extracts its text,
// best effort.
func Get(dir, account, name string, maxChars int) (Statement, error) {
	if maxChars < 1 {
		return Statement{}, fmt.Errorf("max chars must be >= 1, got %d", maxChars)
	}
	baseDir, _ := BaseDir(dir)
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return Statement{}, err
	}
	invalid := fmt.Errorf("invalid statement path: %s/%s", account, name)
	candidate := filepath.Join(base, account, name)
	if !within(base, candidate) || candidate == base {
		return Statement{}, invalid
	}
	info, err := os.Stat(candidate)
	if errors.Is(err, fs.ErrPermission) {
		return Statement{}, fmt.Errorf("could not read statement: %v%s", err, permissionHint(err))
	}
	if err != nil || !info.Mode().IsRegular() {
		return Statement{}, fmt.Errorf("statement not found: %s/%s", account, name)
	}
	// Symlinks must not lead out of the statements folder either.
	realBase, err1 := filepath.EvalSymlinks(base)
	realPath, err2 := filepath.EvalSymlinks(candidate)
	if err1 != nil || err2 != nil || !within(realBase, realPath) {
		return Statement{}, invalid
	}
	raw, err := os.ReadFile(candidate)
	if err != nil {
		return Statement{}, fmt.Errorf("could not read statement: %v%s", err, permissionHint(err))
	}
	st := Statement{Entry: entry(account, candidate, info)}
	if !strings.EqualFold(filepath.Ext(candidate), ".pdf") {
		st.Extraction = "unavailable"
		return st, nil
	}
	result, err := safeExtract(raw)
	if err != nil {
		return Statement{}, err
	}
	text := []rune(result.Text)
	st.TextTruncated = len(text) > maxChars
	if st.TextTruncated {
		text = text[:maxChars]
	}
	st.Text = string(text)
	st.Extraction = result.Status
	return st, nil
}
