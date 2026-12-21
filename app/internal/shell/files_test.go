package shell

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceServiceListDirectoryAndReadFilePreview(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "alpha")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	tsFile := filepath.Join(dir, "main.ts")
	if err := os.WriteFile(tsFile, []byte("export const x = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Minimal valid 1x1 PNG
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	imgFile := filepath.Join(dir, "pixel.png")
	if err := os.WriteFile(imgFile, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfFile := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfFile, []byte("%PDF-1.4\n%fake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binFile := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x00, 0x01, 0x02, 0xff, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewWorkspaceService(nil, nil)

	// ListDirectory hides dotfiles by default and sorts directories first.
	listing, err := svc.ListDirectory(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if listing.Path != filepath.Clean(dir) {
		t.Fatalf("Path = %q, want %q", listing.Path, dir)
	}
	if len(listing.Entries) != 5 {
		t.Fatalf("len(Entries) = %d, want 5 (%+v)", len(listing.Entries), listing.Entries)
	}
	if !listing.Entries[0].IsDir || listing.Entries[0].Name != "alpha" {
		t.Fatalf("first entry = %+v, want dir alpha", listing.Entries[0])
	}

	// showHidden = true includes .hidden
	listingHidden, err := svc.ListDirectory(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(listingHidden.Entries) != 6 {
		t.Fatalf("len(Entries with hidden) = %d, want 6", len(listingHidden.Entries))
	}

	// Text preview
	txt, err := svc.ReadFilePreview(tsFile)
	if err != nil {
		t.Fatal(err)
	}
	if txt.Kind != "text" || txt.Lang != "ts" || txt.Text != "export const x = 1;\n" {
		t.Fatalf("text preview = %+v", txt)
	}

	// Image preview
	img, err := svc.ReadFilePreview(imgFile)
	if err != nil {
		t.Fatal(err)
	}
	if img.Kind != "image" || img.Mime != "image/png" || img.DataBase64 == "" {
		t.Fatalf("image preview = %+v", img)
	}

	// PDF preview
	pdf, err := svc.ReadFilePreview(pdfFile)
	if err != nil {
		t.Fatal(err)
	}
	if pdf.Kind != "pdf" || pdf.Mime != "application/pdf" || pdf.DataBase64 == "" {
		t.Fatalf("pdf preview = %+v", pdf)
	}

	// Binary preview
	bin, err := svc.ReadFilePreview(binFile)
	if err != nil {
		t.Fatal(err)
	}
	if bin.Kind != "binary" || bin.DataBase64 != "" {
		t.Fatalf("binary preview = %+v", bin)
	}
}

func TestBuildFilePreviewFromBytesTruncationAndOversize(t *testing.T) {
	p := buildFilePreviewFromBytes("/srv/app/big.log", "big.log", maxTextPreviewBytes+100, "", []byte("hello"), true)
	if p.Kind != "text" || !p.Truncated || p.Text != "hello" || p.Message == "" {
		t.Fatalf("truncated text preview = %+v", p)
	}
	bigImg := buildFilePreviewFromBytes("/srv/app/huge.png", "huge.png", maxImagePreviewBytes+1, "", []byte{0x89, 0x50}, false)
	if bigImg.Kind != "binary" || !bigImg.Truncated || bigImg.DataBase64 != "" {
		t.Fatalf("oversized image preview = %+v", bigImg)
	}
	bigPDF := buildFilePreviewFromBytes("/srv/app/huge.pdf", "huge.pdf", maxPDFPreviewBytes+1, "", []byte("%PDF-1.4"), false)
	if bigPDF.Kind != "binary" || !bigPDF.Truncated || bigPDF.DataBase64 != "" {
		t.Fatalf("oversized pdf preview = %+v", bigPDF)
	}
}
