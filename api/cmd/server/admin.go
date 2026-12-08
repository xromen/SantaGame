package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *app) requireAdmin(w http.ResponseWriter, r *http.Request) (session, bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	s, ok := a.requireSession(w, r)
	if !ok {
		return session{}, false
	}
	var role string
	if err := a.db.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1`, s.UserID).Scan(&role); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Войдите в аккаунт")
			return session{}, false
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "Не удалось проверить роль пользователя")
		return session{}, false
	}
	if role != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Доступно только администраторам")
		return session{}, false
	}
	return s, true
}

func (a *app) adminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT u.id::text,u.email,u.first_name,u.last_name,u.gender,u.birth_date,u.avatar_kind,u.avatar_ref,u.role,
		EXISTS(SELECT 1 FROM password_credentials pc WHERE pc.user_id=u.id),u.created_at
		FROM users u ORDER BY u.created_at DESC,u.id`)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователей")
		return
	}
	defer rows.Close()
	users := make([]map[string]any, 0)
	for rows.Next() {
		var id, email, kind, ref, role string
		var first, last, gender, birth *string
		var hasPassword bool
		var created time.Time
		if err := rows.Scan(&id, &email, &first, &last, &gender, &birth, &kind, &ref, &role, &hasPassword, &created); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить пользователей")
			return
		}
		users = append(users, map[string]any{"id": id, "email": email, "firstName": first, "lastName": last, "gender": gender, "birthDate": birth, "avatarUrl": avatarURL(kind, ref), "role": role, "hasPassword": hasPassword, "createdAt": created})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователей")
		return
	}
	writeJSON(w, 200, map[string]any{"users": users})
}

func (a *app) adminGetUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	userID := r.PathValue("userID")
	if !validUUID(userID) {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	var role string
	if err := a.db.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1`, userID).Scan(&role); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "not_found", "Пользователь не найден")
		} else {
			writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		}
		return
	}
	u, err := a.loadUser(r.Context(), a.db, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	u.Role = role
	u.AuthMethods, err = a.loadAuthMethods(r.Context(), userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT g.id::text,g.name,g.state,COALESCE(w.wants,''),COALESCE(w.avoids,''),COALESCE(w.confirmed,false),
		COALESCE(r.id::text,''),COALESCE(r.first_name,''),COALESCE(r.last_name,'')
		FROM game_members m JOIN games g ON g.id=m.game_id
		LEFT JOIN wishlists w ON w.game_id=m.game_id AND w.user_id=m.user_id
		LEFT JOIN assignments x ON x.game_id=m.game_id AND x.giver_id=m.user_id AND g.state='drawn'
		LEFT JOIN users r ON r.id=x.recipient_id
		WHERE m.user_id=$1 ORDER BY g.created_at DESC,g.id`, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры пользователя")
		return
	}
	defer rows.Close()
	games := make([]map[string]any, 0)
	for rows.Next() {
		var id, name, state, wants, avoids, recipientID, first, last string
		var confirmed bool
		if err := rows.Scan(&id, &name, &state, &wants, &avoids, &confirmed, &recipientID, &first, &last); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить игры пользователя")
			return
		}
		var recipient any
		if recipientID != "" {
			recipient = map[string]string{"id": recipientID, "firstName": first, "lastName": last}
		}
		games = append(games, map[string]any{"game": map[string]string{"id": id, "name": name, "state": state}, "wishlist": map[string]any{"wants": wants, "avoids": avoids, "confirmed": confirmed}, "recipient": recipient})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры пользователя")
		return
	}
	var adminCount int
	if err := a.db.QueryRow(r.Context(), `SELECT count(*)::int FROM users WHERE role='admin'`).Scan(&adminCount); err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u, "games": games, "adminCount": adminCount})
}

func (a *app) adminPatchUser(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireAdmin(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	userID := r.PathValue("userID")
	if !validUUID(userID) {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	var fields map[string]string
	if !decodeJSON(w, r, &fields) {
		return
	}
	if len(fields) == 0 {
		writeError(w, 400, "validation_failed", "Укажите поля для изменения")
		return
	}
	for key := range fields {
		if key != "firstName" && key != "lastName" && key != "gender" && key != "birthDate" {
			writeError(w, 400, "validation_failed", "Можно менять только профильные поля пользователя")
			return
		}
	}
	for _, key := range []string{"firstName", "lastName"} {
		if value, ok := fields[key]; ok && (cleanText(value) == "" || len([]rune(value)) > 100) {
			writeError(w, 400, "validation_failed", "Имя и фамилия должны содержать от 1 до 100 символов")
			return
		}
	}
	if value, ok := fields["gender"]; ok && !validGender(value) {
		writeError(w, 400, "validation_failed", "Укажите допустимый пол")
		return
	}
	if value, ok := fields["birthDate"]; ok && !validBirthDate(value) {
		writeError(w, 400, "validation_failed", "Укажите корректную дату рождения")
		return
	}
	var birthDate any
	if value, ok := fields["birthDate"]; ok {
		birthDate = value
	}
	result, err := a.db.Exec(r.Context(), `UPDATE users SET
		first_name=CASE WHEN $2 THEN $3 ELSE first_name END,
		last_name=CASE WHEN $4 THEN $5 ELSE last_name END,
		gender=CASE WHEN $6 THEN $7 ELSE gender END,
		birth_date=CASE WHEN $8 THEN $9::date ELSE birth_date END,
		updated_at=now() WHERE id=$1`, userID, has(fields, "firstName"), cleanText(fields["firstName"]), has(fields, "lastName"), cleanText(fields["lastName"]), has(fields, "gender"), fields["gender"], has(fields, "birthDate"), birthDate)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить данные пользователя")
		return
	}
	if result.RowsAffected() == 0 {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	u, err := a.loadUser(r.Context(), a.db, userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	var role string
	if err := a.db.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1`, userID).Scan(&role); err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	u.Role = role
	u.AuthMethods, err = a.loadAuthMethods(r.Context(), userID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить пользователя")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u})
}

func (a *app) loadAuthMethods(ctx context.Context, userID string) ([]string, error) {
	rows, err := a.db.Query(ctx, `SELECT method FROM (
		SELECT 'email' AS method WHERE EXISTS(SELECT 1 FROM password_credentials WHERE user_id=$1)
		UNION SELECT provider FROM oauth_identities WHERE user_id=$1
	) methods ORDER BY CASE method WHEN 'email' THEN 0 WHEN 'google' THEN 1 ELSE 2 END`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	methods := make([]string, 0, 2)
	for rows.Next() {
		var method string
		if err := rows.Scan(&method); err != nil {
			return nil, err
		}
		methods = append(methods, method)
	}
	return methods, rows.Err()
}

func (a *app) adminSetRole(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireAdmin(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	userID := r.PathValue("userID")
	if !validUUID(userID) {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	var input struct {
		Role string `json:"role"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Role != "user" && input.Role != "admin" {
		writeError(w, 400, "validation_failed", "Допустимые роли: user, admin")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить роль")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(82142711)`); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить роль")
		return
	}
	var actorRole string
	if err := tx.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1 FOR UPDATE`, s.UserID).Scan(&actorRole); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Войдите в аккаунт")
		} else {
			writeError(w, 500, "internal_error", "РќРµ СѓРґР°Р»РѕСЃСЊ РёР·РјРµРЅРёС‚СЊ СЂРѕР»СЊ")
		}
		return
	}
	if actorRole != "admin" {
		writeError(w, http.StatusForbidden, "forbidden", "Доступно только администраторам")
		return
	}
	var current string
	if err := tx.QueryRow(r.Context(), `SELECT role FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&current); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "not_found", "Пользователь не найден")
		} else {
			writeError(w, 500, "internal_error", "Не удалось изменить роль")
		}
		return
	}
	if current == "admin" && input.Role != "admin" {
		if userID == s.UserID {
			writeError(w, 409, "self_demotion", "Нельзя снять роль у текущего администратора")
			return
		}
		var admins int
		if err := tx.QueryRow(r.Context(), `SELECT count(*)::int FROM users WHERE role='admin'`).Scan(&admins); err != nil {
			writeError(w, 500, "internal_error", "Не удалось проверить администраторов")
			return
		}
		if admins <= 1 {
			writeError(w, 409, "last_admin", "Нельзя снять роль у последнего администратора")
			return
		}
	}
	if _, err := tx.Exec(r.Context(), `UPDATE users SET role=$2,updated_at=now() WHERE id=$1`, userID, input.Role); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить роль")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить роль")
		return
	}
	writeJSON(w, 200, map[string]string{"id": userID, "role": input.Role})
}

func (a *app) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireAdmin(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	userID := r.PathValue("userID")
	if !validUUID(userID) {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	var exists bool
	if err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)`, userID).Scan(&exists); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	if !exists {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	}
	token, err := randomToken(32)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	defer tx.Rollback(r.Context())
	var lockedUserID string
	if err := tx.QueryRow(r.Context(), `SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&lockedUserID); errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "not_found", "Пользователь не найден")
		return
	} else if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	if _, err = tx.Exec(r.Context(), `UPDATE auth_tokens SET used_at=now() WHERE user_id=$1 AND purpose='password_reset' AND used_at IS NULL`, userID); err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO auth_tokens(id,user_id,purpose,token_hash,expires_at) VALUES($1,$2,'password_reset',$3,'infinity')`, newUUID(), userID, tokenHash(token))
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сбросить пароль")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"token": token})
}

func (a *app) completePasswordReset(w http.ResponseWriter, r *http.Request) {
	if !a.requireOrigin(w, r) {
		return
	}
	if !a.rateAllowed(w, r, "", 8) {
		return
	}
	var input struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len(input.Token) > 128 || input.Token == "" {
		writeError(w, 400, "validation_failed", "Ссылка сброса недействительна")
		return
	}
	if err := validatePassword(input.NewPassword); err != nil {
		writeError(w, 400, "validation_failed", err.Error())
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	defer tx.Rollback(r.Context())
	var userID string
	err = tx.QueryRow(r.Context(), `SELECT user_id::text FROM auth_tokens WHERE token_hash=$1 AND purpose='password_reset' AND used_at IS NULL AND expires_at>now() FOR UPDATE`, tokenHash(input.Token)).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 400, "invalid_token", "Ссылка сброса недействительна или истекла")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	hash, err := hashPassword(input.NewPassword)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO password_credentials(user_id,password_hash) VALUES($1,$2) ON CONFLICT(user_id) DO UPDATE SET password_hash=EXCLUDED.password_hash,changed_at=now()`, userID, hash); err == nil {
		_, err = tx.Exec(r.Context(), `UPDATE auth_tokens SET used_at=now() WHERE user_id=$1 AND purpose='password_reset' AND used_at IS NULL`, userID)
	}
	if err == nil {
		_, err = tx.Exec(r.Context(), `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить пароль")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) adminGames(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT g.id::text,g.name,g.state,g.creator_id::text,COALESCE(u.first_name,'')||' '||COALESCE(u.last_name,''),count(m.user_id)::int,g.created_at
		FROM games g JOIN users u ON u.id=g.creator_id JOIN game_members m ON m.game_id=g.id
		GROUP BY g.id,u.first_name,u.last_name ORDER BY g.created_at DESC,g.id`)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры")
		return
	}
	defer rows.Close()
	games := make([]map[string]any, 0)
	for rows.Next() {
		var id, name, state, creatorID, creatorName string
		var count int
		var created time.Time
		if err := rows.Scan(&id, &name, &state, &creatorID, &creatorName, &count, &created); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить игры")
			return
		}
		games = append(games, map[string]any{"id": id, "name": name, "state": state, "creator": map[string]string{"id": creatorID, "name": strings.TrimSpace(creatorName)}, "memberCount": count, "createdAt": created})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры")
		return
	}
	writeJSON(w, 200, map[string]any{"games": games})
}

func (a *app) adminGetGame(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validUUID(gameID) {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	var name, state, creatorID string
	err := a.db.QueryRow(r.Context(), `SELECT name,state,creator_id::text FROM games WHERE id=$1`, gameID).Scan(&name, &state, &creatorID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игру")
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT u.id::text,u.email,COALESCE(u.first_name,''),COALESCE(u.last_name,''),u.avatar_kind,u.avatar_ref,
		(u.id=$2),COALESCE(w.confirmed,false)
		FROM game_members m JOIN users u ON u.id=m.user_id LEFT JOIN wishlists w ON w.game_id=m.game_id AND w.user_id=m.user_id
		WHERE m.game_id=$1 ORDER BY m.joined_at,u.id`, gameID, creatorID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить участников")
		return
	}
	defer rows.Close()
	participants := make([]map[string]any, 0)
	for rows.Next() {
		var id, email, first, last, kind, ref string
		var creator, ready bool
		if err := rows.Scan(&id, &email, &first, &last, &kind, &ref, &creator, &ready); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить участников")
			return
		}
		participants = append(participants, map[string]any{"id": id, "email": email, "firstName": first, "lastName": last, "avatarUrl": avatarURL(kind, ref), "isCreator": creator, "ready": ready, "canRemove": !creator && state == "preparing"})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить участников")
		return
	}
	writeJSON(w, 200, map[string]any{"game": map[string]string{"id": gameID, "name": name, "state": state}, "creatorId": creatorID, "participants": participants})
}

func (a *app) adminRemoveParticipant(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireAdmin(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID, participantID := r.PathValue("gameID"), r.PathValue("participantID")
	if !validUUID(gameID) || !validUUID(participantID) {
		writeError(w, 404, "not_found", "Игра или участник не найдены")
		return
	}
	if !a.removeGameMember(w, r, gameID, participantID, s.UserID, true) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
