// Package voice implements ApexCode's 100% local, open-source voice transcription engine
// backed by MIT-licensed whisper.cpp and OpenAI Whisper GGML models.
//
// Zero closed-source cloud APIs, zero browser Web Speech APIs, and zero OS ASR APIs are used.
package voice

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// EventVoiceStatus is emitted whenever voice configuration, engine/model status,
// daemon state, or download progress changes.
const EventVoiceStatus = "voice:status"

const (
	// DefaultModelID is the default Whisper GGML model (good balance of latency and accuracy).
	DefaultModelID = "base.en"
	// DefaultHoldDelayMs is the default Spacebar push-to-talk hold delay in milliseconds.
	DefaultHoldDelayMs = 300
	// MinHoldDelayMs and MaxHoldDelayMs bound the configurable hold delay.
	MinHoldDelayMs = 100
	MaxHoldDelayMs = 2000
	// DefaultLanguage is the default transcription language.
	DefaultLanguage = "en"
	// MaxWAVBytes is the maximum accepted WAV audio payload size (16 MiB).
	MaxWAVBytes = 16 << 20
	// MinWAVBytes is the minimum valid RIFF/WAVE header size.
	MinWAVBytes = 44
)

// Emitter broadcasts voice status events to the desktop shell UI.
type Emitter interface {
	Emit(event string, payload any)
}

// ModelSpec defines an available open-source Whisper GGML model from Hugging Face.
type ModelSpec struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Filename     string `json:"filename"`
	URL          string `json:"url"`
	SizeBytes    int64  `json:"sizeBytes"`
	SizeLabel    string `json:"sizeLabel"`
	Description  string `json:"description"`
	Multilingual bool   `json:"multilingual"`
}

// ModelInfo describes a catalog model along with its local installation status.
type ModelInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Filename     string `json:"filename"`
	SizeBytes    int64  `json:"sizeBytes"`
	SizeLabel    string `json:"sizeLabel"`
	Description  string `json:"description"`
	Multilingual bool   `json:"multilingual"`
	Installed    bool   `json:"installed"`
	Path         string `json:"path,omitempty"`
	ActualBytes  int64  `json:"actualBytes,omitempty"`
}

// VoiceModelInfo is an alias for ModelInfo.
type VoiceModelInfo = ModelInfo

// Config is the persisted voice configuration stored in <stateDir>/voice/config.json.
type Config struct {
	Enabled          bool   `json:"enabled"`
	ModelID          string `json:"modelId"`
	AutoSend         bool   `json:"autoSend"`
	LivePreview      bool   `json:"livePreview"`
	HoldDelayMs      int    `json:"holdDelayMs"`
	Language         string `json:"language"`
	CustomBinaryPath string `json:"customBinaryPath,omitempty"`
	CustomServerURL  string `json:"customServerUrl,omitempty"`
}

// Status is the live snapshot of the local voice engine, models, and download state.
type Status struct {
	Config           Config      `json:"config"`
	EngineInstalled  bool        `json:"engineInstalled"`
	EngineBinary     string      `json:"engineBinary,omitempty"`
	EngineKind       string      `json:"engineKind"` // "whisper-server" | "whisper-cli" | "custom-url" | ""
	ServerRunning    bool        `json:"serverRunning"`
	ActiveModelID    string      `json:"activeModelId"`
	ActiveModelReady bool        `json:"activeModelReady"`
	Downloading      bool        `json:"downloading"`
	DownloadTarget   string      `json:"downloadTarget,omitempty"`
	DownloadProgress int         `json:"downloadProgress"` // 0..100
	Models           []ModelInfo `json:"models"`
	LastError        string      `json:"lastError,omitempty"`
	PlatformHint     string      `json:"platformHint,omitempty"`
}

// VoiceStatus is an alias for Status.
type VoiceStatus = Status

// TranscribeOptions configures one local WAV transcription request.
type TranscribeOptions struct {
	IsPreview bool   `json:"isPreview,omitempty"`
	Language  string `json:"language,omitempty"`
	Prompt    string `json:"prompt,omitempty"`
}

// TranscriptResult is returned by TranscribeWAV.
type TranscriptResult struct {
	Text       string `json:"text"`
	RawText    string `json:"rawText,omitempty"`
	DurationMs int64  `json:"durationMs"`
	ModelID    string `json:"modelId"`
	EngineKind string `json:"engineKind"`
	IsPreview  bool   `json:"isPreview"`
}

var modelCatalog = []ModelSpec{
	{
		ID:           "tiny.en",
		Name:         "Tiny (English)",
		Filename:     "ggml-tiny.en.bin",
		URL:          "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-tiny.en.bin",
		SizeBytes:    77704715,
		SizeLabel:    "78 MB",
		Description:  "Fastest local live preview; lightweight English-only model.",
		Multilingual: false,
	},
	{
		ID:           "base.en",
		Name:         "Base (English)",
		Filename:     "ggml-base.en.bin",
		URL:          "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-base.en.bin",
		SizeBytes:    147964211,
		SizeLabel:    "148 MB",
		Description:  "Recommended default; balanced speed and accuracy for English dictation.",
		Multilingual: false,
	},
	{
		ID:           "small.en",
		Name:         "Small (English)",
		Filename:     "ggml-small.en.bin",
		URL:          "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.en.bin",
		SizeBytes:    487614201,
		SizeLabel:    "488 MB",
		Description:  "Higher accuracy for technical terminology and natural speech.",
		Multilingual: false,
	},
	{
		ID:           "large-v3-turbo-q5_0",
		Name:         "Large v3 Turbo (Q5_0)",
		Filename:     "ggml-large-v3-turbo-q5_0.bin",
		URL:          "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-large-v3-turbo-q5_0.bin",
		SizeBytes:    574041195,
		SizeLabel:    "574 MB",
		Description:  "Best accuracy with multilingual support (5-bit quantized).",
		Multilingual: true,
	},
}

// CatalogModels returns a copy of the curated open-source Whisper GGML model catalog.
func CatalogModels() []ModelSpec {
	out := make([]ModelSpec, len(modelCatalog))
	copy(out, modelCatalog)
	return out
}

// FindModel looks up a Whisper model spec by its ID.
func FindModel(id string) (ModelSpec, bool) {
	needle := strings.TrimSpace(id)
	for _, m := range modelCatalog {
		if m.ID == needle {
			return m, true
		}
	}
	return ModelSpec{}, false
}

// DefaultConfig returns the default local Voice Mode configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:     true,
		ModelID:     DefaultModelID,
		AutoSend:    false,
		LivePreview: true,
		HoldDelayMs: DefaultHoldDelayMs,
		Language:    DefaultLanguage,
	}
}

// NormalizeConfig validates and normalizes cfg, enforcing loopback-only custom server URLs.
func NormalizeConfig(cfg Config) (Config, error) {
	out := cfg
	out.ModelID = strings.TrimSpace(out.ModelID)
	if out.ModelID == "" {
		out.ModelID = DefaultModelID
	}
	if _, ok := FindModel(out.ModelID); !ok {
		return Config{}, fmt.Errorf("voice: unknown model %q (supported: tiny.en, base.en, small.en, large-v3-turbo-q5_0)", out.ModelID)
	}

	if out.HoldDelayMs == 0 {
		out.HoldDelayMs = DefaultHoldDelayMs
	}
	if out.HoldDelayMs < MinHoldDelayMs || out.HoldDelayMs > MaxHoldDelayMs {
		return Config{}, fmt.Errorf("voice: holdDelayMs %d out of range (%d-%d)", out.HoldDelayMs, MinHoldDelayMs, MaxHoldDelayMs)
	}

	out.Language = strings.ToLower(strings.TrimSpace(out.Language))
	if out.Language == "" {
		out.Language = DefaultLanguage
	}
	if len(out.Language) > 16 || !isSafeLanguageCode(out.Language) {
		return Config{}, fmt.Errorf("voice: invalid language code %q", cfg.Language)
	}

	out.CustomBinaryPath = strings.TrimSpace(out.CustomBinaryPath)
	if strings.ContainsAny(out.CustomBinaryPath, "\x00\r\n") {
		return Config{}, errors.New("voice: customBinaryPath contains control characters")
	}

	out.CustomServerURL = strings.TrimSpace(out.CustomServerURL)
	if out.CustomServerURL != "" {
		if _, err := ValidateLocalServerURL(out.CustomServerURL); err != nil {
			return Config{}, err
		}
	}

	return out, nil
}

func isSafeLanguageCode(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z')
		isDigit := (c >= '0' && c <= '9')
		if !isLetter && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// ValidateWAV checks that data is a valid RIFF/WAVE payload within MaxWAVBytes.
func ValidateWAV(data []byte) error {
	if len(data) < MinWAVBytes {
		return fmt.Errorf("voice: WAV payload too short (%d bytes, minimum %d)", len(data), MinWAVBytes)
	}
	if len(data) > MaxWAVBytes {
		return fmt.Errorf("voice: WAV payload too large (%d bytes, maximum %d)", len(data), MaxWAVBytes)
	}
	if !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WAVE")) {
		return errors.New("voice: invalid WAV header (expected RIFF/WAVE)")
	}
	// Verify standard fmt chunk or RIFF chunk structure exists.
	hasFmt := false
	hasData := false
	offset := 12
	for offset+8 <= len(data) {
		chunkID := string(data[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		if chunkID == "fmt " {
			if chunkSize < 16 || offset+8+16 > len(data) {
				return errors.New("voice: truncated WAV fmt chunk")
			}
			hasFmt = true
		} else if chunkID == "data" {
			hasData = true
		}
		if hasFmt && hasData {
			break
		}
		next := offset + 8 + chunkSize
		if chunkSize%2 == 1 {
			next++
		}
		if next <= offset || next > len(data) {
			break
		}
		offset = next
	}
	if !hasFmt {
		return errors.New("voice: WAV missing fmt chunk")
	}
	return nil
}

var (
	hallucinationTokenRe = regexp.MustCompile(
		`(?i)(?:\[\s*(?:blank[_\s-]*audio|silence|pause|music|inaudible|no[_\s-]*(?:audio|speech|sound)|noise|applause|laughter|background\s+noise|bell\s+ringing)\s*\]|\(\s*(?:blank[_\s-]*audio|silence|pause|music|inaudible|no[_\s-]*(?:audio|speech|sound)|noise|applause|laughter|background\s+noise|bell\s+ringing)\s*\)|[♪♫]+)`,
	)
	multiSpaceRe = regexp.MustCompile(`\s+`)
)

// CleanTranscript removes common Whisper silence/noise hallucination artifacts
// and normalizes surrounding whitespace.
func CleanTranscript(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := hallucinationTokenRe.ReplaceAllString(raw, " ")
	cleaned = multiSpaceRe.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	// Whisper occasionally emits lone punctuation for silence after stripping markers.
	switch cleaned {
	case ".", "..", "...", ",", "-", "--":
		return ""
	}
	return cleaned
}
