package shell

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"apex/app/internal/voice"
)

// EventVoiceStatus is broadcast over the shell event stream whenever voice configuration,
// download progress, or local whisper-server state changes.
const EventVoiceStatus = voice.EventVoiceStatus

const (
	voiceInstallTimeout           = 10 * time.Minute
	voiceModelDownloadTimeout     = 20 * time.Minute
	voiceWarmUpTimeout            = 45 * time.Second
	voicePreviewTranscribeTimeout = 15 * time.Second
	voiceFinalTranscribeTimeout   = 60 * time.Second
)

// TranscribeAudioRequest carries a base64-encoded RIFF/WAVE recording from the frontend
// for 100% local whisper.cpp transcription.
type TranscribeAudioRequest struct {
	AudioBase64 string `json:"audioBase64"`
	IsPreview   bool   `json:"isPreview,omitempty"`
	Language    string `json:"language,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
}

// VoiceService is the Go service bound to the frontend over loopback RPC.
// Binding name: "apex/app/internal/shell.VoiceService.<Method>".
type VoiceService struct {
	manager *voice.Manager
}

// NewVoiceService wraps manager for loopback RPC exposure.
func NewVoiceService(manager *voice.Manager) *VoiceService {
	return &VoiceService{manager: manager}
}

// Status returns the live status of the local whisper.cpp engine, models, and config.
func (s *VoiceService) Status() voice.Status {
	if s == nil || s.manager == nil {
		return voice.Status{
			Config:        voice.DefaultConfig(),
			ActiveModelID: voice.DefaultModelID,
			Models:        []voice.ModelInfo{},
			LastError:     "voice service unavailable",
		}
	}
	st := s.manager.Status()
	if st.Models == nil {
		st.Models = []voice.ModelInfo{}
	}
	return st
}

// UpdateConfig validates and atomically persists voice configuration.
func (s *VoiceService) UpdateConfig(cfg voice.Config) (voice.Status, error) {
	if s == nil || s.manager == nil {
		return voice.Status{}, errors.New("voice service unavailable")
	}
	return s.manager.UpdateConfig(cfg)
}

// InstallEngine downloads and installs the pinned open-source whisper.cpp binaries.
func (s *VoiceService) InstallEngine() (voice.Status, error) {
	if s == nil || s.manager == nil {
		return voice.Status{}, errors.New("voice service unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), voiceInstallTimeout)
	defer cancel()
	return s.manager.InstallEngine(ctx)
}

// DownloadModel downloads a Whisper GGML model from Hugging Face into local app state.
func (s *VoiceService) DownloadModel(modelID string) (voice.Status, error) {
	if s == nil || s.manager == nil {
		return voice.Status{}, errors.New("voice service unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), voiceModelDownloadTimeout)
	defer cancel()
	return s.manager.DownloadModel(ctx, strings.TrimSpace(modelID))
}

// WarmUp starts the local whisper-server daemon eagerly for low-latency live preview.
func (s *VoiceService) WarmUp() (voice.Status, error) {
	if s == nil || s.manager == nil {
		return voice.Status{}, errors.New("voice service unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), voiceWarmUpTimeout)
	defer cancel()
	return s.manager.WarmUp(ctx)
}

// TranscribeAudio decodes base64 WAV audio and transcribes it locally via whisper.cpp.
func (s *VoiceService) TranscribeAudio(req TranscribeAudioRequest) (voice.TranscriptResult, error) {
	if s == nil || s.manager == nil {
		return voice.TranscriptResult{}, errors.New("voice service unavailable")
	}
	rawB64 := strings.TrimSpace(req.AudioBase64)
	if rawB64 == "" {
		return voice.TranscriptResult{}, errors.New("voice: audioBase64 is empty")
	}
	if base64.StdEncoding.DecodedLen(len(rawB64)) > voice.MaxWAVBytes+3 {
		return voice.TranscriptResult{}, fmt.Errorf("voice: audio payload exceeds %d byte limit", voice.MaxWAVBytes)
	}
	wavBytes, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return voice.TranscriptResult{}, fmt.Errorf("voice: invalid audioBase64: %w", err)
	}

	timeout := voiceFinalTranscribeTimeout
	if req.IsPreview {
		timeout = voicePreviewTranscribeTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	return s.manager.TranscribeWAV(ctx, wavBytes, voice.TranscribeOptions{
		IsPreview: req.IsPreview,
		Language:  strings.TrimSpace(req.Language),
		Prompt:    strings.TrimSpace(req.Prompt),
	})
}

// ServiceShutdown stops the warm whisper-server daemon and cancels active downloads on app exit.
// Not bound to the frontend over RPC.
func (s *VoiceService) ServiceShutdown() error {
	if s == nil || s.manager == nil {
		return nil
	}
	s.manager.Shutdown()
	return nil
}
