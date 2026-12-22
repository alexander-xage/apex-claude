package shell

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"

	"apex/app/internal/rpcserver"
	"apex/app/internal/voice"
)

func makeShellTestWAV(numSamples int) []byte {
	dataBytes := numSamples * 2
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], 16000)
	binary.LittleEndian.PutUint32(buf[28:32], 32000)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes))
	return buf
}

func TestVoiceServiceStatusConfigTranscribeAndShutdown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inference" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"text": "  open settings modal [BLANK_AUDIO] ",
		})
	}))
	defer srv.Close()

	em := &fakeEmitter{}
	mgr := voice.NewManager(
		t.TempDir(),
		em,
		voice.WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }),
	)
	svc := NewVoiceService(mgr)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	// Default status lists all 4 Whisper models.
	st := svc.Status()
	if !st.Config.Enabled || st.ActiveModelID != "base.en" || len(st.Models) != 4 {
		t.Fatalf("unexpected initial status: %+v", st)
	}

	// Remote custom server URL is rejected.
	badCfg := st.Config
	badCfg.CustomServerURL = "https://api.openai.com/v1/audio/transcriptions"
	if _, err := svc.UpdateConfig(badCfg); err == nil {
		t.Fatal("expected UpdateConfig to reject non-loopback server URL")
	}

	// Loopback custom server URL succeeds and emits voice:status.
	goodCfg := st.Config
	goodCfg.CustomServerURL = srv.URL
	goodCfg.AutoSend = true
	updated, err := svc.UpdateConfig(goodCfg)
	if err != nil {
		t.Fatalf("UpdateConfig valid: %v", err)
	}
	if !updated.EngineInstalled || updated.EngineKind != voice.EngineKindCustomURL || !updated.Config.AutoSend {
		t.Fatalf("unexpected updated status: %+v", updated)
	}
	if _, ok := em.last(EventVoiceStatus); !ok {
		t.Fatalf("expected %s event after UpdateConfig", EventVoiceStatus)
	}

	// WarmUp succeeds for custom local server URL.
	if _, err := svc.WarmUp(); err != nil {
		t.Fatalf("WarmUp: %v", err)
	}

	// TranscribeAudio decodes base64 WAV, calls local server, and cleans hallucinations.
	wavB64 := base64.StdEncoding.EncodeToString(makeShellTestWAV(320))
	res, err := svc.TranscribeAudio(TranscribeAudioRequest{
		AudioBase64: wavB64,
		IsPreview:   false,
		Language:    "en",
	})
	if err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	if res.Text != "open settings modal" || res.EngineKind != voice.EngineKindCustomURL {
		t.Fatalf("unexpected TranscriptResult: %+v", res)
	}

	// Validation errors for empty/bad base64.
	if _, err := svc.TranscribeAudio(TranscribeAudioRequest{}); err == nil {
		t.Fatal("expected error for empty audioBase64")
	}
	if _, err := svc.TranscribeAudio(TranscribeAudioRequest{AudioBase64: "%%%not-base64%%%"}); err == nil {
		t.Fatal("expected error for invalid base64")
	}

	// Nil service safety.
	var nilSvc *VoiceService
	if nilSt := nilSvc.Status(); nilSt.LastError == "" {
		t.Fatalf("expected nil VoiceService.Status to report unavailable, got %+v", nilSt)
	}
	if err := nilSvc.ServiceShutdown(); err != nil {
		t.Fatalf("nil ServiceShutdown error: %v", err)
	}
}

func TestVoiceServiceRPCRegistration(t *testing.T) {
	mgr := voice.NewManager(
		t.TempDir(),
		nil,
		voice.WithLookPath(func(string) (string, error) { return "", exec.ErrNotFound }),
	)
	svc := NewVoiceService(mgr)
	t.Cleanup(func() { _ = svc.ServiceShutdown() })

	rpcSrv, err := rpcserver.New(fstest.MapFS{"index.html": {Data: []byte("ok")}})
	if err != nil {
		t.Fatalf("rpcserver.New: %v", err)
	}
	t.Cleanup(func() { _ = rpcSrv.Close() })

	if err := rpcSrv.RegisterService("apex/app/internal/shell.VoiceService", svc); err != nil {
		t.Fatalf("RegisterService VoiceService: %v", err)
	}

	// Verify DownloadModel rejects unknown model cleanly.
	if _, err := svc.DownloadModel("unknown-model"); err == nil || !strings.Contains(err.Error(), "unknown model") {
		t.Fatalf("expected unknown model error, got %v", err)
	}
}
