package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
)

func clientHello(t *testing.T, domain string) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ctx := within(t, patience)
	go tls.Client(client, &tls.Config{ServerName: domain}).HandshakeContext(ctx)
	_ = server.SetReadDeadline(time.Now().Add(patience))
	header := make([]byte, 5)
	if _, err := io.ReadFull(server, header); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, binary.BigEndian.Uint16(header[3:]))
	if _, err := io.ReadFull(server, message); err != nil {
		t.Fatal(err)
	}
	return append(header, message...)
}

func TestWebPrefaceDoesNotRouteAnOversizeIncompleteHTTPRequest(t *testing.T) {
	client, gateway := net.Pipe()
	defer client.Close()
	defer gateway.Close()
	go func() { _, _ = io.WriteString(client, "GET / HTTP/1.1\r\nX-Fill: "+strings.Repeat("x", maxWebPreface)) }()
	if _, err := readWebPreface(context.Background(), gateway, new(adapter.InboundContext), time.Second); err == nil {
		t.Fatal("routed an incomplete request before reading its Host header")
	}
}

func splitClientHello(hello []byte) [][]byte {
	// Split both the TCP writes and TLS records. The first record has only the
	// handshake header and the start of the ClientHello, before the SNI.
	const firstRecordLen = 12
	first := bytes.Clone(hello[:5+firstRecordLen])
	binary.BigEndian.PutUint16(first[3:], firstRecordLen)
	second := append(bytes.Clone(hello[:5]), hello[5+firstRecordLen:]...)
	binary.BigEndian.PutUint16(second[3:], uint16(len(second)-5))
	return [][]byte{first[:7], first[7:], second}
}

func TestWebPrefaceDeadlineAndReplay(t *testing.T) {
	hello := clientHello(t, "site.example")
	for _, prefix := range [][]byte{nil, hello[:7], []byte("GET / HTTP/1.1\r\nHost: site.example\r\n")} {
		client, gateway := net.Pipe()
		go func() { _, _ = client.Write(prefix) }()
		_, err := readWebPreface(context.Background(), gateway, new(adapter.InboundContext), 35*time.Millisecond)
		client.Close()
		gateway.Close()
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatalf("partial input %x returned %v, want timeout", prefix, err)
		}
	}
	for _, fragments := range [][][]byte{
		splitClientHello(hello),
		{[]byte("GET / HTTP/1.1\r\nHo"), []byte("st: Site.Example.\r\n\r\n")},
	} {
		client, gateway := net.Pipe()
		go func() {
			defer client.Close()
			for _, fragment := range fragments {
				_, _ = client.Write(fragment)
			}
		}()
		metadata := new(adapter.InboundContext)
		conn, err := readWebPreface(context.Background(), gateway, metadata, time.Second)
		if err != nil {
			gateway.Close()
			t.Fatal(err)
		}
		got, err := io.ReadAll(conn)
		conn.Close()
		if err != nil || metadata.Domain != "site.example" || !bytes.Equal(got, bytes.Join(fragments, nil)) {
			t.Fatalf("domain=%q replay=%d bytes err=%v", metadata.Domain, len(got), err)
		}
	}
}
