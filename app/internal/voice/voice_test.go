package voice

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recordingEmitter struct {
	mu     sync.Mutex
	events []Status
}

func (e *recordingEmitter) Emit(event string, payload any) {
	if event != EventVoiceStatus {
		return
	}
	if st, ok := payload.(Status); ok {
		e.mu.Lock()
		e.events = append(e.events, st)
		e.mu.Unlock()
	}
}

func (e *recordingEmitter) snapshot() []Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Status, len(e.events))
	copy(out, e.events)
	return out
}

func makeTestWAV(numSamples int) []byte {
	dataBytes := numSamples * 2
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)     // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1)     // mono
	binary.LittleEndian.PutUint32(buf[24:28], 16000) // 16 kHz
	binary.LittleEndian.PutUint32(buf[28:32], 32000) // byte rate
	binary.LittleEndian.PutUint16(buf[32:34], 2)     // block align
	binary.LittleEndian.PutUint16(buf[34:36], 16)    // bits per sample
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes))
	for i := 0; i < numSamples; i++ {
		binary.LittleEndian.PutUint16(buf[44+i*2:44+i*2+2], uint16(i%1000))
	}
	return buf
}

func TestModelsCatalogAndDefaults(t *testing.T) {
	models := CatalogModels()
	if len(models) != 4 {
		t.Fatalf("CatalogModels() len = %d, want 4", len(models))
	}
	want := map[string]struct {
		file string
		url  string
	}{
		"tiny.en":              {"ggml-tiny.en.bin", "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.en.bin"},
		"base.en":              {"ggml-base.en.bin", "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.en.bin"},
		"small.en":             {"ggml-small.en.bin", "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.en.bin"},
		"large-v3-turbo-q5_0":  {"ggml-large-v3-turbo-q5_0.bin", "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin"},
	}
	for id, exp := range want {
		spec, ok := FindModel(id)
		if !ok {
			t.Fatalf("FindModel(%q) not found", id)
		}
		if spec.Filename != exp.file || spec.URL != exp.url {
			t.Errorf("model %s = (%q, %q), want (%q, %q)", id, spec.Filename, spec.URL, exp.file, exp.url)
		}
	}

	def := DefaultConfig()
	if !def.Enabled || def.ModelID != "base.en" || def.AutoSend || !def.LivePreview || def.HoldDelayMs != 300 || def.Language != "en" {
		t.Fatalf("unexpected DefaultConfig: %+v", def)
	}
}

func TestWAVValidation(t *testing.T) {
	if err := ValidateWAV(makeTestWAV(160)); err != nil {
		t.Fatalf("valid WAV rejected: %v", err)
	}
	if err := ValidateWAV([]byte("short")); err == nil {
		t.Fatal("expected short buffer error")
	}
	badHeader := make([]byte, 64)
	copy(badHeader, "NOT_A_WAV_FILE")
	if err := ValidateWAV(badHeader); err == nil {
		t.Fatal("expected invalid header error")
	}
	missingFmt := make([]byte, 64)
	copy(missingFmt[0:4], "RIFF")
	copy(missingFmt[8:12], "WAVE")
	copy(missingFmt[12:16], "JUNK")
	if err := ValidateWAV(missingFmt); err == nil {
		t.Fatal("expected missing fmt chunk error")
	}
	tooLarge := make([]byte, MaxWAVBytes+1)
	copy(tooLarge[0:4], "RIFF")
	copy(tooLarge[8:12], "WAVE")
	if err := ValidateWAV(tooLarge); err == nil {
		t.Fatal("expected oversized WAV rejection")
	}
}

func TestCleanTranscriptHallucinations(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"[BLANK_AUDIO]", ""},
		{"  [blank_audio]  ", ""},
		{"(silence)", ""},
		{"[silence]", ""},
		{"[ Pause ]", ""},
		{"[Music]", ""},
		{"[BLANK_AUDIO] (silence) [ Pause ] [Music]", ""},
		{"  [Music]  run the unit tests  [BLANK_AUDIO] ", "run the unit tests"},
		{"hello   world\n\t(silence)  ", "hello world"},
		{"♪ ♫", ""},
		{"...", ""},
		{"fix auth bug in bridge.c", "fix auth bug in bridge.c"},
	}
	for _, tc := range cases {
		if got := CleanTranscript(tc.in); got != tc.want {
			t.Errorf("CleanTranscript(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLoopbackOnlyURLEnforcement(t *testing.T) {
	allowed := []string{
		"http://127.0.0.1:8178",
		"http://127.0.0.1:8178/inference",
		"http://localhost:8000/v1/audio/transcriptions",
		"http://[::1]:8178/inference",
		"https://127.0.0.1:8443/inference",
	}
	for _, u := range allowed {
		if _, err := ValidateLocalServerURL(u); err != nil {
			t.Errorf("expected loopback URL %q to be allowed, got error: %v", u, err)
		}
	}

	rejected := []string{
		"",
		"https://api.openai.com/v1/audio/transcriptions",
		"http://speech.googleapis.com/v1/speech:recognize",
		"http://192.168.1.50:8000/inference",
		"http://10.0.0.5:8000/inference",
		"http://0.0.0.0:8000/inference",
		"http://[::]:8000/inference",
		"http://[::1%25lo0]:8000/inference",
		"http://user:pass@127.0.0.1:8000/inference",
		"ftp://127.0.0.1:8000/inference",
		"file:///etc/passwd",
		"http://127.0.0.1:99999/inference",
	}
	for _, u := range rejected {
		if _, err := ValidateLocalServerURL(u); err == nil {
			t.Errorf("expected non-loopback/invalid URL %q to be rejected", u)
		}
	}

	// Verify loopback client refuses redirects to external hosts.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://api.openai.com/v1/audio/transcriptions", http.StatusFound)
	}))
	defer redirSrv.Close()

	mgr := NewManager(t.TempDir(), nil)
	defer mgr.Shutdown()
	cfg := DefaultConfig()
	cfg.CustomServerURL = redirSrv.URL
	if _, err := mgr.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig with loopback test server: %v", err)
	}
	if _, err := mgr.TranscribeWAV(context.Background(), makeTestWAV(320), TranscribeOptions{}); err == nil {
		t.Fatal("expected redirect to external URL to be rejected")
	}
}

func makeZipArchive(t *testing.T, files map[string][]byte, symlinks map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range symlinks {
		hdr := &zip.FileHeader{Name: name}
		hdr.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(target))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func makeTarGzArchive(t *testing.T, files map[string][]byte, symlinks map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range symlinks {
		hdr := &tar.Header{
			Name:     name,
			Linkname: target,
			Mode:     0o777,
			Typeflag: tar.TypeSymlink,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestZipSlipAndTarSlipRejection(t *testing.T) {
	badPaths := []string{
		"../escape.txt",
		"Release/../../escape.txt",
		"..\\escape.txt",
		"/etc/passwd",
		"C:/Windows/evil.dll",
	}
	for _, bad := range badPaths {
		zipPath := makeZipArchive(t, map[string][]byte{bad: []byte("pwn")}, nil)
		dest := filepath.Join(t.TempDir(), "out")
		if err := ExtractZipSafe(zipPath, dest); err == nil {
			t.Errorf("ExtractZipSafe accepted malicious path %q", bad)
		}

		tarPath := makeTarGzArchive(t, map[string][]byte{bad: []byte("pwn")}, nil)
		dest2 := filepath.Join(t.TempDir(), "out2")
		if err := ExtractTarGzSafe(tarPath, dest2); err == nil {
			t.Errorf("ExtractTarGzSafe accepted malicious path %q", bad)
		}
	}

	// Symlinks must be rejected in both zip and tar.gz.
	symZip := makeZipArchive(t, nil, map[string]string{"link": "/etc/passwd"})
	if err := ExtractZipSafe(symZip, t.TempDir()); err == nil {
		t.Fatal("ExtractZipSafe accepted symlink")
	}
	symTar := makeTarGzArchive(t, nil, map[string]string{"link": "/etc/passwd"})
	if err := ExtractTarGzSafe(symTar, t.TempDir()); err == nil {
		t.Fatal("ExtractTarGzSafe accepted symlink")
	}

	// Valid archives succeed.
	goodZip := makeZipArchive(t, map[string][]byte{"Release/whisper-server.exe": []byte("bin")}, nil)
	zDest := t.TempDir()
	if err := ExtractZipSafe(goodZip, zDest); err != nil {
		t.Fatalf("ExtractZipSafe valid failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(zDest, "Release", "whisper-server.exe")); err != nil {
		t.Fatalf("expected extracted file: %v", err)
	}

	goodTar := makeTarGzArchive(t, map[string][]byte{"bin/whisper-server": []byte("elf")}, nil)
	tDest := t.TempDir()
	if err := ExtractTarGzSafe(goodTar, tDest); err != nil {
		t.Fatalf("ExtractTarGzSafe valid failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tDest, "bin", "whisper-server")); err != nil {
		t.Fatalf("expected extracted tar file: %v", err)
	}
}

func TestConfigPersistenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	em := &recordingEmitter{}
	m := NewManager(dir, em, WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }))
	defer m.Shutdown()

	// Reject remote server URL.
	bad := DefaultConfig()
	bad.CustomServerURL = "https://api.openai.com/v1/audio/transcriptions"
	if _, err := m.UpdateConfig(bad); err == nil {
		t.Fatal("expected error for remote customServerUrl")
	}

	// Reject unknown model ID and out-of-range hold delay.
	badModel := DefaultConfig()
	badModel.ModelID = "nonexistent"
	if _, err := m.UpdateConfig(badModel); err == nil {
		t.Fatal("expected error for unknown model")
	}
	badHold := DefaultConfig()
	badHold.HoldDelayMs = 50
	if _, err := m.UpdateConfig(badHold); err == nil {
		t.Fatal("expected error for holdDelayMs < 100")
	}

	// Valid config persists atomically and reloads across restarts.
	want := Config{
		Enabled:         true,
		ModelID:         "small.en",
		AutoSend:        true,
		LivePreview:     false,
		HoldDelayMs:     450,
		Language:        "en",
		CustomServerURL: "http://127.0.0.1:8178/inference",
	}
	st, err := m.UpdateConfig(want)
	if err != nil {
		t.Fatalf("UpdateConfig valid: %v", err)
	}
	if st.Config != want || st.EngineKind != EngineKindCustomURL || !st.EngineInstalled || !st.ActiveModelReady {
		t.Fatalf("unexpected status after UpdateConfig: %+v", st)
	}

	cfgFile := filepath.Join(dir, "voice", "config.json")
	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("expected persisted config.json: %v", err)
	}

	// Fresh manager reloads persisted config.
	m2 := NewManager(dir, nil, WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }))
	defer m2.Shutdown()
	if got := m2.Status().Config; got != want {
		t.Fatalf("reloaded config = %+v, want %+v", got, want)
	}

	// Corrupt config falls back safely to defaults.
	if err := os.WriteFile(cfgFile, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := NewManager(dir, nil, WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }))
	defer m3.Shutdown()
	if got := m3.Status().Config; got != DefaultConfig() {
		t.Fatalf("corrupt config fallback = %+v, want %+v", got, DefaultConfig())
	}
}

func TestInstallEngineAndDownloadModelWithProgress(t *testing.T) {
	zipFile := makeZipArchive(t, map[string][]byte{
		"Release/whisper-server.exe": []byte("fake-win-server"),
		"Release/whisper-cli.exe":    []byte("fake-win-cli"),
		"Release/ggml.dll":           []byte("fake-dll"),
	}, nil)
	zipBytes, err := os.ReadFile(zipFile)
	if err != nil {
		t.Fatal(err)
	}
	modelBytes := bytes.Repeat([]byte("GGML"), 1024)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/whisper-bin-x64.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipBytes)
		case "/ggml-base.en.bin":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(modelBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	em := &recordingEmitter{}
	m := NewManager(
		t.TempDir(),
		em,
		WithPlatform("windows", "amd64"),
		WithEngineBaseURL(srv.URL),
		WithModelURLOverride("base.en", srv.URL+"/ggml-base.en.bin"),
		WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }),
	)
	defer m.Shutdown()

	st, err := m.InstallEngine(context.Background())
	if err != nil {
		t.Fatalf("InstallEngine: %v", err)
	}
	if !st.EngineInstalled || st.EngineKind != EngineKindServer || st.Downloading {
		t.Fatalf("unexpected status after InstallEngine: %+v", st)
	}

	st, err = m.DownloadModel(context.Background(), "base.en")
	if err != nil {
		t.Fatalf("DownloadModel: %v", err)
	}
	if !st.ActiveModelReady || st.Downloading || st.DownloadProgress != 100 {
		t.Fatalf("unexpected status after DownloadModel: %+v", st)
	}
	if len(em.snapshot()) < 2 {
		t.Fatalf("expected voice:status progress events, got %d", len(em.snapshot()))
	}

	// macOS without Homebrew binary returns clear guidance.
	macMgr := NewManager(
		t.TempDir(),
		nil,
		WithPlatform("darwin", "arm64"),
		WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }),
	)
	defer macMgr.Shutdown()
	if _, err := macMgr.InstallEngine(context.Background()); err == nil || !strings.Contains(err.Error(), "brew install whisper-cpp") {
		t.Fatalf("expected brew install whisper-cpp guidance on darwin, got %v", err)
	}
}

func TestTranscribeHTTPMockServerAndOpenAIFallback(t *testing.T) {
	// 1. Standard whisper.cpp /inference server.
	var gotLang, gotTemp, gotFormat, gotPrompt, gotFilename string
	whisperSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inference" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotLang = r.FormValue("language")
		gotTemp = r.FormValue("temperature")
		gotFormat = r.FormValue("response_format")
		gotPrompt = r.FormValue("prompt")
		file, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotFilename = hdr.Filename
		_, _ = io.ReadAll(file)
		_ = file.Close()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"text": "  [Music] deploy the fix [BLANK_AUDIO] ",
		})
	}))
	defer whisperSrv.Close()

	m := NewManager(t.TempDir(), nil)
	defer m.Shutdown()
	cfg := DefaultConfig()
	cfg.CustomServerURL = whisperSrv.URL
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}

	res, err := m.TranscribeWAV(context.Background(), makeTestWAV(400), TranscribeOptions{
		Language: "en",
		Prompt:   "ApexCode",
	})
	if err != nil {
		t.Fatalf("TranscribeWAV /inference: %v", err)
	}
	if res.Text != "deploy the fix" {
		t.Fatalf("cleaned text = %q, want %q", res.Text, "deploy the fix")
	}
	if gotFilename != "audio.wav" || gotTemp != "0.0" || gotFormat != "json" || gotLang != "en" || gotPrompt != "ApexCode" {
		t.Fatalf("unexpected multipart fields: file=%q temp=%q fmt=%q lang=%q prompt=%q", gotFilename, gotTemp, gotFormat, gotLang, gotPrompt)
	}

	// 2. OpenAI-compatible local server (/v1/audio/transcriptions) with automatic fallback from 404 /inference.
	var openAIModel string
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseMultipartForm(4 << 20)
		openAIModel = r.FormValue("model")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "open source whisper"})
	}))
	defer openAISrv.Close()

	cfg.CustomServerURL = openAISrv.URL
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	res, err = m.TranscribeWAV(context.Background(), makeTestWAV(400), TranscribeOptions{})
	if err != nil {
		t.Fatalf("TranscribeWAV OpenAI fallback: %v", err)
	}
	if res.Text != "open source whisper" || openAIModel != "base.en" {
		t.Fatalf("OpenAI fallback result = %+v model=%q", res, openAIModel)
	}
}

func TestPreviewCancelledByFinalTranscription(t *testing.T) {
	previewStarted := make(chan struct{})
	var previewCancelled atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(4 << 20)
		if r.FormValue("prompt") == "slow-preview" {
			close(previewStarted)
			<-r.Context().Done()
			previewCancelled.Store(true)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "final transcript wins"})
	}))
	defer srv.Close()

	m := NewManager(t.TempDir(), nil)
	defer m.Shutdown()
	cfg := DefaultConfig()
	cfg.CustomServerURL = srv.URL
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}

	wav := makeTestWAV(320)
	previewErrCh := make(chan error, 1)
	go func() {
		_, err := m.TranscribeWAV(context.Background(), wav, TranscribeOptions{
			IsPreview: true,
			Prompt:    "slow-preview",
		})
		previewErrCh <- err
	}()

	select {
	case <-previewStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for preview request to start")
	}

	start := time.Now()
	finalRes, err := m.TranscribeWAV(context.Background(), wav, TranscribeOptions{IsPreview: false})
	if err != nil {
		t.Fatalf("final TranscribeWAV failed: %v", err)
	}
	if finalRes.Text != "final transcript wins" {
		t.Fatalf("final text = %q, want %q", finalRes.Text, "final transcript wins")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("final transcription took too long (%v), appears blocked by preview", time.Since(start))
	}

	select {
	case pErr := <-previewErrCh:
		if !errors.Is(pErr, context.Canceled) {
			t.Fatalf("expected cancelled preview error, got %v", pErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preview goroutine did not exit after cancellation")
	}
}

func buildMockBinary(t *testing.T, dir, name, src string) string {
	t.Helper()
	goFile := filepath.Join(dir, name+".go")
	if err := os.WriteFile(goFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	outName := name
	if runtime.GOOS == "windows" {
		outName += ".exe"
	}
	outPath := filepath.Join(dir, outName)
	cmd := exec.Command("go", "build", "-o", outPath, goFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build mock %s failed: %v\n%s", name, err, string(out))
	}
	return outPath
}

func TestManagedWhisperServerLifecycleAndCLIFallback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping subprocess build test in -short mode")
	}

	buildDir := t.TempDir()

	// 1. Build a lightweight mock whisper-server binary that speaks /health and /inference.
	serverSrc := `package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
)

func main() {
	host := flag.String("host", "127.0.0.1", "")
	port := flag.Int("port", 0, "")
	model := flag.String("m", "", "")
	noTS := flag.Bool("no-timestamps", false, "")
	flag.Parse()
	if *port <= 0 || *model == "" || !*noTS {
		fmt.Fprintln(os.Stderr, "invalid args")
		os.Exit(2)
	}
	var calls atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"status\":\"ok\"}"))
	})
	mux.HandleFunc("/inference", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"text": fmt.Sprintf("warm call %d [BLANK_AUDIO]", n),
		})
	})
	_ = http.ListenAndServe(fmt.Sprintf("%s:%d", *host, *port), mux)
}
`
	serverBin := buildMockBinary(t, buildDir, "whisper-server", serverSrc)

	// 2. Build a lightweight mock whisper-cli binary.
	cliSrc := `package main

import (
	"fmt"
	"os"
)

func main() {
	var wavPath, modelPath string
	for i := 1; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "-f":
			if i+1 < len(os.Args) { wavPath = os.Args[i+1]; i++ }
		case "-m":
			if i+1 < len(os.Args) { modelPath = os.Args[i+1]; i++ }
		}
	}
	if wavPath == "" || modelPath == "" {
		fmt.Fprintln(os.Stderr, "missing -m or -f")
		os.Exit(2)
	}
	if _, err := os.Stat(wavPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	fmt.Println("  cli fallback hello [silence]  ")
}
`
	cliBin := buildMockBinary(t, buildDir, "whisper-cli", cliSrc)

	// Create state dir with dummy downloaded base.en model.
	stateDir := t.TempDir()
	modelFile := filepath.Join(stateDir, "voice", "models", "ggml-base.en.bin")
	if err := os.MkdirAll(filepath.Dir(modelFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelFile, []byte("mock-ggml-weights"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(stateDir, nil, WithIdleTimeout(300*time.Millisecond), WithLookPath(func(string) (string, error) {
		return "", exec.ErrNotFound
	}))
	defer m.Shutdown()

	// Point to mock whisper-server binary.
	cfg := DefaultConfig()
	cfg.CustomBinaryPath = serverBin
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}

	st, err := m.WarmUp(context.Background())
	if err != nil {
		t.Fatalf("WarmUp failed: %v", err)
	}
	if !st.ServerRunning || st.EngineKind != EngineKindServer {
		t.Fatalf("expected warm server running, got %+v", st)
	}

	wav := makeTestWAV(320)
	r1, err := m.TranscribeWAV(context.Background(), wav, TranscribeOptions{IsPreview: true})
	if err != nil || r1.Text != "warm call 1" {
		t.Fatalf("first warm call = (%+v, %v), want 'warm call 1'", r1, err)
	}
	r2, err := m.TranscribeWAV(context.Background(), wav, TranscribeOptions{IsPreview: false})
	if err != nil || r2.Text != "warm call 2" {
		t.Fatalf("second warm call = (%+v, %v), want 'warm call 2' (same warm daemon)", r2, err)
	}

	// Verify idle timeout stops the daemon cleanly without orphans.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && m.Status().ServerRunning {
		time.Sleep(50 * time.Millisecond)
	}
	if m.Status().ServerRunning {
		t.Fatal("expected idle timeout to stop whisper-server")
	}

	// Switch to mock whisper-cli binary and verify CLI fallback.
	cfg.CustomBinaryPath = cliBin
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	cliRes, err := m.TranscribeWAV(context.Background(), wav, TranscribeOptions{})
	if err != nil {
		t.Fatalf("CLI fallback TranscribeWAV failed: %v", err)
	}
	if cliRes.Text != "cli fallback hello" || cliRes.EngineKind != EngineKindCLI {
		t.Fatalf("CLI fallback result = %+v", cliRes)
	}

	// Re-start server and verify explicit Shutdown terminates it immediately.
	cfg.CustomBinaryPath = serverBin
	if _, err := m.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := m.WarmUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !m.Status().ServerRunning {
		t.Fatal("expected server running before Shutdown")
	}
	m.Shutdown()
	if m.Status().ServerRunning {
		t.Fatal("expected server stopped immediately after Shutdown")
	}
}
