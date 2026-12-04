package main

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"testing"
)

type smtpCapture struct {
	address  string
	messages chan string
	listener net.Listener
}

func newSMTPCapture(t *testing.T) *smtpCapture {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start local SMTP capture: %v", err)
	}
	capture := &smtpCapture{address: listener.Addr().String(), messages: make(chan string, 8), listener: listener}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go capture.handle(connection)
		}
	}()
	return capture
}

func (s *smtpCapture) hostPort() (string, string) {
	host, port, _ := net.SplitHostPort(s.address)
	return host, port
}

func (s *smtpCapture) handle(connection net.Conn) {
	defer connection.Close()
	reader := bufio.NewReader(connection)
	writer := bufio.NewWriter(connection)
	respond := func(value string) bool {
		if _, err := fmt.Fprint(writer, value+"\r\n"); err != nil {
			return false
		}
		return writer.Flush() == nil
	}
	if !respond("220 local-test-smtp") {
		return
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(command, "EHLO "), strings.HasPrefix(command, "HELO "):
			if !respond("250-local-test-smtp") || !respond("250 HELP") {
				return
			}
		case strings.HasPrefix(command, "MAIL FROM:"), strings.HasPrefix(command, "RCPT TO:"):
			if !respond("250 OK") {
				return
			}
		case command == "DATA":
			if !respond("354 End data with <CR><LF>.<CR><LF>") {
				return
			}
			var message strings.Builder
			for {
				part, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(part, "\r\n") == "." {
					break
				}
				if strings.HasPrefix(part, "..") {
					part = part[1:]
				}
				message.WriteString(part)
			}
			s.messages <- message.String()
			if !respond("250 message accepted") {
				return
			}
		case command == "QUIT":
			_ = respond("221 bye")
			return
		default:
			if !respond("250 OK") {
				return
			}
		}
	}
}
