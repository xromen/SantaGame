package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProfilePatchValidatesAndUpdatesOnlyAcceptedFields(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "profile@example.test", true)
	session := testSessionFor(t, a, userID)
	updated := callAPI(t, a, http.MethodPatch, "/api/profile", map[string]string{"firstName": "  Holiday ", "birthDate": "2001-02-03"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, updated, http.StatusOK)
	var firstName, birthDate string
	if err := a.db.QueryRow(context.Background(), `SELECT first_name,birth_date::text FROM users WHERE id=$1`, userID).Scan(&firstName, &birthDate); err != nil || firstName != "Holiday" || birthDate != "2001-02-03" {
		t.Fatalf("profile changes were not trimmed/persisted: first=%q birth=%q err=%v", firstName, birthDate, err)
	}
	for _, body := range []map[string]string{
		{"firstName": "   "},
		{"gender": "unknown"},
		{"birthDate": "2999-01-01"},
		{"middleName": "unsupported"},
	} {
		response := callAPI(t, a, http.MethodPatch, "/api/profile", body, &session, true, a.cfg.PublicOrigin)
		requireStatus(t, response, http.StatusBadRequest)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET first_name='First',birth_date='1990-01-02' WHERE id=$1`, userID); err != nil {
		t.Fatal(err)
	}
}

func TestAvatarUploadValidatesContentAndPresetSelectionRemovesOldUpload(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "avatar@example.test", true)
	session := testSessionFor(t, a, userID)
	pngData := testPNG(t)
	response := uploadTestAvatar(t, a, session, "portrait.png", pngData)
	requireStatus(t, response, http.StatusCreated)
	var kind, ref string
	if err := a.db.QueryRow(context.Background(), `SELECT avatar_kind,avatar_ref FROM users WHERE id=$1`, userID).Scan(&kind, &ref); err != nil || kind != "upload" || !validUUID(ref) {
		t.Fatalf("uploaded avatar was not persisted with a server UUID: kind=%q ref=%q err=%v", kind, ref, err)
	}
	path := filepath.Join(a.cfg.UploadDir, ref+".jpg")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("uploaded avatar file is missing: %v", err)
	}
	imageResponse := callAPI(t, a, http.MethodGet, "/api/avatars/"+ref, nil, &session, false, "")
	requireStatus(t, imageResponse, http.StatusOK)
	if imageResponse.Header().Get("Content-Type") != "image/jpeg" || imageResponse.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("uploaded image headers are unsafe: %v", imageResponse.Header())
	}
	if _, _, err := image.Decode(bytes.NewReader(imageResponse.Body.Bytes())); err != nil {
		t.Fatalf("stored avatar is not a decoded JPEG: %v", err)
	}

	for _, test := range []struct {
		name     string
		filename string
		data     []byte
		status   int
	}{
		{name: "SVG rejected", filename: "portrait.svg", data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), status: http.StatusUnsupportedMediaType},
		{name: "corrupt image rejected", filename: "broken.png", data: []byte("\x89PNG\r\n\x1a\ninvalid"), status: http.StatusUnsupportedMediaType},
		{name: "excessive dimensions rejected", filename: "wide.png", data: testPNGSize(t, 4097, 1), status: http.StatusUnsupportedMediaType},
		{name: "oversized image rejected", filename: "large.png", data: bytes.Repeat([]byte{0}, maxAvatarBytes+1), status: http.StatusRequestEntityTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := uploadTestAvatar(t, a, session, test.filename, test.data)
			requireStatus(t, result, test.status)
		})
	}
	missing := uploadTestAvatar(t, a, session, "", nil)
	requireStatus(t, missing, http.StatusBadRequest)

	selected := callAPI(t, a, http.MethodPut, "/api/profile/avatar/preset", map[string]string{"avatarId": "female-05"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, selected, http.StatusOK)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("switching to preset did not remove old upload: stat err=%v", err)
	}
	invalidPreset := callAPI(t, a, http.MethodPut, "/api/profile/avatar/preset", map[string]string{"avatarId": "female-06"}, &session, true, a.cfg.PublicOrigin)
	requireStatus(t, invalidPreset, http.StatusBadRequest)
	if !bytes.Contains(selected.Body.Bytes(), []byte("/avatars/female-05.png")) {
		t.Fatalf("preset selection did not update response: %s", selected.Body.String())
	}
}

func uploadTestAvatar(t *testing.T, a *app, session testSession, filename string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if filename != "" {
		part, err := writer.CreateFormFile("photo", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/profile/avatar", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Origin", a.cfg.PublicOrigin)
	request.Header.Set("X-CSRF-Token", session.csrf)
	request.AddCookie(&http.Cookie{Name: "santa_session", Value: session.token})
	request.AddCookie(&http.Cookie{Name: "santa_csrf", Value: session.csrf})
	response := httptest.NewRecorder()
	a.routes().ServeHTTP(response, request)
	return response
}

func testPNG(t *testing.T) []byte {
	return testPNGSize(t, 3, 2)
}

func testPNGSize(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	imageData := image.NewRGBA(image.Rect(0, 0, width, height))
	imageData.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buffer, imageData); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
