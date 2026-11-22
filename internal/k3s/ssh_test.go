package k3s

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func generateTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new ssh signer: %v", err)
	}
	return signer
}

// startTestSSHServer starts an in-process SSH server on a specific address
// (or "127.0.0.1:0") presenting hostKey and accepting any password.
func startTestSSHServer(t *testing.T, addr string, hostKey ssh.Signer) (string, func()) {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(hostKey)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("listen %s: %v", addr, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					_ = newChan.Reject(ssh.Prohibited, "test server")
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() {
		_ = ln.Close()
		<-done
	}
}

func TestSSHHostKeyTOFU(t *testing.T) {
	dir := t.TempDir()
	mgr := NewManager(dir)
	khPath := filepath.Join(dir, KnownHostsFile)

	key1 := generateTestSigner(t)
	key2 := generateTestSigner(t)
	fp1 := ssh.FingerprintSHA256(key1.PublicKey())
	fp2 := ssh.FingerprintSHA256(key2.PublicKey())

	addr, stop1 := startTestSSHServer(t, "127.0.0.1:0", key1)

	dial := func(logBuf *bytes.Buffer) (*ssh.Client, error) {
		return ssh.Dial("tcp", addr, &ssh.ClientConfig{
			User:            "root",
			Auth:            []ssh.AuthMethod{ssh.Password("testpass")},
			HostKeyCallback: mgr.hostKeyCallback(logBuf),
			Timeout:         5 * time.Second,
		})
	}

	// 1. First connection: host is unknown -> TOFU records key and logs SHA-256 fingerprint.
	var log1 bytes.Buffer
	client, err := dial(&log1)
	if err != nil {
		stop1()
		t.Fatalf("first dial failed: %v", err)
	}
	_ = client.Close()

	if !strings.Contains(log1.String(), fp1) {
		t.Errorf("first connection log missing SHA-256 fingerprint %s:\n%s", fp1, log1.String())
	}
	info, err := os.Stat(khPath)
	if err != nil {
		stop1()
		t.Fatalf("known_hosts not created: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("known_hosts mode = %04o, want 0600", info.Mode().Perm())
	}
	firstContents, err := os.ReadFile(khPath)
	if err != nil {
		stop1()
		t.Fatal(err)
	}

	// 2. Second connection with the same host key -> succeeds and does not duplicate entry.
	var log2 bytes.Buffer
	client, err = dial(&log2)
	if err != nil {
		stop1()
		t.Fatalf("second dial with matching key failed: %v", err)
	}
	_ = client.Close()

	if !strings.Contains(log2.String(), fp1) {
		t.Errorf("verified connection log missing SHA-256 fingerprint %s:\n%s", fp1, log2.String())
	}
	secondContents, err := os.ReadFile(khPath)
	if err != nil {
		stop1()
		t.Fatal(err)
	}
	if string(secondContents) != string(firstContents) {
		t.Errorf("known_hosts changed on matching key:\ngot:\n%s\nwant:\n%s", secondContents, firstContents)
	}

	// Stop server 1 and start server 2 on the same address with a DIFFERENT key (MITM).
	stop1()
	_, stop2 := startTestSSHServer(t, addr, key2)
	defer stop2()

	// 3. Third connection with changed host key -> MUST be refused with both fingerprints.
	var log3 bytes.Buffer
	client, err = dial(&log3)
	if err == nil {
		_ = client.Close()
		t.Fatal("dial with changed host key succeeded, want refusal")
	}
	msg := err.Error()
	if !strings.Contains(msg, fp1) || !strings.Contains(msg, fp2) {
		t.Errorf("mismatch error must report expected (%s) and received (%s) fingerprints, got: %v", fp1, fp2, err)
	}
	thirdContents, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(thirdContents) != string(firstContents) {
		t.Errorf("known_hosts was modified after key mismatch")
	}
}

func TestSSHHostKeyRequiresKnownHostsPath(t *testing.T) {
	mgr := NewManager("")
	key := generateTestSigner(t)
	cb := mgr.hostKeyCallback(nil)
	err := cb("127.0.0.1:22", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}, key.PublicKey())
	if err == nil {
		t.Fatal("expected error when knownHostsPath is empty")
	}
}
