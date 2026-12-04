package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type failedRandomReader struct{}

func (failedRandomReader) Read([]byte) (int, error) {
	return 0, errors.New("random source unavailable")
}

func TestValidatePasswordUsesUnicodeCodePointsAndHidesByteMaximum(t *testing.T) {
	tests := []struct {
		name          string
		password      string
		valid         bool
		mustHideLimit bool
	}{
		{name: "five ASCII code points", password: "abcde"},
		{name: "six ASCII code points", password: "abcdef", valid: true},
		{name: "five Cyrillic code points", password: "парол"},
		{name: "six Cyrillic code points", password: "пароль", valid: true},
		{name: "five emoji code points", password: "🎅🎄🎁🎀🎉"},
		{name: "six emoji code points", password: "🎅🎄🎁🎀🎉😀", valid: true},
		{name: "128 ASCII bytes", password: strings.Repeat("a", 128), valid: true},
		{name: "129 ASCII bytes", password: strings.Repeat("a", 129), mustHideLimit: true},
		{name: "128 bytes of four-byte runes", password: strings.Repeat("🎅", 32), valid: true},
		{name: "over 128 bytes of four-byte runes", password: strings.Repeat("🎅", 33), mustHideLimit: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePassword(test.password)
			if (err == nil) != test.valid {
				t.Fatalf("validatePassword(%q) error = %v, valid = %t", test.password, err, test.valid)
			}
			if test.mustHideLimit && (strings.Contains(err.Error(), "128") || strings.Contains(strings.ToLower(err.Error()), "максим")) {
				t.Errorf("internal upper bound was exposed in validation text: %q", err.Error())
			}
		})
	}
}

func TestPasswordHashVerifiesAndRejectsMalformedEncodings(t *testing.T) {
	first, err := hashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	second, err := hashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("separate hashes must use independent salts")
	}
	if !verifyPassword(first, "correct horse battery") {
		t.Fatal("correct password did not verify")
	}
	if verifyPassword(first, "wrong password") {
		t.Fatal("wrong password verified")
	}
	for _, malformed := range []string{
		"", "not-a-hash", "$argon2id$v=18$m=65536,t=3,p=2$YWJj$YWJj",
		"$argon2id$v=19$m=999999,t=3,p=2$YWJj$YWJj",
		"$argon2id$v=19$m=65536,t=3,p=2$!$YWJj",
		"$argon2id$v=19$m=65536,t=3,p=2$YWJj$!",
	} {
		if verifyPassword(malformed, "anything") {
			t.Errorf("malformed hash unexpectedly verified: %q", malformed)
		}
	}
}

func TestRandomAssignmentIsOneToOneAndHonorsExclusions(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f"}
	exclusions := map[string]map[string]bool{
		"a": {"b": true}, "b": {"a": true},
		"c": {"d": true}, "d": {"c": true},
	}
	assignments, possible, err := randomAssignment(ids, exclusions)
	if err != nil || !possible {
		t.Fatalf("randomAssignment() = (%v, %t, %v), want possible result", assignments, possible, err)
	}
	if len(assignments) != len(ids) {
		t.Fatalf("assignment count = %d, want %d", len(assignments), len(ids))
	}
	seen := make(map[string]bool, len(ids))
	for giver, recipient := range assignments {
		if giver == recipient {
			t.Errorf("giver %q received themselves", giver)
		}
		if seen[recipient] {
			t.Errorf("recipient %q was assigned more than once", recipient)
		}
		seen[recipient] = true
		if exclusions[giver][recipient] || exclusions[recipient][giver] {
			t.Errorf("mutually excluded pair assigned: %s -> %s", giver, recipient)
		}
	}
	if len(seen) != len(ids) {
		t.Fatalf("distinct recipients = %d, want %d", len(seen), len(ids))
	}
}

func TestRandomAssignmentHandlesEmptySmallAndImpossibleGroups(t *testing.T) {
	tests := []struct {
		name       string
		ids        []string
		exclusions map[string]map[string]bool
		possible   bool
	}{
		{name: "empty group", ids: []string{}, possible: true},
		{name: "one participant", ids: []string{"a"}, possible: false},
		{name: "two participants", ids: []string{"a", "b"}, possible: true},
		{name: "one forbidden pair in a three-person group", ids: []string{"a", "b", "c"}, exclusions: map[string]map[string]bool{
			"a": {"b": true}, "b": {"a": true},
		}, possible: false},
		{name: "all choices excluded", ids: []string{"a", "b", "c"}, exclusions: map[string]map[string]bool{
			"a": {"b": true, "c": true}, "b": {"a": true, "c": true}, "c": {"a": true, "b": true},
		}, possible: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assignments, possible, err := randomAssignment(test.ids, test.exclusions)
			if err != nil {
				t.Fatalf("randomAssignment() error = %v", err)
			}
			if possible != test.possible {
				t.Fatalf("possible = %t, want %t (assignments %v)", possible, test.possible, assignments)
			}
			if !possible && len(assignments) != 0 {
				t.Fatalf("impossible assignment returned partial result: %v", assignments)
			}
		})
	}
}

func TestRandomAssignmentReturnsCryptographicRandomSourceErrors(t *testing.T) {
	oldReader := rand.Reader
	rand.Reader = failedRandomReader{}
	t.Cleanup(func() { rand.Reader = oldReader })
	if _, _, err := randomAssignment([]string{"a", "b"}, nil); err == nil {
		t.Fatal("randomAssignment swallowed secure shuffle failure")
	}
}

func TestSecureShuffleDoesNotReadRandomnessForZeroOrOneValue(t *testing.T) {
	oldReader := rand.Reader
	rand.Reader = failedRandomReader{}
	t.Cleanup(func() { rand.Reader = oldReader })
	for _, values := range [][]int{nil, {1}} {
		if err := secureShuffle(values); err != nil {
			t.Errorf("secureShuffle(%v) = %v", values, err)
		}
	}
}

func TestEmailGenderAndBirthDateValidation(t *testing.T) {
	longLocal := strings.Repeat("a", 307) + "@example.test"
	tests := []struct {
		name string
		fn   func() bool
	}{
		{"simple email", func() bool { return validEmail("santa@example.test") }},
		{"320-byte email", func() bool { return validEmail(longLocal) }},
		{"empty email", func() bool { return validEmail("") }},
		{"email with display name", func() bool { return validEmail("Santa <santa@example.test>") }},
		{"email with newline", func() bool { return validEmail("santa@example.test\nBcc: thief@example.test") }},
		{"email too long", func() bool { return validEmail(strings.Repeat("a", 308) + "@example.test") }},
		{"valid gender", func() bool { return validGender("female") }},
		{"unknown gender", func() bool { return validGender("other") }},
		{"valid leap day", func() bool { return validBirthDate("2000-02-29") }},
		{"invalid leap day", func() bool { return validBirthDate("2023-02-29") }},
		{"non-canonical date", func() bool { return validBirthDate("2024-2-09") }},
		{"future date", func() bool { return validBirthDate(time.Now().AddDate(0, 0, 1).Format("2006-01-02")) }},
	}
	wants := []bool{true, true, false, false, false, false, true, false, true, false, false, false}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.fn(); got != wants[i] {
				t.Fatalf("validation result = %t, want %t", got, wants[i])
			}
		})
	}
}

func TestValidUUIDAndLocalReturnToAllowlist(t *testing.T) {
	for _, id := range []string{"8c1f319c-1e2f-4ba8-9a7e-0cc8721bbf8a", "8C1F319C-1E2F-4BA8-9A7E-0CC8721BBF8A"} {
		if !validUUID(id) {
			t.Errorf("valid UUID rejected: %q", id)
		}
	}
	for _, id := range []string{"", "8c1f319c-1e2f-0ba8-9a7e-0cc8721bbf8a", "8c1f319c-1e2f-4ba8-0a7e-0cc8721bbf8a", "8c1f319c1e2f4ba89a7e0cc8721bbf8a"} {
		if validUUID(id) {
			t.Errorf("invalid UUID accepted: %q", id)
		}
	}
	valid := []string{"/", "/profile", "/create-game", "/invite", "/games/8c1f319c-1e2f-4ba8-9a7e-0cc8721bbf8a", "/invite/" + strings.Repeat("A", 43)}
	for _, path := range valid {
		if got := validateLocalReturnTo(path); got != path {
			t.Errorf("validateLocalReturnTo(%q) = %q", path, got)
		}
	}
	invalid := []string{"", "https://evil.test", "//evil.test", "/\\evil.test", "/profile?next=/", "/profile#x", "/games/not-a-uuid", "/invite/short", "/invite/" + strings.Repeat("x", 44), strings.Repeat("a", 2049)}
	for _, path := range invalid {
		if got := validateLocalReturnTo(path); got != "/" {
			t.Errorf("validateLocalReturnTo(%q) = %q, want /", path, got)
		}
	}
}

func TestValidAvatarIDAllowsExactlyTenPresetAvatars(t *testing.T) {
	for i := 1; i <= 5; i++ {
		for _, category := range []string{"male", "female"} {
			id := fmt.Sprintf("%s-%02d", category, i)
			if !validAvatarID(id) {
				t.Errorf("valid avatar ID rejected: %q", id)
			}
		}
	}
	for _, id := range []string{"male-00", "male-06", "female-00", "female-06", "male-1", "FEMALE-01", "other-01", "male-01.png", "../male-01"} {
		if validAvatarID(id) {
			t.Errorf("invalid avatar ID accepted: %q", id)
		}
	}
}

func TestSessionCSRFOAuthCookieAttributes(t *testing.T) {
	a := &app{cfg: config{PublicOrigin: "https://santa.example.test"}}
	response := httptest.NewRecorder()
	a.setSessionCookies(response, "session-token", "csrf-token")
	a.setOAuthStateCookie(response, "google", "state-value")
	cookies := response.Result().Cookies()
	if len(cookies) != 3 {
		t.Fatalf("Set-Cookie count = %d, want 3", len(cookies))
	}
	byName := map[string]*httpCookieForTest{}
	for _, cookie := range cookies {
		byName[cookie.Name] = &httpCookieForTest{path: cookie.Path, httpOnly: cookie.HttpOnly, secure: cookie.Secure, sameSite: cookie.SameSite, maxAge: cookie.MaxAge}
	}
	session := byName["santa_session"]
	if session == nil || session.path != "/api" || !session.httpOnly || !session.secure || session.sameSite != 2 || session.maxAge != 7*24*60*60 {
		t.Errorf("session cookie attributes are incorrect: %+v", session)
	}
	csrf := byName["santa_csrf"]
	if csrf == nil || csrf.path != "/api" || csrf.httpOnly || !csrf.secure || csrf.sameSite != 2 {
		t.Errorf("CSRF cookie attributes are incorrect: %+v", csrf)
	}
	oauth := byName[oauthStateCookieName("google")]
	if oauth == nil || oauth.path != oauthCallbackPath("google") || !oauth.httpOnly || !oauth.secure || oauth.sameSite != 2 || oauth.maxAge != 600 {
		t.Errorf("OAuth state cookie attributes are incorrect: %+v", oauth)
	}
	if len(response.Result().Header.Values("Set-Cookie")) != 3 {
		t.Fatal("expected three Set-Cookie headers")
	}

	plain := &app{cfg: config{PublicOrigin: "http://localhost:3000"}}
	plainResponse := httptest.NewRecorder()
	plain.setSessionCookies(plainResponse, "session-token", "csrf-token")
	for _, cookie := range plainResponse.Result().Cookies() {
		if cookie.Secure {
			t.Errorf("local HTTP cookie unexpectedly has Secure: %s", cookie.Name)
		}
	}
	if len(response.Body.String()) != 0 {
		t.Fatal(fmt.Sprintf("cookie setters wrote response body %q", response.Body.String()))
	}
}

type httpCookieForTest struct {
	path     string
	httpOnly bool
	secure   bool
	sameSite http.SameSite
	maxAge   int
}

func TestOriginAndCSRFChecks(t *testing.T) {
	a := &app{cfg: config{PublicOrigin: "https://santa.example.test"}}
	for _, test := range []struct {
		name   string
		origin string
		csrf   string
		status int
	}{
		{name: "matching origin and csrf", origin: a.cfg.PublicOrigin, csrf: "secret-token", status: 200},
		{name: "wrong origin", origin: "https://evil.example.test", csrf: "secret-token", status: 403},
		{name: "missing origin", csrf: "secret-token", status: 403},
		{name: "wrong csrf", origin: a.cfg.PublicOrigin, csrf: "wrong-token", status: 403},
		{name: "oversized csrf", origin: a.cfg.PublicOrigin, csrf: strings.Repeat("x", 129), status: 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest("POST", "/api/action", nil)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			request.Header.Set("X-CSRF-Token", test.csrf)
			response := httptest.NewRecorder()
			accepted := a.requireCSRF(response, request, session{CSRF: tokenHash("secret-token")})
			if accepted != (test.status == http.StatusOK) || response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
		})
	}
}

func TestRateLimiterUsesPathIPAndIdentityWindows(t *testing.T) {
	limiter := newRateLimiter()
	request := func(path, remoteIP, forwarded string) *http.Request {
		r := httptest.NewRequest("POST", path, nil)
		r.RemoteAddr = remoteIP + ":1234"
		if forwarded != "" {
			r.Header.Set("X-Real-IP", forwarded)
		}
		return r
	}
	first := request("/api/auth/login", "192.0.2.1", "")
	if !limiter.allow(first, "user@example.test", 2) || !limiter.allow(first, "user@example.test", 2) || limiter.allow(first, "user@example.test", 2) {
		t.Fatal("per-identity limit did not reject the request over the configured limit")
	}
	if limiter.allow(request("/api/auth/login", "192.0.2.1", ""), "other@example.test", 2) {
		t.Fatal("per-IP limit did not include requests across identities")
	}
	if !limiter.allow(request("/api/auth/register", "192.0.2.1", ""), "user@example.test", 2) {
		t.Fatal("rate limit leaked between endpoint paths")
	}
	if !limiter.allow(request("/api/auth/login", "192.0.2.2", ""), "user@example.test", 2) {
		t.Fatal("rate limit leaked between client IPs")
	}
	if !limiter.allow(request("/api/auth/login", "192.0.2.3", "203.0.113.4"), "user@example.test", 2) {
		t.Fatal("valid X-Real-IP was ignored")
	}
}

func TestRateLimitResponseIncludesRetryAfter(t *testing.T) {
	a := &app{rates: newRateLimiter()}
	r := httptest.NewRequest("POST", "/api/auth/login", nil)
	r.RemoteAddr = "192.0.2.1:1234"
	for range 2 {
		if !a.rates.allow(r, "user@example.test", 1) {
			break
		}
	}
	response := httptest.NewRecorder()
	if a.rateAllowed(response, r, "user@example.test", 1) {
		t.Fatal("rateAllowed accepted an over-limit request")
	}
	if response.Code != 429 || response.Header().Get("Retry-After") != "900" {
		t.Fatalf("status/retry-after = %d/%q", response.Code, response.Header().Get("Retry-After"))
	}
}

func TestRateLimiterDoesNotStoreNewIdentitiesAfterIPLimit(t *testing.T) {
	limiter := newRateLimiter()
	request := httptest.NewRequest("POST", "/api/auth/login", nil)
	request.RemoteAddr = "192.0.2.10:1234"
	if !limiter.allow(request, "first@example.test", 1) {
		t.Fatal("first request should be allowed")
	}
	for i := 0; i < 50; i++ {
		if limiter.allow(request, fmt.Sprintf("unique-%d@example.test", i), 1) {
			t.Fatalf("over-limit request %d was accepted", i)
		}
	}
	if len(limiter.entries) != 2 {
		t.Fatalf("over-limit identities expanded rate-limit state to %d keys; want one IP and one original identity key", len(limiter.entries))
	}
}

func TestRateLimiterDoesNotStoreIdentityLongerThanEmailLimit(t *testing.T) {
	limiter := newRateLimiter()
	request := httptest.NewRequest("POST", "/api/auth/login", nil)
	request.RemoteAddr = "192.0.2.11:1234"
	if !limiter.allow(request, strings.Repeat("x", 321), 10) {
		t.Fatal("the first request should remain subject to the IP limit")
	}
	if len(limiter.entries) != 1 {
		t.Fatalf("oversized identity was retained as a rate-limit key; keys = %d, want 1", len(limiter.entries))
	}
}

func TestRateLimiterCapsStateAndReclaimsExpiredEntries(t *testing.T) {
	limiter := newRateLimiter()
	unexpired := time.Now().Add(time.Hour)
	for i := 0; i < maxRateEntries; i++ {
		limiter.entries["seed-"+strconv.Itoa(i)] = rateEntry{count: 1, until: unexpired}
	}
	request := httptest.NewRequest("POST", "/api/auth/login", nil)
	request.RemoteAddr = "192.0.2.12:1234"
	if limiter.allow(request, "", 10) {
		t.Fatal("new IP bucket should be rejected when the state limit is full of live entries")
	}
	if len(limiter.entries) != maxRateEntries {
		t.Fatalf("full rate-limit map grew beyond cap: %d > %d", len(limiter.entries), maxRateEntries)
	}
	for key, entry := range limiter.entries {
		entry.until = time.Now().Add(-time.Second)
		limiter.entries[key] = entry
	}
	if len(limiter.entries) != maxRateEntries {
		t.Fatalf("expired entries were removed before the scheduled sweep: got %d, want %d", len(limiter.entries), maxRateEntries)
	}
	limiter.calls = 127
	if !limiter.allow(request, "", 10) {
		t.Fatal("the 128th call should sweep expired entries and admit a new IP bucket")
	}
	if limiter.calls != 128 || len(limiter.entries) != 1 {
		t.Fatalf("scheduled cleanup state = calls:%d keys:%d, want calls:128 and one new IP bucket", limiter.calls, len(limiter.entries))
	}
}
