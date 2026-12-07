package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMailRemovalMigrationDropsLegacyMailDataAndPreservesGameData(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	migrationsDir := filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	initSQL, err := os.ReadFile(filepath.Join(migrationsDir, "001_init.sql"))
	if err != nil {
		t.Fatal(err)
	}
	legacyMigrationsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyMigrationsDir, "001_init.sql"), initSQL, 0o600); err != nil {
		t.Fatal(err)
	}
	a := newIntegrationAppWithMigrations(t, legacyMigrationsDir)
	userID := seedTestUser(t, a, "legacy@example.test", true)
	otherID := seedTestUser(t, a, "legacy-other@example.test", true)
	gameID := seedTestGame(t, a, userID, []string{userID, otherID}, true)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO auth_tokens(id,user_id,purpose,token_hash,expires_at) VALUES($1,$2,'password_reset',$3,now()+interval '1 hour')`, newUUID(), userID, tokenHash("legacy reset token")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), userID); err != nil {
		t.Fatal(err)
	}

	if err := applyMigrations(context.Background(), a.db, migrationsDir); err != nil {
		t.Fatalf("apply mail removal migration: %v", err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1`, []any{userID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM games WHERE id=$1 AND state='preparing'`, []any{gameID}, 1)
	assertDBCount(t, a, `SELECT count(*) FROM game_members WHERE game_id=$1`, []any{gameID}, 2)
	assertDBCount(t, a, `SELECT count(*) FROM schema_migrations`, nil, 4)
	for _, table := range []string{"mail_outbox"} {
		var exists bool
		if err := a.db.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name=$1)`, table).Scan(&exists); err != nil {
			t.Fatalf("check removed table %q: %v", table, err)
		}
		if exists {
			t.Errorf("mail-related table %q still exists after migration", table)
		}
	}
	var authTokensExists bool
	if err := a.db.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name='auth_tokens')`).Scan(&authTokensExists); err != nil {
		t.Fatalf("check restored auth_tokens table: %v", err)
	}
	if !authTokensExists {
		t.Fatal("auth_tokens table was not restored by the password-reset migration")
	}
	assertDBCount(t, a, `SELECT count(*) FROM auth_tokens`, nil, 0)
}

func TestMigrationsAreRepeatableAndEnforceCoreConstraints(t *testing.T) {
	a := newIntegrationApp(t)
	if err := applyMigrations(context.Background(), a.db, a.cfg.MigrationsDir); err != nil {
		t.Fatalf("second migration run failed: %v", err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM schema_migrations`, nil, 4)
	for _, table := range []string{"mail_outbox"} {
		var exists bool
		if err := a.db.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name=$1)`, table).Scan(&exists); err != nil {
			t.Fatalf("check removed table %q: %v", table, err)
		}
		if exists {
			t.Errorf("mail-related table %q still exists after migrations", table)
		}
	}
	var authTokensExists bool
	if err := a.db.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=current_schema() AND table_name='auth_tokens')`).Scan(&authTokensExists); err != nil {
		t.Fatalf("check auth_tokens table after migrations: %v", err)
	}
	if !authTokensExists {
		t.Fatal("auth_tokens table is missing after migrations")
	}

	alice := seedTestUser(t, a, "alice@example.test", true)
	bob := seedTestUser(t, a, "bob@example.test", true)
	carol := seedTestUser(t, a, "carol@example.test", true)
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND role='user'`, []any{alice}, 1)
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET role='owner' WHERE id=$1`, alice); err == nil {
		t.Fatal("users.role check constraint accepted an unknown role")
	} else {
		expectConstraintViolation(t, err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO users(id,email,gender,avatar_kind,avatar_ref) VALUES($1,'UPPER@example.test','male','preset','male-01')`, newUUID()); err == nil {
		t.Fatal("users.email check constraint accepted non-normalized email")
	} else {
		expectConstraintViolation(t, err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO users(id,email,gender,avatar_kind,avatar_ref) VALUES($1,'bad-gender@example.test','other','preset','male-01')`, newUUID()); err == nil {
		t.Fatal("users.gender check constraint accepted an unknown value")
	} else {
		expectConstraintViolation(t, err)
	}

	gameID := seedTestGame(t, a, alice, []string{alice, bob, carol}, true)
	if _, err := a.db.Exec(context.Background(), `UPDATE wishlists SET wants=$3 WHERE game_id=$1 AND user_id=$2`, gameID, alice, strings.Repeat("x", 5001)); err == nil {
		t.Fatal("wishlists length check accepted more than 5000 characters")
	} else {
		expectConstraintViolation(t, err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, gameID, alice, alice); err == nil {
		t.Fatal("assignments check accepted self-assignment")
	} else {
		expectConstraintViolation(t, err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, gameID, alice, bob); err != nil {
		t.Fatalf("insert first assignment: %v", err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3)`, gameID, carol, bob); err == nil {
		t.Fatal("assignments unique recipient constraint accepted duplicate recipient")
	} else {
		expectConstraintViolation(t, err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO game_exclusions(game_id,participant_low_id,participant_high_id) VALUES($1,$2,$2)`, gameID, bob); err == nil {
		t.Fatal("game_exclusions check accepted a self-exclusion")
	} else {
		expectConstraintViolation(t, err)
	}
}

func TestUserRoleMigrationDefaultsExistingAndNewUsers(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	migrationsDir := filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	initSQL, err := os.ReadFile(filepath.Join(migrationsDir, "001_init.sql"))
	if err != nil {
		t.Fatal(err)
	}
	legacyMigrationsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyMigrationsDir, "001_init.sql"), initSQL, 0o600); err != nil {
		t.Fatal(err)
	}
	a := newIntegrationAppWithMigrations(t, legacyMigrationsDir)
	existingUser := seedTestUser(t, a, "pre-role@example.test", true)
	if err := applyMigrations(context.Background(), a.db, migrationsDir); err != nil {
		t.Fatalf("apply role migration to existing account: %v", err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND role='user'`, []any{existingUser}, 1)
	newUser := seedTestUser(t, a, "post-role@example.test", true)
	assertDBCount(t, a, `SELECT count(*) FROM users WHERE id=$1 AND role='user'`, []any{newUser}, 1)
}
