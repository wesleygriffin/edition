package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/obra/edition/internal/api"
	"github.com/obra/edition/internal/config"
	"github.com/obra/edition/internal/service"
)

// appAuthConfig returns a minimal configuration for auth E2E tests. AI stays
// disabled so app.New does no outbound work.
func appAuthConfig(dbPath string) config.Config {
	return config.Config{
		DatabasePath:  dbPath,
		Addr:          "127.0.0.1:0",
		OpenAIBaseURL: "http://127.0.0.1:1",
		PollerWorkers: 1,
		Timezone:      "UTC",
	}
}

func appAuthClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}
	return &http.Client{Jar: jar}
}

func appAuthRequest(t *testing.T, client *http.Client, method, target string, body any, cookie *http.Cookie, bearer string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(value)
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s %s body: %v", method, target, err)
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, target, err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://localhost")
	if cookie != nil {
		request.AddCookie(cookie)
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	payload, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, target, err)
	}
	return response, payload
}

func appAuthWantStatus(t *testing.T, response *http.Response, payload []byte, want int) {
	t.Helper()
	if response.StatusCode != want {
		t.Fatalf("%s %s status = %d, want %d; body = %s",
			response.Request.Method, response.Request.URL, response.StatusCode, want, payload)
	}
}

func appAuthDecode(t *testing.T, payload []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(payload, out); err != nil {
		t.Fatalf("decode response %q: %v", payload, err)
	}
}

func appAuthError(t *testing.T, payload []byte) string {
	t.Helper()
	var body map[string]string
	appAuthDecode(t, payload, &body)
	return body["error"]
}

func appAuthSessionCookie(t *testing.T, response *http.Response) *http.Cookie {
	t.Helper()
	for _, cookie := range response.Cookies() {
		if cookie.Name == api.SessionCookieName {
			return cookie
		}
	}
	t.Fatalf("%s %s set no %s cookie", response.Request.Method, response.Request.URL, api.SessionCookieName)
	return nil
}

func appAuthSetupOwner(t *testing.T, client *http.Client, baseURL string) *http.Cookie {
	t.Helper()
	response, payload := appAuthRequest(t, client, http.MethodPost, baseURL+"/api/auth/setup",
		map[string]string{"username": "jesse", "password": "initial password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusCreated)
	return appAuthSessionCookie(t, response)
}

type appAuthSetupResult struct {
	status int
	cookie *http.Cookie
	body   []byte
}

func appAuthPostSetup(baseURL string) appAuthSetupResult {
	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/auth/setup",
		strings.NewReader(`{"username":"jesse","password":"initial password"}`))
	if err != nil {
		return appAuthSetupResult{status: -1}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://localhost")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return appAuthSetupResult{status: -1}
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	result := appAuthSetupResult{status: response.StatusCode, body: payload}
	for _, cookie := range response.Cookies() {
		if cookie.Name == api.SessionCookieName {
			result.cookie = cookie
		}
	}
	return result
}

func TestAppFirstRunOnboardingAtomicity(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	application, err := New(ctx, appAuthConfig(path))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})

	client := appAuthClient(t)

	// Empty database: onboarding is required and every protected route is 401.
	response, payload := appAuthRequest(t, client, http.MethodGet, server.URL+"/api/auth/status", nil, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var status api.AuthStatusResponse
	appAuthDecode(t, payload, &status)
	if !status.AuthEnabled || !status.SetupRequired || status.Authenticated {
		t.Fatalf("empty status = %+v, want auth_enabled/setup_required/authenticated = true/true/false", status)
	}
	if !status.PasskeysEnabled {
		t.Fatal("empty status passkeys_enabled = false, want true on a loopback origin")
	}
	response, payload = appAuthRequest(t, client, http.MethodGet, server.URL+"/api/sidebar", nil, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)
	if got := appAuthError(t, payload); got != "unauthorized" {
		t.Fatalf("sidebar error = %q, want unauthorized", got)
	}

	// Validation rejects bad usernames and short passwords.
	response, payload = appAuthRequest(t, client, http.MethodPost, server.URL+"/api/auth/setup",
		map[string]string{"username": "bad name", "password": "long enough password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusBadRequest)
	response, payload = appAuthRequest(t, client, http.MethodPost, server.URL+"/api/auth/setup",
		map[string]string{"username": "jesse", "password": "short"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusBadRequest)

	// Concurrent onboarding creates exactly one owner.
	const attempts = 6
	results := make(chan appAuthSetupResult, attempts)
	var wg sync.WaitGroup
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- appAuthPostSetup(server.URL)
		}()
	}
	wg.Wait()
	close(results)

	var (
		successes int
		conflicts int
		winner    appAuthSetupResult
	)
	for result := range results {
		switch result.status {
		case http.StatusCreated:
			successes++
			winner = result
		case http.StatusConflict:
			conflicts++
		default:
			t.Errorf("concurrent setup status = %d, want 201 or 409; body = %s", result.status, result.body)
		}
	}
	if successes != 1 || conflicts != attempts-1 {
		t.Fatalf("concurrent setup = %d created / %d conflicts, want 1 / %d", successes, conflicts, attempts-1)
	}
	if winner.cookie == nil {
		t.Fatal("winning setup response set no session cookie")
	}
	var setupStatus api.AuthStatusResponse
	appAuthDecode(t, winner.body, &setupStatus)
	if !setupStatus.Authenticated || setupStatus.AuthMethod != "password" ||
		setupStatus.SetupRequired || setupStatus.Username != "jesse" || !setupStatus.PasskeysEnabled {
		t.Fatalf("setup status = %+v, want authenticated password jesse without setup", setupStatus)
	}

	var users int
	if err := application.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 1 {
		t.Fatalf("users after concurrent setup = %d, want 1", users)
	}

	// The winning cookie is a valid password session.
	response, payload = appAuthRequest(t, client, http.MethodGet, server.URL+"/api/sidebar", nil, winner.cookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	claimsRequest := httptest.NewRequest(http.MethodGet, "/api/sidebar", nil)
	claimsRequest.AddCookie(winner.cookie)
	claims, ok := application.Auth.SessionFromRequest(claimsRequest)
	if !ok || claims.UserID <= 0 || claims.AuthMethod != "password" || claims.SessionVersion != 1 {
		t.Fatalf("setup claims = %+v (ok=%v), want password user with version 1", claims, ok)
	}

	// Onboarding is permanently locked and password login now works.
	response, payload = appAuthRequest(t, client, http.MethodPost, server.URL+"/api/auth/setup",
		map[string]string{"username": "second", "password": "another long password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusConflict)
	if got := appAuthError(t, payload); got != "setup already completed" {
		t.Fatalf("second setup error = %q, want setup already completed", got)
	}

	response, payload = appAuthRequest(t, client, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "initial password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var loginStatus api.AuthStatusResponse
	appAuthDecode(t, payload, &loginStatus)
	if loginStatus.AuthMethod != "password" || loginStatus.Username != "jesse" || loginStatus.PasskeyCount != 0 {
		t.Fatalf("login status = %+v, want password jesse with 0 passkeys", loginStatus)
	}
}

func TestAppPersistentSessionSecret(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	cfg := appAuthConfig(path)

	first, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("first app.New: %v", err)
	}
	firstServer := httptest.NewServer(first.Handler)
	client := appAuthClient(t)
	cookie := appAuthSetupOwner(t, client, firstServer.URL)

	var secret string
	if err := first.DB.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = 'session_secret'`).Scan(&secret); err != nil {
		t.Fatalf("load session secret: %v", err)
	}
	if len(secret) != 64 {
		t.Fatalf("session secret length = %d, want 64 hex chars", len(secret))
	}

	firstServer.Close()
	if err := first.DB.Close(); err != nil {
		t.Fatalf("close first database: %v", err)
	}

	second, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("second app.New: %v", err)
	}
	t.Cleanup(func() { second.DB.Close() })
	secondServer := httptest.NewServer(second.Handler)
	t.Cleanup(secondServer.Close)

	var stored string
	if err := second.DB.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = 'session_secret'`).Scan(&stored); err != nil {
		t.Fatalf("load persisted session secret: %v", err)
	}
	if stored != secret {
		t.Fatalf("session secret changed across restarts: %q != %q", stored, secret)
	}

	// A cookie minted by the first instance is accepted by the second.
	response, payload := appAuthRequest(t, client, http.MethodGet, secondServer.URL+"/api/sidebar", nil, cookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, client, http.MethodGet, secondServer.URL+"/api/auth/status", nil, cookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var status api.AuthStatusResponse
	appAuthDecode(t, payload, &status)
	if !status.Authenticated || status.Username != "jesse" || status.AuthMethod != "password" {
		t.Fatalf("status after restart = %+v, want authenticated password jesse", status)
	}
}

func TestAppPasswordLoginAndSessionInvalidation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	application, err := New(ctx, appAuthConfig(path))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})

	appAuthSetupOwner(t, appAuthClient(t), server.URL)

	// Password login sets a password session.
	anonymous := &http.Client{}
	response, payload := appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "initial password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var loginStatus api.AuthStatusResponse
	appAuthDecode(t, payload, &loginStatus)
	if loginStatus.AuthMethod != "password" || loginStatus.Username != "jesse" {
		t.Fatalf("login status = %+v, want password jesse", loginStatus)
	}
	loginCookie := appAuthSessionCookie(t, response)

	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "wrong password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)

	// Changing the password verifies the current one and re-issues a cookie.
	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/password",
		map[string]string{"current_password": "wrong password", "new_password": "a much better password"}, loginCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)
	if got := appAuthError(t, payload); got != "unauthorized" {
		t.Fatalf("wrong current password error = %q, want unauthorized", got)
	}

	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/password",
		map[string]string{"current_password": "initial password", "new_password": "a much better password"}, loginCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var changed map[string]string
	appAuthDecode(t, payload, &changed)
	if changed["status"] != "ok" {
		t.Fatalf("password change body = %v, want status ok", changed)
	}
	freshCookie := appAuthSessionCookie(t, response)
	if freshCookie.Value == loginCookie.Value {
		t.Fatal("password change did not re-issue the session cookie")
	}

	response, payload = appAuthRequest(t, anonymous, http.MethodGet, server.URL+"/api/sidebar", nil, loginCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)
	response, payload = appAuthRequest(t, anonymous, http.MethodGet, server.URL+"/api/sidebar", nil, freshCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)

	claimsRequest := httptest.NewRequest(http.MethodGet, "/api/sidebar", nil)
	claimsRequest.AddCookie(freshCookie)
	claims, ok := application.Auth.SessionFromRequest(claimsRequest)
	if !ok || claims.AuthMethod != "password" || claims.SessionVersion != 2 {
		t.Fatalf("fresh claims = %+v (ok=%v), want password version 2", claims, ok)
	}

	// Sign out everywhere invalidates the fresh cookie too.
	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/logout-all", nil, freshCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var loggedOut api.AuthStatusResponse
	appAuthDecode(t, payload, &loggedOut)
	if loggedOut.Authenticated {
		t.Fatalf("logout-all status = %+v, want authenticated false", loggedOut)
	}
	cleared := appAuthSessionCookie(t, response)
	if cleared.MaxAge >= 0 {
		t.Fatalf("logout-all cookie MaxAge = %d, want negative", cleared.MaxAge)
	}
	response, payload = appAuthRequest(t, anonymous, http.MethodGet, server.URL+"/api/sidebar", nil, freshCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)

	// The new password works and the old one does not.
	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "a much better password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "initial password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusUnauthorized)
}

func TestAppLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	application, err := New(ctx, appAuthConfig(path))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})
	appAuthSetupOwner(t, appAuthClient(t), server.URL)

	anonymous := &http.Client{}
	for i := 0; i < 10; i++ {
		response, payload := appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
			map[string]string{"password": "wrong password"}, nil, "")
		appAuthWantStatus(t, response, payload, http.StatusUnauthorized)
	}
	response, payload := appAuthRequest(t, anonymous, http.MethodPost, server.URL+"/api/auth/login",
		map[string]string{"password": "initial password"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusTooManyRequests)
	if got, err := strconv.Atoi(response.Header.Get("Retry-After")); err != nil || got <= 0 || got > 300 {
		t.Fatalf("Retry-After = %q, want 1-300 seconds", response.Header.Get("Retry-After"))
	}
	if got := appAuthError(t, payload); got != "too many requests" {
		t.Fatalf("rate limit error = %q, want too many requests", got)
	}
}

func TestAppPrivilegeSeparation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	application, err := New(ctx, appAuthConfig(path))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})

	sessionCookie := appAuthSetupOwner(t, appAuthClient(t), server.URL)
	_, plaintext, err := service.NewTokenService(application.DB).CreateToken(ctx, "cli", nil)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	// A Bearer token works on normal reader and write endpoints.
	response, payload := appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/sidebar", nil, nil, plaintext)
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/stream?scope=saved", nil, nil, plaintext)
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodPost, server.URL+"/api/saved",
		map[string]any{"url": "http://127.0.0.1:9/private"}, nil, plaintext)
	appAuthWantStatus(t, response, payload, http.StatusCreated)

	// High-privilege account and credential endpoints reject Bearer tokens.
	protected := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/auth/password", map[string]string{"current_password": "initial password", "new_password": "another long password"}},
		{http.MethodPost, "/api/auth/logout-all", nil},
		{http.MethodPost, "/api/auth/device/approve", map[string]any{"user_code": "ABCD-EFGH", "approve": true}},
		{http.MethodGet, "/api/auth/device/lookup?code=ABCD-EFGH", nil},
		{http.MethodPost, "/api/auth/passkey/register/begin", map[string]any{}},
		{http.MethodPost, "/api/auth/passkey/register/finish", map[string]any{}},
		{http.MethodGet, "/api/settings/passkeys", nil},
		{http.MethodDelete, "/api/settings/passkeys/1", nil},
		{http.MethodGet, "/api/settings/tokens", nil},
		{http.MethodPost, "/api/settings/tokens", map[string]string{"name": "rogue"}},
		{http.MethodDelete, "/api/settings/tokens/1", nil},
	}
	for _, tc := range protected {
		response, payload = appAuthRequest(t, &http.Client{}, tc.method, server.URL+tc.path, tc.body, nil, plaintext)
		appAuthWantStatus(t, response, payload, http.StatusForbidden)
		if got := appAuthError(t, payload); got != "browser session required" {
			t.Fatalf("%s %s error = %q, want browser session required", tc.method, tc.path, got)
		}
	}

	// The browser session reaches the same endpoints.
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/settings/tokens", nil, sessionCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/settings/passkeys", nil, sessionCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodPost, server.URL+"/api/auth/passkey/register/begin",
		map[string]any{}, sessionCookie, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
}

func TestAppAuthDisabledPassThrough(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	cfg := appAuthConfig(path)
	cfg.AuthDisabled = true
	application, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})

	response, payload := appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/sidebar", nil, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/auth/status", nil, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var status api.AuthStatusResponse
	appAuthDecode(t, payload, &status)
	if status.AuthEnabled || status.SetupRequired || !status.Authenticated {
		t.Fatalf("disabled status = %+v, want auth_enabled/setup_required/authenticated = false/false/true", status)
	}

	// RequireSession-protected endpoints pass through when auth is disabled.
	response, payload = appAuthRequest(t, &http.Client{}, http.MethodPost, server.URL+"/api/settings/tokens",
		map[string]string{"name": "cli"}, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusCreated)
}

func TestAppUnauthenticatedStatusReportsPasskeyCount(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "edition.db")
	application, err := New(ctx, appAuthConfig(path))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewServer(application.Handler)
	t.Cleanup(func() {
		server.Close()
		application.DB.Close()
	})

	appAuthSetupOwner(t, appAuthClient(t), server.URL)
	user, err := application.AuthService.GetUserByUsername(ctx, "jesse")
	if err != nil {
		t.Fatalf("GetUserByUsername: %v", err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := application.DB.Exec(ctx, `
			INSERT INTO passkeys (user_id, name, credential_id, public_key)
			VALUES (?, ?, ?, ?)`,
			user.ID, fmt.Sprintf("key-%d", i),
			[]byte(fmt.Sprintf("credential-%d", i)),
			[]byte(fmt.Sprintf("public-key-%d", i))); err != nil {
			t.Fatalf("insert passkey %d: %v", i, err)
		}
	}

	response, payload := appAuthRequest(t, &http.Client{}, http.MethodGet, server.URL+"/api/auth/status", nil, nil, "")
	appAuthWantStatus(t, response, payload, http.StatusOK)
	var status api.AuthStatusResponse
	appAuthDecode(t, payload, &status)
	if status.Authenticated || !status.PasskeysEnabled || status.PasskeyCount != 2 {
		t.Fatalf("unauthenticated status = %+v, want authenticated false, passkeys_enabled true, passkey_count 2", status)
	}
}
