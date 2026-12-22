package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestBrowserCSVImportChromeEdgeBraveAndBOM(t *testing.T) {
	store, err := NewStore(t.TempDir(), NewMemoryKeyProvider())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// Chrome/Edge/Brave CSV with UTF-8 BOM, CRLF, quoted commas, android:// skip, empty password skip, and valid web logins.
	csvText := "\xef\xbb\xbfname,url,username,password,note\r\n" +
		"GitHub,https://github.com/login,octocat@example.com,\"Sup3r,Secret!Pass#1\",\"work, account\"\r\n" +
		"Mobile App,android://abc123@com.example.mobile/,mobileuser,MobileSecret!2,android only\r\n" +
		"Empty Pass,https://empty.example.com/,alice,,missing password\r\n" +
		"Stripe Dashboard,https://dashboard.stripe.com:443/login,ops@company.io,StripePass!99,\r\n"

	preview, err := PreviewBrowserPasswordCSV(store.List(ListFilter{}), csvText)
	if err != nil {
		t.Fatalf("PreviewBrowserPasswordCSV: %v", err)
	}
	if preview.DetectedFormat != "chrome" {
		t.Fatalf("DetectedFormat = %q, want chrome", preview.DetectedFormat)
	}
	if preview.TotalRows != 4 || preview.ValidRows != 2 || preview.SkippedCount != 2 || preview.DuplicateCount != 0 {
		t.Fatalf("unexpected preview counts: %+v", preview)
	}
	// Preview JSON must NEVER contain any plaintext passwords!
	previewJSON, _ := json.Marshal(preview)
	for _, secret := range []string{"Sup3r,Secret!Pass#1", "MobileSecret!2", "StripePass!99"} {
		if strings.Contains(string(previewJSON), secret) {
			t.Fatalf("PreviewBrowserPasswordCSV leaked plaintext password %q: %s", secret, string(previewJSON))
		}
	}

	// Import into store with default AllowAgentRead=false.
	res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{
		CSVText: csvText,
		Scope:   "ws-1",
	})
	if err != nil {
		t.Fatalf("ImportBrowserPasswordCSV: %v", err)
	}
	if res.DetectedFormat != "chrome" || res.Imported != 2 || res.Updated != 0 || res.Skipped != 2 || res.AuthCodesImported != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}

	// Agents can immediately match imported credentials via ResolveForDomain!
	match := store.ResolveForDomain("https://github.com/session")
	if !match.Valid || len(match.Passwords) != 1 {
		t.Fatalf("ResolveForDomain(github.com) = %+v, want 1 password", match)
	}
	gh := match.Passwords[0]
	if gh.Name != "GitHub" || gh.Username != "octocat@example.com" || gh.Scope != "ws-1" || gh.AllowAgentRead {
		t.Fatalf("unexpected imported summary: %+v", gh)
	}

	// Blind browser autofill works with AllowAgentRead=false!
	auto, err := store.ResolveLoginForAutofill("", "https://github.com/login", "browser-agent")
	if err != nil {
		t.Fatalf("ResolveLoginForAutofill: %v", err)
	}
	if auto.Username != "octocat@example.com" || auto.Password != "Sup3r,Secret!Pass#1" {
		t.Fatalf("unexpected autofill login: %+v", auto)
	}

	// Direct agent password read remains fail-closed by default!
	if _, err := store.GetPasswordForAgent("GitHub", "https://github.com/login", "agent-1"); !errors.Is(err, ErrAgentReadDenied) {
		t.Fatalf("expected ErrAgentReadDenied on default imported password, got %v", err)
	}

	// Audit log contains import summary and zero plaintext passwords.
	auditJSON, _ := json.Marshal(store.ListAudit(20))
	for _, secret := range []string{"Sup3r,Secret!Pass#1", "StripePass!99"} {
		if strings.Contains(string(auditJSON), secret) {
			t.Fatalf("audit log leaked imported password %q", secret)
		}
	}
}

func TestBrowserCSVImportFirefoxSafariBitwarden1PasswordAndTOTP(t *testing.T) {
	t.Run("firefox", func(t *testing.T) {
		store, err := NewStore("", NewMemoryKeyProvider())
		if err != nil {
			t.Fatal(err)
		}
		csvText := strings.Join([]string{
			`"url","username","password","httpRealm","formActionOrigin","guid","timeCreated","timeLastUsed","timePasswordChanged"`,
			`"https://gitlab.com","dev@corp.io","FoxPass!123","","https://gitlab.com","{g1}","1700000000","1700000001","1700000002"`,
			`"https://gitlab.com","alt@corp.io","FoxPass!456","","https://gitlab.com","{g2}","1700000000","1700000001","1700000002"`,
			`"chrome://FirefoxAccounts","sync","SkipMe!","","","{g3}","0","0","0"`,
		}, "\n")

		prev, err := PreviewBrowserPasswordCSV(nil, csvText)
		if err != nil {
			t.Fatalf("preview firefox: %v", err)
		}
		if prev.DetectedFormat != "firefox" || prev.ValidRows != 2 || prev.SkippedCount != 1 {
			t.Fatalf("unexpected firefox preview: %+v", prev)
		}
		res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText})
		if err != nil {
			t.Fatalf("import firefox: %v", err)
		}
		if res.Imported != 2 || res.Skipped != 1 {
			t.Fatalf("unexpected firefox result: %+v", res)
		}
		dm := store.ResolveForDomain("https://gitlab.com/users/sign_in")
		if len(dm.Passwords) != 2 {
			t.Fatalf("expected 2 distinct gitlab accounts, got %+v", dm.Passwords)
		}
	})

	t.Run("safari_with_otpauth", func(t *testing.T) {
		store, err := NewStore("", NewMemoryKeyProvider())
		if err != nil {
			t.Fatal(err)
		}
		csvText := strings.Join([]string{
			"Title,URL,Username,Password,Notes,OTPAuth",
			"Cloudflare,https://dash.cloudflare.com/login,admin@site.dev,CfSecret!88,infra,otpauth://totp/Cloudflare:admin%40site.dev?secret=JBSWY3DPEHPK3PXP&issuer=Cloudflare&digits=6&period=30",
		}, "\n")

		prev, err := PreviewBrowserPasswordCSV(nil, csvText)
		if err != nil {
			t.Fatalf("preview safari: %v", err)
		}
		if prev.DetectedFormat != "safari" || prev.ValidRows != 1 || !prev.Entries[0].HasTOTP {
			t.Fatalf("unexpected safari preview: %+v", prev)
		}
		prevBytes, _ := json.Marshal(prev)
		if strings.Contains(string(prevBytes), "JBSWY3DPEHPK3PXP") || strings.Contains(string(prevBytes), "CfSecret!88") {
			t.Fatalf("safari preview leaked secret or TOTP seed: %s", string(prevBytes))
		}

		res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText})
		if err != nil {
			t.Fatalf("import safari: %v", err)
		}
		if res.Imported != 1 || res.AuthCodesImported != 1 {
			t.Fatalf("unexpected safari import result: %+v", res)
		}

		dm := store.ResolveForDomain("https://dash.cloudflare.com/")
		if len(dm.Passwords) != 1 || len(dm.AuthCodes) != 1 {
			t.Fatalf("expected 1 password + 1 auth_code for dash.cloudflare.com, got %+v", dm)
		}
		if dm.Passwords[0].LinkedAuthCodeID != dm.AuthCodes[0].ID {
			t.Fatalf("password LinkedAuthCodeID=%q != authCode ID=%q", dm.Passwords[0].LinkedAuthCodeID, dm.AuthCodes[0].ID)
		}

		codeRes, err := store.GetAuthCode(context.Background(), "", "https://dash.cloudflare.com/login", "agent-1", 0)
		if err != nil || len(codeRes.Code) != 6 {
			t.Fatalf("GetAuthCode for imported Safari TOTP failed: res=%+v err=%v", codeRes, err)
		}
	})

	t.Run("bitwarden_with_non_login_and_raw_totp", func(t *testing.T) {
		store, err := NewStore("", NewMemoryKeyProvider())
		if err != nil {
			t.Fatal(err)
		}
		csvText := strings.Join([]string{
			"folder,favorite,type,name,notes,fields,reprompt,login_uri,login_username,login_password,login_totp",
			"Work,0,login,AWS Console,prod,,0,https://signin.aws.amazon.com/console,aws-admin,AwsPass!999,JBSWY3DPEHPK3PXP",
			"Work,0,note,WiFi Note,not a login,,0,,,,",
			"Work,0,login,Bad TOTP,still imports pw,,0,https://example.org/login,bob,BobPass!1,otpauth://hotp/Bad?secret=SUPERSECRETSEED123",
		}, "\n")

		prev, err := PreviewBrowserPasswordCSV(nil, csvText)
		if err != nil {
			t.Fatalf("preview bitwarden: %v", err)
		}
		if prev.DetectedFormat != "bitwarden" || prev.TotalRows != 3 || prev.ValidRows != 2 || prev.SkippedCount != 1 {
			t.Fatalf("unexpected bitwarden preview: %+v", prev)
		}
		if !prev.Entries[0].HasTOTP || prev.Entries[1].HasTOTP {
			t.Fatalf("unexpected bitwarden HasTOTP flags: %+v", prev.Entries)
		}
		// Warning for bad TOTP must never leak the raw seed.
		prevBytes, _ := json.Marshal(prev)
		if strings.Contains(string(prevBytes), "SUPERSECRETSEED123") || strings.Contains(string(prevBytes), "AwsPass!999") {
			t.Fatalf("bitwarden preview leaked secret: %s", string(prevBytes))
		}

		res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText})
		if err != nil {
			t.Fatalf("import bitwarden: %v", err)
		}
		if res.Imported != 2 || res.Skipped != 1 || res.AuthCodesImported != 1 {
			t.Fatalf("unexpected bitwarden result: %+v", res)
		}
		resBytes, _ := json.Marshal(res)
		if strings.Contains(string(resBytes), "SUPERSECRETSEED123") {
			t.Fatalf("bitwarden result warnings leaked TOTP seed: %s", string(resBytes))
		}
	})

	t.Run("1password", func(t *testing.T) {
		store, err := NewStore("", NewMemoryKeyProvider())
		if err != nil {
			t.Fatal(err)
		}
		csvText := strings.Join([]string{
			"Title,Website,Username,Password,Notes,OTPAuth",
			"Linear,https://linear.app/login,dev@team.io,LinearPass!7,issue tracker,otpauth://totp/Linear:dev?secret=JBSWY3DPEHPK3PXP&issuer=Linear",
		}, "\n")

		prev, err := PreviewBrowserPasswordCSV(nil, csvText)
		if err != nil {
			t.Fatalf("preview 1password: %v", err)
		}
		if prev.DetectedFormat != "1password" || prev.ValidRows != 1 || !prev.Entries[0].HasTOTP {
			t.Fatalf("unexpected 1password preview: %+v", prev)
		}
		res, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText})
		if err != nil {
			t.Fatalf("import 1password: %v", err)
		}
		if res.Imported != 1 || res.AuthCodesImported != 1 {
			t.Fatalf("unexpected 1password result: %+v", res)
		}
	})
}

func TestBrowserCSVImportDuplicateModesAndLimits(t *testing.T) {
	store, err := NewStore("", NewMemoryKeyProvider())
	if err != nil {
		t.Fatal(err)
	}
	existing, err := store.Upsert(CredentialInput{
		Name:     "GitHub Existing",
		Kind:     KindPassword,
		Domains:  []string{"github.com"},
		Username: "octocat@example.com",
		Password: "OldPassword!1",
	})
	if err != nil {
		t.Fatal(err)
	}

	csvText := strings.Join([]string{
		"name,url,username,password,note",
		"GitHub,https://github.com/login,OCTOCAT@example.com,NewPassword!2,updated note",
		"New Site,https://newsite.dev/auth,dev,NewSitePass!3,",
	}, "\n")

	// Preview marks existing (domain, username) match as duplicate.
	prev, err := PreviewBrowserPasswordCSV(store.List(ListFilter{}), csvText)
	if err != nil {
		t.Fatalf("preview duplicates: %v", err)
	}
	if prev.DuplicateCount != 1 || !prev.Entries[0].Duplicate || prev.Entries[1].Duplicate {
		t.Fatalf("unexpected duplicate preview: %+v", prev)
	}

	// Default duplicateMode="skip" preserves old password and only imports New Site.
	skipRes, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText, DuplicateMode: "skip"})
	if err != nil {
		t.Fatalf("import skip: %v", err)
	}
	if skipRes.Imported != 1 || skipRes.Updated != 0 || skipRes.Skipped != 1 {
		t.Fatalf("unexpected skip result: %+v", skipRes)
	}
	detail, err := store.RevealForUI(existing.ID)
	if err != nil || detail.Password != "OldPassword!1" {
		t.Fatalf("skip mode modified existing password: %+v, err=%v", detail, err)
	}

	// duplicateMode="update" updates existing GitHub password in-place and skips/updates New Site cleanly.
	updRes, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText, DuplicateMode: "update"})
	if err != nil {
		t.Fatalf("import update: %v", err)
	}
	if updRes.Imported != 0 || updRes.Updated != 2 || updRes.Skipped != 0 {
		t.Fatalf("unexpected update result: %+v", updRes)
	}
	detail, err = store.RevealForUI(existing.ID)
	if err != nil || detail.Password != "NewPassword!2" || detail.Notes != "updated note" {
		t.Fatalf("update mode did not update existing credential: %+v, err=%v", detail, err)
	}

	// Reject invalid duplicate mode, empty CSV, missing headers, malformed quotes, > 4 MiB, > 2000 rows.
	if _, err := ImportBrowserPasswordCSV(store, BrowserImportRequest{CSVText: csvText, DuplicateMode: "merge"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid duplicateMode, got %v", err)
	}
	if _, err := PreviewBrowserPasswordCSV(nil, "   \n"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty CSV, got %v", err)
	}
	if _, err := PreviewBrowserPasswordCSV(nil, "foo,bar\n1,2\n"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for missing url/password headers, got %v", err)
	}
	if _, err := PreviewBrowserPasswordCSV(nil, "name,url,username,password\n\"unclosed,https://a.com,u,p\n"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for malformed quotes, got %v", err)
	}
	oversized := "name,url,username,password\n" + strings.Repeat("a", MaxBrowserCSVBytes+1)
	if _, err := PreviewBrowserPasswordCSV(nil, oversized); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for oversized CSV, got %v", err)
	}
	var manyRows strings.Builder
	manyRows.WriteString("name,url,username,password\n")
	for i := 0; i <= MaxBrowserCSVRows; i++ {
		fmt.Fprintf(&manyRows, "Site%d,https://s%d.example.com,u,p\n", i, i)
	}
	if _, err := PreviewBrowserPasswordCSV(nil, manyRows.String()); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for > %d rows, got %v", MaxBrowserCSVRows, err)
	}
}
