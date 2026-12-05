package main

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

type gameSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	MemberCount int    `json:"memberCount"`
	MyReady     bool   `json:"myReady"`
	IsCreator   bool   `json:"isCreator"`
}

func (a *app) listGames(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT g.id::text,g.name,g.state,count(m.user_id)::int,
		COALESCE(bool_or(m.user_id=$1 AND u.first_name IS NOT NULL AND u.last_name IS NOT NULL AND u.gender IS NOT NULL AND u.birth_date IS NOT NULL AND COALESCE(w.confirmed,false)),false),
		(g.creator_id=$1)
		FROM games g JOIN game_members mine ON mine.game_id=g.id AND mine.user_id=$1
		JOIN game_members m ON m.game_id=g.id JOIN users u ON u.id=m.user_id
		LEFT JOIN wishlists w ON w.game_id=g.id AND w.user_id=m.user_id
		GROUP BY g.id ORDER BY g.created_at DESC`, s.UserID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры")
		return
	}
	defer rows.Close()
	games := make([]gameSummary, 0)
	for rows.Next() {
		var item gameSummary
		if err := rows.Scan(&item.ID, &item.Name, &item.State, &item.MemberCount, &item.MyReady, &item.IsCreator); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить игры")
			return
		}
		games = append(games, item)
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить игры")
		return
	}
	writeJSON(w, 200, map[string]any{"games": games})
}

func (a *app) createGame(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > 120 {
		writeError(w, 400, "validation_failed", "Название должно содержать от 1 до 120 символов")
		return
	}
	id := newUUID()
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать игру")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), `INSERT INTO games(id,creator_id,name) VALUES($1,$2,$3)`, id, s.UserID, name); err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO game_members(game_id,user_id) VALUES($1,$2)`, id, s.UserID)
	}
	if err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO wishlists(game_id,user_id) VALUES($1,$2)`, id, s.UserID)
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать игру")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать игру")
		return
	}
	writeJSON(w, 201, map[string]any{"game": map[string]any{"id": id, "name": name, "state": "preparing"}})
}

func (a *app) getGame(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	var name, state string
	var count int
	var ready, wishlistConfirmed, creator, invite bool
	err := a.db.QueryRow(r.Context(), `SELECT g.name,g.state,
		(SELECT count(*) FROM game_members WHERE game_id=g.id)::int,
		(u.first_name IS NOT NULL AND u.last_name IS NOT NULL AND u.gender IS NOT NULL AND u.birth_date IS NOT NULL AND COALESCE(w.confirmed,false)),
		COALESCE(w.confirmed,false),
		(g.creator_id=$2), EXISTS(SELECT 1 FROM game_invites i WHERE i.game_id=g.id AND i.revoked_at IS NULL)
		FROM games g JOIN users u ON u.id=$2 LEFT JOIN wishlists w ON w.game_id=g.id AND w.user_id=$2 WHERE g.id=$1`, gameID, s.UserID).Scan(&name, &state, &count, &ready, &wishlistConfirmed, &creator, &invite)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "not_found", "Игра не найдена")
		} else {
			writeError(w, 500, "internal_error", "Не удалось загрузить игру")
		}
		return
	}
	writeJSON(w, 200, map[string]any{"game": map[string]any{"id": gameID, "name": name, "state": state}, "memberCount": count, "myReady": ready, "myWishlistConfirmed": wishlistConfirmed, "isCreator": creator, "hasActiveInvite": invite})
}

func (a *app) listParticipants(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) {
		return
	}
	if !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT u.id::text,COALESCE(u.first_name,''),COALESCE(u.last_name,''),u.avatar_kind,u.avatar_ref,
		(u.first_name IS NOT NULL AND u.last_name IS NOT NULL AND u.gender IS NOT NULL AND u.birth_date IS NOT NULL AND COALESCE(w.confirmed,false))
		FROM game_members m JOIN users u ON u.id=m.user_id LEFT JOIN wishlists w ON w.game_id=m.game_id AND w.user_id=m.user_id
		WHERE m.game_id=$1 ORDER BY m.joined_at,u.id`, gameID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить участников")
		return
	}
	defer rows.Close()
	participants := make([]map[string]any, 0)
	for rows.Next() {
		var id string
		var first, last, kind, ref string
		var ready bool
		if err := rows.Scan(&id, &first, &last, &kind, &ref, &ready); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить участников")
			return
		}
		participants = append(participants, map[string]any{"id": id, "firstName": first, "lastName": last, "avatarUrl": avatarURL(kind, ref), "ready": ready, "isMe": id == s.UserID})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить участников")
		return
	}
	writeJSON(w, 200, map[string]any{"participants": participants})
}

func (a *app) leaveGame(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	if !a.removeGameMember(w, r, gameID, s.UserID, s.UserID, false) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) removeParticipant(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID, participantID := r.PathValue("gameID"), r.PathValue("participantID")
	if !validGameID(w, r, gameID) || !validUUID(participantID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	if !a.removeGameMember(w, r, gameID, participantID, s.UserID, true) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) removeGameMember(w http.ResponseWriter, r *http.Request, gameID, participantID, actorID string, creatorAction bool) bool {
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить состав игры")
		return false
	}
	defer tx.Rollback(r.Context())
	var state, creator string
	if err = tx.QueryRow(r.Context(), `SELECT state,creator_id::text FROM games WHERE id=$1 FOR UPDATE`, gameID).Scan(&state, &creator); err != nil {
		writeError(w, 404, "not_found", "Игра не найдена")
		return false
	}
	if state != "preparing" {
		writeError(w, 409, "conflict", "Жеребьёвка уже проведена")
		return false
	}
	if creator == participantID {
		writeError(w, 403, "forbidden", "Создатель не может покинуть игру")
		return false
	}
	if !creatorAction && actorID != participantID {
		writeError(w, 403, "forbidden", "Недопустимое действие")
		return false
	}
	for _, query := range []string{
		`DELETE FROM game_exclusions WHERE game_id=$1 AND (participant_low_id=$2 OR participant_high_id=$2)`,
		`DELETE FROM assignments WHERE game_id=$1 AND (giver_id=$2 OR recipient_id=$2)`,
		`DELETE FROM wishlists WHERE game_id=$1 AND user_id=$2`,
	} {
		if _, err = tx.Exec(r.Context(), query, gameID, participantID); err != nil {
			writeError(w, 500, "internal_error", "Не удалось изменить состав игры")
			return false
		}
	}
	if _, err = tx.Exec(r.Context(), `DELETE FROM game_members WHERE game_id=$1 AND user_id=$2`, gameID, participantID); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить состав игры")
		return false
	}
	if err = tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось изменить состав игры")
		return false
	}
	return true
}

func (a *app) getExclusions(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT participant_low_id::text,participant_high_id::text FROM game_exclusions WHERE game_id=$1 ORDER BY participant_low_id,participant_high_id`, gameID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
		return
	}
	defer rows.Close()
	pairs := make([]map[string]string, 0)
	for rows.Next() {
		var low, high string
		if err := rows.Scan(&low, &high); err != nil {
			writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
			return
		}
		pairs = append(pairs, map[string]string{"participantAId": low, "participantBId": high})
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
		return
	}
	writeJSON(w, 200, map[string]any{"pairs": pairs})
}

func (a *app) putExclusions(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	var input struct {
		Pairs []struct {
			A string `json:"participantAId"`
			B string `json:"participantBId"`
		} `json:"pairs"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len(input.Pairs) > 19_900 {
		writeError(w, 400, "validation_failed", "Слишком много исключений")
		return
	}
	pairs := make(map[string][2]string, len(input.Pairs))
	memberIDs := make(map[string]struct{})
	for _, pair := range input.Pairs {
		if !validUUID(pair.A) || !validUUID(pair.B) || pair.A == pair.B {
			writeError(w, 400, "validation_failed", "Исключение должно содержать двух разных участников")
			return
		}
		ids := []string{strings.ToLower(pair.A), strings.ToLower(pair.B)}
		sort.Strings(ids)
		pairs[ids[0]+":"+ids[1]] = [2]string{ids[0], ids[1]}
		memberIDs[ids[0]], memberIDs[ids[1]] = struct{}{}, struct{}{}
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить исключения")
		return
	}
	defer tx.Rollback(r.Context())
	var state string
	err = tx.QueryRow(r.Context(), `SELECT state FROM games WHERE id=$1 FOR UPDATE`, gameID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить исключения")
		return
	}
	if state != "preparing" {
		writeError(w, 409, "conflict", "Жеребьёвка уже проведена")
		return
	}
	memberIDList := make([]string, 0, len(memberIDs))
	for id := range memberIDs {
		memberIDList = append(memberIDList, id)
	}
	var count int
	if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM game_members WHERE game_id=$1 AND user_id::text=ANY($2::text[])`, gameID, memberIDList).Scan(&count); err != nil {
		writeError(w, 500, "internal_error", "Не удалось проверить участников")
		return
	}
	if count != len(memberIDList) {
		writeError(w, 400, "validation_failed", "Оба участника должны быть в этой игре")
		return
	}
	if _, err := tx.Exec(r.Context(), `DELETE FROM game_exclusions WHERE game_id=$1`, gameID); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить исключения")
		return
	}
	lows, highs := make([]string, 0, len(pairs)), make([]string, 0, len(pairs))
	for _, pair := range pairs {
		lows, highs = append(lows, pair[0]), append(highs, pair[1])
	}
	if len(lows) > 0 {
		if _, err := tx.Exec(r.Context(), `INSERT INTO game_exclusions(game_id,participant_low_id,participant_high_id)
			SELECT $1,low_id::uuid,high_id::uuid FROM unnest($2::text[],$3::text[]) AS pair(low_id,high_id)`, gameID, lows, highs); err != nil {
			writeError(w, 500, "internal_error", "Не удалось сохранить исключения")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить исключения")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) createInvite(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	token, err := randomToken(32)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать приглашение")
		return
	}
	inviteID := newUUID()
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать приглашение")
		return
	}
	defer tx.Rollback(r.Context())
	var state string
	if err := tx.QueryRow(r.Context(), `SELECT state FROM games WHERE id=$1 FOR UPDATE`, gameID).Scan(&state); err != nil {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	if state != "preparing" {
		writeError(w, 409, "conflict", "Жеребьёвка уже проведена")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE game_invites SET revoked_at=now() WHERE game_id=$1 AND revoked_at IS NULL`, gameID); err == nil {
		_, err = tx.Exec(r.Context(), `INSERT INTO game_invites(id,game_id,created_by,token_hash) VALUES($1,$2,$3,$4)`, inviteID, gameID, s.UserID, tokenHash(token))
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать приглашение")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось создать приглашение")
		return
	}
	writeJSON(w, 201, map[string]string{"inviteId": inviteID, "url": a.cfg.PublicOrigin + "/invite/" + token})
}

func (a *app) getInvite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	token := r.PathValue("token")
	if len(token) > 128 {
		writeError(w, 404, "not_found", "Приглашение не найдено")
		return
	}
	var id, name string
	err := a.db.QueryRow(r.Context(), `SELECT g.id::text,g.name FROM game_invites i JOIN games g ON g.id=i.game_id WHERE i.token_hash=$1 AND i.revoked_at IS NULL AND g.state='preparing'`, tokenHash(token)).Scan(&id, &name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "not_found", "Приглашение не найдено")
		} else {
			writeError(w, 500, "internal_error", "Не удалось проверить приглашение")
		}
		return
	}
	writeJSON(w, 200, map[string]any{"game": map[string]string{"id": id, "name": name}, "status": "active"})
}

func (a *app) acceptInvite(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	token := r.PathValue("token")
	if len(token) > 128 {
		writeError(w, 404, "not_found", "Приглашение не найдено")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось принять приглашение")
		return
	}
	defer tx.Rollback(r.Context())
	var gameID, name string
	var state string
	err = tx.QueryRow(r.Context(), `SELECT g.id::text,g.name,g.state FROM game_invites i JOIN games g ON g.id=i.game_id WHERE i.token_hash=$1 AND i.revoked_at IS NULL FOR UPDATE OF g`, tokenHash(token)).Scan(&gameID, &name, &state)
	if err != nil {
		writeError(w, 404, "not_found", "Приглашение не найдено")
		return
	}
	if state != "preparing" {
		writeError(w, 409, "conflict", "Игра уже закрыта")
		return
	}
	var joined bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM game_members WHERE game_id=$1 AND user_id=$2)`, gameID, s.UserID).Scan(&joined); err != nil {
		writeError(w, 500, "internal_error", "Не удалось принять приглашение")
		return
	}
	if !joined {
		var count int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM game_members WHERE game_id=$1`, gameID).Scan(&count); err != nil {
			writeError(w, 500, "internal_error", "Не удалось проверить состав игры")
			return
		}
		if count >= 200 {
			writeError(w, 409, "conflict", "В одной игре может быть не более 200 участников")
			return
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO game_members(game_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, gameID, s.UserID); err != nil {
			writeError(w, 500, "internal_error", "Не удалось принять приглашение")
			return
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO wishlists(game_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, gameID, s.UserID); err != nil {
			writeError(w, 500, "internal_error", "Не удалось принять приглашение")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось принять приглашение")
		return
	}
	writeJSON(w, 200, map[string]any{"game": map[string]string{"id": gameID, "name": name, "state": "preparing"}})
}

func (a *app) revokeInvite(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	_, err := a.db.Exec(r.Context(), `UPDATE game_invites SET revoked_at=now() WHERE game_id=$1 AND revoked_at IS NULL`, gameID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось отозвать приглашение")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) getWishlist(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	var wants, avoids string
	var confirmed bool
	err := a.db.QueryRow(r.Context(), `SELECT wants,avoids,confirmed FROM wishlists WHERE game_id=$1 AND user_id=$2`, gameID, s.UserID).Scan(&wants, &avoids, &confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, map[string]any{"wants": "", "avoids": "", "confirmed": false})
		return
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить вишлист")
		return
	}
	writeJSON(w, 200, map[string]any{"wants": wants, "avoids": avoids, "confirmed": confirmed})
}

func (a *app) putWishlist(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	var input struct {
		Wants     string `json:"wants"`
		Avoids    string `json:"avoids"`
		Confirmed bool   `json:"confirmed"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len([]rune(input.Wants)) > 5000 || len([]rune(input.Avoids)) > 5000 || !input.Confirmed {
		writeError(w, 400, "validation_failed", "Подтвердите вишлист и проверьте длину текста")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить вишлист")
		return
	}
	defer tx.Rollback(r.Context())
	var state string
	if err := tx.QueryRow(r.Context(), `SELECT state FROM games WHERE id=$1 FOR UPDATE`, gameID).Scan(&state); err != nil {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	if state != "preparing" {
		writeError(w, 409, "conflict", "Жеребьёвка уже проведена")
		return
	}
	_, err = tx.Exec(r.Context(), `INSERT INTO wishlists(game_id,user_id,wants,avoids,confirmed,updated_at) VALUES($1,$2,$3,$4,true,now()) ON CONFLICT(game_id,user_id) DO UPDATE SET wants=EXCLUDED.wants,avoids=EXCLUDED.avoids,confirmed=true,updated_at=now()`, gameID, s.UserID, input.Wants, input.Avoids)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить вишлист")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить вишлист")
		return
	}
	writeJSON(w, 200, map[string]any{"wants": input.Wants, "avoids": input.Avoids, "confirmed": true})
}

func (a *app) drawGame(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireCreator(w, r, gameID, s.UserID) {
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось провести жеребьёвку")
		return
	}
	defer tx.Rollback(r.Context())
	var state string
	if err := tx.QueryRow(r.Context(), `SELECT state FROM games WHERE id=$1 FOR UPDATE`, gameID).Scan(&state); err != nil {
		writeError(w, 404, "not_found", "Игра не найдена")
		return
	}
	if state == "drawn" {
		writeJSON(w, 200, map[string]any{"game": map[string]string{"id": gameID, "state": "drawn"}})
		return
	}
	rows, err := tx.Query(r.Context(), `SELECT m.user_id::text,u.first_name IS NOT NULL AND u.last_name IS NOT NULL AND u.gender IS NOT NULL AND u.birth_date IS NOT NULL AND COALESCE(w.confirmed,false)
		FROM game_members m JOIN users u ON u.id=m.user_id LEFT JOIN wishlists w ON w.game_id=m.game_id AND w.user_id=m.user_id
		WHERE m.game_id=$1 ORDER BY m.joined_at,m.user_id`, gameID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось проверить готовность участников")
		return
	}
	ids := make([]string, 0)
	allReady := true
	for rows.Next() {
		var id string
		var ready bool
		if err := rows.Scan(&id, &ready); err != nil {
			rows.Close()
			writeError(w, 500, "internal_error", "Не удалось проверить готовность участников")
			return
		}
		ids = append(ids, id)
		allReady = allReady && ready
	}
	rows.Close()
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "Не удалось проверить готовность участников")
		return
	}
	if len(ids) < 2 || !allReady {
		writeError(w, 409, "draw_not_ready", "Нужно не менее двух участников с заполненным профилем и подтверждённым вишлистом")
		return
	}
	if len(ids) > 200 {
		writeError(w, 409, "conflict", "В одной игре может быть не более 200 участников")
		return
	}
	exclusionRows, err := tx.Query(r.Context(), `SELECT participant_low_id::text,participant_high_id::text FROM game_exclusions WHERE game_id=$1`, gameID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
		return
	}
	exclusions := make(map[string]map[string]bool)
	for exclusionRows.Next() {
		var left, right string
		if err := exclusionRows.Scan(&left, &right); err != nil {
			exclusionRows.Close()
			writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
			return
		}
		if exclusions[left] == nil {
			exclusions[left] = make(map[string]bool)
		}
		if exclusions[right] == nil {
			exclusions[right] = make(map[string]bool)
		}
		exclusions[left][right], exclusions[right][left] = true, true
	}
	if exclusionRows.Err() != nil {
		exclusionRows.Close()
		writeError(w, 500, "internal_error", "Не удалось загрузить исключения")
		return
	}
	exclusionRows.Close()
	pairs, possible, err := randomAssignment(ids, exclusions)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось провести жеребьёвку")
		return
	}
	if !possible {
		writeError(w, 409, "draw_impossible", "С текущими исключениями нельзя распределить всех участников")
		return
	}
	givers, recipients := make([]string, 0, len(pairs)), make([]string, 0, len(pairs))
	for giver, recipient := range pairs {
		givers = append(givers, giver)
		recipients = append(recipients, recipient)
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO assignments(game_id,giver_id,recipient_id)
		SELECT $1,giver_id::uuid,recipient_id::uuid FROM unnest($2::text[],$3::text[]) AS pair(giver_id,recipient_id)`, gameID, givers, recipients); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить результаты жеребьёвки")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE games SET state='drawn',drawn_at=now() WHERE id=$1`, gameID); err != nil {
		writeError(w, 500, "internal_error", "Не удалось завершить жеребьёвку")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE game_invites SET revoked_at=now() WHERE game_id=$1 AND revoked_at IS NULL`, gameID); err != nil {
		writeError(w, 500, "internal_error", "Не удалось закрыть приглашение")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось завершить жеребьёвку")
		return
	}
	writeJSON(w, 200, map[string]any{"game": map[string]string{"id": gameID, "state": "drawn"}})
}

func (a *app) getAssignment(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	gameID := r.PathValue("gameID")
	if !validGameID(w, r, gameID) || !a.requireMember(w, r, gameID, s.UserID) {
		return
	}
	var recipientID, first, last, kind, ref, wants, avoids string
	err := a.db.QueryRow(r.Context(), `SELECT recipient.id::text,recipient.first_name,recipient.last_name,recipient.avatar_kind,recipient.avatar_ref,w.wants,w.avoids
		FROM games g JOIN assignments a ON a.game_id=g.id AND a.giver_id=$2
		JOIN users recipient ON recipient.id=a.recipient_id JOIN wishlists w ON w.game_id=g.id AND w.user_id=recipient.id
		WHERE g.id=$1 AND g.state='drawn'`, gameID, s.UserID).Scan(&recipientID, &first, &last, &kind, &ref, &wants, &avoids)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "not_found", "Результат ещё недоступен")
		} else {
			writeError(w, 500, "internal_error", "Не удалось загрузить результат")
		}
		return
	}
	writeJSON(w, 200, map[string]any{"recipient": map[string]any{"id": recipientID, "firstName": first, "lastName": last, "avatarUrl": avatarURL(kind, ref)}, "wishlist": map[string]string{"wants": wants, "avoids": avoids}})
}
