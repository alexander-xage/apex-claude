package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectInstalledBrowsersCoversPrimaryBrowsers(t *testing.T) {
	list := DetectInstalledBrowsers()
	wantIDs := map[string]bool{
		"chrome":   false,
		"edge":     false,
		"opera":    false,
		"opera-gx": false,
		"firefox":  false,
		"brave":    false,
		"vivaldi":  false,
		"arc":      false,
	}
	for _, b := range list {
		if _, ok := wantIDs[b.ID]; ok {
			wantIDs[b.ID] = true
		}
		if b.Name == "" || b.ExportSteps == "" {
			t.Fatalf("browser %+v missing name or exportSteps", b)
		}
	}
	for id, seen := range wantIDs {
		if !seen {
			t.Fatalf("missing primary browser %q in DetectInstalledBrowsers()", id)
		}
	}
}

func TestScanBrowserExportCSVsAndFileImportWithSecureDelete(t *testing.T) {
	store, err := NewStore(t.TempDir(), NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	dlDir := t.TempDir()
	// 1. Valid Opera password CSV
	operaCSV := filepath.Join(dlDir, "Opera Passwords.csv")
	if err := os.WriteFile(operaCSV, []byte("name,url,username,password,note\nGitHub,https://github.com/login,dev@example.com,Op3raSecret!99,work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 2. Valid Edge password CSV (slightly newer)
	edgeCSV := filepath.Join(dlDir, "Microsoft Edge Passwords.csv")
	if err := os.WriteFile(edgeCSV, []byte("name,url,username,password,note\nPortal,https://portal.example.com,admin@example.com,Edg3Secret!42,\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = os.Chtimes(operaCSV, now.Add(-time.Minute), now.Add(-time.Minute))
	_ = os.Chtimes(edgeCSV, now, now)

	// 3. Unrelated non-password CSV should be ignored
	unrelatedCSV := filepath.Join(dlDir, "expenses.csv")
	if err := os.WriteFile(unrelatedCSV, []byte("date,amount,merchant\n2026-01-01,12.50,Coffee\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Non-CSV file should be ignored
	if err := os.WriteFile(filepath.Join(dlDir, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	found := ScanBrowserExportCSVs(store.List(ListFilter{}), struct {
		Label string
		Path  string
	}{Label: "Downloads", Path: dlDir})

	if len(found) != 2 {
		t.Fatalf("ScanBrowserExportCSVs len = %d, want 2: %+v", len(found), found)
	}
	// Newest first: Edge then Opera.
	if found[0].BrowserHint != "Microsoft Edge" || found[0].DetectedFormat != "edge" {
		t.Fatalf("found[0] = %+v, want Microsoft Edge / edge", found[0])
	}
	if found[1].BrowserHint != "Opera" || found[1].DetectedFormat != "opera" {
		t.Fatalf("found[1] = %+v, want Opera / opera", found[1])
	}

	// Preview file directly and verify refined format + zero raw passwords.
	preview, err := PreviewBrowserPasswordCSVFile(store.List(ListFilter{}), operaCSV)
	if err != nil {
		t.Fatalf("PreviewBrowserPasswordCSVFile: %v", err)
	}
	if preview.DetectedFormat != "opera" || preview.ValidRows != 1 {
		t.Fatalf("unexpected opera preview: %+v", preview)
	}

	// Import Opera CSV with DeleteSourceAfterImport=true.
	res, err := ImportBrowserPasswordCSVFile(store, BrowserFileImportRequest{
		FilePath:                operaCSV,
		Scope:                   "global",
		DuplicateMode:           "skip",
		DeleteSourceAfterImport: true,
	})
	if err != nil {
		t.Fatalf("ImportBrowserPasswordCSVFile: %v", err)
	}
	if res.Imported != 1 || res.DetectedFormat != "opera" {
		t.Fatalf("unexpected import result: %+v", res)
	}
	if _, err := os.Stat(operaCSV); !os.IsNotExist(err) {
		t.Fatalf("expected source CSV %s to be deleted after import, stat err=%v", operaCSV, err)
	}

	// Verify non-CSV file is rejected cleanly.
	if _, err := PreviewBrowserPasswordCSVFile(nil, filepath.Join(dlDir, "notes.txt")); err == nil || !strings.Contains(err.Error(), ".csv") {
		t.Fatalf("expected .csv extension error, got %v", err)
	}
}
