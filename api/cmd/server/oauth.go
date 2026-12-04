package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/oauth2"
)

type oauthIdentity struct {
	Subject, Email, FirstName, LastName string
	EmailVerified                       bool
}

func (a *app) oauthConfig(provider string) (oauth2.Config, bool) {
	callback := strings.TrimRight(a.cfg.PublicOrigin, "/") + "/api/auth/oauth/" + provider + "/callback"
	switch provider {
	case "google":
		if a.cfg.GoogleClientID == "" || a.cfg.GoogleSecret == "" {
			return oauth2.Config{}, false
		}
		return oauth2.Config{ClientID: a.cfg.GoogleClientID, ClientSecret: a.cfg.GoogleSecret, RedirectURL: callback, Scopes: []string{oidc.ScopeOpenID, "email", "profile"}, Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token"}}, true
	case "yandex":
		if a.cfg.YandexClientID == "" || a.cfg.YandexSecret == "" {
			return oauth2.Config{}, false
		}
		return oauth2.Config{ClientID: a.cfg.YandexClientID, ClientSecret: a.cfg.YandexSecret, RedirectURL: callback, Scopes: []string{"login:info", "login:email"}, Endpoint: oauth2.Endpoint{AuthURL: "https://oauth.yandex.com/authorize", TokenURL: "https://oauth.yandex.com/token"}}, true
	default:
		return oauth2.Config{}, false
	}
}

func (a *app) oauthStart(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if !a.rateAllowed(w, r, "", 20) {
		return
	}
	config, enabled := a.oauthConfig(provider)
	if !enabled {
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "Вход через этот сервис пока не настроен")
		return
	}
	state, err := randomToken(32)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось начать вход")
		return
	}
	verifier, err := randomToken(32)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось начать вход")
		return
	}
	var nonce any
	if provider == "google" {
		value, err := randomToken(32)
		if err != nil {
			writeError(w, 500, "internal_error", "Не удалось начать вход")
			return
		}
		nonce = value
	}
	returnTo := validateLocalReturnTo(r.URL.Query().Get("returnTo"))
	_, _ = a.db.Exec(r.Context(), `DELETE FROM oauth_flows WHERE expires_at<=now()`)
	_, err = a.db.Exec(r.Context(), `INSERT INTO oauth_flows(id,state_hash,provider,pkce_verifier,nonce,return_to,expires_at) VALUES($1,$2,$3,$4,$5,$6,now()+interval '10 minutes')`, newUUID(), tokenHash(state), provider, verifier, nonce, returnTo)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось начать вход")
		return
	}
	a.setOAuthStateCookie(w, provider, state)
	options := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	if provider == "google" {
		options = append(options, oauth2.SetAuthURLParam("nonce", nonce.(string)))
	}
	http.Redirect(w, r, config.AuthCodeURL(state, options...), http.StatusFound)
}

func (a *app) oauthCallback(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	config, enabled := a.oauthConfig(provider)
	if !enabled {
		a.clearOAuthStateCookie(w, provider)
		writeError(w, http.StatusServiceUnavailable, "oauth_unavailable", "Вход через этот сервис пока не настроен")
		return
	}
	if r.URL.Query().Get("error") != "" {
		a.clearOAuthStateCookie(w, provider)
		writeError(w, http.StatusUnauthorized, "unauthorized", "Вход через сервис отменён")
		return
	}
	state, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")
	stateCookie, cookieErr := r.Cookie(oauthStateCookieName(provider))
	if state == "" || code == "" || len(state) > 128 || len(code) > 2048 || cookieErr != nil || len(stateCookie.Value) != len(state) || subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) != 1 {
		a.clearOAuthStateCookie(w, provider)
		writeError(w, 400, "validation_failed", "Ответ OAuth некорректен")
		return
	}
	a.clearOAuthStateCookie(w, provider)
	if !a.rateAllowed(w, r, "", 20) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось завершить вход")
		return
	}
	var flowProvider, verifier, returnTo string
	var nonce *string
	err = tx.QueryRow(ctx, `DELETE FROM oauth_flows WHERE state_hash=$1 AND expires_at>now() RETURNING provider,pkce_verifier,nonce,return_to`, tokenHash(state)).Scan(&flowProvider, &verifier, &nonce, &returnTo)
	if err != nil || flowProvider != provider {
		_ = tx.Rollback(ctx)
		writeError(w, 400, "validation_failed", "OAuth-ссылка недействительна или истекла")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, 500, "internal_error", "Не удалось завершить вход")
		return
	}
	identity, err := a.fetchOAuthIdentity(ctx, provider, config, code, verifier, nonce)
	if err != nil {
		writeError(w, 401, "unauthorized", "Не удалось подтвердить аккаунт у провайдера")
		return
	}
	if !validEmail(normalizeEmail(identity.Email)) || identity.Subject == "" {
		writeError(w, 400, "validation_failed", "Провайдер не вернул подходящий email")
		return
	}
	identity.Email = normalizeEmail(identity.Email)
	_, token, csrf, err := a.completeOAuthLogin(ctx, provider, identity, sessionCookie(r))
	if errors.Is(err, errEmailConflict) {
		writeError(w, http.StatusConflict, "email_conflict", "Войдите способом, которым вы создали аккаунт")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось завершить вход")
		return
	}
	a.setSessionCookies(w, token, csrf)
	w.Header().Set("X-CSRF-Token", csrf)
	http.Redirect(w, r, a.cfg.PublicOrigin+validateLocalReturnTo(returnTo), http.StatusSeeOther)
}

func (a *app) fetchOAuthIdentity(ctx context.Context, provider string, config oauth2.Config, code, verifier string, nonce *string) (oauthIdentity, error) {
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return oauthIdentity{}, err
	}
	client := config.Client(ctx, token)
	client.Timeout = 10 * time.Second
	if provider == "google" {
		idTokenRaw, ok := token.Extra("id_token").(string)
		if !ok || idTokenRaw == "" {
			return oauthIdentity{}, errors.New("google token response has no id token")
		}
		issuer, err := oidc.NewProvider(ctx, "https://accounts.google.com")
		if err != nil {
			return oauthIdentity{}, err
		}
		idToken, err := issuer.Verifier(&oidc.Config{ClientID: config.ClientID}).Verify(ctx, idTokenRaw)
		if err != nil {
			return oauthIdentity{}, err
		}
		var claims struct {
			Subject       string `json:"sub"`
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
			Nonce         string `json:"nonce"`
			FirstName     string `json:"given_name"`
			LastName      string `json:"family_name"`
		}
		if err := idToken.Claims(&claims); err != nil {
			return oauthIdentity{}, err
		}
		if nonce == nil || claims.Nonce == "" || subtleString(claims.Nonce, *nonce) != 1 || !claims.EmailVerified {
			return oauthIdentity{}, errors.New("google identity claims did not pass validation")
		}
		return oauthIdentity{Subject: claims.Subject, Email: claims.Email, EmailVerified: true, FirstName: claims.FirstName, LastName: claims.LastName}, nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://login.yandex.ru/info?format=json", nil)
	if err != nil {
		return oauthIdentity{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return oauthIdentity{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return oauthIdentity{}, errors.New("yandex userinfo request failed")
	}
	var profile struct {
		ID           string `json:"id"`
		DefaultEmail string `json:"default_email"`
		FirstName    string `json:"first_name"`
		LastName     string `json:"last_name"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&profile); err != nil {
		return oauthIdentity{}, err
	}
	return oauthIdentity{Subject: profile.ID, Email: profile.DefaultEmail, EmailVerified: false, FirstName: profile.FirstName, LastName: profile.LastName}, nil
}

var errEmailConflict = errors.New("oauth email already belongs to a different identity")

func (a *app) completeOAuthLogin(ctx context.Context, provider string, identity oauthIdentity, oldToken string) (string, string, string, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", "", "", err
	}
	defer tx.Rollback(ctx)
	var userID string
	err = tx.QueryRow(ctx, `SELECT user_id::text FROM oauth_identities WHERE provider=$1 AND provider_subject=$2`, provider, identity.Subject).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, identity.Email).Scan(new(string))
		if err == nil {
			return "", "", "", errEmailConflict
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", "", err
		}
		userID = newUUID()
		var verified any
		if identity.EmailVerified {
			verified = time.Now()
		}
		first, last := nullableTrim(identity.FirstName), nullableTrim(identity.LastName)
		_, err = tx.Exec(ctx, `INSERT INTO users(id,email,email_verified_at,first_name,last_name,avatar_kind,avatar_ref) VALUES($1,$2,$3,$4,$5,'preset',$6)`, userID, identity.Email, verified, first, last, randomPreset())
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return "", "", "", errEmailConflict
			}
			return "", "", "", err
		}
		_, err = tx.Exec(ctx, `INSERT INTO oauth_identities(id,user_id,provider,provider_subject) VALUES($1,$2,$3,$4)`, newUUID(), userID, provider, identity.Subject)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), userID)
		}
		if err != nil {
			return "", "", "", err
		}
	} else if err != nil {
		return "", "", "", err
	}
	token, csrf, err := a.createSession(ctx, tx, userID, oldToken)
	if err != nil {
		return "", "", "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", "", err
	}
	return userID, token, csrf, nil
}

func nullableTrim(value string) any {
	value = cleanText(value)
	if value == "" {
		return nil
	}
	return value
}

func randomPreset() string {
	n, _ := randomInt(10)
	if n < 5 {
		return "male-0" + string(rune('1'+n))
	}
	return "female-0" + string(rune('1'+n-5))
}

func subtleString(a, b string) int {
	if len(a) != len(b) {
		return 0
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b))
}
