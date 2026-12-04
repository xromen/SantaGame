package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	_ "golang.org/x/image/webp"
)

const maxAvatarBytes = 5 << 20

func (a *app) getProfile(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok {
		return
	}
	u, err := a.loadUser(r.Context(), a.db, s.UserID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить профиль")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u})
}

func (a *app) patchProfile(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	var fields map[string]json.RawMessage
	if !decodeJSON(w, r, &fields) {
		return
	}
	allowed := map[string]bool{"firstName": true, "lastName": true, "gender": true, "birthDate": true}
	values := map[string]string{}
	for name, raw := range fields {
		if !allowed[name] {
			writeError(w, 400, "validation_failed", "Неизвестное поле профиля")
			return
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			writeError(w, 400, "validation_failed", "Поля профиля должны быть строками")
			return
		}
		values[name] = value
	}
	if len(values) == 0 {
		writeError(w, 400, "validation_failed", "Укажите поля для изменения")
		return
	}
	for _, field := range []string{"firstName", "lastName"} {
		if value, exists := values[field]; exists && (cleanText(value) == "" || len([]rune(value)) > 100) {
			writeError(w, 400, "validation_failed", "Имя и фамилия должны содержать от 1 до 100 символов")
			return
		}
	}
	if value, exists := values["gender"]; exists && !validGender(value) {
		writeError(w, 400, "validation_failed", "Укажите допустимый пол")
		return
	}
	if value, exists := values["birthDate"]; exists && !validBirthDate(value) {
		writeError(w, 400, "validation_failed", "Укажите корректную дату рождения")
		return
	}
	_, err := a.db.Exec(r.Context(), `UPDATE users SET
		first_name=CASE WHEN $2 THEN $3 ELSE first_name END,
		last_name=CASE WHEN $4 THEN $5 ELSE last_name END,
		gender=CASE WHEN $6 THEN $7 ELSE gender END,
		birth_date=CASE WHEN $8 THEN $9::date ELSE birth_date END,
		updated_at=now() WHERE id=$1`,
		s.UserID, has(values, "firstName"), cleanText(values["firstName"]), has(values, "lastName"), cleanText(values["lastName"]), has(values, "gender"), values["gender"], has(values, "birthDate"), values["birthDate"])
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить профиль")
		return
	}
	u, err := a.loadUser(r.Context(), a.db, s.UserID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить профиль")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u})
}

func (a *app) chooseAvatar(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	var input struct {
		AvatarID string `json:"avatarId"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !validAvatarID(input.AvatarID) {
		writeError(w, 400, "validation_failed", "Выберите один из готовых аватаров")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить аватар")
		return
	}
	defer tx.Rollback(r.Context())
	oldKind, oldRef, err := currentAvatar(r.Context(), tx, s.UserID)
	if err == nil {
		_, err = tx.Exec(r.Context(), `UPDATE users SET avatar_kind='preset',avatar_ref=$2,updated_at=now() WHERE id=$1`, s.UserID, input.AvatarID)
	}
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить аватар")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить аватар")
		return
	}
	removePreviousUpload(a.cfg.UploadDir, oldKind, oldRef)
	u, err := a.loadUser(r.Context(), a.db, s.UserID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить профиль")
		return
	}
	writeJSON(w, 200, map[string]any{"user": u})
}

func (a *app) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	s, ok := a.requireSession(w, r)
	if !ok || !a.requireCSRF(w, r, s) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBytes+(64<<10))
	if err := r.ParseMultipartForm(maxAvatarBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, 413, "file_too_large", "Фото превышает 5 MiB")
		} else {
			writeError(w, 400, "validation_failed", "Не удалось прочитать фото")
		}
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, _, err := r.FormFile("photo")
	if err != nil {
		writeError(w, 400, "validation_failed", "Добавьте файл в поле photo")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxAvatarBytes+1))
	if err != nil {
		writeError(w, 400, "validation_failed", "Не удалось прочитать фото")
		return
	}
	if len(data) > maxAvatarBytes {
		writeError(w, 413, "file_too_large", "Фото превышает 5 MiB")
		return
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") {
		writeError(w, 415, "unsupported_media_type", "Поддерживаются JPEG, PNG и WebP")
		return
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > 4096 || config.Height > 4096 || int64(config.Width)*int64(config.Height) > 16_000_000 {
		writeError(w, 415, "unsupported_media_type", "Размер изображения превышает допустимый предел")
		return
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		writeError(w, 415, "unsupported_media_type", "Изображение повреждено")
		return
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, decoded, &jpeg.Options{Quality: 88}); err != nil {
		writeError(w, 415, "unsupported_media_type", "Не удалось обработать изображение")
		return
	}
	avatarID := newUUID()
	path := filepath.Join(a.cfg.UploadDir, avatarID+".jpg")
	if err := os.WriteFile(path, encoded.Bytes(), 0o640); err != nil {
		writeError(w, 500, "internal_error", "Не удалось сохранить фото")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		_ = os.Remove(path)
		writeError(w, 500, "internal_error", "Не удалось сохранить фото")
		return
	}
	defer tx.Rollback(r.Context())
	oldKind, oldRef, err := currentAvatar(r.Context(), tx, s.UserID)
	if err == nil {
		_, err = tx.Exec(r.Context(), `UPDATE users SET avatar_kind='upload',avatar_ref=$2,updated_at=now() WHERE id=$1`, s.UserID, avatarID)
	}
	if err != nil {
		_ = os.Remove(path)
		writeError(w, 500, "internal_error", "Не удалось сохранить фото")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		_ = os.Remove(path)
		writeError(w, 500, "internal_error", "Не удалось сохранить фото")
		return
	}
	removePreviousUpload(a.cfg.UploadDir, oldKind, oldRef)
	u, err := a.loadUser(r.Context(), a.db, s.UserID)
	if err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить профиль")
		return
	}
	writeJSON(w, 201, map[string]any{"user": u})
}

func (a *app) getUploadedAvatar(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireSession(w, r); !ok {
		return
	}
	avatarID := r.PathValue("avatarID")
	if !validUUID(avatarID) {
		http.NotFound(w, r)
		return
	}
	var exists bool
	if err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE avatar_kind='upload' AND avatar_ref=$1)`, avatarID).Scan(&exists); err != nil {
		writeError(w, 500, "internal_error", "Не удалось загрузить фото")
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filepath.Join(a.cfg.UploadDir, avatarID+".jpg"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, file)
}

func validAvatarID(value string) bool {
	if strings.HasPrefix(value, "male-") {
		return len(value) == 7 && value[5] == '0' && value[6] >= '1' && value[6] <= '5'
	}
	if strings.HasPrefix(value, "female-") {
		return len(value) == 9 && value[7] == '0' && value[8] >= '1' && value[8] <= '5'
	}
	return false
}

func has(values map[string]string, key string) bool { _, ok := values[key]; return ok }

func currentAvatar(ctx context.Context, tx pgx.Tx, userID string) (string, string, error) {
	var kind, ref string
	err := tx.QueryRow(ctx, `SELECT avatar_kind,avatar_ref FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&kind, &ref)
	return kind, ref, err
}

func removePreviousUpload(dir, kind, ref string) {
	if kind == "upload" && validUUID(ref) {
		_ = os.Remove(filepath.Join(dir, ref+".jpg"))
	}
}
