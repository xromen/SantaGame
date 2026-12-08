package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func setTestRole(t *testing.T, a *app, userID, role string) {
	t.Helper()
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET role=$2 WHERE id=$1`, userID, role); err != nil {
		t.Fatalf("set test role: %v", err)
	}
}

func TestAdminEndpointsRequireAdminSessionAndCSRF(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-access@example.test", true)
	userID := seedTestUser(t, a, "user-access@example.test", true)
	gameID := seedTestGame(t, a, adminID, []string{adminID, userID}, true)
	admin := testSessionFor(t, a, adminID)
	user := testSessionFor(t, a, userID)
	setTestRole(t, a, adminID, "admin")

	readRoutes := []string{"/api/admin/users", "/api/admin/users/" + userID, "/api/admin/games", "/api/admin/games/" + gameID}
	for _, route := range readRoutes {
		t.Run("user denied "+route, func(t *testing.T) {
			requireStatus(t, callAPI(t, a, http.MethodGet, route, nil, &user, false, ""), http.StatusForbidden)
		})
		t.Run("anonymous denied "+route, func(t *testing.T) {
			requireStatus(t, callAPI(t, a, http.MethodGet, route, nil, nil, false, ""), http.StatusUnauthorized)
		})
	}

	mutations := []struct {
		method, route string
		body          any
	}{
		{http.MethodPatch, "/api/admin/users/" + userID, map[string]string{"firstName": "Changed"}},
		{http.MethodPut, "/api/admin/users/" + userID + "/role", map[string]string{"role": "admin"}},
		{http.MethodPost, "/api/admin/users/" + userID + "/password/reset", map[string]string{}},
		{http.MethodDelete, "/api/admin/games/" + gameID + "/participants/" + userID, nil},
	}
	for _, route := range mutations {
		t.Run("CSRF required "+route.route, func(t *testing.T) {
			requireStatus(t, callAPI(t, a, route.method, route.route, route.body, &admin, false, a.cfg.PublicOrigin), http.StatusForbidden)
		})
		t.Run("user denied mutation "+route.route, func(t *testing.T) {
			requireStatus(t, callAPI(t, a, route.method, route.route, route.body, &user, true, a.cfg.PublicOrigin), http.StatusForbidden)
		})
	}
	badOrigin := callAPI(t, a, http.MethodPatch, "/api/admin/users/"+userID, map[string]string{"firstName": "Changed"}, &admin, true, "https://attacker.example")
	requireStatus(t, badOrigin, http.StatusForbidden)
}

func TestAdminUserManagementShowsPrivateGameDataAndRestrictsChanges(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-users@example.test", true)
	giverID := seedTestUser(t, a, "giver@example.test", true)
	recipientID := seedTestUser(t, a, "recipient@example.test", true)
	admin := testSessionFor(t, a, adminID)
	setTestRole(t, a, adminID, "admin")
	gameID := seedTestGame(t, a, adminID, []string{adminID, giverID, recipientID}, true)
	if _, err := a.db.Exec(context.Background(), `UPDATE games SET state='drawn',drawn_at=now() WHERE id=$1`, gameID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, gameID, giverID, recipientID); err != nil {
		t.Fatal(err)
	}

	list := callAPI(t, a, http.MethodGet, "/api/admin/users", nil, &admin, false, "")
	requireStatus(t, list, http.StatusOK)
	if !containsJSON(t, list.Body.Bytes(), "role", "user") {
		t.Fatalf("new users should default to user role: %s", list.Body.String())
	}

	detail := callAPI(t, a, http.MethodGet, "/api/admin/users/"+giverID, nil, &admin, false, "")
	requireStatus(t, detail, http.StatusOK)
	var userPayload struct {
		User struct {
			Role string `json:"role"`
		} `json:"user"`
		Games []struct {
			Game struct {
				ID string `json:"id"`
			} `json:"game"`
			Wishlist struct {
				Wants  string `json:"wants"`
				Avoids string `json:"avoids"`
			} `json:"wishlist"`
			Recipient *struct {
				ID string `json:"id"`
			} `json:"recipient"`
		} `json:"games"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &userPayload); err != nil {
		t.Fatal(err)
	}
	if len(userPayload.Games) != 1 || userPayload.Games[0].Game.ID != gameID || userPayload.Games[0].Wishlist.Wants != "Book" || userPayload.Games[0].Wishlist.Avoids != "Mug" || userPayload.Games[0].Recipient == nil || userPayload.Games[0].Recipient.ID != recipientID {
		t.Fatalf("admin user detail omitted wishlist or assignment: %+v", userPayload)
	}

	updated := callAPI(t, a, http.MethodPatch, "/api/admin/users/"+giverID, map[string]string{"firstName": "Updated", "gender": "unspecified"}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, updated, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND first_name='Updated'`, []any{giverID}, 1)
	roleViaProfile := callAPI(t, a, http.MethodPatch, "/api/admin/users/"+giverID, map[string]string{"role": "admin"}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, roleViaProfile, http.StatusBadRequest)
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND role='user'`, []any{giverID}, 1)
	roleUpdate := callAPI(t, a, http.MethodPut, "/api/admin/users/"+giverID+"/role", map[string]string{"role": "admin"}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, roleUpdate, http.StatusOK)
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND role='admin'`, []any{giverID}, 1)
	invalidRole := callAPI(t, a, http.MethodPut, "/api/admin/users/"+recipientID+"/role", map[string]string{"role": "owner"}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, invalidRole, http.StatusBadRequest)
}

func TestAdminUserDetailsShowsAvailableAuthenticationMethods(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-auth-methods@example.test", true)
	emailUserID := seedTestUser(t, a, "email-auth-methods@example.test", true)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,'test-hash')`, emailUserID); err != nil {
		t.Fatal(err)
	}
	googleUserID, _, _, err := a.completeOAuthLogin(context.Background(), "google", oauthIdentity{Subject: "google-auth-methods", Email: "google-auth-methods@example.test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,'test-hash')`, googleUserID); err != nil {
		t.Fatal(err)
	}
	yandexUserID, _, _, err := a.completeOAuthLogin(context.Background(), "yandex", oauthIdentity{Subject: "yandex-auth-methods", Email: "yandex-auth-methods@example.test"}, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := testSessionFor(t, a, adminID)
	setTestRole(t, a, adminID, "admin")

	for _, test := range []struct {
		name, userID string
		want         []string
	}{
		{name: "email and password", userID: emailUserID, want: []string{"email"}},
		{name: "email and Google", userID: googleUserID, want: []string{"email", "google"}},
		{name: "Yandex", userID: yandexUserID, want: []string{"yandex"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := callAPI(t, a, http.MethodGet, "/api/admin/users/"+test.userID, nil, &admin, false, "")
			requireStatus(t, response, http.StatusOK)
			var payload struct {
				User struct {
					AuthMethods []string `json:"authMethods"`
				} `json:"user"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if len(payload.User.AuthMethods) != len(test.want) {
				t.Fatalf("authMethods = %v, want %v", payload.User.AuthMethods, test.want)
			}
			for i, method := range test.want {
				if payload.User.AuthMethods[i] != method {
					t.Fatalf("authMethods = %v, want %v", payload.User.AuthMethods, test.want)
				}
			}
		})
	}
}

func TestAdminRoleChangesPreventSelfDemotionAndLastAdminRace(t *testing.T) {
	a := newIntegrationApp(t)
	firstID := seedTestUser(t, a, "admin-first@example.test", true)
	secondID := seedTestUser(t, a, "admin-second@example.test", true)
	first := testSessionFor(t, a, firstID)
	second := testSessionFor(t, a, secondID)
	setTestRole(t, a, firstID, "admin")
	setTestRole(t, a, secondID, "admin")

	self := callAPI(t, a, http.MethodPut, "/api/admin/users/"+firstID+"/role", map[string]string{"role": "user"}, &first, true, a.cfg.PublicOrigin)
	requireStatus(t, self, http.StatusConflict)
	if responseErrorCode(t, self) != "self_demotion" {
		t.Fatalf("unexpected self-demotion error: %s", self.Body.String())
	}

	var wg sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, request := range []struct {
		target  string
		session testSession
	}{{secondID, first}, {firstID, second}} {
		request := request
		wg.Add(1)
		go func() {
			defer wg.Done()
			responses <- callAPI(t, a, http.MethodPut, "/api/admin/users/"+request.target+"/role", map[string]string{"role": "user"}, &request.session, true, a.cfg.PublicOrigin)
		}()
	}
	wg.Wait()
	close(responses)
	for response := range responses {
		if response.Code != http.StatusOK && response.Code != http.StatusConflict && response.Code != http.StatusForbidden {
			t.Fatalf("unexpected concurrent demotion status %d: %s", response.Code, response.Body.String())
		}
	}
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE role='admin'`, nil, 1)
}

func TestAdminPasswordResetIsOneTimeHashedAndRevokesSessions(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-reset@example.test", true)
	targetID := seedTestUser(t, a, "target-reset@example.test", true)
	admin := testSessionFor(t, a, adminID)
	targetSession := testSessionFor(t, a, targetID)
	setTestRole(t, a, adminID, "admin")

	issued := callAPI(t, a, http.MethodPost, "/api/admin/users/"+targetID+"/password/reset", map[string]string{}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, issued, http.StatusOK)
	if issued.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("reset token response cache policy = %q, want no-store", issued.Header().Get("Cache-Control"))
	}
	var first struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &first); err != nil || first.Token == "" {
		t.Fatalf("invalid reset token response: %s err=%v", issued.Body.String(), err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM auth_tokens WHERE user_id=$1 AND token_hash=$2`, []any{targetID, tokenHash(first.Token)}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM auth_tokens WHERE user_id=$1 AND token_hash=$2`, []any{targetID, []byte(first.Token)}, 0)
	var neverExpires bool
	if err := a.db.QueryRow(context.Background(), `SELECT expires_at='infinity'::timestamptz FROM auth_tokens WHERE user_id=$1 AND token_hash=$2`, targetID, tokenHash(first.Token)).Scan(&neverExpires); err != nil {
		t.Fatal(err)
	}
	if !neverExpires {
		t.Fatal("admin reset token expires_at is not PostgreSQL infinity")
	}

	secondIssued := callAPI(t, a, http.MethodPost, "/api/admin/users/"+targetID+"/password/reset", map[string]string{}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, secondIssued, http.StatusOK)
	var second struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(secondIssued.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.Token == first.Token {
		t.Fatal("reset token was reused")
	}
	oldLink := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": first.Token, "newPassword": "first replacement password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, oldLink, http.StatusBadRequest)

	completed := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": second.Token, "newPassword": "replacement password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, completed, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM password_credentials WHERE user_id=$1 AND password_hash LIKE '$argon2id$%'`, []any{targetID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM user_sessions WHERE user_id=$1 AND revoked_at IS NULL`, []any{targetID}, 0)
	requireStatus(t, callAPI(t, a, http.MethodGet, "/api/profile", nil, &targetSession, false, ""), http.StatusUnauthorized)
	repeated := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": second.Token, "newPassword": "replacement password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, repeated, http.StatusBadRequest)

	expired := callAPI(t, a, http.MethodPost, "/api/admin/users/"+targetID+"/password/reset", map[string]string{}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, expired, http.StatusOK)
	var expiredToken struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(expired.Body.Bytes(), &expiredToken); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE auth_tokens SET expires_at=now()-interval '1 minute' WHERE token_hash=$1`, tokenHash(expiredToken.Token)); err != nil {
		t.Fatal(err)
	}
	expiredUse := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": expiredToken.Token, "newPassword": "replacement password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, expiredUse, http.StatusBadRequest)
}

func TestAdminResetSupportsOAuthOnlyAccount(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-oauth-reset@example.test", true)
	oauthID, oauthSessionToken, _, err := a.completeOAuthLogin(context.Background(), "google", oauthIdentity{Subject: "oauth-reset-subject", Email: "oauth-reset@example.test", EmailVerified: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := testSessionFor(t, a, adminID)
	setTestRole(t, a, adminID, "admin")
	issued := callAPI(t, a, http.MethodPost, "/api/admin/users/"+oauthID+"/password/reset", map[string]string{}, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, issued, http.StatusOK)
	var payload struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	reset := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": payload.Token, "newPassword": "oauth replacement password"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, reset, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM password_credentials WHERE user_id=$1`, []any{oauthID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM user_sessions WHERE user_id=$1 AND revoked_at IS NULL`, []any{oauthID}, 0)
	oldOAuthSession := testSession{token: oauthSessionToken}
	requireStatus(t, callAPI(t, a, http.MethodGet, "/api/profile", nil, &oldOAuthSession, false, ""), http.StatusUnauthorized)
}

func TestAdminGameAccessAndRemovalRules(t *testing.T) {
	a := newIntegrationApp(t)
	adminID := seedTestUser(t, a, "admin-games@example.test", true)
	creatorID := seedTestUser(t, a, "creator-games@example.test", true)
	memberID := seedTestUser(t, a, "member-games@example.test", true)
	admin := testSessionFor(t, a, adminID)
	setTestRole(t, a, adminID, "admin")
	gameID := seedTestGame(t, a, creatorID, []string{creatorID, memberID}, true)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO game_exclusions(game_id,participant_low_id,participant_high_id) VALUES($1,LEAST($2::uuid,$3::uuid),GREATEST($2::uuid,$3::uuid))`, gameID, creatorID, memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, gameID, creatorID, memberID); err != nil {
		t.Fatal(err)
	}

	games := callAPI(t, a, http.MethodGet, "/api/admin/games", nil, &admin, false, "")
	requireStatus(t, games, http.StatusOK)
	if !containsJSON(t, games.Body.Bytes(), "id", gameID) {
		t.Fatalf("admin games list omitted game: %s", games.Body.String())
	}
	detail := callAPI(t, a, http.MethodGet, "/api/admin/games/"+gameID, nil, &admin, false, "")
	requireStatus(t, detail, http.StatusOK)
	if !containsJSON(t, detail.Body.Bytes(), "isCreator", "true") || !containsJSON(t, detail.Body.Bytes(), "canRemove", "true") {
		t.Fatalf("admin game detail has incorrect participant removal permissions: %s", detail.Body.String())
	}
	removeCreator := callAPI(t, a, http.MethodDelete, "/api/admin/games/"+gameID+"/participants/"+creatorID, nil, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, removeCreator, http.StatusForbidden)
	removeMember := callAPI(t, a, http.MethodDelete, "/api/admin/games/"+gameID+"/participants/"+memberID, nil, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, removeMember, http.StatusNoContent)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{gameID, memberID}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM wishlists WHERE game_id=$1 AND user_id=$2`, []any{gameID, memberID}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM game_exclusions WHERE game_id=$1`, []any{gameID}, 0)
	assertDBCount(t, a, `SELECT count(*) FROM assignments WHERE game_id=$1`, []any{gameID}, 0)

	drawnGameID := seedTestGame(t, a, creatorID, []string{creatorID, memberID}, true)
	if _, err := a.db.Exec(context.Background(), `UPDATE games SET state='drawn',drawn_at=now() WHERE id=$1`, drawnGameID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, drawnGameID, creatorID, memberID); err != nil {
		t.Fatal(err)
	}
	drawnRemoval := callAPI(t, a, http.MethodDelete, "/api/admin/games/"+drawnGameID+"/participants/"+memberID, nil, &admin, true, a.cfg.PublicOrigin)
	requireStatus(t, drawnRemoval, http.StatusConflict)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id=$2`, []any{drawnGameID, memberID}, 1)
}

func TestAdminResetCompletionRequiresOriginAndValidPassword(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "reset-origin@example.test", true)
	token, err := randomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO auth_tokens(id,user_id,purpose,token_hash,expires_at) VALUES($1,$2,'password_reset',$3,now()+interval '15 minutes')`, newUUID(), userID, tokenHash(token)); err != nil {
		t.Fatal(err)
	}
	noOrigin := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": token, "newPassword": "a new password"}, nil, false, "")
	requireStatus(t, noOrigin, http.StatusForbidden)
	shortPassword := callAPI(t, a, http.MethodPost, "/api/auth/password/reset", map[string]string{"token": token, "newPassword": "123"}, nil, false, a.cfg.PublicOrigin)
	requireStatus(t, shortPassword, http.StatusBadRequest)
	assertDBCount(t, a, `SELECT count(*) FROM auth_tokens WHERE token_hash=$1 AND used_at IS NULL`, []any{tokenHash(token)}, 1)
}

func containsJSON(t *testing.T, data []byte, key, expected string) bool {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode JSON response: %v", err)
	}
	return findJSONValue(value, key, expected)
}

func findJSONValue(value any, key, expected string) bool {
	switch value := value.(type) {
	case map[string]any:
		for childKey, child := range value {
			if childKey == key && jsonScalar(child) == expected {
				return true
			}
			if findJSONValue(child, key, expected) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if findJSONValue(child, key, expected) {
				return true
			}
		}
	}
	return false
}

func jsonScalar(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case bool:
		if value {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}
