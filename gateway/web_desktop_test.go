package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebDesktopFitRequiresAuthenticatedOwner(t *testing.T) {
	frames := make(chan [2]uint16, 8)
	d := newWebDesktop(t.Context(), nil, func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			var b [4]byte
			for {
				if _, err := io.ReadFull(server, b[:]); err != nil {
					return
				}
				frames <- [2]uint16{binary.BigEndian.Uint16(b[:2]), binary.BigEndian.Uint16(b[2:])}
				if _, err := server.Write([]byte{0}); err != nil {
					return
				}
			}
		}()
		return client, nil
	})
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	d.sessions[first] = &desktopWebSession{peer: "100.64.0.1"}
	d.sessions[second] = &desktopWebSession{peer: "100.64.0.2", authenticated: true}
	t.Cleanup(func() {
		if d.fit != nil {
			_ = d.fit.Close()
		}
	})
	request := func(id, host, origin, mode string, width, height int, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"mode":%q,"width":%d,"height":%d}`, mode, width, height)
		r := httptest.NewRequest(http.MethodPost, "http://avm.test:8080/fit?session="+id, strings.NewReader(body))
		r.RemoteAddr = host + ":12345"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		d.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s status=%d, want %d: %s", mode, rec.Code, want, rec.Body.String())
		}
	}
	same := "http://avm.test:8080"
	request(first, "100.64.0.1", "http://evil.test", "enable", 390, 664, http.StatusForbidden)
	request(first, "100.64.0.1", same, "enable", 390, 664, http.StatusUnauthorized)
	request(second, "100.64.0.1", same, "enable", 390, 664, http.StatusUnauthorized)
	request(second, "100.64.0.2", same, "enable", 1, 8192, http.StatusBadRequest)
	select {
	case frame := <-frames:
		t.Fatalf("unexpected fit request: %v", frame)
	default:
	}
	d.sessions[first].authenticated = true
	request(first, "100.64.0.1", same, "enable", 390, 664, http.StatusNoContent)
	request(second, "100.64.0.2", same, "enable", 620, 480, http.StatusNoContent)
	request(first, "100.64.0.1", same, "update", 800, 640, http.StatusBadRequest)
	request(first, "100.64.0.1", same, "disable", 0, 0, http.StatusConflict)
	request(second, "100.64.0.2", same, "update", 900, 400, http.StatusBadRequest)
	request(second, "100.64.0.2", same, "disable", 0, 0, http.StatusNoContent)
	for _, want := range [][2]uint16{{780, 1328}, {1240, 960}, {0, 0}} {
		select {
		case got := <-frames:
			if got != want {
				t.Fatalf("fit=%v, want %v", got, want)
			}
		default:
			t.Fatalf("missing fit request %v", want)
		}
	}
}

func TestDesktopDisconnectKeepsDisplayFit(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	owner := &desktopWebSession{authenticated: true}
	d := newWebDesktop(t.Context(), nil, nil)
	d.sessions["session"] = owner
	d.owner, d.fit = owner, client
	d.removeSession("session", owner)
	if d.owner != nil || d.fit != client || len(d.sessions) != 0 {
		t.Fatal("disconnect must keep display fit without retaining the session")
	}
	_ = server.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var data [4]byte
	if _, err := server.Read(data[:]); err == nil {
		t.Fatal("disconnect unexpectedly changed the display")
	}
}

type desktopAuthFixture struct {
	*bytes.Reader
	written bytes.Buffer
}

func (b *desktopAuthFixture) Write(p []byte) (int, error) { return b.written.Write(p) }

func TestDesktopAuthRelaysOnlyAppleAccounts(t *testing.T) {
	const version = "RFB 003.008\n"
	for _, tc := range []struct {
		name      string
		choice    byte
		auth      []byte
		wantError bool
	}{
		{"authenticated", 30, []byte{0, 0, 0, 0}, false},
		{"guest rejected", 30, []byte{0, 0, 0, 1, 0, 0, 0, 3, 'n', 'o', '!'}, true},
		{"no authentication", 1, nil, true},
		{"truncated result", 30, []byte{0, 0}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 固定假数据用于检查原样转发，不包含任何真实凭据。
			credentials := bytes.Repeat([]byte{7}, 130)
			challenge := []byte{0, 2, 0, 2, 3, 4, 5, 6}
			guestBytes := append([]byte(version), 2, 30, 1)
			guestBytes = append(append(guestBytes, challenge...), tc.auth...)
			browserBytes := append(append([]byte(version), tc.choice), credentials...)
			browser := &desktopAuthFixture{Reader: bytes.NewReader(browserBytes)}
			guest := &desktopAuthFixture{Reader: bytes.NewReader(guestBytes)}
			err := relayDesktopAuth(browser, guest)
			if (err != nil) != tc.wantError {
				t.Fatalf("result: %v", err)
			}
			if !tc.wantError && (!bytes.Equal(browser.written.Bytes(), guestBytes) ||
				!bytes.Equal(guest.written.Bytes(), browserBytes)) {
				t.Fatal("authentication handshake changed in relay")
			}
			if tc.choice != 30 && guest.written.Len() != len(version) {
				t.Fatal("forwarded the rejected security type")
			}
		})
	}
}
