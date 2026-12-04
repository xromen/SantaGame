package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestRegisterAndLoginCreateAndRotateSecureSessions(t *testing.T) {
	a := newIntegrationApp(t)
	registerBody := map[string]any{
		"email": "  Santa@Example.Test ", "password": "correct horse battery",
		"firstName": "  Noel ", "lastName": " Claus ", "gender": "unspecified", "birthDate": "1990-01-02",
	}
	noOrigin := callAPI(t, a, http.MethodPost, "/api/auth/register", registerBody, nil, false, "")
	requireStatus(t, noOrigin, http.StatusForbidden)
	invalid := callAPI(t, a, http.MethodPost, "/api/auth/register", map[string]any{"email": "wrong", "password": "short"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, invalid, http.StatusBadRequest)
	assertDBCount(t, a, `SELECT count(*) FROM users`, nil, 0)

	registered := callAPI(t, a, http.MethodPost, "/api/auth/register", registerBody, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, registered, http.StatusCreated)
	var payload struct {
		User struct {
			ID              string `json:"id"`
			Email           string `json:"email"`
			EmailVerified   bool   `json:"emailVerified"`
			HasPassword     bool   `json:"hasPassword"`
			FirstName       string `json:"firstName"`
			LastName        string `json:"lastName"`
			ProfileComplete bool   `json:"profileComplete"`
			AvatarURL       string `json:"avatarUrl"`
		} `json:"user"`
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(registered.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.User.Email != "santa@example.test" || payload.User.FirstName != "Noel" || payload.User.LastName != "Claus" || payload.User.EmailVerified || !payload.User.HasPassword || !payload.User.ProfileComplete || !validAvatarID(strings.TrimSuffix(strings.TrimPrefix(payload.User.AvatarURL, "/avatars/"), ".png")) {
		t.Fatalf("unexpected registration response user: %+v", payload.User)
	}
	cookies := registered.Result().Cookies()
	var sessionCookie, csrfCookie *http.Cookie
	for _, cookie := range cookies {
		switch cookie.Name {
		case "santa_session":
			sessionCookie = cookie
		case "santa_csrf":
			csrfCookie = cookie
		}
	}
	if sessionCookie == nil || csrfCookie == nil || sessionCookie.Value == "" || csrfCookie.Value != payload.CSRFToken {
		t.Fatalf("registration did not set matching session and CSRF cookies: %#v", cookies)
	}
	assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE kind='welcome' AND user_id=$1`, []any{payload.User.ID}, 1)
	var storedTokenHash, storedCSRFHash []byte
	if err := a.db.QueryRow(context.Background(), `SELECT token_hash,csrf_token_hash FROM user_sessions WHERE user_id=$1`, payload.User.ID).Scan(&storedTokenHash, &storedCSRFHash); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(storedTokenHash, tokenHash(sessionCookie.Value)) || !bytes.Equal(storedCSRFHash, tokenHash(csrfCookie.Value)) {
		t.Fatal("database did not store only hashes of session and CSRF tokens")
	}
	var storedPassword string
	if err := a.db.QueryRow(context.Background(), `SELECT password_hash FROM password_credentials WHERE user_id=$1`, payload.User.ID).Scan(&storedPassword); err != nil {
		t.Fatal(err)
	}
	if storedPassword == registerBody["password"] || !verifyPassword(storedPassword, registerBody["password"].(string)) {
		t.Fatal("registration password was not stored as a verifiable Argon2id hash")
	}

	oldSession := testSession{token: sessionCookie.Value, csrf: csrfCookie.Value}
	wrongPassword := callAPI(t, a, http.MethodPost, "/api/auth/login", map[string]string{"email": "santa@example.test", "password": "incorrect password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, wrongPassword, http.StatusUnauthorized)
	login := callAPI(t, a, http.MethodPost, "/api/auth/login", map[string]string{"email": " SANTA@EXAMPLE.TEST ", "password": registerBody["password"].(string)}, &oldSession, false, a.cfg.PublicOrigin)
	requireStatus(t, login, http.StatusOK)
	var newSession testSession
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == "santa_session" {
			newSession.token = cookie.Value
		}
		if cookie.Name == "santa_csrf" {
			newSession.csrf = cookie.Value
		}
	}
	if newSession.token == "" || newSession.token == oldSession.token || newSession.csrf == "" {
		t.Fatalf("login did not rotate session cookies: %+v", newSession)
	}
	var revoked bool
	if err := a.db.QueryRow(context.Background(), `SELECT revoked_at IS NOT NULL FROM user_sessions WHERE token_hash=$1`, tokenHash(oldSession.token)).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("old session was not revoked: revoked=%t err=%v", revoked, err)
	}
	oldProfile := callAPI(t, a, http.MethodGet, "/api/profile", nil, &oldSession, false, "")
	requireStatus(t, oldProfile, http.StatusUnauthorized)
	newProfile := callAPI(t, a, http.MethodGet, "/api/profile", nil, &newSession, false, "")
	requireStatus(t, newProfile, http.StatusOK)
}

func TestRegisterAcceptsOptionalAndSelectedPresetAvatars(t *testing.T) {
	tests := []struct {
		name         string
		gender       string
		avatarID     string
		includeID    bool
		expectedID   string
		expectedPref string
	}{
		{name: "omitted avatar gets a generated male preset", gender: "male", expectedPref: "male-"},
		{name: "selected male avatar is saved", gender: "female", avatarID: "male-05", includeID: true, expectedID: "male-05"},
		{name: "selected female avatar is saved", gender: "unspecified", avatarID: "female-02", includeID: true, expectedID: "female-02"},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			a := newIntegrationApp(t)
			body := task2RegisterBody(fmt.Sprintf("avatar-%d@example.test", i), "abcdef", test.gender)
			if test.includeID {
				body["avatarId"] = test.avatarID
			}
			response := callAPI(t, a, http.MethodPost, "/api/auth/register", body, nil, false, a.cfg.PublicOrigin)
			requireStatus(t, response, http.StatusCreated)
			var payload struct {
				User struct {
					ID        string `json:"id"`
					AvatarURL string `json:"avatarUrl"`
				} `json:"user"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			selected := strings.TrimSuffix(strings.TrimPrefix(payload.User.AvatarURL, "/avatars/"), ".png")
			if !validAvatarID(selected) || !strings.HasPrefix(selected, test.expectedPref) || (test.expectedID != "" && selected != test.expectedID) {
				t.Fatalf("registration avatar = %q, expected prefix %q/id %q", selected, test.expectedPref, test.expectedID)
			}
			assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND avatar_kind='preset' AND avatar_ref=$2`, []any{payload.User.ID, selected}, 1)
			assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE user_id=$1 AND kind='welcome'`, []any{payload.User.ID}, 1)
		})
	}
}

func TestRegisterRejectsMalformedPresetAvatarIDs(t *testing.T) {
	a := newIntegrationApp(t)
	tests := []struct {
		name  string
		value any
	}{
		{name: "malformed preset string", value: "male-00"},
		{name: "null", value: nil},
		{name: "empty string", value: ""},
		{name: "non-string", value: 12},
		{name: "unknown preset", value: "robot-01"},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			email := fmt.Sprintf("invalid-avatar-%d@example.test", i)
			body := task2RegisterBody(email, "abcdef", "unspecified")
			body["avatarId"] = test.value
			response := callAPI(t, a, http.MethodPost, "/api/auth/register", body, nil, false, a.cfg.PublicOrigin)
			requireStatus(t, response, http.StatusBadRequest)
			if responseErrorCode(t, response) != "validation_failed" {
				t.Fatalf("unexpected invalid avatar error: %s", response.Body.String())
			}
			assertDBCount(t, a, `SELECT count(*) FROM users WHERE email=$1`, []any{email}, 0)
		})
	}
	assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE kind='welcome'`, nil, 0)
}

func TestRegistrationAcceptsSixASCIICharactersAndHidesInternalMaximum(t *testing.T) {
	a := newIntegrationApp(t)
	short := callAPI(t, a, http.MethodPost, "/api/auth/register", task2RegisterBody("five@example.test", "abcde", "unspecified"), nil, false, a.cfg.PublicOrigin)
	requireStatus(t, short, http.StatusBadRequest)
	valid := callAPI(t, a, http.MethodPost, "/api/auth/register", task2RegisterBody("six@example.test", "abcdef", "unspecified"), nil, false, a.cfg.PublicOrigin)
	requireStatus(t, valid, http.StatusCreated)
	longPassword := strings.Repeat("x", 129)
	tooLong := callAPI(t, a, http.MethodPost, "/api/auth/register", task2RegisterBody("long@example.test", longPassword, "unspecified"), nil, false, a.cfg.PublicOrigin)
	requireStatus(t, tooLong, http.StatusBadRequest)
	text := strings.ToLower(tooLong.Body.String())
	if strings.Contains(text, "128") || strings.Contains(text, "максим") || strings.Contains(text, "байт") {
		t.Fatalf("register response exposed the internal password maximum: %s", tooLong.Body.String())
	}
	assertDBCount(t, a, `SELECT count(*) FROM users`, nil, 1)
	var passwordHash string
	if err := a.db.QueryRow(context.Background(), `SELECT password_hash FROM password_credentials WHERE user_id=(SELECT id FROM users WHERE email='six@example.test')`).Scan(&passwordHash); err != nil || !verifyPassword(passwordHash, "abcdef") {
		t.Fatalf("six-character password was not accepted and stored: %v", err)
	}
}

func task2RegisterBody(email, password, gender string) map[string]any {
	return map[string]any{
		"email": email, "password": password, "firstName": "New", "lastName": "User",
		"gender": gender, "birthDate": "1990-01-02",
	}
}

func TestSessionProtectedMutationRequiresCSRF(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "csrf@example.test", true)
	session := testSessionFor(t, a, userID)
	response := callAPI(t, a, http.MethodPatch, "/api/profile", map[string]string{"firstName": "Updated"}, &session, false, a.cfg.PublicOrigin)
	requireStatus(t, response, http.StatusForbidden)
	if responseErrorCode(t, response) != "forbidden" {
		t.Fatalf("unexpected CSRF error response: %s", response.Body.String())
	}
	valid := callAPI(t, a, http.MethodPatch, "/api/profile", map[string]string{"firstName": "Updated"}, &session, true, "https://attacker.example.test")
	requireStatus(t, valid, http.StatusForbidden)
	var firstName string
	if err := a.db.QueryRow(context.Background(), `SELECT first_name FROM users WHERE id=$1`, userID).Scan(&firstName); err != nil || firstName != "First" {
		t.Fatalf("blocked requests changed profile: firstName=%q err=%v", firstName, err)
	}
}

func TestAuthSessionRestoresStableCSRFAndLogoutRevokesSession(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "logout@example.test", true)
	session := testSessionFor(t, a, userID)
	missingCSRF := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	missingCSRF.AddCookie(&http.Cookie{Name: "santa_session", Value: session.token})
	restored := httptest.NewRecorder()
	a.routes().ServeHTTP(restored, missingCSRF)
	requireStatus(t, restored, http.StatusOK)
	var payload struct {
		CSRFToken string `json:"csrfToken"`
		User      any    `json:"user"`
	}
	if err := json.Unmarshal(restored.Body.Bytes(), &payload); err != nil || payload.CSRFToken == "" || payload.User == nil {
		t.Fatalf("session endpoint failed to restore CSRF: payload=%+v err=%v", payload, err)
	}
	var csrfCookie *http.Cookie
	for _, cookie := range restored.Result().Cookies() {
		if cookie.Name == "santa_csrf" {
			csrfCookie = cookie
		}
	}
	if csrfCookie == nil || csrfCookie.Value != payload.CSRFToken {
		t.Fatalf("session endpoint did not set its returned CSRF value: %+v", csrfCookie)
	}
	withCSRF := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	withCSRF.AddCookie(&http.Cookie{Name: "santa_session", Value: session.token})
	withCSRF.AddCookie(csrfCookie)
	stable := httptest.NewRecorder()
	a.routes().ServeHTTP(stable, withCSRF)
	requireStatus(t, stable, http.StatusOK)
	var stablePayload struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(stable.Body.Bytes(), &stablePayload); err != nil || stablePayload.CSRFToken != csrfCookie.Value {
		t.Fatalf("valid CSRF cookie was not stable across session load: payload=%+v err=%v", stablePayload, err)
	}
	active := testSession{token: session.token, csrf: csrfCookie.Value}
	logout := callAPI(t, a, http.MethodPost, "/api/auth/logout", map[string]string{}, &active, true, a.cfg.PublicOrigin)
	requireStatus(t, logout, http.StatusNoContent)
	clearCount := 0
	for _, cookie := range logout.Result().Cookies() {
		if (cookie.Name == "santa_session" || cookie.Name == "santa_csrf") && cookie.MaxAge < 0 {
			clearCount++
		}
	}
	if clearCount != 2 {
		t.Fatalf("logout did not clear both cookies: %#v", logout.Result().Cookies())
	}
	profile := callAPI(t, a, http.MethodGet, "/api/profile", nil, &active, false, "")
	requireStatus(t, profile, http.StatusUnauthorized)
}

func TestPasswordResetIsGenericOneTimeAndRevokesSessions(t *testing.T) {
	a := newIntegrationApp(t)
	capture := newSMTPCapture(t)
	a.cfg.SMTPHost, a.cfg.SMTPPort = capture.hostPort()
	a.cfg.SMTPFrom = "no-reply@example.test"
	userID := seedTestUser(t, a, "reset@example.test", true)
	oldPassword := "old secure password"
	oldHash, err := hashPassword(oldPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2)`, userID, oldHash); err != nil {
		t.Fatal(err)
	}
	oldSession := testSessionFor(t, a, userID)

	unknown := callAPI(t, a, http.MethodPost, "/api/auth/password/reset-requests", map[string]string{"email": "missing@example.test"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, unknown, http.StatusAccepted)
	existing := callAPI(t, a, http.MethodPost, "/api/auth/password/reset-requests", map[string]string{"email": " RESET@EXAMPLE.TEST "}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, existing, http.StatusAccepted)
	if unknown.Body.String() != existing.Body.String() {
		t.Fatalf("password reset response reveals account existence: %q vs %q", unknown.Body.String(), existing.Body.String())
	}
	var message string
	select {
	case message = <-capture.messages:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the reset email")
	}
	parsed, err := mail.ReadMessage(strings.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatal(err)
	}
	tokenMatch := regexp.MustCompile(`token=([A-Za-z0-9_-]{43})`).FindSubmatch(decoded)
	if len(tokenMatch) != 2 {
		t.Fatalf("reset message does not contain a 32-byte URL-safe token: %s", decoded)
	}
	reset := callAPI(t, a, http.MethodPost, "/api/auth/password/resets", map[string]string{"token": string(tokenMatch[1]), "newPassword": "new secure password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, reset, http.StatusNoContent)
	var encoded string
	if err := a.db.QueryRow(context.Background(), `SELECT password_hash FROM password_credentials WHERE user_id=$1`, userID).Scan(&encoded); err != nil || !verifyPassword(encoded, "new secure password") || verifyPassword(encoded, oldPassword) {
		t.Fatalf("reset did not replace password hash: err=%v", err)
	}
	var revoked bool
	if err := a.db.QueryRow(context.Background(), `SELECT revoked_at IS NOT NULL FROM user_sessions WHERE token_hash=$1`, tokenHash(oldSession.token)).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("reset did not revoke existing session: revoked=%t err=%v", revoked, err)
	}
	used := callAPI(t, a, http.MethodPost, "/api/auth/password/resets", map[string]string{"token": string(tokenMatch[1]), "newPassword": "another secure password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, used, http.StatusBadRequest)
	if responseErrorCode(t, used) != "validation_failed" {
		t.Fatalf("unexpected used-token error: %s", used.Body.String())
	}
	expiredToken, err := randomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO auth_tokens(id,user_id,purpose,token_hash,created_at,expires_at) VALUES($1,$2,'password_reset',$3,now()-interval '2 hours',now()-interval '1 hour')`, newUUID(), userID, tokenHash(expiredToken)); err != nil {
		t.Fatal(err)
	}
	expired := callAPI(t, a, http.MethodPost, "/api/auth/password/resets", map[string]string{"token": expiredToken, "newPassword": "another secure password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, expired, http.StatusBadRequest)
}

func TestChangePasswordChecksCurrentPasswordAndRotatesSession(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "change@example.test", true)
	oldHash, err := hashPassword("original secure password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2)`, userID, oldHash); err != nil {
		t.Fatal(err)
	}
	session := testSessionFor(t, a, userID)
	wrong := callAPI(t, a, http.MethodPost, "/api/auth/password", map[string]string{"currentPassword": "wrong password", "newPassword": "replacement secure password"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, wrong, http.StatusUnauthorized)
	invalid := callAPI(t, a, http.MethodPost, "/api/auth/password", map[string]string{"currentPassword": "original secure password", "newPassword": "short"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, invalid, http.StatusBadRequest)
	changed := callAPI(t, a, http.MethodPost, "/api/auth/password", map[string]string{"currentPassword": "original secure password", "newPassword": "replacement secure password"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, changed, http.StatusNoContent)
	var rotated testSession
	for _, cookie := range changed.Result().Cookies() {
		if cookie.Name == "santa_session" {
			rotated.token = cookie.Value
		}
		if cookie.Name == "santa_csrf" {
			rotated.csrf = cookie.Value
		}
	}
	if rotated.token == "" || rotated.token == session.token || rotated.csrf == "" || changed.Header().Get("X-CSRF-Token") != rotated.csrf {
		t.Fatalf("password change did not return a rotated session and CSRF token: %+v", rotated)
	}
	var encoded string
	if err := a.db.QueryRow(context.Background(), `SELECT password_hash FROM password_credentials WHERE user_id=$1`, userID).Scan(&encoded); err != nil || !verifyPassword(encoded, "replacement secure password") {
		t.Fatalf("password change did not update credentials: %v", err)
	}
	oldSessionResponse := callAPI(t, a, http.MethodGet, "/api/profile", nil, &session, false, "")
	requireStatus(t, oldSessionResponse, http.StatusUnauthorized)
	newSessionResponse := callAPI(t, a, http.MethodGet, "/api/profile", nil, &rotated, false, "")
	requireStatus(t, newSessionResponse, http.StatusOK)
}

func TestOAuthStartBindsStatePKCEAndProviderCookie(t *testing.T) {
	for _, provider := range []string{"google", "yandex"} {
		t.Run(provider, func(t *testing.T) {
			a := newIntegrationApp(t)
			a.cfg.GoogleClientID, a.cfg.GoogleSecret = "google-client", "google-secret"
			a.cfg.YandexClientID, a.cfg.YandexSecret = "yandex-client", "yandex-secret"
			response := callAPI(t, a, http.MethodGet, "/api/auth/oauth/"+provider+"/start?returnTo=%2Fprofile", nil, nil, false, "")
			requireStatus(t, response, http.StatusFound)
			location, err := url.Parse(response.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			state := location.Query().Get("state")
			challenge := location.Query().Get("code_challenge")
			if len(state) != 43 || len(challenge) != 43 || location.Query().Get("code_challenge_method") != "S256" {
				t.Fatalf("OAuth redirect has invalid state/PKCE parameters: %s", location)
			}
			var flowProvider, verifier, returnTo string
			var nonce *string
			var stateHash []byte
			if err := a.db.QueryRow(context.Background(), `SELECT state_hash,provider,pkce_verifier,nonce,return_to FROM oauth_flows`).Scan(&stateHash, &flowProvider, &verifier, &nonce, &returnTo); err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(verifier))
			if flowProvider != provider || returnTo != "/profile" || !bytes.Equal(stateHash, tokenHash(state)) || challenge != base64.RawURLEncoding.EncodeToString(hash[:]) {
				t.Fatalf("OAuth flow did not bind state/provider/PKCE/returnTo: provider=%q returnTo=%q", flowProvider, returnTo)
			}
			if (provider == "google") != (nonce != nil && *nonce != "") {
				t.Fatalf("unexpected %s nonce: %v", provider, nonce)
			}
			var stateCookie *http.Cookie
			for _, cookie := range response.Result().Cookies() {
				if cookie.Name == oauthStateCookieName(provider) {
					stateCookie = cookie
				}
			}
			if stateCookie == nil || stateCookie.Value != state || stateCookie.Path != oauthCallbackPath(provider) || !stateCookie.HttpOnly || stateCookie.MaxAge != 600 {
				t.Fatalf("OAuth state cookie is not provider/path-bound: %+v", stateCookie)
			}

			callback := httptest.NewRequest(http.MethodGet, "/api/auth/oauth/"+provider+"/callback?state="+url.QueryEscape(state)+"&code=unused", nil)
			callback.AddCookie(&http.Cookie{Name: oauthStateCookieName(provider), Value: "different-state"})
			failed := httptest.NewRecorder()
			a.routes().ServeHTTP(failed, callback)
			requireStatus(t, failed, http.StatusBadRequest)
			cleared := false
			for _, cookie := range failed.Result().Cookies() {
				if cookie.Name == oauthStateCookieName(provider) && cookie.MaxAge < 0 {
					cleared = true
				}
			}
			if !cleared {
				t.Fatal("failed OAuth callback did not clear the provider state cookie")
			}
		})
	}

	if _, ok := (&app{}).oauthConfig("unknown"); ok {
		t.Fatal("unknown OAuth provider was enabled")
	}
}

func TestOAuthLoginCreatesIdentityWithoutLinkingExistingEmail(t *testing.T) {
	a := newIntegrationApp(t)
	identity := oauthIdentity{Subject: "google-subject-1", Email: "google@example.test", EmailVerified: true, FirstName: " Google ", LastName: " User "}
	userID, token, csrf, err := a.completeOAuthLogin(context.Background(), "google", identity, "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.loadUser(context.Background(), a.db, userID)
	if err != nil {
		t.Fatal(err)
	}
	if !u.EmailVerified || u.HasPassword || u.ProfileComplete || u.FirstName == nil || *u.FirstName != "Google" || u.LastName == nil || *u.LastName != "User" {
		t.Fatalf("unexpected OAuth-created user: %+v", u)
	}
	assertDBCount(t, a, `SELECT count(*) FROM user_sessions WHERE token_hash=$1 AND csrf_token_hash=$2`, []any{tokenHash(token), tokenHash(csrf)}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE kind='welcome' AND user_id=$1`, []any{userID}, 1)
	secondUserID, token2, csrf2, err := a.completeOAuthLogin(context.Background(), "google", identity, token)
	if err != nil || secondUserID != userID || token2 == token {
		t.Fatalf("repeat OAuth login did not reuse account and rotate session: user=%s token changed=%t err=%v", secondUserID, token2 != token, err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE kind='welcome' AND user_id=$1`, []any{userID}, 1)
	var oldRevoked bool
	if err := a.db.QueryRow(context.Background(), `SELECT revoked_at IS NOT NULL FROM user_sessions WHERE token_hash=$1`, tokenHash(token)).Scan(&oldRevoked); err != nil || !oldRevoked {
		t.Fatalf("OAuth login did not revoke prior session: revoked=%t err=%v", oldRevoked, err)
	}
	if _, _, _, err := a.completeOAuthLogin(context.Background(), "yandex", oauthIdentity{Subject: "yandex-subject-2", Email: "google@example.test"}, ""); err != errEmailConflict {
		t.Fatalf("OAuth login linked an existing email from another provider: err=%v", err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM oauth_identities WHERE user_id=$1`, []any{userID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM user_sessions WHERE token_hash=$1 AND csrf_token_hash=$2`, []any{tokenHash(token2), tokenHash(csrf2)}, 1)
}

func TestOAuthAccountCanAddPasswordWithoutAnExistingPassword(t *testing.T) {
	a := newIntegrationApp(t)
	userID, token, csrf, err := a.completeOAuthLogin(context.Background(), "yandex", oauthIdentity{Subject: "yandex-no-password", Email: "no-password@example.test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	session := &testSession{token: token, csrf: csrf}
	added := callAPI(t, a, http.MethodPost, "/api/auth/password", map[string]string{"newPassword": "new password for oauth"}, session, true, a.cfg.PublicOrigin)
	requireStatus(t, added, http.StatusNoContent)
	var rotated testSession
	for _, cookie := range added.Result().Cookies() {
		if cookie.Name == "santa_session" {
			rotated.token = cookie.Value
		}
		if cookie.Name == "santa_csrf" {
			rotated.csrf = cookie.Value
		}
	}
	assertDBCount(t, a, `SELECT count(*) FROM password_credentials WHERE user_id=$1`, []any{userID}, 1)
	wrongMode := callAPI(t, a, http.MethodPost, "/api/auth/password", map[string]string{"newPassword": "another secure password"}, &rotated, true, a.cfg.PublicOrigin)
	requireStatus(t, wrongMode, http.StatusUnauthorized)
}
