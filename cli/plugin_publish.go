package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/mod/module"
)

const pluginPublishScope = "plugins:publish"

var errDeviceSlowDown = errors.New("marketplace requested slower device-flow polling")

var marketplaceHTTPClient = &http.Client{Timeout: 2 * time.Minute}

var pluginPublish = &cobra.Command{
	Use:   "publish <plugin-directory>",
	Short: "Submit a plugin release to the Lemmego marketplace",
	Args:  cobra.ExactArgs(1),
	RunE:  publishPluginCommand,
}

func init() {
	pluginPublish.Flags().String("version", "", "Release version (for example v1.2.3)")
	pluginPublish.Flags().String("marketplace", "https://marketplace.lemmego.org", "Marketplace base URL")
	pluginPublish.Flags().String("client-id", os.Getenv("LEMMEGO_PLUGIN_PUBLISH_CLIENT_ID"), "Marketplace device-flow OAuth client ID")
}

func publishPluginCommand(cmd *cobra.Command, args []string) error {
	if !isLemmegoProject() {
		return errors.New("this does not appear to be a Lemmego project directory")
	}
	version, _ := cmd.Flags().GetString("version")
	base, _ := cmd.Flags().GetString("marketplace")
	clientID, _ := cmd.Flags().GetString("client-id")
	if strings.TrimSpace(version) == "" {
		return errors.New("set --version to the release version, such as v1.2.3")
	}
	if module.CanonicalVersion(version) != version || module.IsPseudoVersion(version) {
		return fmt.Errorf("release version %q must be a canonical semantic version tag such as v1.2.3", version)
	}
	if strings.TrimSpace(clientID) == "" {
		return errors.New("set --client-id or LEMMEGO_PLUGIN_PUBLISH_CLIENT_ID to the marketplace CLI OAuth client ID")
	}
	baseURL, err := validateMarketplaceURL(base)
	if err != nil {
		return err
	}
	manifest, err := readPluginManifest(args[0])
	if err != nil {
		return err
	}
	if err = module.Check(manifest.GoModule, version); err != nil {
		return fmt.Errorf("release version %q does not match plugin module %q: %w", version, manifest.GoModule, err)
	}
	if err = validatePluginReleaseTag(args[0], version); err != nil {
		return err
	}
	archive, digest, cleanup, err := packagePluginForPublish(args[0], manifest.ID, version)
	if err != nil {
		return err
	}
	defer cleanup()
	token, err := authorizeMarketplaceCLI(cmd.Context(), cmd, baseURL, clientID)
	if err != nil {
		return err
	}
	pluginID, err := marketplacePluginID(cmd.Context(), baseURL, token, manifest.ID)
	if err != nil {
		return err
	}
	code, err := readSecondFactor(cmd)
	if err != nil {
		return err
	}
	if err = submitMarketplaceRelease(cmd.Context(), baseURL, token, pluginID, version, code, archive); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Submitted %s %s to marketplace review.\nSHA-256: %s\n", manifest.ID, version, digest)
	return err
}

func packagePluginForPublish(pluginDir, pluginID, version string) (string, string, func(), error) {
	dir, err := os.MkdirTemp("", "lemmego-plugin-publish-")
	if err != nil {
		return "", "", func() {}, err
	}
	archive := filepath.Join(dir, pluginID+"-"+version+".zip")
	archive, digest, err := packagePlugin(pluginDir, archive, false)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", func() {}, err
	}
	return archive, digest, func() { _ = os.RemoveAll(dir) }, nil
}

func validateMarketplaceURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("marketplace URL must be an HTTPS origin without credentials, query, or fragment")
	}
	local := parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1"
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && local) {
		return nil, errors.New("marketplace URL must use HTTPS; HTTP is allowed only for localhost")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed, nil
}

type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type oauthTokenResponse struct {
	AccessToken string `json:"access_token"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func authorizeMarketplaceCLI(ctx context.Context, cmd *cobra.Command, base *url.URL, clientID string) (string, error) {
	form := url.Values{"client_id": {clientID}, "scope": {pluginPublishScope}}
	var device deviceAuthorization
	if err := postMarketplaceForm(ctx, base, "/oauth/device/code", form, "", &device); err != nil {
		return "", err
	}
	if err := printDeviceAuthorization(cmd, base, device); err != nil {
		return "", err
	}
	return pollMarketplaceToken(ctx, base, clientID, device)
}

func printDeviceAuthorization(cmd *cobra.Command, base *url.URL, device deviceAuthorization) error {
	verification, err := url.Parse(device.VerificationURI)
	if err != nil || verification.Host != base.Host || verification.Scheme != base.Scheme {
		return errors.New("marketplace returned an unexpected device verification URL")
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Sign in to the marketplace and authorize this CLI:\n  %s\n  Code: %s\n", verification.String(), device.UserCode)
	return err
}

func pollMarketplaceToken(ctx context.Context, base *url.URL, clientID string, device deviceAuthorization) (string, error) {
	interval := time.Duration(device.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(device.ExpiresIn) * time.Second)
	for time.Now().Before(deadline) {
		if err := waitForDevicePoll(ctx, interval); err != nil {
			return "", err
		}
		token, err := requestMarketplaceToken(ctx, base, clientID, device.DeviceCode)
		if errors.Is(err, errDeviceSlowDown) {
			interval += 5 * time.Second
			continue
		}
		if token != "" || err != nil {
			return token, err
		}
	}
	return "", errors.New("marketplace device authorization expired; run publish again")
}

func waitForDevicePoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func requestMarketplaceToken(ctx context.Context, base *url.URL, clientID, deviceCode string) (string, error) {
	form := url.Values{
		"client_id": {clientID}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {deviceCode},
	}
	var token oauthTokenResponse
	err := postMarketplaceForm(ctx, base, "/oauth/token", form, "", &token)
	if err == nil {
		return token.AccessToken, nil
	}
	switch token.Error {
	case "authorization_pending":
		return "", nil
	case "slow_down":
		return "", errDeviceSlowDown
	case "":
		return "", err
	default:
		return "", fmt.Errorf("marketplace authorization failed: %s", token.Description)
	}
}

func marketplacePluginID(ctx context.Context, base *url.URL, token, pluginID string) (uint64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint(base, "/api/cli/plugins"), nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	var response struct {
		Plugins []struct {
			ID       uint64 `json:"id"`
			Identity string `json:"identity"`
		} `json:"plugins"`
	}
	if err = doMarketplaceJSON(request, &response); err != nil {
		return 0, err
	}
	for _, item := range response.Plugins {
		if item.Identity == pluginID {
			return item.ID, nil
		}
	}
	return 0, fmt.Errorf("marketplace has no plugin listing with identity %q for this developer account", pluginID)
}

func readSecondFactor(cmd *cobra.Command) (string, error) {
	if _, err := fmt.Fprint(cmd.OutOrStdout(), "Authenticator code: "); err != nil {
		return "", err
	}
	var code string
	if _, err := fmt.Fscanln(cmd.InOrStdin(), &code); err != nil {
		return "", err
	}
	return strings.TrimSpace(code), nil
}

func submitMarketplaceRelease(ctx context.Context, base *url.URL, token string, pluginID uint64, version, code, archive string) error {
	body, contentType, err := releaseUploadBody(version, code, archive)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(base, fmt.Sprintf("/api/cli/plugins/%d/releases", pluginID)), body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", contentType)
	return doMarketplaceJSON(request, nil)
}

func releaseUploadBody(version, code, archive string) (io.Reader, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("version", version); err != nil {
		return nil, "", err
	}
	if err := writer.WriteField("code", code); err != nil {
		return nil, "", err
	}
	file, err := writer.CreateFormFile("source", filepath.Base(archive))
	if err != nil {
		return nil, "", err
	}
	if err = copyZipArchive(file, archive); err != nil {
		return nil, "", err
	}
	return &body, writer.FormDataContentType(), writer.Close()
}

func copyZipArchive(destination io.Writer, archive string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(destination, file)
	return err
}

func postMarketplaceForm(ctx context.Context, base *url.URL, route string, form url.Values, bearer string, result any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(base, route), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	return doMarketplaceJSON(request, result)
}

func doMarketplaceJSON(request *http.Request, result any) error {
	response, err := marketplaceHTTPClient.Do(request)
	if err != nil {
		return fmt.Errorf("contacting marketplace: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if result != nil {
			_ = json.NewDecoder(response.Body).Decode(result)
		}
		var apiError struct {
			Error            string `json:"error"`
			Message          string `json:"message"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.NewDecoder(response.Body).Decode(&apiError)
		message := apiError.Message
		if message == "" {
			message = apiError.ErrorDescription
		}
		if message == "" {
			message = apiError.Error
		}
		if message == "" {
			message = response.Status
		}
		return fmt.Errorf("marketplace returned %s: %s", response.Status, message)
	}
	if result == nil {
		_, err = io.Copy(io.Discard, response.Body)
		return err
	}
	return json.NewDecoder(response.Body).Decode(result)
}

func endpoint(base *url.URL, route string) string {
	copy := *base
	copy.Path = strings.TrimRight(base.Path, "/") + route
	return copy.String()
}
