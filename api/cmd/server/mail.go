package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *app) sendMail(ctx context.Context, recipient, subject, body string) error {
	if a.cfg.SMTPHost == "" {
		return errors.New("SMTP is not configured")
	}
	from := mail.Address{Address: a.cfg.SMTPFrom}
	to := mail.Address{Address: recipient}
	var message strings.Builder
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", from.String(), to.String(), mime.QEncoding.Encode("UTF-8", subject))
	encoded := quotedprintable.NewWriter(&message)
	if _, err := encoded.Write([]byte(body)); err != nil {
		return err
	}
	if err := encoded.Close(); err != nil {
		return err
	}
	deadline := 10 * time.Second
	if value, ok := ctx.Deadline(); ok && time.Until(value) < deadline {
		deadline = time.Until(value)
	}
	conn, err := (&net.Dialer{Timeout: deadline}).DialContext(ctx, "tcp", net.JoinHostPort(a.cfg.SMTPHost, a.cfg.SMTPPort))
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(deadline))
	client, err := smtp.NewClient(conn, a.cfg.SMTPHost)
	if err != nil {
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{MinVersion: tls.VersionTLS12, ServerName: a.cfg.SMTPHost}); err != nil {
			return err
		}
	} else if !localSMTPHost(a.cfg.SMTPHost) {
		return errors.New("SMTP server does not offer STARTTLS")
	}
	if a.cfg.SMTPUsername != "" {
		auth := smtp.PlainAuth("", a.cfg.SMTPUsername, a.cfg.SMTPPassword, a.cfg.SMTPHost)
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(to.Address); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write([]byte(message.String())); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func (a *app) runMailWorker(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		for {
			found, delivered := a.deliverOne(ctx)
			if !found || !delivered {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *app) deliverOne(ctx context.Context) (bool, bool) {
	mailCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := a.db.Begin(mailCtx)
	if err != nil {
		return false, false
	}
	defer tx.Rollback(mailCtx)
	var id, kind, userID string
	var gameID *string
	err = tx.QueryRow(mailCtx, `SELECT id::text,kind,user_id::text,game_id::text FROM mail_outbox WHERE sent_at IS NULL AND available_at<=now() ORDER BY available_at,id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&id, &kind, &userID, &gameID)
	if errors.Is(err, pgx.ErrNoRows) || err != nil {
		return false, false
	}
	var recipient, subject, body string
	if kind == "welcome" {
		if err := tx.QueryRow(mailCtx, `SELECT email FROM users WHERE id=$1`, userID).Scan(&recipient); err != nil {
			return true, false
		}
		subject = "Добро пожаловать в Тайного Санту"
		body = "Аккаунт создан. Теперь вы можете присоединиться к игре по ссылке-приглашению или создать свою."
	} else if kind == "draw_result" && gameID != nil {
		var first, last, wants, avoids, gameName string
		err = tx.QueryRow(mailCtx, `SELECT giver.email,recipient.first_name,recipient.last_name,w.wants,w.avoids,g.name
			FROM assignments x JOIN users giver ON giver.id=x.giver_id JOIN users recipient ON recipient.id=x.recipient_id
			JOIN wishlists w ON w.game_id=x.game_id AND w.user_id=x.recipient_id JOIN games g ON g.id=x.game_id
			WHERE x.game_id=$1 AND x.giver_id=$2`, *gameID, userID).Scan(&recipient, &first, &last, &wants, &avoids, &gameName)
		if err != nil {
			return true, false
		}
		subject = "Результат жеребьёвки: " + gameName
		body = "В игре «" + gameName + "» вы дарите подарок: " + strings.TrimSpace(first+" "+last) + ".\n\nХочет получить:\n" + wants + "\n\nНе хочет получить:\n" + avoids + "\n\nОткройте игру, чтобы посмотреть актуальную информацию."
	} else {
		return true, false
	}
	if err := a.sendMail(mailCtx, recipient, subject, body); err != nil {
		var attempts int
		_ = tx.QueryRow(mailCtx, `SELECT attempts FROM mail_outbox WHERE id=$1`, id).Scan(&attempts)
		backoff := time.Duration(1<<min(attempts, 10)) * time.Minute
		if backoff > time.Hour {
			backoff = time.Hour
		}
		_, _ = tx.Exec(mailCtx, `UPDATE mail_outbox SET attempts=attempts+1,available_at=now()+$2*interval '1 second',last_error_code='delivery_failed' WHERE id=$1`, id, backoff.Seconds())
		log.Printf("email delivery failed: kind=%s", kind)
		_ = tx.Commit(mailCtx)
		return true, false
	}
	if _, err := tx.Exec(mailCtx, `UPDATE mail_outbox SET sent_at=now(),attempts=attempts+1,last_error_code=NULL WHERE id=$1`, id); err != nil {
		return true, false
	}
	_ = tx.Commit(mailCtx)
	return true, true
}

func localSMTPHost(host string) bool {
	if host == "localhost" || host == "mailpit" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
