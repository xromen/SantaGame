package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testSession struct {
	token string
	csrf  string
}

func newIntegrationApp(t *testing.T) *app {
	return newIntegrationAppWithMigrations(t, "")
}

func newIntegrationAppWithMigrations(t *testing.T, migrationsDir string) *app {
	t.Helper()
	connectionString := os.Getenv("SANTAGAME_TEST_DATABASE_URL")
	if connectionString == "" {
		t.Skip("set SANTAGAME_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	adminConfig, err := pgxpool.ParseConfig(connectionString)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	databaseName := strings.ToLower(adminConfig.ConnConfig.Database)
	if !strings.Contains(databaseName, "test") {
		t.Fatalf("refusing to use database %q: the database name must contain 'test'", adminConfig.ConnConfig.Database)
	}

	adminPool, err := pgxpool.NewWithConfig(context.Background(), adminConfig)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	schema := "santa_test_" + strings.ReplaceAll(newUUID(), "-", "")
	if _, err := adminPool.Exec(context.Background(), "CREATE SCHEMA "+schema); err != nil {
		adminPool.Close()
		t.Fatalf("create isolated test schema: %v", err)
	}

	t.Cleanup(func() { adminPool.Close() })
	poolConfig := adminConfig.Copy()
	if poolConfig.ConnConfig.RuntimeParams == nil {
		poolConfig.ConnConfig.RuntimeParams = make(map[string]string)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = schema
	poolConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	db, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		t.Fatalf("connect to isolated schema: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		if _, err := adminPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated test schema: %v", err)
		}
	})

	ctx := context.Background()
	if err := db.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test schema: %v", err)
	}
	if migrationsDir == "" {
		_, file, _, _ := runtime.Caller(0)
		migrationsDir = filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	}
	if err := applyMigrations(ctx, db, migrationsDir); err != nil {
		t.Fatalf("apply PostgreSQL migrations: %v", err)
	}
	return newApp(config{PublicOrigin: "http://localhost:3000", UploadDir: t.TempDir(), MigrationsDir: migrationsDir}, db)
}

func seedTestUser(t *testing.T, a *app, email string, complete bool) string {
	t.Helper()
	id := newUUID()
	var err error
	if complete {
		_, err = a.db.Exec(context.Background(), `INSERT INTO users(id,email,first_name,last_name,gender,birth_date,avatar_kind,avatar_ref)
			VALUES($1,$2,'First','Last','unspecified','1990-01-02','preset','male-01')`, id, email)
	} else {
		_, err = a.db.Exec(context.Background(), `INSERT INTO users(id,email,avatar_kind,avatar_ref) VALUES($1,$2,'preset','male-01')`, id, email)
	}
	if err != nil {
		t.Fatalf("insert test user %q: %v", email, err)
	}
	return id
}

func testSessionFor(t *testing.T, a *app, userID string) testSession {
	t.Helper()
	tx, err := a.db.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin session fixture: %v", err)
	}
	defer tx.Rollback(context.Background())
	token, csrf, err := a.createSession(context.Background(), tx, userID, "")
	if err != nil {
		t.Fatalf("create session fixture: %v", err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatalf("commit session fixture: %v", err)
	}
	return testSession{token: token, csrf: csrf}
}

func seedTestGame(t *testing.T, a *app, creatorID string, members []string, ready bool) string {
	t.Helper()
	gameID := newUUID()
	tx, err := a.db.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin game fixture: %v", err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), `INSERT INTO games(id,creator_id,name) VALUES($1,$2,'Test game')`, gameID, creatorID); err != nil {
		t.Fatalf("insert game fixture: %v", err)
	}
	for _, memberID := range members {
		if _, err := tx.Exec(context.Background(), `INSERT INTO game_members(game_id,user_id) VALUES($1,$2)`, gameID, memberID); err != nil {
			t.Fatalf("insert game member fixture: %v", err)
		}
		if _, err := tx.Exec(context.Background(), `INSERT INTO wishlists(game_id,user_id,wants,avoids,confirmed) VALUES($1,$2,'Book','Mug',$3)`, gameID, memberID, ready); err != nil {
			t.Fatalf("insert wishlist fixture: %v", err)
		}
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatalf("commit game fixture: %v", err)
	}
	return gameID
}

func callAPI(t *testing.T, a *app, method, path string, body any, session *testSession, csrf bool, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(data))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if session != nil {
		request.AddCookie(&http.Cookie{Name: "santa_session", Value: session.token})
		request.AddCookie(&http.Cookie{Name: "santa_csrf", Value: session.csrf})
		if csrf {
			request.Header.Set("X-CSRF-Token", session.csrf)
		}
	}
	recorder := httptest.NewRecorder()
	a.routes().ServeHTTP(recorder, request)
	return recorder
}

func requireStatus(t *testing.T, response *httptest.ResponseRecorder, status int) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("unexpected status: got %d, want %d; body: %s", response.Code, status, response.Body.String())
	}
}

func responseErrorCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	return payload.Error.Code
}

func assertDBCount(t *testing.T, a *app, query string, args []any, want int) {
	t.Helper()
	var got int
	if err := a.db.QueryRow(context.Background(), query, args...).Scan(&got); err != nil {
		t.Fatalf("query count: %v", err)
	}
	if got != want {
		t.Fatalf("unexpected count: got %d, want %d", got, want)
	}
}

func expectConstraintViolation(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected PostgreSQL constraint violation")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected PostgreSQL constraint error, got %T: %v", err, err)
	}
}
