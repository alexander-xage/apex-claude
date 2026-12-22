package vault

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// DetectedBrowser describes an installed primary web browser and its official password export workflow.
// ApexCode intentionally NEVER reads or decrypts private browser password databases (e.g. Chromium
// App-Bound Encryption Login Data or Firefox NSS key4.db); instead it guides the user through the
// browser's own authenticated export and automatically picks up the resulting CSV from Downloads.
type DetectedBrowser struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Installed       bool   `json:"installed"`
	BinaryPath      string `json:"binaryPath,omitempty"`
	ProfileFound    bool   `json:"profileFound"`
	ExportURL       string `json:"exportUrl"`
	ExportSteps     string `json:"exportSteps"`
	CanLaunchExport bool   `json:"canLaunchExport"`
}

// DiscoveredBrowserCSV describes a browser password export CSV found in standard user export folders
// (e.g. Downloads or Desktop). It NEVER contains raw passwords or TOTP seeds.
type DiscoveredBrowserCSV struct {
	Path           string    `json:"path"`
	Filename       string    `json:"filename"`
	DirLabel       string    `json:"dirLabel"`
	BrowserHint    string    `json:"browserHint"`
	DetectedFormat string    `json:"detectedFormat"`
	TotalRows      int       `json:"totalRows"`
	ValidRows      int       `json:"validRows"`
	DuplicateCount int       `json:"duplicateCount"`
	SizeBytes      int64     `json:"sizeBytes"`
	ModTime        time.Time `json:"modTime"`
}

// BrowserFileImportRequest imports a browser password CSV directly from disk into the encrypted Vault.
type BrowserFileImportRequest struct {
	FilePath                string `json:"filePath"`
	Scope                   string `json:"scope,omitempty"`
	DuplicateMode           string `json:"duplicateMode,omitempty"` // "skip" (default) or "update"
	AllowAgentRead          bool   `json:"allowAgentRead,omitempty"`
	DeleteSourceAfterImport bool   `json:"deleteSourceAfterImport,omitempty"`
}

// LaunchBrowserExportResult reports the outcome of opening a browser's official password export page.
type LaunchBrowserExportResult struct {
	BrowserID   string `json:"browserId"`
	BrowserName string `json:"browserName"`
	ExportURL   string `json:"exportUrl"`
	Launched    bool   `json:"launched"`
	Detail      string `json:"detail"`
}

type browserSpec struct {
	id          string
	name        string
	exportURL   string
	exportSteps string
	winBins     []string
	winProfiles []string
	macApps     []string
	macProfiles []string
	linBins     []string
	linProfiles []string
}

func primaryBrowserCatalog() []browserSpec {
	return []browserSpec{
		{
			id:          "chrome",
			name:        "Google Chrome",
			exportURL:   "chrome://password-manager/settings",
			exportSteps: "Open chrome://password-manager/settings → Export passwords → Download file (saves to Downloads).",
			winBins: []string{
				`%ProgramFiles%\Google\Chrome\Application\chrome.exe`,
				`%ProgramFiles(x86)%\Google\Chrome\Application\chrome.exe`,
				`%LocalAppData%\Google\Chrome\Application\chrome.exe`,
			},
			winProfiles: []string{`%LocalAppData%\Google\Chrome\User Data`},
			macApps:     []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
			macProfiles: []string{"~/Library/Application Support/Google/Chrome"},
			linBins:     []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"},
			linProfiles: []string{"~/.config/google-chrome", "~/.config/chromium"},
		},
		{
			id:          "edge",
			name:        "Microsoft Edge",
			exportURL:   "edge://wallet/passwords",
			exportSteps: "Open edge://wallet/passwords (or edge://settings/passwords) → ⋯ More actions → Export passwords.",
			winBins: []string{
				`%ProgramFiles(x86)%\Microsoft\Edge\Application\msedge.exe`,
				`%ProgramFiles%\Microsoft\Edge\Application\msedge.exe`,
				`%LocalAppData%\Microsoft\Edge\Application\msedge.exe`,
			},
			winProfiles: []string{`%LocalAppData%\Microsoft\Edge\User Data`},
			macApps:     []string{"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
			macProfiles: []string{"~/Library/Application Support/Microsoft Edge"},
			linBins:     []string{"microsoft-edge", "microsoft-edge-stable"},
			linProfiles: []string{"~/.config/microsoft-edge"},
		},
		{
			id:          "opera",
			name:        "Opera",
			exportURL:   "opera://password-manager/settings",
			exportSteps: "Open opera://password-manager/settings → Export passwords → Download file.",
			winBins: []string{
				`%LocalAppData%\Programs\Opera\opera.exe`,
				`%ProgramFiles%\Opera\opera.exe`,
				`%ProgramFiles(x86)%\Opera\opera.exe`,
			},
			winProfiles: []string{`%AppData%\Opera Software\Opera Stable`},
			macApps:     []string{"/Applications/Opera.app/Contents/MacOS/Opera"},
			macProfiles: []string{"~/Library/Application Support/com.operasoftware.Opera"},
			linBins:     []string{"opera"},
			linProfiles: []string{"~/.config/opera"},
		},
		{
			id:          "opera-gx",
			name:        "Opera GX",
			exportURL:   "opera://password-manager/settings",
			exportSteps: "Open opera://password-manager/settings → Export passwords → Download file.",
			winBins: []string{
				`%LocalAppData%\Programs\Opera GX\opera.exe`,
				`%ProgramFiles%\Opera GX\opera.exe`,
			},
			winProfiles: []string{`%AppData%\Opera Software\Opera GX Stable`},
			macApps:     []string{"/Applications/Opera GX.app/Contents/MacOS/Opera"},
			macProfiles: []string{"~/Library/Application Support/com.operasoftware.OperaGX"},
			linBins:     []string{"opera-gx"},
			linProfiles: []string{"~/.config/opera-gx"},
		},
		{
			id:          "firefox",
			name:        "Mozilla Firefox",
			exportURL:   "about:logins",
			exportSteps: "Open about:logins → ⋯ menu (top-right) → Export Logins… → Save logins.csv.",
			winBins: []string{
				`%ProgramFiles%\Mozilla Firefox\firefox.exe`,
				`%ProgramFiles(x86)%\Mozilla Firefox\firefox.exe`,
				`%LocalAppData%\Mozilla Firefox\firefox.exe`,
			},
			winProfiles: []string{`%AppData%\Mozilla\Firefox\Profiles`},
			macApps:     []string{"/Applications/Firefox.app/Contents/MacOS/firefox"},
			macProfiles: []string{"~/Library/Application Support/Firefox/Profiles"},
			linBins:     []string{"firefox"},
			linProfiles: []string{"~/.mozilla/firefox"},
		},
		{
			id:          "brave",
			name:        "Brave",
			exportURL:   "brave://password-manager/settings",
			exportSteps: "Open brave://password-manager/settings → Export passwords → Download file.",
			winBins: []string{
				`%ProgramFiles%\BraveSoftware\Brave-Browser\Application\brave.exe`,
				`%ProgramFiles(x86)%\BraveSoftware\Brave-Browser\Application\brave.exe`,
				`%LocalAppData%\BraveSoftware\Brave-Browser\Application\brave.exe`,
			},
			winProfiles: []string{`%LocalAppData%\BraveSoftware\Brave-Browser\User Data`},
			macApps:     []string{"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
			macProfiles: []string{"~/Library/Application Support/BraveSoftware/Brave-Browser"},
			linBins:     []string{"brave-browser", "brave"},
			linProfiles: []string{"~/.config/BraveSoftware/Brave-Browser"},
		},
		{
			id:          "vivaldi",
			name:        "Vivaldi",
			exportURL:   "vivaldi://password-manager/settings",
			exportSteps: "Open vivaldi://password-manager/settings → Export passwords → Download file.",
			winBins: []string{
				`%LocalAppData%\Vivaldi\Application\vivaldi.exe`,
				`%ProgramFiles%\Vivaldi\Application\vivaldi.exe`,
			},
			winProfiles: []string{`%LocalAppData%\Vivaldi\User Data`},
			macApps:     []string{"/Applications/Vivaldi.app/Contents/MacOS/Vivaldi"},
			macProfiles: []string{"~/Library/Application Support/Vivaldi"},
			linBins:     []string{"vivaldi", "vivaldi-stable"},
			linProfiles: []string{"~/.config/vivaldi"},
		},
		{
			id:          "arc",
			name:        "Arc",
			exportURL:   "arc://password-manager/settings",
			exportSteps: "Open arc://password-manager/settings → Export passwords → Download file.",
			winBins:     []string{`%LocalAppData%\Microsoft\WindowsApps\Arc.exe`},
			winProfiles: []string{`%LocalAppData%\Packages\TheBrowserCompany.Arc_ttt1ap7aakyb4\LocalCache\Local\Arc\User Data`},
			macApps:     []string{"/Applications/Arc.app/Contents/MacOS/Arc"},
			macProfiles: []string{"~/Library/Application Support/Arc/User Data"},
			linBins:     nil,
			linProfiles: nil,
		},
	}
}

func expandHostPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			s = filepath.Join(home, s[2:])
		}
	}
	// Expand Windows-style %VAR% placeholders cleanly without touching other characters.
	for {
		start := strings.IndexByte(s, '%')
		if start < 0 {
			break
		}
		end := strings.IndexByte(s[start+1:], '%')
		if end < 0 {
			break
		}
		varName := s[start+1 : start+1+end]
		val := os.Getenv(varName)
		if val == "" {
			return ""
		}
		s = s[:start] + val + s[start+1+end+1:]
	}
	return filepath.Clean(s)
}

func fileExistsRegular(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// DetectInstalledBrowsers inspects standard OS install paths and profile directory existence
// for primary web browsers (Chrome, Microsoft Edge, Opera, Opera GX, Firefox, Brave, Vivaldi, Arc, Safari).
// It NEVER reads or opens private browser credential databases.
func DetectInstalledBrowsers() []DetectedBrowser {
	return detectInstalledBrowsersForOS(runtime.GOOS)
}

func detectInstalledBrowsersForOS(goos string) []DetectedBrowser {
	catalog := primaryBrowserCatalog()
	out := make([]DetectedBrowser, 0, len(catalog)+1)

	for _, spec := range catalog {
		var binPath string
		var profFound bool

		switch goos {
		case "windows":
			for _, cand := range spec.winBins {
				p := expandHostPath(cand)
				if fileExistsRegular(p) {
					binPath = p
					break
				}
			}
			for _, cand := range spec.winProfiles {
				if dirExists(expandHostPath(cand)) {
					profFound = true
					break
				}
			}
		case "darwin":
			for _, cand := range spec.macApps {
				p := expandHostPath(cand)
				if fileExistsRegular(p) {
					binPath = p
					break
				}
			}
			for _, cand := range spec.macProfiles {
				if dirExists(expandHostPath(cand)) {
					profFound = true
					break
				}
			}
		default:
			for _, bin := range spec.linBins {
				if p, err := exec.LookPath(bin); err == nil && p != "" {
					binPath = p
					break
				}
			}
			for _, cand := range spec.linProfiles {
				if dirExists(expandHostPath(cand)) {
					profFound = true
					break
				}
			}
		}

		installed := binPath != "" || profFound
		out = append(out, DetectedBrowser{
			ID:              spec.id,
			Name:            spec.name,
			Installed:       installed,
			BinaryPath:      binPath,
			ProfileFound:    profFound,
			ExportURL:       spec.exportURL,
			ExportSteps:     spec.exportSteps,
			CanLaunchExport: binPath != "",
		})
	}

	if goos == "darwin" {
		safariBin := "/Applications/Safari.app"
		installed := dirExists(safariBin)
		out = append(out, DetectedBrowser{
			ID:              "safari",
			Name:            "Safari / Apple Passwords",
			Installed:       installed,
			BinaryPath:      safariBin,
			ProfileFound:    installed,
			ExportURL:       "",
			ExportSteps:     "Open Safari → Settings → Passwords (or macOS Passwords app) → File → Export Passwords to CSV.",
			CanLaunchExport: false,
		})
	}

	// Present installed browsers first while keeping deterministic order within each group.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Installed != out[j].Installed {
			return out[i].Installed
		}
		return false
	})
	return out
}

// LaunchBrowserExport opens a detected browser directly to its official password export UI so the
// user can authenticate with their OS/browser and save a standard CSV export for ApexCode to pick up.
func LaunchBrowserExport(browserID string) (LaunchBrowserExportResult, error) {
	id := strings.ToLower(strings.TrimSpace(browserID))
	if id == "" {
		return LaunchBrowserExportResult{}, fmt.Errorf("%w: browserId is required", ErrInvalidInput)
	}
	browsers := DetectInstalledBrowsers()
	var match *DetectedBrowser
	for i := range browsers {
		if browsers[i].ID == id {
			match = &browsers[i]
			break
		}
	}
	if match == nil {
		return LaunchBrowserExportResult{}, fmt.Errorf("%w: unsupported browser %q", ErrInvalidInput, browserID)
	}
	res := LaunchBrowserExportResult{
		BrowserID:   match.ID,
		BrowserName: match.Name,
		ExportURL:   match.ExportURL,
	}
	if !match.CanLaunchExport || match.BinaryPath == "" {
		res.Detail = match.ExportSteps
		return res, nil
	}

	var args []string
	if match.ExportURL != "" {
		args = append(args, match.ExportURL)
	}
	cmd := exec.Command(match.BinaryPath, args...)
	if err := cmd.Start(); err != nil {
		res.Detail = fmt.Sprintf("Could not auto-launch %s (%v). Copy %s and open it manually.", match.Name, err, match.ExportURL)
		return res, nil
	}
	// Release child handle so the browser runs independently.
	go func() {
		_ = cmd.Wait()
	}()
	res.Launched = true
	res.Detail = fmt.Sprintf("Opened %s. Authenticate and export CSV to Downloads, then return to ApexCode.", match.Name)
	return res, nil
}

// DefaultBrowserExportScanDirs returns the standard user directories where browsers save exported CSVs.
func DefaultBrowserExportScanDirs() []struct {
	Label string
	Path  string
} {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	candidates := []struct {
		Label string
		Path  string
	}{
		{Label: "Downloads", Path: filepath.Join(home, "Downloads")},
		{Label: "Desktop", Path: filepath.Join(home, "Desktop")},
	}
	out := make([]struct {
		Label string
		Path  string
	}, 0, len(candidates))
	for _, c := range candidates {
		if dirExists(c.Path) {
			out = append(out, c)
		}
	}
	return out
}

// inferBrowserHintFromFilename maps standard browser export filenames to a friendly browser name.
func inferBrowserHintFromFilename(filename, detectedFormat string) string {
	lower := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.Contains(lower, "opera gx") || strings.Contains(lower, "operagx"):
		return "Opera GX"
	case strings.Contains(lower, "opera"):
		return "Opera"
	case strings.Contains(lower, "edge") || strings.Contains(lower, "msedge"):
		return "Microsoft Edge"
	case strings.Contains(lower, "brave"):
		return "Brave"
	case strings.Contains(lower, "vivaldi"):
		return "Vivaldi"
	case strings.Contains(lower, "arc"):
		return "Arc"
	case strings.Contains(lower, "chrome"):
		return "Google Chrome"
	case strings.Contains(lower, "firefox") || lower == "logins.csv":
		return "Mozilla Firefox"
	case strings.Contains(lower, "safari") || strings.Contains(lower, "apple"):
		return "Safari"
	case strings.Contains(lower, "1password"):
		return "1Password"
	case strings.Contains(lower, "bitwarden"):
		return "Bitwarden"
	}
	switch detectedFormat {
	case "firefox":
		return "Mozilla Firefox"
	case "safari":
		return "Safari"
	case "1password":
		return "1Password"
	case "bitwarden":
		return "Bitwarden"
	case "chrome":
		return "Chromium / Chrome"
	default:
		return "Browser CSV"
	}
}

func refineDetectedFormatFromFilename(filename, detectedFormat string) string {
	if detectedFormat != "chrome" {
		return detectedFormat
	}
	lower := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.Contains(lower, "opera gx") || strings.Contains(lower, "operagx"):
		return "opera-gx"
	case strings.Contains(lower, "opera"):
		return "opera"
	case strings.Contains(lower, "edge") || strings.Contains(lower, "msedge"):
		return "edge"
	case strings.Contains(lower, "brave"):
		return "brave"
	case strings.Contains(lower, "vivaldi"):
		return "vivaldi"
	case strings.Contains(lower, "arc"):
		return "arc"
	default:
		return detectedFormat
	}
}

// ScanBrowserExportCSVs inspects top-level .csv files inside the provided (or default Downloads/Desktop)
// directories, returning metadata-only summaries for valid browser password CSV exports.
// It NEVER returns raw passwords or TOTP seeds.
func ScanBrowserExportCSVs(existing []CredentialSummary, dirs ...struct {
	Label string
	Path  string
}) []DiscoveredBrowserCSV {
	scanDirs := dirs
	if len(scanDirs) == 0 {
		scanDirs = DefaultBrowserExportScanDirs()
	}
	const maxCandidates = 24
	found := make([]DiscoveredBrowserCSV, 0, 8)
	seenPaths := make(map[string]struct{})

	for _, dir := range scanDirs {
		if dir.Path == "" {
			continue
		}
		entries, err := os.ReadDir(dir.Path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.EqualFold(filepath.Ext(name), ".csv") {
				continue
			}
			fullPath := filepath.Join(dir.Path, name)
			cleanPath := filepath.Clean(fullPath)
			key := strings.ToLower(cleanPath)
			if _, dup := seenPaths[key]; dup {
				continue
			}
			seenPaths[key] = struct{}{}

			info, statErr := entry.Info()
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			if info.Size() == 0 || info.Size() > MaxBrowserCSVBytes {
				continue
			}
			raw, readErr := os.ReadFile(cleanPath)
			if readErr != nil || len(raw) > MaxBrowserCSVBytes {
				continue
			}
			preview, prevErr := PreviewBrowserPasswordCSV(existing, string(raw))
			if prevErr != nil || preview.ValidRows == 0 {
				continue
			}
			refinedFmt := refineDetectedFormatFromFilename(name, preview.DetectedFormat)
			found = append(found, DiscoveredBrowserCSV{
				Path:           cleanPath,
				Filename:       name,
				DirLabel:       dir.Label,
				BrowserHint:    inferBrowserHintFromFilename(name, refinedFmt),
				DetectedFormat: refinedFmt,
				TotalRows:      preview.TotalRows,
				ValidRows:      preview.ValidRows,
				DuplicateCount: preview.DuplicateCount,
				SizeBytes:      info.Size(),
				ModTime:        info.ModTime().UTC(),
			})
			if len(found) >= maxCandidates {
				break
			}
		}
	}

	sort.Slice(found, func(i, j int) bool {
		if !found[i].ModTime.Equal(found[j].ModTime) {
			return found[i].ModTime.After(found[j].ModTime)
		}
		return found[i].Filename < found[j].Filename
	})
	return found
}

func readValidatedCSVFile(filePath string) (string, string, error) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" || clean == "." {
		return "", "", fmt.Errorf("%w: filePath is required", ErrInvalidInput)
	}
	if !strings.EqualFold(filepath.Ext(clean), ".csv") {
		return "", "", fmt.Errorf("%w: browser password import file must have a .csv extension", ErrInvalidInput)
	}
	info, err := os.Stat(clean)
	if err != nil {
		return "", "", fmt.Errorf("%w: reading CSV file: %v", ErrInvalidInput, err)
	}
	if !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: CSV path must be a regular file", ErrInvalidInput)
	}
	if info.Size() > MaxBrowserCSVBytes {
		return "", "", fmt.Errorf("%w: browser password CSV exceeds %d byte limit", ErrInvalidInput, MaxBrowserCSVBytes)
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return "", "", fmt.Errorf("vault: reading CSV file: %w", err)
	}
	return clean, string(raw), nil
}

// PreviewBrowserPasswordCSVFile reads a local browser export CSV directly on the host and returns
// a safe metadata-only preview (zero raw passwords or TOTP seeds).
func PreviewBrowserPasswordCSVFile(existing []CredentialSummary, filePath string) (BrowserImportPreview, error) {
	clean, text, err := readValidatedCSVFile(filePath)
	if err != nil {
		return BrowserImportPreview{}, err
	}
	preview, err := PreviewBrowserPasswordCSV(existing, text)
	if err != nil {
		return BrowserImportPreview{}, err
	}
	preview.DetectedFormat = refineDetectedFormatFromFilename(filepath.Base(clean), preview.DetectedFormat)
	return preview, nil
}

// ImportBrowserPasswordCSVFile reads and imports a local browser export CSV directly on the host
// so raw passwords never traverse the frontend IPC boundary. If req.DeleteSourceAfterImport is true
// and at least one credential was imported/updated, the plaintext CSV file is zero-overwritten and removed.
func ImportBrowserPasswordCSVFile(store *Store, req BrowserFileImportRequest) (BrowserImportResult, error) {
	if store == nil {
		return BrowserImportResult{}, errors.New("vault: nil store")
	}
	clean, text, err := readValidatedCSVFile(req.FilePath)
	if err != nil {
		return BrowserImportResult{}, err
	}
	res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{
		CSVText:        text,
		Scope:          req.Scope,
		DuplicateMode:  req.DuplicateMode,
		AllowAgentRead: req.AllowAgentRead,
	})
	if err != nil {
		return BrowserImportResult{}, err
	}
	res.DetectedFormat = refineDetectedFormatFromFilename(filepath.Base(clean), res.DetectedFormat)

	if req.DeleteSourceAfterImport && (res.Imported > 0 || res.Updated > 0) {
		if delErr := secureDeleteFile(clean); delErr != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("imported successfully, but could not delete CSV %s: %v", filepath.Base(clean), delErr))
		}
	}
	return res, nil
}

// secureDeleteFile best-effort overwrites a regular file with zeroes before removing it.
func secureDeleteFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	if f, openErr := os.OpenFile(path, os.O_WRONLY, 0); openErr == nil {
		size := info.Size()
		if size > 0 && size <= MaxBrowserCSVBytes {
			zeros := make([]byte, min(int64(32768), size))
			var written int64
			for written < size {
				n := min(int64(len(zeros)), size-written)
				if _, wErr := f.Write(zeros[:n]); wErr != nil {
					break
				}
				written += n
			}
			_ = f.Sync()
		}
		_ = f.Close()
	}
	return os.Remove(path)
}
