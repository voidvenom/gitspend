package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEd25519AndHMACLoad(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating ed25519 keypair: %v", err)
	}

	edVerifier, err := NewEd25519Verifier(pub)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	hmacSecret := []byte("0123456789abcdef0123456789abcdef")
	hmacVerifier, err := NewHMACVerifier(hmacSecret)
	if err != nil {
		t.Fatalf("NewHMACVerifier: %v", err)
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	edToken, err := EncodeEd25519Token(Claims{
		LicenseID: "lic_ed_001",
		Tier:      TierPro,
		Holder:    "studio@example.com",
		IssuedAt:  now.Add(-time.Hour),
		ExpiresAt: now.Add(24 * time.Hour),
	}, priv)
	if err != nil {
		t.Fatalf("EncodeEd25519Token: %v", err)
	}

	hmacToken, err := EncodeHMACToken(Claims{
		LicenseID: "lic_hm_002",
		Tier:      TierTeam,
		Holder:    "team@example.com",
		IssuedAt:  now.Add(-time.Hour),
	}, hmacSecret)
	if err != nil {
		t.Fatalf("EncodeHMACToken: %v", err)
	}

	expiredToken, err := EncodeEd25519Token(Claims{
		LicenseID: "lic_exp_003",
		Tier:      TierPro,
		ExpiresAt: now.Add(-time.Minute),
	}, priv)
	if err != nil {
		t.Fatalf("EncodeEd25519Token expired: %v", err)
	}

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

	freeStatus := Status{Tier: TierFree, Capabilities: capabilitiesForTier(TierFree)}
	proStatus := Status{Tier: TierPro, Valid: true, Active: true, Capabilities: capabilitiesForTier(TierPro)}
	teamStatus := Status{Tier: TierTeam, Valid: true, Active: true, Capabilities: capabilitiesForTier(TierTeam)}

	tests := []struct {
		name       string
		status     Status
		feature    Feature
		requirePro bool
		wantAllow  bool
		wantNotice bool
		wantErr    bool
	}{
		{
			name:       "free basic export allowed without notice",
			status:     freeStatus,
			feature:    FeatureExportBasic,
			requirePro: true,
			wantAllow:  true,
		},
		{
			name:       "free guard allowed even when requirePro true",
			status:     freeStatus,
			feature:    FeatureGuard,
			requirePro: true,
			wantAllow:  true,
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
			name:       "launch mode blocks unlicensed pro client export",
			status:     freeStatus,
			feature:    FeatureExportClient,
			requirePro: true,
			wantAllow:  false,
			wantErr:    true,
		},
		{
			name:       "pro license unlocks html export silently",
			status:     proStatus,
			feature:    FeatureExportHTML,
			requirePro: true,
			wantAllow:  true,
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

			if tt.wantErr && !errors.Is(got.UpgradeErr, ErrProRequired) {
				t.Errorf("UpgradeErr = %v, want ErrProRequired", got.UpgradeErr)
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

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	verifier, err := NewEd25519Verifier(pub)
	if err != nil {
		t.Fatal(err)
	}

	tok, err := EncodeEd25519Token(Claims{
		LicenseID: "lic_save_1",
		Tier:      TierPro,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}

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

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	verifier, err := NewEd25519Verifier(pub)
	if err != nil {
		t.Fatalf("NewEd25519Verifier: %v", err)
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	boundToken, err := EncodeEd25519Token(Claims{
		LicenseID: "lic_bound_1",
		Tier:      TierPro,
		Holder:    "bound@example.com",
		MachineID: "mach-alpha-001",
		IssuedAt:  now.Add(-time.Minute),
	}, priv)
	if err != nil {
		t.Fatalf("EncodeEd25519Token bound: %v", err)
	}

	unboundToken, err := EncodeEd25519Token(Claims{
		LicenseID: "lic_unbound_1",
		Tier:      TierPro,
		Holder:    "ci@example.com",
		IssuedAt:  now.Add(-time.Minute),
	}, priv)
	if err != nil {
		t.Fatalf("EncodeEd25519Token unbound: %v", err)
	}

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
