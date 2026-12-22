package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/voidvenom/gitspend/internal/license"
	"github.com/voidvenom/gitspend/internal/sanitize"
)

const (
	// DefaultAPIBaseURL is the default gitspend license activation API endpoint.
	DefaultAPIBaseURL = "https://api.gitspend.dev"
	// EnvAPIURL overrides DefaultAPIBaseURL when set.
	EnvAPIURL = "GITSPEND_API_URL"
	// EnvActivationKey supplies the license key via environment variable instead of argv.
	EnvActivationKey = "GITSPEND_ACTIVATION_KEY"

	licenseHTTPTimeout     = 15 * time.Second
	licenseValidateTimeout = 3 * time.Second
	maxLicenseRespBodySize = 256 * 1024
	maxActivationKeyBytes  = 1024
)

var errEchoUnsupported = errors.New("terminal echo masking unsupported on this platform")

type activateRequest struct {
	LicenseKey      string `json:"license_key"`
	MachineID       string `json:"machine_id"`
	LegacyMachineID string `json:"legacy_machine_id,omitempty"`
	MachineLabel    string `json:"machine_label"`
	CLIVersion      string `json:"cli_version"`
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
	Token           string `json:"token,omitempty"`
	LicenseKey      string `json:"license_key,omitempty"`
	MachineID       string `json:"machine_id"`
	LegacyMachineID string `json:"legacy_machine_id,omitempty"`
}

type deactivateAPIResponse struct {
	Status          string `json:"status"`
	Deactivated     bool   `json:"deactivated"`
	Revoked         bool   `json:"revoked,omitempty"`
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

type apiHTTPError struct {
	statusCode int
	detail     string
	err        error
}

func (e *apiHTTPError) Error() string {
	return e.err.Error()
}

func (e *apiHTTPError) Unwrap() error {
	return e.err
}

func newLicenseCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var statusAPIURL string

	cmd := &cobra.Command{
		Use:     "license",
		GroupID: groupPro,
		Short:   "Manage and inspect offline Pro/Team licenses",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps, "")
		},
	}

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show current local license tier, source, and unlocked capabilities",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseStatus(cmd, *flags, deps, statusAPIURL)
		},
	}
	statusCmd.Flags().StringVar(&statusAPIURL, "api", "", "License API base URL for revocation checks (defaults to GITSPEND_API_URL or "+DefaultAPIBaseURL+")")

	cmd.AddCommand(
		statusCmd,
		newLicenseActivateCmd(flags, deps),
		newLicenseDeactivateCmd(flags, deps),
	)

	return cmd
}

func newLicenseActivateCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		apiURL   string
		label    string
		keyStdin bool
	)

	cmd := &cobra.Command{
		Use:   "activate [license-key]",
		Short: "Activate a Pro or Team license key on this device and cache its signed offline token",
		Long: "Activate a Pro or Team license key on this device and cache its signed offline token in ~/.config/gitspend/license.json (mode 0600).\n\n" +
			"Security note: avoid passing license keys as positional command-line arguments on shared systems (visible in shell history and process lists). " +
			"Prefer --key-stdin, " + EnvActivationKey + ", or the interactive prompt.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rawKey, err := resolveActivateKeyInput(cmd, args, keyStdin)
			if err != nil {
				return err
			}

			return runLicenseActivate(cmd, *flags, deps, rawKey, apiURL, label)
		},
	}

	cmd.Flags().StringVar(&apiURL, "api", "", "License API base URL (defaults to GITSPEND_API_URL or "+DefaultAPIBaseURL+")")
	cmd.Flags().StringVar(&label, "label", "", "Non-sensitive device label (defaults to OS-ARCH)")
	cmd.Flags().BoolVar(&keyStdin, "key-stdin", false, "Read license key from stdin instead of a command-line argument")

	return cmd
}

func newLicenseDeactivateCmd(flags *commonFlags, deps cliDeps) *cobra.Command {
	var (
		apiURL     string
		licenseKey string
		keyStdin   bool
		localOnly  bool
	)

	cmd := &cobra.Command{
		Use:   "deactivate",
		Short: "Deactivate this device slot and remove the local license file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLicenseDeactivate(cmd, *flags, deps, apiURL, licenseKey, keyStdin, localOnly)
		},
	}

	cmd.Flags().StringVar(&apiURL, "api", "", "License API base URL (defaults to GITSPEND_API_URL or "+DefaultAPIBaseURL+")")
	cmd.Flags().StringVar(&licenseKey, "key", "", "License key to deactivate (prefer --key-stdin or stored device token)")
	cmd.Flags().BoolVar(&keyStdin, "key-stdin", false, "Read license key from stdin instead of --key")
	cmd.Flags().BoolVar(&localOnly, "local", false, "Remove the local license file even if the server reports no matching slot or cannot be reached")

	return cmd
}

func runLicenseStatus(cmd *cobra.Command, flags commonFlags, deps cliDeps, apiFlag string) error {
	opts := deps.licenseOpts
	opts.RequirePro = deps.requirePro

	if strings.TrimSpace(apiFlag) != "" {
		if _, err := resolveAPIBaseURL(apiFlag); err != nil {
			return err
		}

		opts.Validate = newCLILicenseValidator(apiFlag)
	}

	status := license.LoadWithContext(cmd.Context(), opts)
	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), status)
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), license.FormatStatusText(status))
	return err
}

func newCLILicenseValidator(apiFlag string) license.ValidatorFunc {
	return func(ctx context.Context, req license.ValidateRequest) (license.ValidateResponse, error) {
		baseURL, err := resolveAPIBaseURL(apiFlag)
		if err != nil {
			return license.ValidateResponse{}, err
		}

		return postLicenseValidate(ctx, baseURL+"/v1/licenses/validate", req)
	}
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

	machineID, legacyMachineID := resolveCLIMachineIDs(deps.licenseOpts)

	reqBody := activateRequest{
		LicenseKey:      keyArg,
		MachineID:       machineID,
		LegacyMachineID: legacyMachineID,
		MachineLabel:    deviceLabel,
		CLIVersion:      Version,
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

	alg := verifier.Algorithm()

	if err := license.SaveFile(cfgPath, license.File{
		Key:       apiResp.Key,
		Algorithm: alg,
	}); err != nil {
		return fmt.Errorf("saving activated license: %w", err)
	}

	var verifiedExpiresAt string
	if !claims.ExpiresAt.IsZero() {
		verifiedExpiresAt = claims.ExpiresAt.UTC().Format(time.RFC3339)
	}

	out := activateCLIOutput{
		Activated:       true,
		Tier:            string(claims.Tier),
		Billing:         apiResp.Billing,
		LicenseID:       claims.LicenseID,
		ExpiresAt:       verifiedExpiresAt,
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
		sanitize.Terminal(out.Tier), out.ActivationsUsed, out.MaxActivations, sanitize.Terminal(expLabel), sanitize.Terminal(out.ConfigPath))
	return err
}

func runLicenseDeactivate(cmd *cobra.Command, flags commonFlags, deps cliDeps, apiFlag, keyFlag string, keyStdin, localOnly bool) error {
	if keyStdin && strings.TrimSpace(keyFlag) != "" {
		return errors.New("cannot combine --key-stdin with --key")
	}

	cfgPath, err := resolveLicenseFilePath(deps.licenseOpts)
	if err != nil {
		return err
	}

	machineID, legacyMachineID := resolveCLIMachineIDs(deps.licenseOpts)

	reqBody, usedLocalFile, err := buildDeactivateRequest(cmd, cfgPath, keyFlag, keyStdin, machineID, legacyMachineID)
	if err != nil {
		return err
	}

	baseURL, err := resolveAPIBaseURL(apiFlag)
	if err != nil {
		return err
	}

	var apiResp deactivateAPIResponse
	if err := postLicenseJSON(cmd.Context(), baseURL+"/v1/licenses/deactivate", reqBody, &apiResp); err != nil {
		return handleDeactivatePostError(cmd, flags, cfgPath, err, usedLocalFile, localOnly)
	}

	if !apiResp.Deactivated {
		return handleDeactivateNotMatched(cmd, flags, cfgPath, apiResp, usedLocalFile, localOnly)
	}

	if err := license.RemoveFile(cfgPath); err != nil {
		return err
	}

	return writeDeactivateOutput(cmd, flags, deactivateCLIOutput{
		Deactivated:     apiResp.Deactivated,
		ActivationsUsed: apiResp.ActivationsUsed,
		ConfigPath:      cfgPath,
		LocalRemoved:    true,
	}, fmt.Sprintf("License deactivated on this device (activations used: %d).\nRemoved local license file %s\n",
		apiResp.ActivationsUsed, sanitize.Terminal(cfgPath)))
}

func buildDeactivateRequest(
	cmd *cobra.Command,
	cfgPath, keyFlag string,
	keyStdin bool,
	machineID, legacyMachineID string,
) (deactivateRequest, bool, error) {
	reqBody := deactivateRequest{
		MachineID:       machineID,
		LegacyMachineID: legacyMachineID,
	}

	switch {
	case keyStdin:
		keyArg, readErr := readBoundedKeyLine(cmd.InOrStdin())
		if readErr != nil {
			return deactivateRequest{}, false, fmt.Errorf("reading license key from stdin: %w", readErr)
		}

		reqBody.LicenseKey = keyArg
		return reqBody, false, nil
	case strings.TrimSpace(keyFlag) != "":
		reqBody.LicenseKey = strings.TrimSpace(keyFlag)
		return reqBody, false, nil
	}

	lf, found, readErr := license.ReadFile(cfgPath)
	if readErr != nil {
		return deactivateRequest{}, false, fmt.Errorf("reading local license file: %w", readErr)
	}

	switch {
	case found && strings.TrimSpace(lf.Key) != "":
		reqBody.Token = strings.TrimSpace(lf.Key)
		return reqBody, true, nil
	case found && strings.TrimSpace(lf.LicenseKey) != "":
		reqBody.LicenseKey = strings.TrimSpace(lf.LicenseKey)
		return reqBody, true, nil
	case strings.TrimSpace(os.Getenv(EnvActivationKey)) != "":
		reqBody.LicenseKey = strings.TrimSpace(os.Getenv(EnvActivationKey))
		return reqBody, false, nil
	default:
		return deactivateRequest{}, false, fmt.Errorf("no license token or key found in %s (pass --key-stdin or --key)", sanitize.Terminal(cfgPath))
	}
}

func handleDeactivatePostError(cmd *cobra.Command, flags commonFlags, cfgPath string, err error, usedLocalFile, localOnly bool) error {
	if !shouldRemoveLocalOnDeactivateErr(err, usedLocalFile, localOnly) {
		return err
	}

	if rmErr := license.RemoveFile(cfgPath); rmErr != nil {
		return errors.Join(err, rmErr)
	}

	if localOnly {
		return writeDeactivateOutput(cmd, flags, deactivateCLIOutput{
			ConfigPath:   cfgPath,
			LocalRemoved: true,
		}, fmt.Sprintf("Removed local license file %s (server request failed: %v).\n", sanitize.Terminal(cfgPath), err))
	}

	return fmt.Errorf("%w; removed local license file %s", err, sanitize.Terminal(cfgPath))
}

func handleDeactivateNotMatched(
	cmd *cobra.Command,
	flags commonFlags,
	cfgPath string,
	apiResp deactivateAPIResponse,
	usedLocalFile, localOnly bool,
) error {
	if (usedLocalFile && (apiResp.ActivationsUsed == 0 || apiResp.Revoked)) || localOnly {
		if err := license.RemoveFile(cfgPath); err != nil {
			return err
		}

		return writeDeactivateOutput(cmd, flags, deactivateCLIOutput{
			ActivationsUsed: apiResp.ActivationsUsed,
			ConfigPath:      cfgPath,
			LocalRemoved:    true,
		}, fmt.Sprintf("No active server slot matched this device (activations used: %d).\nRemoved local license file %s\n",
			apiResp.ActivationsUsed, sanitize.Terminal(cfgPath)))
	}

	return fmt.Errorf(
		"no active server slot matched this machine's fingerprint (activations still used: %d); kept local license file %s to avoid stranding a server slot — retry with 'gitspend license deactivate --key-stdin', pass --local to remove only the local file, or contact support@gitspend.dev",
		apiResp.ActivationsUsed, sanitize.Terminal(cfgPath),
	)
}

func shouldRemoveLocalOnDeactivateErr(err error, usedLocalFile, localOnly bool) bool {
	if localOnly {
		return true
	}

	if !usedLocalFile {
		return false
	}

	httpErr, ok := errors.AsType[*apiHTTPError](err)
	if !ok {
		return false
	}

	if httpErr.statusCode == http.StatusNotFound {
		return true
	}

	return httpErr.statusCode == http.StatusForbidden && strings.Contains(strings.ToLower(httpErr.detail), "revoked")
}

func writeDeactivateOutput(cmd *cobra.Command, flags commonFlags, out deactivateCLIOutput, text string) error {
	if flags.asJSON {
		return printJSON(cmd.OutOrStdout(), out)
	}

	_, err := fmt.Fprint(cmd.OutOrStdout(), text)
	return err
}

func resolveActivateKeyInput(cmd *cobra.Command, args []string, keyStdin bool) (string, error) {
	if keyStdin {
		if len(args) > 0 {
			return "", errors.New("cannot combine --key-stdin with positional license key argument")
		}

		key, err := readBoundedKeyLine(cmd.InOrStdin())
		if err != nil {
			return "", fmt.Errorf("reading license key from stdin: %w", err)
		}

		return key, nil
	}

	if len(args) == 1 {
		key := strings.TrimSpace(args[0])
		if key == "" {
			return "", errors.New("license key cannot be empty")
		}

		return key, nil
	}

	if envKey := strings.TrimSpace(os.Getenv(EnvActivationKey)); envKey != "" {
		return envKey, nil
	}

	if f, ok := interactiveFile(cmd.InOrStdin()); ok {
		return readInteractiveKey(cmd.Context(), f, cmd.ErrOrStderr())
	}

	return "", errors.New("license key is required (pass --key-stdin, set " + EnvActivationKey + ", or run interactively)")
}

func readInteractiveKey(ctx context.Context, f *os.File, errOut io.Writer) (string, error) {
	return readInteractiveKeyWith(ctx, f, errOut, disableTerminalEcho, nil)
}

func readInteractiveKeyWith(
	ctx context.Context,
	f *os.File,
	errOut io.Writer,
	disableEcho func(*os.File) (func() error, error),
	readerDone chan<- struct{},
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	if disableEcho == nil {
		disableEcho = disableTerminalEcho
	}

	if errOut == nil {
		errOut = io.Discard
	}

	restore, echoErr := disableEcho(f)
	if echoErr != nil {
		if errors.Is(echoErr, errEchoUnsupported) {
			return "", fmt.Errorf(
				"interactive license key prompt is disabled because terminal echo cannot be masked on this platform; use --key-stdin or set %s: %w",
				EnvActivationKey, echoErr,
			)
		}

		return "", fmt.Errorf("disabling terminal echo: %w", echoErr)
	}

	var (
		restoreOnce sync.Once
		restoreErr  error
	)
	restoreEcho := func() error {
		restoreOnce.Do(func() {
			if restore != nil {
				restoreErr = restore()
			}

			_, _ = fmt.Fprintln(errOut)
		})

		return restoreErr
	}
	defer func() { _ = restoreEcho() }()

	_, _ = fmt.Fprint(errOut, "License key: ")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	type readResult struct {
		key string
		err error
	}

	resCh := make(chan readResult, 1)
	go func() {
		if readerDone != nil {
			defer close(readerDone)
		}

		key, err := readInteractiveKeyLine(f)
		resCh <- readResult{key: key, err: err}
	}()

	select {
	case <-ctx.Done():
		return "", joinRestoreErr(ctx.Err(), restoreEcho())
	case <-sigCh:
		return "", joinRestoreErr(context.Canceled, restoreEcho())
	case res := <-resCh:
		rErr := restoreEcho()
		if res.err != nil {
			return "", joinRestoreErr(fmt.Errorf("reading license key: %w", res.err), rErr)
		}

		if rErr != nil {
			return "", joinRestoreErr(nil, rErr)
		}

		return res.key, nil
	}
}

func joinRestoreErr(opErr, restoreErr error) error {
	if restoreErr == nil {
		return opErr
	}

	wrapped := fmt.Errorf("restoring terminal echo (terminal echo may remain disabled): %w", restoreErr)
	if opErr == nil {
		return wrapped
	}

	return errors.Join(opErr, wrapped)
}

func readInteractiveKeyLine(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("empty stdin")
	}

	buf := make([]byte, 0, 64)
	var b [1]byte

	for {
		n, err := r.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				break
			}

			if len(buf) >= maxActivationKeyBytes {
				return "", fmt.Errorf("license key exceeds %d byte limit", maxActivationKeyBytes)
			}

			buf = append(buf, b[0])
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return "", err
		}
	}

	trimmed := strings.TrimSpace(string(buf))
	if trimmed == "" {
		return "", errors.New("license key cannot be empty")
	}

	return trimmed, nil
}

func readBoundedKeyLine(r io.Reader) (string, error) {
	if r == nil {
		return "", errors.New("empty stdin")
	}

	br := bufio.NewReaderSize(io.LimitReader(r, maxActivationKeyBytes), maxActivationKeyBytes)
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}

	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", errors.New("license key cannot be empty")
	}

	return trimmed, nil
}

func interactiveFile(r io.Reader) (*os.File, bool) {
	f, ok := r.(*os.File)
	if !ok || !isTerminalFile(f) {
		return nil, false
	}

	return f, true
}

func resolveCLIMachineIDs(opts license.Options) (string, string) {
	primary := strings.TrimSpace(opts.MachineID)
	legacy := strings.TrimSpace(opts.LegacyMachineID)
	if primary != "" {
		if legacy == primary {
			legacy = ""
		}

		return primary, legacy
	}

	ids := license.MachineIDs()
	if len(ids) > 0 {
		primary = ids[0]
	}

	if len(ids) > 1 && ids[1] != primary {
		legacy = ids[1]
	} else if legacy == primary {
		legacy = ""
	}

	return primary, legacy
}

func resolveLicenseFilePath(opts license.Options) (string, error) {
	if p := strings.TrimSpace(opts.ConfigPath); p != "" {
		return p, nil
	}

	return license.DefaultFilePath()
}

func redactURLForError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "(empty URL)"
	}

	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "(malformed URL)"
	}

	safe := url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
	}

	out := sanitize.Terminal(safe.String())
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return out + " [redacted]"
	}

	return out
}

func sanitizeHTTPError(err error) error {
	if err == nil {
		return nil
	}

	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		safeURL := redactURLForError(urlErr.URL)
		inner := sanitizeHTTPError(urlErr.Err)
		if urlErr.Op == "parse" {
			inner = errors.New("malformed URL")
		}

		return &url.Error{
			Op:  urlErr.Op,
			URL: safeURL,
			Err: inner,
		}
	}

	return err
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
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return "", fmt.Errorf("invalid license API URL %q", redactURLForError(raw))
	}

	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return "", fmt.Errorf("invalid license API URL %q (query and fragment are not allowed)", redactURLForError(raw))
	}

	switch strings.ToLower(parsed.Scheme) {
	case "https":
		return raw, nil
	case "http":
		host := strings.ToLower(parsed.Hostname())
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			return raw, nil
		}

		return "", fmt.Errorf("refusing non-TLS license API URL %q (use https://)", redactURLForError(raw))
	default:
		return "", fmt.Errorf("unsupported license API URL scheme %q (expected https://)", sanitize.Terminal(parsed.Scheme))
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
		return fmt.Errorf("building license request: %w", sanitizeHTTPError(err))
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitspend/"+Version)

	client := &http.Client{
		Timeout: licenseHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("HTTP redirects are disabled")
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contacting license server: %w", sanitizeHTTPError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxLicenseRespBodySize+1))
	if err != nil {
		return fmt.Errorf("reading license server response: %w", sanitizeHTTPError(err))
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

	detail := sanitize.Terminal(errBody.Error)
	if detail == "" {
		detail = http.StatusText(statusCode)
	}

	switch statusCode {
	case http.StatusForbidden:
		return &apiHTTPError{statusCode: statusCode, detail: detail, err: fmt.Errorf("license cannot be used on this device: %s", detail)}
	case http.StatusNotFound:
		return &apiHTTPError{statusCode: statusCode, detail: detail, err: fmt.Errorf("license key not found: %s", detail)}
	case http.StatusConflict:
		return &apiHTTPError{statusCode: statusCode, detail: detail, err: fmt.Errorf("activation limit reached (%s) — run 'gitspend license deactivate' on another machine first", detail)}
	case http.StatusTooManyRequests:
		return &apiHTTPError{statusCode: statusCode, detail: detail, err: fmt.Errorf("license server rate limit reached (%s) — wait a moment and retry", detail)}
	default:
		return &apiHTTPError{statusCode: statusCode, detail: detail, err: fmt.Errorf("license server returned HTTP %d: %s", statusCode, detail)}
	}
}

func postLicenseValidate(ctx context.Context, endpoint string, reqPayload license.ValidateRequest) (license.ValidateResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	reqCtx, cancel := context.WithTimeout(ctx, licenseValidateTimeout)
	defer cancel()

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return license.ValidateResponse{}, fmt.Errorf("encoding validate request: %w", err)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return license.ValidateResponse{}, fmt.Errorf("building validate request: %w", sanitizeHTTPError(err))
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitspend/"+Version)

	client := &http.Client{
		Timeout: licenseValidateTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("HTTP redirects are disabled")
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return license.ValidateResponse{}, fmt.Errorf("contacting license server: %w", sanitizeHTTPError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxLicenseRespBodySize+1))
	if err != nil {
		return license.ValidateResponse{}, fmt.Errorf("reading license validation response: %w", sanitizeHTTPError(err))
	}

	if len(rawResp) > maxLicenseRespBodySize {
		return license.ValidateResponse{}, errors.New("license validation response exceeded size limit")
	}

	return decodeValidateHTTPResponse(resp.StatusCode, resp.Header.Get("Content-Type"), rawResp)
}

func decodeValidateHTTPResponse(statusCode int, contentType string, rawResp []byte) (license.ValidateResponse, error) {
	switch statusCode {
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return license.ValidateResponse{}, license.ErrValidationUnsupported
	case http.StatusNotFound:
		if strings.Contains(strings.ToLower(contentType), "application/json") {
			var parsed license.ValidateResponse
			if err := json.Unmarshal(rawResp, &parsed); err == nil && (parsed.Status != "" || parsed.Error != "" || parsed.Reason != "") {
				parsed.Valid = false
				if parsed.Status == "" {
					parsed.Status = "not_found"
				}

				return parsed, nil
			}
		}

		return license.ValidateResponse{}, license.ErrValidationUnsupported
	case http.StatusUnauthorized, http.StatusForbidden:
		var parsed license.ValidateResponse
		_ = json.Unmarshal(rawResp, &parsed)
		parsed.Valid = false
		if parsed.Error == "" && parsed.Reason == "" {
			parsed.Error = http.StatusText(statusCode)
		}

		return parsed, nil
	case http.StatusOK:
		var parsed license.ValidateResponse
		if err := json.Unmarshal(rawResp, &parsed); err != nil {
			return license.ValidateResponse{}, fmt.Errorf("parsing license validation response: %w", err)
		}

		return parsed, nil
	default:
		return license.ValidateResponse{}, fmt.Errorf("license validation returned HTTP %d", statusCode)
	}
}
