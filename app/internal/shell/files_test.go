package shell

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"apex/app/internal/envexec"
	"apex/internal/config"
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
	bigAudio := buildFilePreviewFromBytes("/srv/app/huge.mp3", "huge.mp3", maxAudioPreviewBytes+1, "", []byte("ID3"), false)
	if bigAudio.Kind != "binary" || !bigAudio.Truncated || bigAudio.DataBase64 != "" || !strings.Contains(bigAudio.Message, "Audio exceeds") {
		t.Fatalf("oversized audio preview = %+v", bigAudio)
	}
	truncAudio := buildFilePreviewFromBytes("/srv/app/cut.wav", "cut.wav", 1024, "", []byte("RIFF"), true)
	if truncAudio.Kind != "binary" || !truncAudio.Truncated || truncAudio.DataBase64 != "" {
		t.Fatalf("truncated audio preview = %+v", truncAudio)
	}
	bigVideo := buildFilePreviewFromBytes("/srv/app/huge.mp4", "huge.mp4", maxVideoPreviewBytes+1, "", []byte{0, 0, 0, 0x18}, false)
	if bigVideo.Kind != "binary" || !bigVideo.Truncated || bigVideo.DataBase64 != "" || !strings.Contains(bigVideo.Message, "Video exceeds") {
		t.Fatalf("oversized video preview = %+v", bigVideo)
	}
	truncVideo := buildFilePreviewFromBytes("/srv/app/cut.webm", "cut.webm", 1024, "", []byte{0x1a, 0x45}, true)
	if truncVideo.Kind != "binary" || !truncVideo.Truncated || truncVideo.DataBase64 != "" {
		t.Fatalf("truncated video preview = %+v", truncVideo)
	}
}

func TestAudioAndVideoClassificationAndPreview(t *testing.T) {
	audioExts := map[string]string{
		"mp3":  "audio/mpeg",
		"wav":  "audio/wav",
		"m4a":  "audio/mp4",
		"aac":  "audio/aac",
		"ogg":  "audio/ogg",
		"opus": "audio/opus",
		"flac": "audio/flac",
		"weba": "audio/webm",
	}
	videoExts := map[string]string{
		"mp4":  "video/mp4",
		"webm": "video/webm",
		"mov":  "video/quicktime",
		"m4v":  "video/mp4",
		"ogv":  "video/ogg",
	}

	dir := t.TempDir()
	svc := NewWorkspaceService(nil, nil)

	for ext, wantMime := range audioExts {
		name := "clip." + ext
		if got := classifyFileExt(name, ext); got != "audio" {
			t.Errorf("classifyFileExt(%q) = %q, want audio", name, got)
		}
		p := filepath.Join(dir, name)
		payload := []byte("fake-audio-" + ext)
		if err := os.WriteFile(p, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		prev, err := svc.ReadFilePreview(p)
		if err != nil {
			t.Fatalf("ReadFilePreview(%s): %v", name, err)
		}
		if prev.Kind != "audio" || prev.Mime != wantMime || prev.DataBase64 != base64.StdEncoding.EncodeToString(payload) {
			t.Errorf("audio preview %s = %+v, want mime %q", name, prev, wantMime)
		}
	}

	for ext, wantMime := range videoExts {
		name := "vid." + ext
		if got := classifyFileExt(name, ext); got != "video" {
			t.Errorf("classifyFileExt(%q) = %q, want video", name, got)
		}
		p := filepath.Join(dir, name)
		payload := []byte("fake-video-" + ext)
		if err := os.WriteFile(p, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		prev, err := svc.ReadFilePreview(p)
		if err != nil {
			t.Fatalf("ReadFilePreview(%s): %v", name, err)
		}
		if prev.Kind != "video" || prev.Mime != wantMime || prev.DataBase64 != base64.StdEncoding.EncodeToString(payload) {
			t.Errorf("video preview %s = %+v, want mime %q", name, prev, wantMime)
		}
	}

	// Unsupported containers remain binary.
	for _, name := range []string{"movie.mkv", "legacy.avi"} {
		ext := strings.TrimPrefix(filepath.Ext(name), ".")
		if got := classifyFileExt(name, ext); got != "binary" {
			t.Errorf("classifyFileExt(%q) = %q, want binary", name, got)
		}
	}

	// ListDirectory reports audio and video kinds.
	listing, err := svc.ListDirectory(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	kindByName := make(map[string]string, len(listing.Entries))
	for _, e := range listing.Entries {
		kindByName[e.Name] = e.Kind
	}
	if kindByName["clip.mp3"] != "audio" || kindByName["vid.mp4"] != "video" {
		t.Fatalf("ListDirectory kinds = %+v", kindByName)
	}

	// Extensionless MIME sniffing for audio/ and video/.
	wavHeader := []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	wavNoExt := filepath.Join(dir, "mystery_audio")
	if err := os.WriteFile(wavNoExt, wavHeader, 0o644); err != nil {
		t.Fatal(err)
	}
	wavPrev, err := svc.ReadFilePreview(wavNoExt)
	if err != nil {
		t.Fatal(err)
	}
	if wavPrev.Kind != "audio" || !strings.HasPrefix(wavPrev.Mime, "audio/") || wavPrev.DataBase64 == "" {
		t.Fatalf("sniffed audio preview = %+v", wavPrev)
	}

	mp4Header := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	mp4NoExt := filepath.Join(dir, "mystery_video")
	if err := os.WriteFile(mp4NoExt, mp4Header, 0o644); err != nil {
		t.Fatal(err)
	}
	mp4Prev, err := svc.ReadFilePreview(mp4NoExt)
	if err != nil {
		t.Fatal(err)
	}
	if mp4Prev.Kind != "video" || !strings.HasPrefix(mp4Prev.Mime, "video/") || mp4Prev.DataBase64 == "" {
		t.Fatalf("sniffed video preview = %+v", mp4Prev)
	}

	// buildFilePreviewFromBytes also sniffs extensionless audio/video.
	bWav := buildFilePreviewFromBytes("/srv/audio_raw", "audio_raw", int64(len(wavHeader)), "", wavHeader, false)
	if bWav.Kind != "audio" || !strings.HasPrefix(bWav.Mime, "audio/") || bWav.DataBase64 == "" {
		t.Fatalf("buildFilePreviewFromBytes sniffed audio = %+v", bWav)
	}
	bMP4 := buildFilePreviewFromBytes("/srv/video_raw", "video_raw", int64(len(mp4Header)), "", mp4Header, false)
	if bMP4.Kind != "video" || !strings.HasPrefix(bMP4.Mime, "video/") || bMP4.DataBase64 == "" {
		t.Fatalf("buildFilePreviewFromBytes sniffed video = %+v", bMP4)
	}

	// Oversize ReadFilePreview using sparse files avoids allocating 50 MiB on disk.
	oversizeAudio := filepath.Join(dir, "big.mp3")
	fa, err := os.Create(oversizeAudio)
	if err != nil {
		t.Fatal(err)
	}
	if err := fa.Truncate(maxAudioPreviewBytes + 1); err != nil {
		fa.Close()
		t.Fatal(err)
	}
	fa.Close()
	bigAPrev, err := svc.ReadFilePreview(oversizeAudio)
	if err != nil {
		t.Fatal(err)
	}
	if bigAPrev.Kind != "binary" || !bigAPrev.Truncated || bigAPrev.DataBase64 != "" || !strings.Contains(bigAPrev.Message, "Audio exceeds") {
		t.Fatalf("oversized ReadFilePreview audio = %+v", bigAPrev)
	}

	oversizeVideo := filepath.Join(dir, "big.mp4")
	fv, err := os.Create(oversizeVideo)
	if err != nil {
		t.Fatal(err)
	}
	if err := fv.Truncate(maxVideoPreviewBytes + 1); err != nil {
		fv.Close()
		t.Fatal(err)
	}
	fv.Close()
	bigVPrev, err := svc.ReadFilePreview(oversizeVideo)
	if err != nil {
		t.Fatal(err)
	}
	if bigVPrev.Kind != "binary" || !bigVPrev.Truncated || bigVPrev.DataBase64 != "" || !strings.Contains(bigVPrev.Message, "Video exceeds") {
		t.Fatalf("oversized ReadFilePreview video = %+v", bigVPrev)
	}
}

func TestWorkspaceServiceHelperEnabledAndLocalSandboxedBrowse(t *testing.T) {
	rec := &recorder{}
	reg := NewWorkspaceRegistry(rec)
	reg.branch = func(string) string { return "" }

	// 1. Non-local helper-enabled + sandboxed workspace routes ListWorkspaceDirectory and ReadWorkspaceFilePreview via envMgr.
	remoteDir := realTemp(t)
	if _, err := config.Save(remoteDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:     config.EnvRemote,
			Host:       "build.internal",
			User:       "ci",
			WorkDir:    "/srv/helper-app",
			HelperMode: config.HelperModeAuto,
			HelperPath: "/opt/apex/apex-remote",
			Sandbox:    &config.SandboxConfig{Mode: config.SandboxWorkspace},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	remoteWS, err := reg.Add(AddWorkspaceRequest{Name: "helper-remote", Roots: []string{remoteDir}})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Local sandboxed workspace uses host filesystem for browse/preview and rejects scope="guest".
	localDir := realTemp(t)
	if err := os.WriteFile(filepath.Join(localDir, "hello.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Save(localDir, &config.Config{
		Version: config.CurrentVersion,
		Environment: config.EnvironmentConfig{
			Target:  config.EnvLocal,
			Sandbox: &config.SandboxConfig{Mode: config.SandboxWorkspace},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	localWS, err := reg.Add(AddWorkspaceRequest{Name: "local-sbx", Roots: []string{localDir}})
	if err != nil {
		t.Fatal(err)
	}

	runner := &stubEnvRunner{
		bins: map[string]string{"ssh": "/usr/bin/ssh"},
		runFn: func(ctx context.Context, name string, args []string, dir string, env []string, maxOutput int) (envexec.ExecResult, error) {
			joined := strings.Join(args, " ")
			switch {
			case strings.Contains(joined, `for p in "$d"/*`):
				return envexec.ExecResult{Stdout: "f\t18\t1700000000\tservice.go\n"}, nil
			case strings.Contains(joined, "/srv/helper-app/service.go"):
				return envexec.ExecResult{Stdout: "18\t1700000000\npackage helperapp\n"}, nil
			default:
				return envexec.ExecResult{}, nil
			}
		},
	}
	envMgr := envexec.NewManagerWithRunner(t.TempDir(), nil, rec, runner, "darwin")
	t.Cleanup(envMgr.Shutdown)

	wsSvc := NewWorkspaceService(reg, nil)
	wsSvc.SetEnvManager(envMgr)

	listing, err := wsSvc.ListWorkspaceDirectory(remoteWS.ID, "", false, "auto")
	if err != nil {
		t.Fatalf("helper-enabled ListWorkspaceDirectory: %v", err)
	}
	if listing.EnvScope != "guest" || listing.EnvTarget != config.EnvRemote || len(listing.Entries) != 1 || listing.Entries[0].Name != "service.go" {
		t.Fatalf("helper-enabled listing = %+v", listing)
	}
	preview, err := wsSvc.ReadWorkspaceFilePreview(remoteWS.ID, "/srv/helper-app/service.go", "auto")
	if err != nil {
		t.Fatalf("helper-enabled ReadWorkspaceFilePreview: %v", err)
	}
	if preview.EnvScope != "guest" || preview.EnvTarget != config.EnvRemote || preview.Text != "package helperapp\n" {
		t.Fatalf("helper-enabled preview = %+v", preview)
	}

	localListing, err := wsSvc.ListWorkspaceDirectory(localWS.ID, "", false, "auto")
	if err != nil {
		t.Fatalf("local sandboxed ListWorkspaceDirectory: %v", err)
	}
	if localListing.EnvScope != "host" || localListing.EnvTarget != config.EnvLocal || len(localListing.Entries) != 1 || localListing.Entries[0].Name != "hello.go" {
		t.Fatalf("local sandboxed listing = %+v", localListing)
	}
	if _, err := wsSvc.ListWorkspaceDirectory(localWS.ID, "", false, "guest"); err == nil {
		t.Fatal("expected local sandboxed workspace to reject scope=guest")
	}
}
