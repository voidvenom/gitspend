package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Public key for synthetic, pre-signed test vectors only.
var fixturePublicKey = []byte{85, 160, 128, 232, 228, 204, 146, 161, 108, 184, 226, 234, 124, 207, 120, 85, 62, 89, 146, 155, 16, 198, 37, 145, 145, 101, 156, 248, 179, 73, 116, 106}

func TestEd25519AndHMACLoad(t *testing.T) {
	t.Parallel()

	edVerifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	hmacSecret := []byte("0123456789abcdef0123456789abcdef")
	hmacVerifier, err := NewHMACVerifier(hmacSecret)
	if err != nil {
		t.Fatalf("NewHMACVerifier: %v", err)
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	const edToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2VkXzAwMSIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJzdHVkaW9AZXhhbXBsZS5jb20iLCJpc3N1ZWRfYXQiOiIyMDI2LTA2LTE1VDExOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTA2LTE2VDEyOjAwOjAwWiJ9.YGA4gt9v-Y3OBxDTI-9FfmSyB9wD1azsqtsm62YPWZhy-QlMMfTVHdgRXCu0RbaFpyG38mfs5k2sYkU2Hk2HBA"

	const hmacToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2htXzAwMiIsInRpZXIiOiJ0ZWFtIiwiaG9sZGVyIjoidGVhbUBleGFtcGxlLmNvbSIsImlzc3VlZF9hdCI6IjIwMjYtMDYtMTVUMTE6MDA6MDBaIn0.dosr3ahLJtAPc6i_hGdbEs5S9mJT82rj5KZLkpG1cP8"

	const expiredToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2V4cF8wMDMiLCJ0aWVyIjoicHJvIiwiZXhwaXJlc19hdCI6IjIwMjYtMDYtMTVUMTE6NTk6MDBaIn0.ohUF8kbOQ_IqIYF6t6CpFVRvwRiH0gjg-Q_lcNs4e8OrDz2X8cL8FMqBZlFZcfisqmffg-Fjqq-08GhOIr4aAQ"

	// Tamper the signature in its first character (guaranteed bit change in decoded signature).
	parts := strings.Split(edToken, ".")
	sigBytes := []byte(parts[2])
	if sigBytes[0] == 'A' {
		sigBytes[0] = 'B'
	} else {
		sigBytes[0] = 'A'
	}
	tampered := parts[0] + "." + parts[1] + "." + string(sigBytes)

	// Also test non-canonical trailing padding bits in the final base64url character.
	const b64url = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	malleableBytes := []byte(parts[2])
	lastIdx := strings.IndexByte(b64url, malleableBytes[len(malleableBytes)-1])
	if lastIdx < 0 {
		t.Fatalf("unexpected base64url char %q", malleableBytes[len(malleableBytes)-1])
	}
	malleableBytes[len(malleableBytes)-1] = b64url[lastIdx^1]
	malleable := parts[0] + "." + parts[1] + "." + string(malleableBytes)

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "license.json")
	rawJSON, err := json.Marshal(File{Key: edToken})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(cfgPath, rawJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		opts        Options
		wantTier    Tier
		wantActive  bool
		wantExpired bool
		wantSource  string
	}{
		{
			name: "no license returns free",
			opts: Options{
				Verifier:    edVerifier,
				DisableEnv:  true,
				DisableFile: true,
			},
			wantTier:   TierFree,
			wantActive: false,
			wantSource: "none",
		},
		{
			name: "valid ed25519 token from env",
			opts: Options{
				EnvKey:      edToken,
				Verifier:    edVerifier,
				Now:         func() time.Time { return now },
				DisableFile: true,
			},
			wantTier:   TierPro,
			wantActive: true,
			wantSource: "env",
		},
		{
			name: "valid ed25519 token from file",
			opts: Options{
				ConfigPath: cfgPath,
				Verifier:   edVerifier,
				Now:        func() time.Time { return now },
				DisableEnv: true,
			},
			wantTier:   TierPro,
			wantActive: true,
			wantSource: "file",
		},
		{
			name: "valid hmac team token from env",
			opts: Options{
				EnvKey:      hmacToken,
				Verifier:    hmacVerifier,
				Now:         func() time.Time { return now },
				DisableFile: true,
			},
			wantTier:   TierTeam,
			wantActive: true,
			wantSource: "env",
		},
		{
			name: "expired token rejected cleanly",
			opts: Options{
				EnvKey:      expiredToken,
				Verifier:    edVerifier,
				Now:         func() time.Time { return now },
				DisableFile: true,
			},
			wantTier:    TierFree,
			wantActive:  false,
			wantExpired: true,
			wantSource:  "env",
		},
		{
			name: "tampered signature rejected cleanly",
			opts: Options{
				EnvKey:      tampered,
				Verifier:    edVerifier,
				Now:         func() time.Time { return now },
				DisableFile: true,
			},
			wantTier:   TierFree,
			wantActive: false,
			wantSource: "env",
		},
		{
			name: "non-canonical signature padding rejected cleanly",
			opts: Options{
				EnvKey:      malleable,
				Verifier:    edVerifier,
				Now:         func() time.Time { return now },
				DisableFile: true,
			},
			wantTier:   TierFree,
			wantActive: false,
			wantSource: "env",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := Load(tt.opts)
			if got.Tier != tt.wantTier {
				t.Errorf("Tier = %q, want %q (reason=%q)", got.Tier, tt.wantTier, got.Reason)
			}

			if got.Active != tt.wantActive {
				t.Errorf("Active = %v, want %v (reason=%q)", got.Active, tt.wantActive, got.Reason)
			}

			if got.Expired != tt.wantExpired {
				t.Errorf("Expired = %v, want %v", got.Expired, tt.wantExpired)
			}

			if got.Source != tt.wantSource {
				t.Errorf("Source = %q, want %q", got.Source, tt.wantSource)
			}
		})
	}
}

func TestCheckEntitlements(t *testing.T) {
	t.Parallel()

	freeStatus := Status{Tier: TierFree, Source: "none", Reason: "no license configured", Capabilities: capabilitiesForTier(TierFree)}
	expiredStatus := Status{Tier: TierFree, Source: "file", Expired: true, Reason: ErrExpired.Error(), Capabilities: capabilitiesForTier(TierFree)}
	proStatus := Status{Tier: TierPro, Valid: true, Active: true, Capabilities: capabilitiesForTier(TierPro)}
	teamStatus := Status{Tier: TierTeam, Valid: true, Active: true, Capabilities: capabilitiesForTier(TierTeam)}

	tests := []struct {
		name            string
		status          Status
		feature         Feature
		requirePro      bool
		wantAllow       bool
		wantNotice      bool
		wantErr         bool
		wantErrContains []string
	}{
		{
			name:            "launch mode blocks unlicensed final basic export",
			status:          freeStatus,
			feature:         FeatureExportBasic,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"CSV/Markdown", "--format html --preview", "license activate"},
		},
		{
			name:            "launch mode blocks unlicensed guard enforcement",
			status:          freeStatus,
			feature:         FeatureGuard,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"guard budget enforcement", "--dry-run", "license activate"},
		},
		{
			name:            "launch mode blocks unlicensed hook enforcement",
			status:          freeStatus,
			feature:         FeatureHook,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"Claude Code guard hook", "hook status", "hook uninstall"},
		},
		{
			name:       "mvp mode allows pro client export with gentle notice",
			status:     freeStatus,
			feature:    FeatureExportClient,
			requirePro: false,
			wantAllow:  true,
			wantNotice: true,
		},
		{
			name:            "launch mode blocks unlicensed pro client export",
			status:          freeStatus,
			feature:         FeatureExportClient,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"client spend statement", "--format html --preview"},
		},
		{
			name:            "launch mode blocks unlicensed final html export",
			status:          freeStatus,
			feature:         FeatureExportHTML,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"final HTML spend statement", "--format html --preview"},
		},
		{
			name:            "expired license surfaces reason and source in upgrade error",
			status:          expiredStatus,
			feature:         FeatureGuard,
			requirePro:      true,
			wantAllow:       false,
			wantErr:         true,
			wantErrContains: []string{"license has expired", "from file", "license status"},
		},
		{
			name:       "pro license unlocks final basic export silently",
			status:     proStatus,
			feature:    FeatureExportBasic,
			requirePro: true,
			wantAllow:  true,
		},
		{
			name:       "pro license unlocks html export silently",
			status:     proStatus,
			feature:    FeatureExportHTML,
			requirePro: true,
			wantAllow:  true,
		},
		{
			name:       "pro license unlocks guard enforcement silently",
			status:     proStatus,
			feature:    FeatureGuard,
			requirePro: true,
			wantAllow:  true,
		},
		{
			name:       "pro license unlocks hook enforcement silently",
			status:     proStatus,
			feature:    FeatureHook,
			requirePro: true,
			wantAllow:  true,
		},
		{
			name:       "pro license cannot unlock team sync",
			status:     proStatus,
			feature:    FeatureTeamSync,
			requirePro: true,
			wantAllow:  false,
			wantErr:    true,
		},
		{
			name:       "team license unlocks pro and team features",
			status:     teamStatus,
			feature:    FeatureTeamSync,
			requirePro: true,
			wantAllow:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := Check(tt.status, tt.feature, tt.requirePro)
			if got.Allowed != tt.wantAllow {
				t.Errorf("Allowed = %v, want %v", got.Allowed, tt.wantAllow)
			}

			if (got.Notice != "") != tt.wantNotice {
				t.Errorf("Notice = %q, wantNotice %v", got.Notice, tt.wantNotice)
			}

			if (got.UpgradeErr != nil) != tt.wantErr {
				t.Errorf("UpgradeErr = %v, wantErr %v", got.UpgradeErr, tt.wantErr)
			}

			if tt.wantErr {
				if !errors.Is(got.UpgradeErr, ErrProRequired) {
					t.Errorf("UpgradeErr = %v, want ErrProRequired", got.UpgradeErr)
				}

				for _, want := range tt.wantErrContains {
					if !strings.Contains(got.UpgradeErr.Error(), want) {
						t.Errorf("UpgradeErr = %q, missing %q", got.UpgradeErr.Error(), want)
					}
				}
			}
		})
	}
}

func TestFormatStatusTextOmitsSecrets(t *testing.T) {
	t.Parallel()

	s := Status{
		Tier:         TierPro,
		Valid:        true,
		Active:       true,
		Source:       "env",
		LicenseID:    "lic_123",
		Holder:       "acme-agency",
		Reason:       "active",
		Capabilities: capabilitiesForTier(TierPro),
	}

	out := FormatStatusText(s)
	for _, want := range []string{"Tier:", "pro", "lic_123", "acme-agency", "mvp-preview"} {
		if !strings.Contains(out, want) {
			t.Errorf("FormatStatusText missing %q in:\n%s", want, out)
		}
	}
}

func TestKeyValidationErrors(t *testing.T) {
	t.Parallel()

	if _, err := NewEd25519Verifier([]byte("short")); err == nil {
		t.Error("expected error for short ed25519 key")
	}

	if _, err := NewHMACVerifier([]byte("short")); err == nil {
		t.Error("expected error for short hmac secret")
	}

	rawPub, err := base64.StdEncoding.DecodeString(defaultEd25519PubKeyB64)
	if err != nil {
		t.Fatalf("decoding default pubkey: %v", err)
	}

	if len(rawPub) != ed25519.PublicKeySize {
		t.Fatalf("default pubkey len = %d, want %d", len(rawPub), ed25519.PublicKeySize)
	}

	if v := DefaultVerifier(); v == nil || v.Algorithm() != "ed25519" {
		t.Fatalf("unexpected DefaultVerifier: %+v", v)
	}
}

func TestSaveRemoveFileAndMachineID(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	defPath, err := DefaultFilePath()
	if err != nil {
		t.Fatalf("DefaultFilePath: %v", err)
	}

	cfgPath, err := DefaultConfigPath()
	if err != nil || defPath != cfgPath {
		t.Fatalf("DefaultFilePath (%q) != DefaultConfigPath (%q, %v)", defPath, cfgPath, err)
	}

	verifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}

	const tok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3NhdmVfMSIsInRpZXIiOiJwcm8ifQ.3e6s4d0R-5IHN_FImnAZ5hnYDe3RPGuOFN-7UIZ5hYReWVVLC5M8NBsYorY9tauAdVYQhPTFA2oVRjKhqA9-Aw"

	nestedPath := filepath.Join(t.TempDir(), "nested", "license.json")
	if err := SaveFile(nestedPath, File{
		Key:        tok,
		Algorithm:  "ed25519",
		LicenseKey: "GSP-PRO-TEST-1234",
	}); err != nil {
		t.Fatalf("SaveFile: %v", err)
	}

	info, err := os.Stat(nestedPath)
	if err != nil {
		t.Fatalf("stat saved license file: %v", err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("license file mode = %o, want 0600", perm)
	}

	readBack, found, err := ReadFile(nestedPath)
	if err != nil || !found {
		t.Fatalf("ReadFile = (%+v, %v, %v)", readBack, found, err)
	}

	if readBack.LicenseKey != "GSP-PRO-TEST-1234" || readBack.Key != tok {
		t.Errorf("unexpected ReadFile payload: %+v", readBack)
	}

	status := Load(Options{
		ConfigPath: nestedPath,
		Verifier:   verifier,
		DisableEnv: true,
	})
	if !status.Active || status.Tier != TierPro || status.LicenseID != "lic_save_1" {
		t.Errorf("unexpected Load status after SaveFile: %+v", status)
	}

	if err := RemoveFile(nestedPath); err != nil {
		t.Fatalf("RemoveFile: %v", err)
	}

	if err := RemoveFile(nestedPath); err != nil {
		t.Fatalf("RemoveFile missing file should not fail: %v", err)
	}

	id1 := MachineID()
	id2 := MachineID()
	if len(id1) != 64 || id1 != id2 {
		t.Fatalf("MachineID unstable or invalid length: %q vs %q", id1, id2)
	}

	host, _ := os.Hostname()
	if host != "" && strings.Contains(id1, host) {
		t.Errorf("MachineID leaked raw hostname %q", host)
	}
}

func TestMachineBoundTokens(t *testing.T) {
	t.Parallel()

	verifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	const boundToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2JvdW5kXzEiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoiYm91bmRAZXhhbXBsZS5jb20iLCJtYWNoaW5lX2lkIjoibWFjaC1hbHBoYS0wMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTA2LTE1VDExOjU5OjAwWiJ9.tFNo2aSSCBEtfaGihwkHvjoQkvskhvLQ2_zz10-uQzukiVZodEmEH4OwWq_1WyJZ7pMsnYXGZriKMZRu4-WKCA"

	const unboundToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3VuYm91bmRfMSIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJjaUBleGFtcGxlLmNvbSIsImlzc3VlZF9hdCI6IjIwMjYtMDYtMTVUMTE6NTk6MDBaIn0.qA7OnV9LxJqOPAGwxGEFQ-1EmRf6QM91gZUjf-9u---rZJVTOgYBcnInvrh6-RhTukGdiD_Jo-8hP35xeLiNBQ"

	if _, err := VerifyTokenForMachine(boundToken, verifier, now, "mach-alpha-001"); err != nil {
		t.Fatalf("VerifyTokenForMachine matching machine failed: %v", err)
	}

	if _, err := VerifyTokenForMachine(boundToken, verifier, now, "mach-beta-002"); !errors.Is(err, ErrMachineMismatch) {
		t.Fatalf("VerifyTokenForMachine wrong machine err = %v, want ErrMachineMismatch", err)
	}

	if _, err := VerifyTokenForMachine(boundToken, verifier, now, "  "); !errors.Is(err, ErrMachineMismatch) {
		t.Fatalf("VerifyTokenForMachine empty machine err = %v, want ErrMachineMismatch", err)
	}

	if _, err := VerifyTokenForMachine(unboundToken, verifier, now, "mach-beta-002"); err != nil {
		t.Fatalf("VerifyTokenForMachine unbound token failed: %v", err)
	}

	matchingStatus := Load(Options{
		EnvKey:      boundToken,
		MachineID:   "mach-alpha-001",
		Verifier:    verifier,
		Now:         func() time.Time { return now },
		DisableFile: true,
	})
	if !matchingStatus.Active || !matchingStatus.DeviceBound || matchingStatus.Tier != TierPro {
		t.Fatalf("unexpected matchingStatus: %+v", matchingStatus)
	}

	if txt := FormatStatusText(matchingStatus); !strings.Contains(txt, "Device Bound:  yes") {
		t.Errorf("expected Device Bound:  yes in status text:\n%s", txt)
	}

	mismatchStatus := Load(Options{
		EnvKey:      boundToken,
		MachineID:   "mach-beta-002",
		Verifier:    verifier,
		Now:         func() time.Time { return now },
		DisableFile: true,
	})
	if mismatchStatus.Active || mismatchStatus.Tier != TierFree || mismatchStatus.DeviceBound {
		t.Fatalf("expected inactive free status on mismatched machine, got: %+v", mismatchStatus)
	}

	if !strings.Contains(mismatchStatus.Reason, ErrMachineMismatch.Error()) {
		t.Errorf("mismatchStatus.Reason = %q, want %q", mismatchStatus.Reason, ErrMachineMismatch.Error())
	}

	unboundStatus := Load(Options{
		EnvKey:      unboundToken,
		MachineID:   "mach-beta-002",
		Verifier:    verifier,
		Now:         func() time.Time { return now },
		DisableFile: true,
	})
	if !unboundStatus.Active || unboundStatus.DeviceBound || unboundStatus.Tier != TierPro {
		t.Fatalf("unexpected unboundStatus: %+v", unboundStatus)
	}

	if txt := FormatStatusText(unboundStatus); !strings.Contains(txt, "Device Bound:  no") {
		t.Errorf("expected Device Bound:  no in status text:\n%s", txt)
	}
}

func TestParseIOPlatformUUID(t *testing.T) {
	t.Parallel()

	sample := `+-o Root  <class IORegistryEntry, id 0x100000100, retain 20>
    {
      "IOPlatformSerialNumber" = "C02XXXXXX"
      "IOPlatformUUID" = "12345678-90AB-CDEF-1234-567890ABCDEF"
    }`

	if got := parseIOPlatformUUID(sample); got != "12345678-90AB-CDEF-1234-567890ABCDEF" {
		t.Fatalf("parseIOPlatformUUID valid = %q", got)
	}

	if got := parseIOPlatformUUID(`"IOPlatformSerialNumber" = "C02"`); got != "" {
		t.Fatalf("expected empty UUID when missing, got %q", got)
	}

	if got := parseIOPlatformUUID(`"IOPlatformUUID" = "bad value with spaces"`); got != "" {
		t.Fatalf("expected empty UUID for malformed value, got %q", got)
	}
}

// TEST-ONLY, NON-PRODUCTION golden constants for legacy macOS/Windows compatibility tests.
// Never use these test values in production builds or real user licenses.
const (
	goldenTestOnlyPubKeyB64 = "fi0lMgIF8uvw8kNqmWY+8jih+Ogqg2onuuNz8jnO9+k="

	goldenLegacyMacID    = "7a83483e0a223c68558684cc2d7bd73b3a11def9b2a4e540219b3fb7b25945d9"
	goldenUpgradedMacID  = "2e80984230bde05af12a37c5326650e79252b390f697b698a25c0fb81f711433"
	goldenOtherMacID     = "4424c9daf65e15b416e536f05ea289b4ea885d043797385b7776c7314ad5af62"
	goldenLegacyWinID    = "7238102fa7049cadd5bfb2b3562d6ddffa2c064d82fd60cf027fab9187190f9c"
	goldenUpgradedWinID  = "dcc218e1f2545bd502fe065de84996c4ccd442802becdf330000eb2a9804547e"
	goldenLinuxPrimaryID = "34510695d8c3bb8841a1ad230cc089e1b92836109721986e8d9c3723b21f99ee"

	goldenLegacyMacToken         = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19sZWdhY3kiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoibWFjQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6IjdhODM0ODNlMGEyMjNjNjg1NTg2ODRjYzJkN2JkNzNiM2ExMWRlZjliMmE0ZTU0MDIxOWIzZmI3YjI1OTQ1ZDkiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTExVDEyOjAwOjAwWiJ9.smUmpX9s3IHSVzMuaKaXugPdO0jeOxu5IJ34fNZUJB1fpOdK6DMC5sdfndfZGYC6WhdKFjsPifsfkEUSHu3ICw"
	goldenTamperedLegacyMacToken = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19sZWdhY3kiLCJ0aWVyIjoicHJvIiwiaG9sZGVyIjoibWFjQGV4YW1wbGUuY29tIiwibWFjaGluZV9pZCI6IjdhODM0ODNlMGEyMjNjNjg1NTg2ODRjYzJkN2JkNzNiM2ExMWRlZjliMmE0ZTU0MDIxOWIzZmI3YjI1OTQ1ZDkiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTExVDEyOjAwOjAwWiJ9.tmUmpX9s3IHSVzMuaKaXugPdO0jeOxu5IJ34fNZUJB1fpOdK6DMC5sdfndfZGYC6WhdKFjsPifsfkEUSHu3ICw"
	goldenOtherMacToken          = "gs1.eyJsaWNlbnNlX2lkIjoibGljX21hY19vdGhlciIsInRpZXIiOiJwcm8iLCJob2xkZXIiOiJvdGhlckBleGFtcGxlLmNvbSIsIm1hY2hpbmVfaWQiOiI0NDI0YzlkYWY2NWUxNWI0MTZlNTM2ZjA1ZWEyODliNGVhODg1ZDA0Mzc5NzM4NWI3Nzc2YzczMTRhZDVhZjYyIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xMVQxMjowMDowMFoifQ.XvHx3dXRn7BUJdXGysWKodX6msnR3r4F48IvyT1oYZuIbXe1eG-3DFkql_FTFJGWmsPansqWvL3hKebSjSPfDg"
	goldenLegacyWinToken         = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3dpbl9sZWdhY3kiLCJ0aWVyIjoidGVhbSIsImhvbGRlciI6IndpbkBleGFtcGxlLmNvbSIsIm1hY2hpbmVfaWQiOiI3MjM4MTAyZmE3MDQ5Y2FkZDViZmIyYjM1NjJkNmRkZmZhMmMwNjRkODJmZDYwY2YwMjdmYWI5MTg3MTkwZjljIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xMVQxMjowMDowMFoifQ.ecxQEBOHySKj2eXz7MmjeoN4bvszmcwCHxTy89p1yzd3l0Bx6q_TGCKdvgR_3bwqFNMQA5CKG43vMjGZ__XHBQ"
)

func TestLegacyMachineIDCompatibilityAndPlatformBinding(t *testing.T) {
	t.Parallel()

	// Cross-check frozen golden hashes against machineIDFromComponents so any separator/format/algorithm drift fails immediately.
	if got := machineIDFromComponents("", "dev-mac.local", "darwin", "arm64"); got != goldenLegacyMacID {
		t.Fatalf("legacy mac fingerprint drifted: got %s, want golden %s", got, goldenLegacyMacID)
	}
	if got := machineIDFromComponents("UUID-1234", "dev-mac.local", "darwin", "arm64"); got != goldenUpgradedMacID {
		t.Fatalf("upgraded mac fingerprint drifted: got %s, want golden %s", got, goldenUpgradedMacID)
	}
	if got := machineIDFromComponents("UUID-9999", "other-mac.local", "darwin", "arm64"); got != goldenOtherMacID {
		t.Fatalf("other mac fingerprint drifted: got %s, want golden %s", got, goldenOtherMacID)
	}
	if got := machineIDFromComponents("", "dev-win", "windows", "amd64"); got != goldenLegacyWinID {
		t.Fatalf("legacy win fingerprint drifted: got %s, want golden %s", got, goldenLegacyWinID)
	}
	if got := machineIDFromComponents("11111111-2222-3333-4444-555555555555", "dev-win", "windows", "amd64"); got != goldenUpgradedWinID {
		t.Fatalf("upgraded win fingerprint drifted: got %s, want golden %s", got, goldenUpgradedWinID)
	}
	if got := machineIDFromComponents("abcdef0123456789abcdef0123456789", "dev-linux", "linux", "amd64"); got != goldenLinuxPrimaryID {
		t.Fatalf("linux fingerprint drifted: got %s, want golden %s", got, goldenLinuxPrimaryID)
	}

	if goldenLegacyMacID == goldenUpgradedMacID || goldenLegacyWinID == goldenUpgradedWinID {
		t.Fatal("expected hardware OS ID to change fingerprint from legacy empty-OS-ID format")
	}

	// Verify platform MachineIDs policy: darwin/windows include legacy fallback; linux strictly stays single-ID.
	macIDs := machineIDsForPlatform("UUID-1234", "dev-mac.local", "darwin", "arm64")
	if len(macIDs) != 2 || macIDs[0] != goldenUpgradedMacID || macIDs[1] != goldenLegacyMacID {
		t.Fatalf("darwin machineIDsForPlatform = %v, want [%s, %s]", macIDs, goldenUpgradedMacID, goldenLegacyMacID)
	}

	macNoUUID := machineIDsForPlatform("", "dev-mac.local", "darwin", "arm64")
	if len(macNoUUID) != 1 || macNoUUID[0] != goldenLegacyMacID {
		t.Fatalf("darwin empty-OS-ID machineIDsForPlatform = %v, want [%s]", macNoUUID, goldenLegacyMacID)
	}

	winIDs := machineIDsForPlatform("11111111-2222-3333-4444-555555555555", "dev-win", "windows", "amd64")
	if len(winIDs) != 2 || winIDs[0] != goldenUpgradedWinID || winIDs[1] != goldenLegacyWinID {
		t.Fatalf("windows machineIDsForPlatform = %v, want [%s, %s]", winIDs, goldenUpgradedWinID, goldenLegacyWinID)
	}

	linuxIDs := machineIDsForPlatform("abcdef0123456789abcdef0123456789", "dev-linux", "linux", "amd64")
	if len(linuxIDs) != 1 || linuxIDs[0] != goldenLinuxPrimaryID {
		t.Fatalf("linux machineIDsForPlatform must never weaken binding: got %v, want [%s]", linuxIDs, goldenLinuxPrimaryID)
	}

	pub, err := base64.StdEncoding.DecodeString(goldenTestOnlyPubKeyB64)
	if err != nil {
		t.Fatalf("decode golden test pubkey: %v", err)
	}

	verifier, err := NewEd25519Verifier(pub)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	// Strict single-ID VerifyTokenForMachine rejects legacy golden token when only upgraded ID is provided.
	if _, err := VerifyTokenForMachine(goldenLegacyMacToken, verifier, now, goldenUpgradedMacID); !errors.Is(err, ErrMachineMismatch) {
		t.Fatalf("VerifyTokenForMachine(legacy, upgradedID) err = %v, want ErrMachineMismatch", err)
	}

	// VerifyTokenForMachines accepts hardcoded legacy golden token when upgraded + legacy IDs are supplied.
	if claims, err := VerifyTokenForMachines(goldenLegacyMacToken, verifier, now, goldenUpgradedMacID, goldenLegacyMacID); err != nil || claims.LicenseID != "lic_mac_legacy" {
		t.Fatalf("VerifyTokenForMachines(legacyMac) = (%+v, %v), want lic_mac_legacy", claims, err)
	}

	if _, err := VerifyTokenForMachines(goldenOtherMacToken, verifier, now, goldenUpgradedMacID, goldenLegacyMacID); !errors.Is(err, ErrMachineMismatch) {
		t.Fatalf("VerifyTokenForMachines(otherMac) err = %v, want ErrMachineMismatch", err)
	}

	if _, err := VerifyTokenForMachines(goldenTamperedLegacyMacToken, verifier, now, goldenUpgradedMacID, goldenLegacyMacID); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("VerifyTokenForMachines(tampered) err = %v, want ErrInvalidSignature", err)
	}

	if _, err := VerifyTokenForMachines(goldenLegacyMacToken, verifier, now, "", "  "); !errors.Is(err, ErrMachineMismatch) {
		t.Fatalf("VerifyTokenForMachines(empty IDs) err = %v, want ErrMachineMismatch", err)
	}

	// Offline Load() with license.json accepts hardcoded legacy macOS token on upgraded macOS machine.
	cfgPath := filepath.Join(t.TempDir(), "license.json")
	if err := SaveFile(cfgPath, File{Key: goldenLegacyMacToken, Algorithm: "ed25519"}); err != nil {
		t.Fatalf("SaveFile: %v", err)
	}

	upgradedFileStatus := Load(Options{
		ConfigPath:      cfgPath,
		MachineID:       goldenUpgradedMacID,
		LegacyMachineID: goldenLegacyMacID,
		Verifier:        verifier,
		Now:             func() time.Time { return now },
		DisableEnv:      true,
	})
	if !upgradedFileStatus.Active || !upgradedFileStatus.DeviceBound || upgradedFileStatus.Tier != TierPro || upgradedFileStatus.LicenseID != "lic_mac_legacy" {
		t.Fatalf("upgraded macOS Load(file) failed: %+v", upgradedFileStatus)
	}

	// Offline Load() accepts hardcoded legacy Windows token on upgraded Windows machine.
	upgradedWinStatus := Load(Options{
		EnvKey:          goldenLegacyWinToken,
		MachineID:       goldenUpgradedWinID,
		LegacyMachineID: goldenLegacyWinID,
		Verifier:        verifier,
		Now:             func() time.Time { return now },
		DisableFile:     true,
	})
	if !upgradedWinStatus.Active || !upgradedWinStatus.DeviceBound || upgradedWinStatus.Tier != TierTeam || upgradedWinStatus.LicenseID != "lic_win_legacy" {
		t.Fatalf("upgraded Windows Load(env) failed: %+v", upgradedWinStatus)
	}

	// Offline Load() rejects another machine's token with ErrMachineMismatch.
	otherStatus := Load(Options{
		EnvKey:          goldenOtherMacToken,
		MachineID:       goldenUpgradedMacID,
		LegacyMachineID: goldenLegacyMacID,
		Verifier:        verifier,
		Now:             func() time.Time { return now },
		DisableFile:     true,
	})
	if otherStatus.Active || otherStatus.Tier != TierFree || !strings.Contains(otherStatus.Reason, ErrMachineMismatch.Error()) {
		t.Fatalf("expected ErrMachineMismatch for other machine, got: %+v", otherStatus)
	}

	// Offline Load() rejects tampered signature even when machine IDs match.
	tamperedStatus := Load(Options{
		EnvKey:          goldenTamperedLegacyMacToken,
		MachineID:       goldenUpgradedMacID,
		LegacyMachineID: goldenLegacyMacID,
		Verifier:        verifier,
		Now:             func() time.Time { return now },
		DisableFile:     true,
	})
	if tamperedStatus.Active || tamperedStatus.Tier != TierFree || !strings.Contains(tamperedStatus.Reason, ErrInvalidSignature.Error()) {
		t.Fatalf("expected ErrInvalidSignature for tampered legacy token, got: %+v", tamperedStatus)
	}

	// Current host MachineIDs always starts with MachineID().
	hostIDs := MachineIDs()
	if len(hostIDs) == 0 || hostIDs[0] != MachineID() {
		t.Fatalf("MachineIDs() = %v, expected first entry %q", hostIDs, MachineID())
	}

	if runtime.GOOS == "linux" && len(hostIDs) != 1 {
		t.Fatalf("on linux, MachineIDs() must only contain MachineID(), got %v", hostIDs)
	}

	if legacy := LegacyMachineID(); len(legacy) != 64 {
		t.Fatalf("LegacyMachineID() len = %d, want 64", len(legacy))
	}
}
