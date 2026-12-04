package main

import (
	"context"
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestDrawOutboxEmailsOnlyTheGiverTheirRecipientAndWishlist(t *testing.T) {
	a := newIntegrationApp(t)
	ids := []string{
		seedTestUser(t, a, "giver@example.test", true),
		seedTestUser(t, a, "recipient@example.test", true),
		seedTestUser(t, a, "other@example.test", true),
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET first_name='Gift',last_name='Giver' WHERE id=$1`, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET first_name='Beryl',last_name='Bright' WHERE id=$1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE users SET first_name='Cedar',last_name='Carol' WHERE id=$1`, ids[2]); err != nil {
		t.Fatal(err)
	}
	gameID := seedTestGame(t, a, ids[0], ids, true)
	if _, err := a.db.Exec(context.Background(), `UPDATE wishlists SET wants='Blue book',avoids='Mugs' WHERE game_id=$1 AND user_id=$2`, gameID, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE wishlists SET wants='Secret camera',avoids='Red scarf' WHERE game_id=$1 AND user_id=$2`, gameID, ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO assignments(game_id,giver_id,recipient_id) VALUES($1,$2,$3),($1,$3,$4),($1,$4,$2)`, gameID, ids[0], ids[1], ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `UPDATE games SET state='drawn',drawn_at=now() WHERE id=$1`, gameID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(context.Background(), `INSERT INTO mail_outbox(id,kind,user_id,game_id) VALUES($1,'draw_result',$2,$3)`, newUUID(), ids[0], gameID); err != nil {
		t.Fatal(err)
	}
	capture := newSMTPCapture(t)
	a.cfg.SMTPHost, a.cfg.SMTPPort = capture.hostPort()
	a.cfg.SMTPFrom = "no-reply@example.test"
	found, delivered := a.deliverOne(context.Background())
	if !found || !delivered {
		t.Fatalf("deliverOne() = (%t, %t), want (true, true)", found, delivered)
	}
	var message string
	select {
	case message = <-capture.messages:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for draw result email")
	}
	parsed, err := mail.ReadMessage(strings.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	to, err := mail.ParseAddress(parsed.Header.Get("To"))
	if err != nil || to.Address != "giver@example.test" {
		t.Fatalf("draw result was addressed to %q, want giver@example.test; parse error: %v", parsed.Header.Get("To"), err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatal(err)
	}
	content := string(body)
	for _, expected := range []string{"Beryl Bright", "Blue book", "Mugs"} {
		if !strings.Contains(content, expected) {
			t.Errorf("email did not contain intended recipient detail %q: %s", expected, content)
		}
	}
	for _, forbidden := range []string{"Cedar Carol", "Secret camera", "Red scarf", "recipient@example.test", "other@example.test"} {
		if strings.Contains(content, forbidden) {
			t.Errorf("email leaked unrelated participant data %q: %s", forbidden, content)
		}
	}
	assertDBCount(t, a, `SELECT count(*) FROM mail_outbox WHERE game_id=$1 AND user_id=$2 AND sent_at IS NOT NULL AND attempts=1`, []any{gameID, ids[0]}, 1)
	found, delivered = a.deliverOne(context.Background())
	if found || delivered {
		t.Fatalf("delivered outbox message was not removed from the pending queue: (%t, %t)", found, delivered)
	}
}

func TestMailDeliveryFailureSchedulesSafeRetry(t *testing.T) {
	a := newIntegrationApp(t)
	userID := seedTestUser(t, a, "retry@example.test", true)
	if _, err := a.db.Exec(context.Background(), `INSERT INTO mail_outbox(id,kind,user_id) VALUES($1,'welcome',$2)`, newUUID(), userID); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	found, delivered := a.deliverOne(context.Background())
	if !found || delivered {
		t.Fatalf("deliverOne() = (%t, %t), want one failed attempt", found, delivered)
	}
	var attempts int
	var available time.Time
	var errorCode *string
	if err := a.db.QueryRow(context.Background(), `SELECT attempts,available_at,last_error_code FROM mail_outbox WHERE user_id=$1`, userID).Scan(&attempts, &available, &errorCode); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || errorCode == nil || *errorCode != "delivery_failed" || !available.After(before) {
		t.Fatalf("failed delivery did not schedule a safe retry: attempts=%d available=%s code=%v", attempts, available, errorCode)
	}
}

func TestLocalSMTPHostOnlyAllowsLoopbackOrMailpit(t *testing.T) {
	for _, test := range []struct {
		host  string
		local bool
	}{
		{"localhost", true}, {"mailpit", true}, {"127.0.0.1", true}, {"::1", true}, {"192.0.2.1", false}, {"smtp.example.test", false},
	} {
		if got := localSMTPHost(test.host); got != test.local {
			t.Errorf("localSMTPHost(%q) = %t, want %t", test.host, got, test.local)
		}
	}
}
