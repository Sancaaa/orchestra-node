package web

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckWSOrigin(t *testing.T) {
	req := func(remoteAddr, host, origin, secSite, xfProto string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/pods/default/web-1/shell", nil)
		r.RemoteAddr = remoteAddr
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if secSite != "" {
			r.Header.Set("Sec-Fetch-Site", secSite)
		}
		if xfProto != "" {
			r.Header.Set("X-Forwarded-Proto", xfProto)
		}
		return r
	}

	if !checkWSOrigin(req("127.0.0.1:4000", "k3s.example.com", "https://k3s.example.com", "same-origin", "https")) {
		t.Error("expected matching https Origin behind Caddy to pass")
	}
	if !checkWSOrigin(req("127.0.0.1:4000", "127.0.0.1:8085", "http://127.0.0.1:8085", "", "")) {
		t.Error("expected matching local http Origin to pass")
	}
	if checkWSOrigin(req("127.0.0.1:4000", "k3s.example.com", "https://evil.example", "cross-site", "https")) {
		t.Error("expected cross-site Origin to be rejected")
	}
	if checkWSOrigin(req("127.0.0.1:4000", "k3s.example.com", "", "", "https")) {
		t.Error("expected missing Origin to be rejected")
	}
	if checkWSOrigin(req("127.0.0.1:4000", "k3s.example.com", "http://k3s.example.com", "same-origin", "https")) {
		t.Error("expected http Origin on forwarded https request to be rejected")
	}
}

func TestWebSocketRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := acceptWS(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer ws.Close(1000, "done")
		for {
			op, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if op == wsOpBinary {
				if err := ws.WriteBinary(append([]byte("echo:"), data...)); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	const clientKey = "dGhlIHNhbXBsZSBub25jZQ=="
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\n"+
		"Host: "+addr+"\r\n"+
		"Upgrade: websocket\r\n"+
		"Connection: Upgrade\r\n"+
		"Sec-WebSocket-Key: "+clientKey+"\r\n"+
		"Sec-WebSocket-Version: 13\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	sum := sha1.Sum([]byte(clientKey + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != wantAccept {
		t.Fatalf("Sec-WebSocket-Accept = %q, want %q", got, wantAccept)
	}

	// Send masked binary frame "hi".
	mask := [4]byte{1, 2, 3, 4}
	payload := []byte("hi")
	frame := []byte{0x80 | wsOpBinary, 0x80 | byte(len(payload)), mask[0], mask[1], mask[2], mask[3], payload[0] ^ mask[0], payload[1] ^ mask[1]}
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}

	// Read unmasked server binary frame "echo:hi".
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		t.Fatal(err)
	}
	if hdr[0]&0x0F != wsOpBinary || hdr[1]&0x80 != 0 {
		t.Fatalf("unexpected server frame header: %v", hdr)
	}
	n := int(hdr[1] & 0x7F)
	out := make([]byte, n)
	if _, err := io.ReadFull(br, out); err != nil {
		t.Fatal(err)
	}
	if string(out) != "echo:hi" {
		t.Fatalf("got %q, want echo:hi", out)
	}

	// Send masked close frame cleanly.
	closeFrame := []byte{0x80 | wsOpClose, 0x80 | 2, mask[0], mask[1], mask[2], mask[3], 0x03 ^ mask[0], 0xe8 ^ mask[1]}
	_, _ = conn.Write(closeFrame)
	_ = binary.BigEndian
}
