package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type config struct {
	HTTPAddr, PublicOrigin, DatabaseURL, UploadDir, MigrationsDir string
	GoogleClientID, GoogleSecret, YandexClientID, YandexSecret    string
}

type app struct {
	cfg   config
	db    *pgxpool.Pool
	rates *rateLimiter
}

type user struct {
	ID              string   `json:"id"`
	Email           string   `json:"email"`
	Role            string   `json:"role"`
	HasPassword     bool     `json:"hasPassword"`
	AuthMethods     []string `json:"authMethods,omitempty"`
	FirstName       *string  `json:"firstName"`
	LastName        *string  `json:"lastName"`
	Gender          *string  `json:"gender"`
	BirthDate       *string  `json:"birthDate"`
	AvatarURL       string   `json:"avatarUrl"`
	ProfileComplete bool     `json:"profileComplete"`
}

type session struct {
	UserID string
	CSRF   []byte
}

type apiError struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func newApp(cfg config, db *pgxpool.Pool) *app {
	return &app{cfg: cfg, db: db, rates: newRateLimiter()}
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /api/auth/session", a.authSession)
	mux.HandleFunc("POST /api/auth/register", a.register)
	mux.HandleFunc("POST /api/auth/login", a.login)
	mux.HandleFunc("POST /api/auth/logout", a.logout)
	mux.HandleFunc("GET /api/auth/oauth/{provider}/start", a.oauthStart)
	mux.HandleFunc("GET /api/auth/oauth/{provider}/callback", a.oauthCallback)
	mux.HandleFunc("POST /api/auth/password", a.changePassword)
	mux.HandleFunc("POST /api/auth/password/reset", a.completePasswordReset)
	mux.HandleFunc("GET /api/profile", a.getProfile)
	mux.HandleFunc("PATCH /api/profile", a.patchProfile)
	mux.HandleFunc("PUT /api/profile/avatar/preset", a.chooseAvatar)
	mux.HandleFunc("POST /api/profile/avatar", a.uploadAvatar)
	mux.HandleFunc("GET /api/avatars/{avatarID}", a.getUploadedAvatar)
	mux.HandleFunc("GET /api/games", a.listGames)
	mux.HandleFunc("POST /api/games", a.createGame)
	mux.HandleFunc("GET /api/games/{gameID}", a.getGame)
	mux.HandleFunc("GET /api/games/{gameID}/participants", a.listParticipants)
	mux.HandleFunc("DELETE /api/games/{gameID}/participants/me", a.leaveGame)
	mux.HandleFunc("DELETE /api/games/{gameID}/participants/{participantID}", a.removeParticipant)
	mux.HandleFunc("GET /api/games/{gameID}/exclusions", a.getExclusions)
	mux.HandleFunc("PUT /api/games/{gameID}/exclusions", a.putExclusions)
	mux.HandleFunc("POST /api/games/{gameID}/invites", a.createInvite)
	mux.HandleFunc("DELETE /api/games/{gameID}/invites/active", a.revokeInvite)
	mux.HandleFunc("GET /api/invites/{token}", a.getInvite)
	mux.HandleFunc("POST /api/invites/{token}/accept", a.acceptInvite)
	mux.HandleFunc("GET /api/games/{gameID}/wishlist/me", a.getWishlist)
	mux.HandleFunc("PUT /api/games/{gameID}/wishlist/me", a.putWishlist)
	mux.HandleFunc("POST /api/games/{gameID}/draw", a.drawGame)
	mux.HandleFunc("GET /api/games/{gameID}/assignment/me", a.getAssignment)
	mux.HandleFunc("GET /api/admin/users", a.adminUsers)
	mux.HandleFunc("GET /api/admin/users/{userID}", a.adminGetUser)
	mux.HandleFunc("PATCH /api/admin/users/{userID}", a.adminPatchUser)
	mux.HandleFunc("PUT /api/admin/users/{userID}/role", a.adminSetRole)
	mux.HandleFunc("POST /api/admin/users/{userID}/password/reset", a.adminResetPassword)
	mux.HandleFunc("GET /api/admin/games", a.adminGames)
	mux.HandleFunc("GET /api/admin/games/{gameID}", a.adminGetGame)
	mux.HandleFunc("DELETE /api/admin/games/{gameID}/participants/{participantID}", a.adminRemoveParticipant)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка")
			}
		}()
		mux.ServeHTTP(w, r)
	})
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if a.db.Ping(ctx) != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *app) originOK(r *http.Request) bool {
	return strings.TrimRight(r.Header.Get("Origin"), "/") == a.cfg.PublicOrigin
}

func (a *app) requireOrigin(w http.ResponseWriter, r *http.Request) bool {
	if !a.originOK(r) {
		writeError(w, http.StatusForbidden, "forbidden", "Недопустимый источник запроса")
		return false
	}
	return true
}

func (a *app) requireSession(w http.ResponseWriter, r *http.Request) (session, bool) {
	cookie, err := r.Cookie("santa_session")
	if err != nil || len(cookie.Value) > 128 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Войдите в аккаунт")
		return session{}, false
	}
	var s session
	var csrfHash []byte
	err = a.db.QueryRow(r.Context(), `SELECT user_id::text, csrf_token_hash FROM user_sessions WHERE token_hash=$1 AND revoked_at IS NULL AND expires_at>now()`, tokenHash(cookie.Value)).Scan(&s.UserID, &csrfHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Войдите в аккаунт")
		} else {
			writeError(w, http.StatusInternalServerError, "internal_error", "Не удалось проверить сессию")
		}
		return session{}, false
	}
	s.CSRF = csrfHash
	return s, true
}

func (a *app) requireCSRF(w http.ResponseWriter, r *http.Request, s session) bool {
	if !a.requireOrigin(w, r) {
		return false
	}
	provided := tokenHash(r.Header.Get("X-CSRF-Token"))
	if len(r.Header.Get("X-CSRF-Token")) > 128 || subtle.ConstantTimeCompare(provided, s.CSRF) != 1 {
		writeError(w, http.StatusForbidden, "forbidden", "Недопустимый CSRF-токен")
		return false
	}
	return true
}

func (a *app) requireCreator(w http.ResponseWriter, r *http.Request, gameID, userID string) bool {
	var creator string
	err := a.db.QueryRow(r.Context(), `SELECT creator_id::text FROM games WHERE id=$1`, gameID).Scan(&creator)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "Игра не найдена")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Не удалось загрузить игру")
		return false
	}
	if creator != userID {
		writeError(w, http.StatusForbidden, "forbidden", "Доступно только создателю игры")
		return false
	}
	return true
}

func (a *app) requireMember(w http.ResponseWriter, r *http.Request, gameID, userID string) bool {
	var exists bool
	err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM game_members WHERE game_id=$1 AND user_id=$2)`, gameID, userID).Scan(&exists)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Не удалось загрузить игру")
		return false
	}
	if !exists {
		writeError(w, http.StatusNotFound, "not_found", "Игра не найдена")
		return false
	}
	return true
}

func validGameID(w http.ResponseWriter, r *http.Request, gameID string) bool {
	if validUUID(gameID) {
		return true
	}
	writeError(w, http.StatusNotFound, "not_found", "Игра не найдена")
	return false
}

func (a *app) createSession(ctx context.Context, tx pgx.Tx, userID string, oldToken string) (string, string, error) {
	if oldToken != "" {
		_, _ = tx.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL`, tokenHash(oldToken))
	}
	raw, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	csrf, err := randomToken(32)
	if err != nil {
		return "", "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO user_sessions(id,user_id,token_hash,csrf_token_hash,expires_at) VALUES($1,$2,$3,$4,now()+interval '7 days')`, newUUID(), userID, tokenHash(raw), tokenHash(csrf))
	return raw, csrf, err
}

func (a *app) rotateSession(ctx context.Context, userID string, oldToken string) (string, string, error) {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(ctx)
	raw, csrf, err := a.createSession(ctx, tx, userID, oldToken)
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return raw, csrf, nil
}

func (a *app) setSessionCookie(w http.ResponseWriter, value string) {
	http.SetCookie(w, &http.Cookie{Name: "santa_session", Value: value, Path: "/api", HttpOnly: true, Secure: strings.HasPrefix(a.cfg.PublicOrigin, "https://"), SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(7 * 24 * time.Hour), MaxAge: 7 * 24 * 60 * 60})
}

func (a *app) setCSRFCookie(w http.ResponseWriter, value string) {
	http.SetCookie(w, &http.Cookie{Name: "santa_csrf", Value: value, Path: "/api", Secure: strings.HasPrefix(a.cfg.PublicOrigin, "https://"), SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(7 * 24 * time.Hour), MaxAge: 7 * 24 * 60 * 60})
}

func (a *app) setSessionCookies(w http.ResponseWriter, sessionToken, csrfToken string) {
	a.setSessionCookie(w, sessionToken)
	a.setCSRFCookie(w, csrfToken)
}

func clearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: "santa_session", Value: "", Path: "/api", HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, Expires: time.Unix(1, 0), MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "santa_csrf", Value: "", Path: "/api", Secure: secure, SameSite: http.SameSiteLaxMode, Expires: time.Unix(1, 0), MaxAge: -1})
}

func oauthStateCookieName(provider string) string { return "santa_oauth_state_" + provider }

func oauthCallbackPath(provider string) string { return "/api/auth/oauth/" + provider + "/callback" }

func (a *app) setOAuthStateCookie(w http.ResponseWriter, provider, state string) {
	if provider != "google" && provider != "yandex" {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName(provider), Value: state, Path: oauthCallbackPath(provider), HttpOnly: true, Secure: strings.HasPrefix(a.cfg.PublicOrigin, "https://"), SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(10 * time.Minute), MaxAge: 600})
}

func (a *app) clearOAuthStateCookie(w http.ResponseWriter, provider string) {
	if provider != "google" && provider != "yandex" {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName(provider), Value: "", Path: oauthCallbackPath(provider), HttpOnly: true, Secure: strings.HasPrefix(a.cfg.PublicOrigin, "https://"), SameSite: http.SameSiteLaxMode, Expires: time.Unix(1, 0), MaxAge: -1})
}

func (a *app) loadUser(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, userID string) (user, error) {
	var u user
	var first, last, gender pgtype.Text
	var birth pgtype.Date
	var hasPassword bool
	var kind, ref string
	err := q.QueryRow(ctx, `SELECT u.id::text,u.email,u.first_name,u.last_name,u.gender,u.birth_date,u.avatar_kind,u.avatar_ref,u.role,EXISTS(SELECT 1 FROM password_credentials pc WHERE pc.user_id=u.id) FROM users u WHERE u.id=$1`, userID).Scan(&u.ID, &u.Email, &first, &last, &gender, &birth, &kind, &ref, &u.Role, &hasPassword)
	if err != nil {
		return user{}, err
	}
	u.HasPassword = hasPassword
	if first.Valid {
		value := first.String
		u.FirstName = &value
	}
	if last.Valid {
		value := last.String
		u.LastName = &value
	}
	if gender.Valid {
		value := gender.String
		u.Gender = &value
	}
	if birth.Valid {
		value := birth.Time.Format("2006-01-02")
		u.BirthDate = &value
	}
	u.AvatarURL = avatarURL(kind, ref)
	u.ProfileComplete = u.FirstName != nil && u.LastName != nil && u.Gender != nil && u.BirthDate != nil
	return u, nil
}

func avatarURL(kind, ref string) string {
	if kind == "upload" {
		return "/api/avatars/" + url.PathEscape(ref)
	}
	return "/avatars/" + url.PathEscape(ref) + ".png"
}

func avatarPreset(gender string) string {
	prefix := gender
	if prefix != "male" && prefix != "female" {
		return randomPreset()
	}
	n, _ := randomInt(5)
	return fmt.Sprintf("%s-%02d", prefix, n+1)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]apiError{"error": {Code: code, Message: message}})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "JSON-запрос превышает 4 MiB")
			return false
		}
		writeError(w, http.StatusBadRequest, "validation_failed", "Некорректный JSON")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "validation_failed", "В запросе должно быть одно JSON-значение")
		return false
	}
	return true
}

func randomToken(size int) (string, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func randomInt(max int) (int, error) {
	if max <= 0 {
		return 0, errors.New("invalid random range")
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return 0, err
	}
	var n uint64
	for _, v := range b {
		n = (n << 8) | uint64(v)
	}
	return int(n % uint64(max)), nil
}

func tokenHash(token string) []byte { sum := sha256.Sum256([]byte(token)); return sum[:] }

func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func validUUID(value string) bool { return uuidRE.MatchString(value) }

func normalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

func cleanText(s string) string { return strings.TrimSpace(s) }

func trimOrigin(origin string) (string, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("PUBLIC_ORIGIN must be an HTTP(S) origin")
	}
	host := strings.ToLower(parsed.Hostname())
	isLocal := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if parsed.Scheme != "https" && !isLocal {
		return "", errors.New("PUBLIC_ORIGIN must use HTTPS outside localhost")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	return strings.TrimRight(parsed.String(), "/"), nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func clientIP(r *http.Request) string {
	// Nginx overwrites X-Real-IP and API is only reachable inside the Compose network.
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(ip) != nil {
		return ip
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func validateLocalReturnTo(value string) string {
	if len(value) == 0 || len(value) > 2048 || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.Contains(value, "\\") {
		return "/"
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "/"
	}
	path := parsed.Path
	if path == "/" || path == "/profile" || path == "/create-game" || path == "/invite" {
		return path
	}
	if strings.HasPrefix(path, "/games/") && validUUID(strings.TrimPrefix(path, "/games/")) {
		return path
	}
	if strings.HasPrefix(path, "/invite/") {
		token := strings.TrimPrefix(path, "/invite/")
		if len(token) == 43 && tokenRE.MatchString(token) {
			return path
		}
	}
	return "/"
}
