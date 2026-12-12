package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/license"
)

const (
	// DefaultAPIBaseURL is the default gitspend license activation API endpoint.
	DefaultAPIBaseURL = "https://api.79-72-29-168.sslip.io"
	// EnvAPIURL overrides DefaultAPIBaseURL when set.
	EnvAPIURL = "GITSPEND_API_URL"

	licenseHTTPTimeout     = 15 * time.Second
	maxLicenseRespBodySize = 256 * 1024
)

type activateRequest struct {
	LicenseKey   string `json:"license_key"`
	MachineID    string `json:"machine_id"`
	MachineLabel string `json:"machine_label"`
	CLIVersion   string `json:"cli_version"`
}

type activateAPIResponse struct {
	Key             string `json:"key"`
	Algorithm       string `json:"algorithm"`
	Tier            string `json:"tier"`
	Billing         string `json:"billing,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	ActivationsUsed int    `json:"activations_used"`
	MaxActivations  int    `json:"max_activations"`
}

type activateCLIOutput struct {
	Activated       bool   `json:"activated"`
	Tier            string `json:"tier"`
	Billing         string `json:"billing,omitempty"`
	LicenseID       string `json:"license_id,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	ActivationsUsed int    `json:"activations_used"`
	MaxActivations  int    `json:"max_activations"`
	ConfigPath      string `json:"config_path"`
}

type deactivateRequest struct {
	LicenseKey string `json:"license_key"`
	MachineID  string `json:"machine_id"`
}

type deactivateAPIResponse struct {
	Status          string `json:"status"`
	Deactivated     bool   `json:"deactivated"`
	ActivationsUsed int    `json:"activations_used"`
}

type deactivateCLIOutput struct {
	Deactivated     bool   `json:"deactivated"`
	ActivationsUsed int    `json:"activations_used"`
	ConfigPath      string `json:"config_path"`
	LocalRemoved    bool   `json:"local_removed"`
}

type apiErrorResponse struct {
	Error string `json:"error"`
}

func newLicenseCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "license",
		GroupID: groupPro,
		Short:   "Manage and inspect offline Pro/Team licenses",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps)
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show current local license tier, source, and unlocked capabilities",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps)
		},
	}

	cmd.AddCommand(
		statusCmd,
		newLicenseActivateCmd(flags, deps),
		newLicenseDeactivateCmd(flags, deps),
	)

	return cmd
}

func newLicenseActivateCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		apiURL string
		label  string
	)

	cmd := &cobra.Command{
		Use:   "activate <license-key>",
		Short: "Activate a Pro or Team license key on this device and cache its signed offline token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLicenseActivate(cmd, *flags, deps, args[0], apiURL, label)
		},
	}

	cmd.Flags().StringVar(&apiURL, "api", "", "License API base URL (defaults to GITSPEND_API_URL or "+DefaultAPIBaseURL+")")
	cmd.Flags().StringVar(&label, "label", "", "Non-sensitive device label (defaults to OS-ARCH)")

	return cmd
}

func newLicenseDeactivateCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		apiURL     string
		licenseKey string
	)

	cmd := &cobra.Command{
		Use:   "deactivate",
		Short: "Deactivate this device slot and remove the local license file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseDeactivate(cmd, *flags, deps, apiURL, licenseKey)
		},
	}

	cmd.Flags().StringVar(&apiURL, "api", "", "License API base URL (defaults to GITSPEND_API_URL or "+DefaultAPIBaseURL+")")
	cmd.Flags().StringVar(&licenseKey, "key", "", "License key to deactivate (defaults to license_key stored in license.json)")

	return cmd
}

func runLicenseStatus(cmd *cobra.Command, flags commonFlags, deps cliDeps) error {
	status := license.Load(deps.licenseOpts)
	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), status)
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), license.FormatStatusText(status))
	return err
}

func runLicenseActivate(cmd *cobra.Command, flags commonFlags, deps cliDeps, rawKey, apiFlag, labelFlag string) error {
	keyArg := strings.TrimSpace(rawKey)
	if keyArg == "" {
		return errors.New("license key cannot be empty")
	}

	baseURL, err := resolveAPIBaseURL(apiFlag)
	if err != nil {
		return err
	}

	cfgPath, err := resolveLicenseFilePath(deps.licenseOpts)
	if err != nil {
		return err
	}

	deviceLabel := strings.TrimSpace(labelFlag)
	if deviceLabel == "" {
		deviceLabel = runtime.GOOS + "-" + runtime.GOARCH
	}

	reqBody := activateRequest{
		LicenseKey:   keyArg,
		MachineID:    license.MachineID(),
		MachineLabel: deviceLabel,
		CLIVersion:   Version,
	}

	var apiResp activateAPIResponse
	if err := postLicenseJSON(cmd.Context(), baseURL+"/v1/licenses/activate", reqBody, &apiResp); err != nil {
		return err
	}

	verifier := deps.licenseOpts.Verifier
	if verifier == nil {
		verifier = license.DefaultOptions().Verifier
	}

	nowFn := deps.licenseOpts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	claims, err := license.VerifyTokenForMachine(apiResp.Key, verifier, nowFn(), reqBody.MachineID)
	if err != nil {
		return fmt.Errorf("license token failed cryptographic verification (not saved): %w", err)
	}

	alg := strings.TrimSpace(apiResp.Algorithm)
	if alg == "" {
		alg = verifier.Algorithm()
	}

	if err := license.SaveFile(cfgPath, license.File{
		Key:        apiResp.Key,
		Algorithm:  alg,
		LicenseKey: keyArg,
	}); err != nil {
		return fmt.Errorf("saving activated license: %w", err)
	}

	tier := strings.TrimSpace(apiResp.Tier)
	if tier == "" {
		tier = string(claims.Tier)
	}

	out := activateCLIOutput{
		Activated:       true,
		Tier:            tier,
		Billing:         apiResp.Billing,
		LicenseID:       claims.LicenseID,
		ExpiresAt:       apiResp.ExpiresAt,
		ActivationsUsed: apiResp.ActivationsUsed,
		MaxActivations:  apiResp.MaxActivations,
		ConfigPath:      cfgPath,
	}

	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), out)
	}

	expLabel := out.ExpiresAt
	if expLabel == "" {
		expLabel = "perpetual"
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(),
		"License activated!\nTier:              %s\nActivations used:  %d/%d\nExpires At:        %s\nSaved to %s\n",
		out.Tier, out.ActivationsUsed, out.MaxActivations, expLabel, out.ConfigPath)
	return err
}

func runLicenseDeactivate(cmd *cobra.Command, flags commonFlags, deps cliDeps, apiFlag, keyFlag string) error {
	cfgPath, err := resolveLicenseFilePath(deps.licenseOpts)
	if err != nil {
		return err
	}

	keyArg := strings.TrimSpace(keyFlag)
	if keyArg == "" {
		lf, found, readErr := license.ReadFile(cfgPath)
		if readErr != nil {
			return fmt.Errorf("reading local license file: %w", readErr)
		}

		if !found || strings.TrimSpace(lf.LicenseKey) == "" {
			return fmt.Errorf("no license_key found in %s (pass --key <license-key> explicitly)", cfgPath)
		}

		keyArg = strings.TrimSpace(lf.LicenseKey)
	}

	baseURL, err := resolveAPIBaseURL(apiFlag)
	if err != nil {
		return err
	}

	reqBody := deactivateRequest{
		LicenseKey: keyArg,
		MachineID:  license.MachineID(),
	}

	var apiResp deactivateAPIResponse
	if err := postLicenseJSON(cmd.Context(), baseURL+"/v1/licenses/deactivate", reqBody, &apiResp); err != nil {
		return err
	}

	if err := license.RemoveFile(cfgPath); err != nil {
		return err
	}

	out := deactivateCLIOutput{
		Deactivated:     apiResp.Deactivated,
		ActivationsUsed: apiResp.ActivationsUsed,
		ConfigPath:      cfgPath,
		LocalRemoved:    true,
	}

	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), out)
	}

	_, err = fmt.Fprintf(cmd.OutOrStdout(),
		"License deactivated on this device (activations used: %d).\nRemoved local license file %s\n",
		out.ActivationsUsed, out.ConfigPath)
	return err
}

func resolveLicenseFilePath(opts license.Options) (string, error) {
	if p := strings.TrimSpace(opts.ConfigPath); p != "" {
		return p, nil
	}

	return license.DefaultFilePath()
}

func resolveAPIBaseURL(flagVal string) (string, error) {
	raw := strings.TrimSpace(flagVal)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(EnvAPIURL))
	}

	if raw == "" {
		raw = DefaultAPIBaseURL
	}

	raw = strings.TrimRight(raw, "/")

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid license API URL %q", raw)
	}

	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return raw, nil
	case "http":
		host := strings.ToLower(parsed.Hostname())
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			return raw, nil
		}

		return "", fmt.Errorf("refusing non-TLS license API URL %q (use https://)", raw)
	default:
		return "", fmt.Errorf("unsupported license API URL scheme %q (expected https://)", parsed.Scheme)
	}
}

func postLicenseJSON(ctx context.Context, endpoint string, reqPayload, respPayload any) error {
	if ctx == nil {
		ctx = context.Background()
	}

	reqCtx, cancel := context.WithTimeout(ctx, licenseHTTPTimeout)
	defer cancel()

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return fmt.Errorf("encoding license request: %w", err)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("building license request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitspend/"+Version)

	client := &http.Client{Timeout: licenseHTTPTimeout}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contacting license server: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxLicenseRespBodySize+1))
	if err != nil {
		return fmt.Errorf("reading license server response: %w", err)
	}

	if len(rawResp) > maxLicenseRespBodySize {
		return errors.New("license server response exceeded size limit")
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return formatLicenseAPIError(resp.StatusCode, rawResp)
	}

	if err := json.Unmarshal(rawResp, respPayload); err != nil {
		return fmt.Errorf("parsing license server response: %w", err)
	}

	return nil
}

func formatLicenseAPIError(statusCode int, body []byte) error {
	var errBody apiErrorResponse
	_ = json.Unmarshal(body, &errBody)

	detail := strings.TrimSpace(errBody.Error)
	if detail == "" {
		detail = http.StatusText(statusCode)
	}

	switch statusCode {
	case http.StatusForbidden:
		return fmt.Errorf("license cannot be used on this device: %s", detail)
	case http.StatusNotFound:
		return fmt.Errorf("license key not found: %s", detail)
	case http.StatusConflict:
		return fmt.Errorf("activation limit reached (%s) — run 'gitspend license deactivate' on another machine first", detail)
	case http.StatusTooManyRequests:
		return fmt.Errorf("license server rate limit reached (%s) — wait a moment and retry", detail)
	default:
		return fmt.Errorf("license server returned HTTP %d: %s", statusCode, detail)
	}
}
