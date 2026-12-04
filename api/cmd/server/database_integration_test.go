package main

import (
	"context"
	"strings"
	"testing"
)

func TestMigrationsAreRepeatableAndEnforceCoreConstraints(t *testing.T) {
	a := newIntegrationApp(t)
	if err := applyMigrations(context.Background(), a.db, a.cfg.MigrationsDir); err != nil {
		t.Fatalf("second migration run failed: %v", err)
	}
	assertDBCount(t, a, `SELECT count(*) FROM schema_migrations`, nil, 1)

	alice := seedTestUser(t, a, "alice@example.test", true)
	bob := seedTestUser(t, a, "bob@example.test", true)
	carol := seedTestUser(t, a, "carol@example.test", true)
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
	if _, err := a.db.Exec(context.Background(), `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), alice); err != nil {
		t.Fatalf("insert first welcome message: %v", err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), alice); err == nil {
		t.Fatal("mail_outbox accepted a duplicate welcome message")
	} else {
		expectConstraintViolation(t, err)
	}
}
