package ade

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// OpenCode that is busy when it is time to close an idle connection resets it and
// never reads what has arrived on it.
func TestNoRequestIsLostWithAnIdleConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				sent := bufio.NewReader(conn)
				r, err := http.ReadRequest(sent)
				if err != nil {
					return
				}
				io.Copy(io.Discard, r.Body)
				fmt.Fprint(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}")
				sent.Peek(1)
				conn.(*net.TCPConn).SetLinger(0)
			}()
		}
	}()
	p := &Provider{Config: Config{ID: "one"}, client: &http.Client{Transport: nativeTransport("one")}, address: "http://" + listener.Addr().String()}
	for _, request := range []string{"GET /api/session", "POST /api/session", "GET /api/session", "PATCH /api/session/ses_1",
		"GET /api/session", "DELETE /api/session/ses_1", "GET /api/session"} {
		method, path, _ := strings.Cut(request, " ")
		var body any
		if method != "GET" {
			body = obj{"title": "a session"}
		}
		if _, err := p.call(t.Context(), method, path, body); err != nil {
			t.Error(err)
		}
	}
}
