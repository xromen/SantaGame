package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type registerRequest struct {
	Email     string          `json:"email"`
	Password  string          `json:"password"`
	FirstName string          `json:"firstName"`
	LastName  string          `json:"lastName"`
	Gender    string          `json:"gender"`
	BirthDate string          `json:"birthDate"`
	AvatarID  json.RawMessage `json:"avatarId"`
}

func (a *app) register(w http.ResponseWriter, r *http.Request) {
	if !a.requireOrigin(w, r) {
		return
	}
	var input registerRequest
	if !decodeJSON(w, r, &input) {
		return
	}
	if !a.rateAllowed(w, r, input.Email, 5) {
		return
	}
	input.Email = normalizeEmail(input.Email)
	if !validEmail(input.Email) || cleanText(input.FirstName) == "" || cleanText(input.LastName) == "" || len([]rune(input.FirstName)) > 100 || len([]rune(input.LastName)) > 100 || !validGender(input.Gender) || !validBirthDate(input.BirthDate) {
		writeError(w, http.StatusBadRequest, "validation_failed", "Проверьте email и данные профиля")
		return
	}
	if err := validatePassword(input.Password); err != nil {
		writeError(w, 400, "validation_failed", err.Error())
		return
	}
	avatarID := avatarPreset(input.Gender)
	if len(input.AvatarID) > 0 {
		var selectedAvatarID string
		if err := json.Unmarshal(input.AvatarID, &selectedAvatarID); err != nil || !validAvatarID(selectedAvatarID) {
			writeError(w, http.StatusBadRequest, "validation_failed", "Выберите один из готовых аватаров")
			return
		}
		avatarID = selectedAvatarID
	}
	passwordHash, err := hashPassword(input.Password)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать аккаунт")
		return
	}
	userID := newUUID()
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать аккаунт")
		return
	}
	defer tx.Rollback(r.Context())
	_, err = tx.Exec(r.Context(), `INSERT INTO users(id,email,first_name,last_name,gender,birth_date,avatar_kind,avatar_ref) VALUES($1,$2,$3,$4,$5,$6,'preset',$7)`, userID, input.Email, cleanText(input.FirstName), cleanText(input.LastName), input.Gender, input.BirthDate, avatarID)
	if err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2)`, userID, passwordHash)
	}
	if err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), userID)
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "email_conflict", "Этот email уже зарегистрирован")
			return
		}
		writeError(w, 500, "internal_error", "Не удалось создать аккаунт")
		return
	}
	oldToken := sessionCookie(r)
	raw, csrf, err := a.createSession(r.Context(), tx, userID, oldToken)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать сессию")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать аккаунт")
		return
	}
	u, err := a.loadUser(r.Context(), a.db, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить аккаунт")
		return
	}
	a.setSessionCookies(w, raw, csrf)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "csrfToken": csrf})
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	if !a.requireOrigin(w, r) {
		return
	}
	var input struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !a.rateAllowed(w, r, input.Email, 8) {
		return
	}
	input.Email = normalizeEmail(input.Email)
	if !validEmail(input.Email) || len(input.Password) == 0 || len(input.Password) > 128 {
		writeError(w, 401, "unauthorized", "Email или пароль неверны")
		return
	}
	var userID, encoded string
	err := a.db.QueryRow(r.Context(), `SELECT u.id::text,pc.password_hash FROM users u JOIN password_credentials pc ON pc.user_id=u.id WHERE u.email=$1`, input.Email).Scan(&userID, &encoded)
	if err != nil || !verifyPassword(encoded, input.Password) {
		writeError(w, 401, "unauthorized", "Email или пароль неверны")
		return
	}
	raw, csrf, err := a.rotateSession(r.Context(), userID, sessionCookie(r))
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось войти")
		return
	}
	u, err := a.loadUser(r.Context(), a.db, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось войти")
		return
	}
	a.setSessionCookies(w, raw, csrf)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "csrfToken": csrf})
}

func (a *app) authSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("santa_session")
	if err != nil {
		writeJSON(w, 200, map[string]any{"user": nil})
		return
	}
	if len(cookie.Value) > 128 {
		clearSessionCookie(w, strings.HasPrefix(a.cfg.PublicOrigin, "https://"))
		writeJSON(w, 200, map[string]any{"user": nil})
		return
	}
	var userID string
	var storedCSRFHash []byte
	err = a.db.QueryRow(r.Context(), `SELECT user_id::text,csrf_token_hash FROM user_sessions WHERE token_hash=$1 AND revoked_at IS NULL AND expires_at>now()`, tokenHash(cookie.Value)).Scan(&userID, &storedCSRFHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			clearSessionCookie(w, strings.HasPrefix(a.cfg.PublicOrigin, "https://"))
			writeJSON(w, 200, map[string]any{"user": nil})
		} else {
			writeError(w, 500, "internal_error", "Не удалось загрузить сессию")
		}
		return
	}
	csrfCookie, csrfErr := r.Cookie("santa_csrf")
	csrf := ""
	if csrfErr == nil && len(csrfCookie.Value) <= 128 && subtle.ConstantTimeCompare(tokenHash(csrfCookie.Value), storedCSRFHash) == 1 {
		csrf = csrfCookie.Value
	}
	if csrf == "" {
		csrf, err = randomToken(32)
		if err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить сессию")
			return
		}
		_, err = a.db.Exec(r.Context(), `UPDATE user_sessions SET csrf_token_hash=$1 WHERE token_hash=$2 AND revoked_at IS NULL`, tokenHash(csrf), tokenHash(cookie.Value))
		if err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить сессию")
			return
		}
		a.setCSRFCookie(w, csrf)
	}
	u, err := a.loadUser(r.Context(), a.db, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить сессию")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u, "csrfToken": csrf})
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	cookie, _ := r.Cookie("santa_session")
	_, _ = a.db.Exec(r.Context(), `UPDATE user_sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL`, tokenHash(cookie.Value))
	clearSessionCookie(w, strings.HasPrefix(a.cfg.PublicOrigin, "https://"))
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) requestPasswordReset(w http.ResponseWriter, r *http.Request) {
	if !a.requireOrigin(w, r) {
		return
	}
	var input struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !a.rateAllowed(w, r, input.Email, 5) {
		return
	}
	input.Email = normalizeEmail(input.Email)
	if validEmail(input.Email) {
		var userID string
		if err := a.db.QueryRow(r.Context(), `SELECT id::text FROM users WHERE email=$1`, input.Email).Scan(&userID); err == nil {
			token, tokenErr := randomToken(32)
			if tokenErr == nil {
				tx, txErr := a.db.Begin(r.Context())
				if txErr == nil {
					_, txErr = tx.Exec(r.Context(), `UPDATE auth_tokens SET used_at=now() WHERE user_id=$1 AND purpose='password_reset' AND used_at IS NULL`, userID)
					if txErr == nil {
						_, txErr = tx.Exec(r.Context(), `INSERT INTO auth_tokens(id,user_id,purpose,token_hash,expires_at) VALUES($1,$2,'password_reset',$3,now()+interval '30 minutes')`, newUUID(), userID, tokenHash(token))
					}
					if txErr == nil {
						txErr = tx.Commit(r.Context())
					} else {
						_ = tx.Rollback(r.Context())
					}
					if txErr == nil {
						link := a.cfg.PublicOrigin + "/reset-password?token=" + url.QueryEscape(token)
						body := "Для смены пароля откройте ссылку в течение 30 минут:\n\n" + link + "\n\nЕсли вы не запрашивали смену пароля, проигнорируйте это письмо."
						go func(email, subject, message string) {
							mailCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							defer cancel()
							if err := a.sendMail(mailCtx, email, subject, message); err != nil {
								log.Printf("password reset email delivery failed")
							}
						}(input.Email, "Сброс пароля Тайного Санты", body)
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": "Если аккаунт с таким email существует, мы отправили инструкцию по восстановлению"})
}

func (a *app) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !a.requireOrigin(w, r) {
		return
	}
	var input struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !a.rateAllowed(w, r, "", 8) {
		return
	}
	if len(input.Token) < 40 || len(input.Token) > 128 || validatePassword(input.NewPassword) != nil {
		writeError(w, 400, "validation_failed", "Проверьте токен и новый пароль")
		return
	}
	newHash, err := hashPassword(input.NewPassword)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось обновить пароль")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось обновить пароль")
		return
	}
	defer tx.Rollback(r.Context())
	var tokenID, userID string
	err = tx.QueryRow(r.Context(), `SELECT id::text,user_id::text FROM auth_tokens WHERE token_hash=$1 AND purpose='password_reset' AND used_at IS NULL AND expires_at>now() FOR UPDATE`, tokenHash(input.Token)).Scan(&tokenID, &userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 400, "validation_failed", "Ссылка недействительна или истекла")
		} else {
			writeError(w, 500, "internal_error", "Не удалось обновить пароль")
		}
		return
	}
	_, err = tx.Exec(r.Context(), `UPDATE auth_tokens SET used_at=now() WHERE user_id=$1 AND purpose='password_reset' AND used_at IS NULL`, userID)
	if err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO password_credentials(user_id,password_hash,changed_at) VALUES($1,$2,now()) ON CONFLICT(user_id) DO UPDATE SET password_hash=EXCLUDED.password_hash,changed_at=now()`, userID, newHash)
	}
	if err == nil {
		_, err = tx.Exec(r.Context(), `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось обновить пароль")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось обновить пароль")
		return
	}
	clearSessionCookie(w, strings.HasPrefix(a.cfg.PublicOrigin, "https://"))
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) changePassword(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if err := validatePassword(input.NewPassword); err != nil {
		writeError(w, 400, "validation_failed", err.Error())
		return
	}
	var current string
	err := a.db.QueryRow(r.Context(), `SELECT password_hash FROM password_credentials WHERE user_id=$1`, s.UserID).Scan(&current)
	if err == nil && !verifyPassword(current, input.CurrentPassword) {
		writeError(w, 401, "unauthorized", "Текущий пароль неверен")
		return
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "internal_error", "Не удалось проверить пароль")
		return
	}
	if errors.Is(err, pgx.ErrNoRows) && input.CurrentPassword != "" {
		writeError(w, 400, "validation_failed", "Для аккаунта без пароля укажите только новый пароль")
		return
	}
	newHash, err := hashPassword(input.NewPassword)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	newToken, newCSRF, err := a.rotatePasswordSession(r.Context(), s.UserID, newHash)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	a.setSessionCookies(w, newToken, newCSRF)
	w.Header().Set("X-CSRF-Token", newCSRF)
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) rotatePasswordSession(ctx context.Context, userID, hash string) (string, string, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `INSERT INTO password_credentials(user_id,password_hash,changed_at) VALUES($2,$1,now()) ON CONFLICT(user_id) DO UPDATE SET password_hash=EXCLUDED.password_hash,changed_at=now()`, hash, userID); err != nil {
		return "", "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID); err != nil {
		return "", "", err
	}
	token, csrf, err := a.createSession(ctx, tx, userID, "")
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return token, csrf, nil
}

func validEmail(email string) bool {
	if len(email) < 3 || len(email) > 320 || strings.ContainsAny(email, "\r\n") {
		return false
	}
	parsed, err := mail.ParseAddress(email)
	return err == nil && strings.EqualFold(parsed.Address, email) && strings.Contains(email, "@")
}

func validGender(gender string) bool {
	return gender == "male" || gender == "female" || gender == "unspecified"
}

func validBirthDate(value string) bool {
	date, err := time.Parse("2006-01-02", value)
	return err == nil && !date.After(time.Now()) && date.Format("2006-01-02") == value
}

func sessionCookie(r *http.Request) string {
	cookie, err := r.Cookie("santa_session")
	if err != nil {
		return ""
	}
	return cookie.Value
}
