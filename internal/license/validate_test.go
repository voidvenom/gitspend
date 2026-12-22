package license

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadFixture(ctx context.Context, opts Options) Status {
	return loadWithContext(ctx, opts, func() (string, error) { return "09090909090909090909090909090909", nil })
}

func TestLoadWithContextOnlineRevocationAndTrialFailClosed(t *testing.T) {
	t.Parallel()

	verifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	const machineID = "machine-a-0001"

	const trialTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3RyaWFsXzEiLCJ0aWVyIjoicHJvIiwibWFjaGluZV9pZCI6Im1hY2hpbmUtYS0wMDAxIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNlQxMTowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xN1QxMTowMDowMFoifQ.hD2MVICRovX-10xEd8HqOH7HOpxU2HKQuxMlSt2d3qYGrlfBi-sJ8dxBD-zbKTh7tlHbObbnw2AQYXNU2QhMBQ"

	const perpetualTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3BlcnBfMSIsInRpZXIiOiJwcm8iLCJtYWNoaW5lX2lkIjoibWFjaGluZS1hLTAwMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDExOjAwOjAwWiJ9.-4b-Uxmdf9db95FRS2utY6gKt-M1P7CLBN-1Fs7tWkrlhrMOm6Ud7Sad2JszsTKACKOjDjBbFeI7OGK9SaKkBQ"

	t.Run("active signed validation response succeeds", func(t *testing.T) {
		t.Parallel()

		cfg := filepath.Join(t.TempDir(), "license.json")
		if err := SaveFile(cfg, File{Key: trialTok, Algorithm: "ed25519"}); err != nil {
			t.Fatal(err)
		}

		st := loadFixture(t.Context(), Options{
			ConfigPath: cfg,
			MachineID:  machineID,
			Verifier:   verifier,
			DisableEnv: true,
			Now:        func() time.Time { return now },
			Validate: func(_ context.Context, req ValidateRequest) (ValidateResponse, error) {
				ts := now.Format(time.RFC3339)
				return ValidateResponse{
					Valid:      true,
					Status:     "active",
					ServerTime: ts,
					Nonce:      req.Nonce,
					Signature:  "DSCimTpNUIZYvblogxfXclWUsj73OdWqBHoYmkkeVm-jjXs2ETBJN_2XZyM9rPI--qClK3jBjtf3dtbYNachCg",
				}, nil
			},
		})
		if !st.Active || !st.VerifiedOnline || st.Tier != TierPro {
			t.Fatalf("expected active verified trial, got %+v", st)
		}
	})

	t.Run("revoked or deactivated trial is denied immediately and deletes local file", func(t *testing.T) {
		t.Parallel()

		for _, statusStr := range []string{"revoked", "deactivated"} {
			cfg := filepath.Join(t.TempDir(), "license.json")
			if err := SaveFile(cfg, File{Key: trialTok, Algorithm: "ed25519"}); err != nil {
				t.Fatal(err)
			}

			st := loadFixture(t.Context(), Options{
				ConfigPath: cfg,
				MachineID:  machineID,
				Verifier:   verifier,
				DisableEnv: true,
				Now:        func() time.Time { return now },
				Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
					return ValidateResponse{Valid: false, Status: statusStr}, nil
				},
			})
			if st.Active || st.Tier != TierFree || st.HasTier(TierPro) {
				t.Fatalf("status=%s should deny trial, got %+v", statusStr, st)
			}

			if _, statErr := os.Stat(cfg); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("status=%s should remove local license.json, stat err=%v", statusStr, statErr)
			}
		}
	})

	t.Run("short-lived trial fails closed offline and when validate endpoint is unsupported", func(t *testing.T) {
		t.Parallel()

		for _, valErr := range []error{errors.New("connection refused"), ErrValidationUnsupported} {
			st := loadFixture(t.Context(), Options{
				EnvKey:      trialTok,
				MachineID:   machineID,
				Verifier:    verifier,
				DisableFile: true,
				Now:         func() time.Time { return now },
				Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
					return ValidateResponse{}, valErr
				},
			})
			if st.Active || st.HasTier(TierPro) {
				t.Fatalf("trial must fail closed on %v, got %+v", valErr, st)
			}
		}
	})

	t.Run("perpetual license allows offline fallback when unreachable but blocks when revoked online", func(t *testing.T) {
		t.Parallel()

		offline := loadFixture(t.Context(), Options{
			EnvKey:      perpetualTok,
			MachineID:   machineID,
			Verifier:    verifier,
			DisableFile: true,
			Now:         func() time.Time { return now },
			Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
				return ValidateResponse{}, errors.New("network unreachable")
			},
		})
		if !offline.Active || !offline.HasTier(TierPro) || offline.VerifiedOnline {
			t.Fatalf("perpetual license should stay active offline, got %+v", offline)
		}

		revoked := loadFixture(t.Context(), Options{
			EnvKey:      perpetualTok,
			MachineID:   machineID,
			Verifier:    verifier,
			DisableFile: true,
			Now:         func() time.Time { return now },
			Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
				return ValidateResponse{Valid: false, Status: "revoked"}, nil
			},
		})
		if revoked.Active || !revoked.Revoked {
			t.Fatalf("perpetual license must be denied when revoked online, got %+v", revoked)
		}
	})

	t.Run("unsigned or wrong-key active response and clock rollback are rejected", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			sig  string
		}{
			{"missing signature", ""},
			{"wrong signing key", "USY7d4_97MJQyGBrIGJmZAUPirOqB9vsdp5eyjIavoQRB_as9_C3lr6esbBQQM33TOlFEWK6m-6ieVG7zikkBQ"},
			{"wrong nonce", "onFWVTo_26kPKrb9i1NHQ4ycFS90n4e23AqwxwQW8hwQkwdMw9Ak56WeEWTPX7PGUEhaz6E4W6G4nIB_f30LAg"},
		} {
			st := loadFixture(t.Context(), Options{
				EnvKey:      trialTok,
				MachineID:   machineID,
				Verifier:    verifier,
				DisableFile: true,
				Now:         func() time.Time { return now },
				Validate: func(_ context.Context, req ValidateRequest) (ValidateResponse, error) {
					ts := now.Format(time.RFC3339)
					return ValidateResponse{Valid: true, Status: "active", ServerTime: ts, Nonce: req.Nonce, Signature: tc.sig}, nil
				},
			})
			if st.Active {
				t.Fatalf("%s must be rejected, got %+v", tc.name, st)
			}
		}

		// Local clock is before ExpiresAt, but authoritative server_time is past ExpiresAt.
		cfg := filepath.Join(t.TempDir(), "license.json")
		if err := SaveFile(cfg, File{Key: trialTok, Algorithm: "ed25519"}); err != nil {
			t.Fatal(err)
		}

		rolledBack := loadFixture(t.Context(), Options{
			ConfigPath: cfg,
			MachineID:  machineID,
			Verifier:   verifier,
			DisableEnv: true,
			Now:        func() time.Time { return now },
			Validate: func(_ context.Context, req ValidateRequest) (ValidateResponse, error) {
				ts := now.Add(48 * time.Hour).Format(time.RFC3339)
				return ValidateResponse{
					Valid:      true,
					Status:     "active",
					ServerTime: ts,
					Nonce:      req.Nonce,
					Signature:  "kHqejuFLCMqWK7hxFDpb4K2L-Wg0fAa84DM7XNsS4jufdZSesQ7eiWjVsHBpApWXt2V-apdyIJj15MmX6klIBg",
				}, nil
			},
		})
		if rolledBack.Active || !rolledBack.Expired {
			t.Fatalf("expected server_time past expiry to expire license, got %+v", rolledBack)
		}
	})

	t.Run("no network call when no license is configured", func(t *testing.T) {
		t.Parallel()

		called := false
		st := loadFixture(t.Context(), Options{
			DisableEnv:  true,
			DisableFile: true,
			Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
				called = true
				return ValidateResponse{}, nil
			},
		})
		if called || st.Active {
			t.Fatalf("expected no validate call without license (called=%v, st=%+v)", called, st)
		}
	})
}

func TestVerifyTokenClockSkewSizeCapAndSymlinkRejection(t *testing.T) {
	t.Parallel()

	verifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	const futureTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2Z1dHVyZSIsInRpZXIiOiJwcm8iLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDE0OjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE3VDE0OjAwOjAwWiJ9.vbtvM5zF272i_bZ3eIrHae-IM1xsAT4GQNiNezmpJ_04a8NV1JgOz7m9-7D2AK9x9fmNIzIYmJToK9gq0Pi-BA"

	if _, err := VerifyToken(futureTok, verifier, now); !errors.Is(err, ErrNotYetValid) {
		t.Fatalf("future IssuedAt err = %v, want ErrNotYetValid", err)
	}

	const invertedTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX2ludiIsInRpZXIiOiJwcm8iLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDEyOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE2VDExOjAwOjAwWiJ9.ai_QTkSVbBIqYc2l3jKAYFJ5FuzB6rW14e395RJJAsJZFI0O7TbIPrHo3kR-INL0JNizMKNFNzcoZuBFS6iiDw"

	if _, err := VerifyToken(invertedTok, verifier, now); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("inverted ExpiresAt err = %v, want ErrInvalidToken", err)
	}

	if _, err := VerifyToken("gs1."+strings.Repeat("a", maxLicenseFileBytes)+".b", verifier, now); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("oversized token err = %v, want ErrInvalidToken", err)
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "other.json")
	if err := os.WriteFile(target, []byte(`{"key":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(dir, "license.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if _, _, err := ReadFile(link); err == nil {
		t.Fatal("expected ReadFile to reject symlink")
	}

	if err := SaveFile(link, File{Key: "x"}); err == nil {
		t.Fatal("expected SaveFile to reject replacing symlink")
	}
}

func TestValidationDefenseInDepthWatermarkAndRefreshBinding(t *testing.T) {
	t.Parallel()

	verifier, err := NewEd25519Verifier(fixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	const machineID = "machine-a-0001"

	const baseTok = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3YxZCIsInRpZXIiOiJwcm8iLCJtYWNoaW5lX2lkIjoibWFjaGluZS1hLTAwMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDExOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE3VDExOjAwOjAwWiIsInJlcXVpcmVfb25saW5lIjp0cnVlfQ.-k49JzzOWKAGyCOEo6Uenwx8yUKmtVaLV_CA0m8PRhGzb3P8R-TyiJcqTd7RyaGD33UoYO2fr83LOccH298KCw"

	t.Run("unsigned rejected response does not advance clock watermark", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		cfg := filepath.Join(dir, "license.json")
		if err := SaveFile(cfg, File{Key: baseTok, Algorithm: "ed25519"}); err != nil {
			t.Fatal(err)
		}

		st := loadFixture(t.Context(), Options{
			ConfigPath: cfg,
			MachineID:  machineID,
			Verifier:   verifier,
			DisableEnv: true,
			Now:        func() time.Time { return now },
			Validate: func(_ context.Context, _ ValidateRequest) (ValidateResponse, error) {
				return ValidateResponse{
					Valid:      false,
					Status:     "revoked",
					ServerTime: "2099-01-01T00:00:00Z",
				}, nil
			},
		})
		if st.Active || !st.Revoked {
			t.Fatalf("expected revoked status, got %+v", st)
		}

		if wm, ok := readClockWatermark(cfg); ok && wm.After(now.Add(time.Minute)) {
			t.Fatalf("unsigned rejection poisoned clock watermark to %v", wm)
		}
	})

	t.Run("refreshed token must match LicenseID, non-decreasing IssuedAt, RequireOnline, and device binding", func(t *testing.T) {
		t.Parallel()

		const otherID = "gs1.eyJsaWNlbnNlX2lkIjoibGljX09USEVSXzk5OSIsInRpZXIiOiJ0ZWFtIiwibWFjaGluZV9pZCI6Im1hY2hpbmUtYS0wMDAxIiwiaXNzdWVkX2F0IjoiMjAyNi0xMi0xNlQxMjowMDowMFoiLCJleHBpcmVzX2F0IjoiMjAyNi0xMi0xOFQxMjowMDowMFoiLCJyZXF1aXJlX29ubGluZSI6dHJ1ZX0.igvQDwuOo5jTts0kao5rmUPVGbsivsJRVCbHfGguAPpLAOu4Elx-ikcKAcZn7fQNDn6Sl5yRV_jZawgsrszgDQ"

		const olderIssued = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3YxZCIsInRpZXIiOiJwcm8iLCJtYWNoaW5lX2lkIjoibWFjaGluZS1hLTAwMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDEwOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE4VDEyOjAwOjAwWiIsInJlcXVpcmVfb25saW5lIjp0cnVlfQ.kRGOIRuHRzFJLW1fz8DafcOest2v83hzd5PAhFPwD8y3SqLudL5ZFGxIF0_KDBQ7dhfc-mts7sq9Tz6QUn8gCQ"

		const downgradeOnline = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3YxZCIsInRpZXIiOiJwcm8iLCJtYWNoaW5lX2lkIjoibWFjaGluZS1hLTAwMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDEyOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI3LTAxLTE1VDEyOjAwOjAwWiJ9.CzKcy1fqf-k8BY8jOB4JDsiiT2rD1TuTKaYEu1UavtltmRIh-JIzOG0p47jdW-NrTRTszCzGjVxA1SpNaWhBCw"

		const unbound = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3YxZCIsInRpZXIiOiJwcm8iLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDEyOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE4VDEyOjAwOjAwWiIsInJlcXVpcmVfb25saW5lIjp0cnVlfQ.ADdeA--f-q74gIfGGSpwl9DxnZ2MAwJ28oPvJ_WsIFllUN_aGNrbvq08oEmjFzLlzE16j-nqkxLYVWg_6IZhCA"

		const validRefresh = "gs1.eyJsaWNlbnNlX2lkIjoibGljX3YxZCIsInRpZXIiOiJwcm8iLCJtYWNoaW5lX2lkIjoibWFjaGluZS1hLTAwMDEiLCJpc3N1ZWRfYXQiOiIyMDI2LTEyLTE2VDEyOjAwOjAwWiIsImV4cGlyZXNfYXQiOiIyMDI2LTEyLTE4VDEyOjAwOjAwWiIsInJlcXVpcmVfb25saW5lIjp0cnVlfQ.H1uHF4O6yW7dL3MrDU8lUxjCeWzkqzCQVMLwt52O-_PRA6Z1NLk16g82iaX8_MG72HfAyPFmEhvlP2QgohFEAA"

		for _, tc := range []struct {
			name        string
			key         string
			wantReplace bool
		}{
			{"different license_id", otherID, false},
			{"older issued_at", olderIssued, false},
			{"downgraded require_online", downgradeOnline, false},
			{"unbound downgrade", unbound, false},
			{"valid newer refresh", validRefresh, true},
		} {
			cfg := filepath.Join(t.TempDir(), "license.json")
			if err := SaveFile(cfg, File{Key: baseTok, Algorithm: "ed25519"}); err != nil {
				t.Fatal(err)
			}

			st := loadFixture(t.Context(), Options{
				ConfigPath: cfg,
				MachineID:  machineID,
				Verifier:   verifier,
				DisableEnv: true,
				Now:        func() time.Time { return now },
				Validate: func(_ context.Context, req ValidateRequest) (ValidateResponse, error) {
					ts := now.Format(time.RFC3339)
					return ValidateResponse{
						Valid:      true,
						Status:     "active",
						ServerTime: ts,
						Nonce:      req.Nonce,
						Signature:  "FkRKrAdnmAOB2MxAWzTi2ABFrU196EY1SqQmSj_4qMCr47FrkZ9QjZNVMoMNMZl9DkrcE6clCPzWC7q6ZPDwCQ",
						Key:        tc.key,
					}, nil
				},
			})
			if !st.Active {
				t.Fatalf("%s: expected active status, got %+v", tc.name, st)
			}

			lf, found, readErr := ReadFile(cfg)
			if readErr != nil || !found {
				t.Fatalf("%s: ReadFile failed: %v", tc.name, readErr)
			}

			replaced := lf.Key == tc.key
			if replaced != tc.wantReplace {
				t.Fatalf("%s: replaced=%v, want %v (tier=%s id=%s)", tc.name, replaced, tc.wantReplace, st.Tier, st.LicenseID)
			}
		}
	})
}
