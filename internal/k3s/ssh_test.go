package k3s

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

type recordedExec struct {
	cmd   string
	stdin string
}

func startTestExecSSHServer(t *testing.T, hostKey ssh.Signer, probeOut string) (string, *[]recordedExec, func()) {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(hostKey)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	var mu sync.Mutex
	var execs []recordedExec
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
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
						continue
					}
					ch, chReqs, err := newChan.Accept()
					if err != nil {
						continue
					}
					go func(ch ssh.Channel, chReqs <-chan *ssh.Request) {
						defer ch.Close()
						for req := range chReqs {
							if req.Type != "exec" {
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
								continue
							}
							var payload struct {
								Command string
							}
							_ = ssh.Unmarshal(req.Payload, &payload)
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
							stdinBytes, _ := io.ReadAll(ch)
							mu.Lock()
							execs = append(execs, recordedExec{cmd: payload.Command, stdin: string(stdinBytes)})
							mu.Unlock()

							if payload.Command == privilegeProbeCmd {
								_, _ = io.WriteString(ch, probeOut+"\n")
							} else {
								_, _ = io.WriteString(ch, "ok\n")
							}
							var status [4]byte
							binary.BigEndian.PutUint32(status[:], 0)
							_, _ = ch.SendRequest("exit-status", false, status[:])
							return
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), &execs, func() {
		_ = ln.Close()
		<-done
	}
}

func dialTestSSH(t *testing.T, addr, user string, hostKey ssh.Signer) *ssh.Client {
	t.Helper()
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password("sshsecret")},
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh dial: %v", err)
	}
	return client
}

func TestRunJoinScriptOverSSH(t *testing.T) {
	const script = "#!/usr/bin/env bash\necho 'hello' K3S_TOKEN='K10secret'\n"
	const token = "K10secret"

	t.Run("root runs bash -s without sudo probe", func(t *testing.T) {
		key := generateTestSigner(t)
		addr, execs, stop := startTestExecSSHServer(t, key, privNoPasswd)
		defer stop()

		client := dialTestSSH(t, addr, "root", key)
		defer client.Close()

		var log bytes.Buffer
		if err := runJoinScriptOverSSH(client, "10.0.0.2", 22, "root", script, token, "sshsecret", &log); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(*execs) != 1 {
			t.Fatalf("got %d execs, want 1", len(*execs))
		}
		if (*execs)[0].cmd != "bash -s" || (*execs)[0].stdin != script {
			t.Errorf("got exec %+v, want cmd=%q stdin=script", (*execs)[0], "bash -s")
		}
		if strings.Contains(log.String(), token) || strings.Contains(log.String(), "sshsecret") {
			t.Errorf("log leaked secret:\n%s", log.String())
		}
	})

	t.Run("non-root with NOPASSWD sudo runs sudo bash -s with script on stdin", func(t *testing.T) {
		key := generateTestSigner(t)
		addr, execs, stop := startTestExecSSHServer(t, key, privNoPasswd)
		defer stop()

		client := dialTestSSH(t, addr, "ancapi", key)
		defer client.Close()

		var log bytes.Buffer
		if err := runJoinScriptOverSSH(client, "10.0.0.2", 22, "ancapi", script, token, "sshsecret", &log); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(*execs) != 2 {
			t.Fatalf("got %d execs, want 2 (probe + script)", len(*execs))
		}
		if (*execs)[1].cmd != "sudo bash -s" || (*execs)[1].stdin != script {
			t.Errorf("got exec %+v, want cmd=%q stdin=script", (*execs)[1], "sudo bash -s")
		}
		if !strings.Contains(log.String(), "'sudo bash -s' < join.sh") {
			t.Errorf("log missing sudo bash -s indicator:\n%s", log.String())
		}
		if strings.Contains(log.String(), token) || strings.Contains(log.String(), "sshsecret") {
			t.Errorf("log leaked secret:\n%s", log.String())
		}
	})

	t.Run("non-root with password sudo feeds password on stdin", func(t *testing.T) {
		key := generateTestSigner(t)
		addr, execs, stop := startTestExecSSHServer(t, key, privNeedPass)
		defer stop()

		client := dialTestSSH(t, addr, "ancapi", key)
		defer client.Close()

		var log bytes.Buffer
		if err := runJoinScriptOverSSH(client, "10.0.0.2", 22, "ancapi", script, token, "sudopass'1", &log); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(*execs) != 2 {
			t.Fatalf("got %d execs, want 2", len(*execs))
		}
		got := (*execs)[1]
		wantCmd := "sudo -S -p '' bash -c " + shellSingleQuote(script)
		if got.cmd != wantCmd || got.stdin != "sudopass'1\n" {
			t.Errorf("got exec %+v, want cmd=%q stdin=%q", got, wantCmd, "sudopass'1\n")
		}
		if strings.Contains(log.String(), token) || strings.Contains(log.String(), "sudopass'1") {
			t.Errorf("log leaked secret:\n%s", log.String())
		}
	})

	t.Run("non-root requiring password fails clearly when empty", func(t *testing.T) {
		key := generateTestSigner(t)
		addr, execs, stop := startTestExecSSHServer(t, key, privNeedPass)
		defer stop()

		client := dialTestSSH(t, addr, "ancapi", key)
		defer client.Close()

		var log bytes.Buffer
		err := runJoinScriptOverSSH(client, "10.0.0.2", 22, "ancapi", script, token, "", &log)
		if err == nil || !strings.Contains(err.Error(), "requires a sudo password") {
			t.Fatalf("got err=%v, want sudo password error", err)
		}
		if len(*execs) != 1 {
			t.Fatalf("script should not execute without sudo password, got %d execs", len(*execs))
		}
	})

	t.Run("non-root without sudo fails clearly", func(t *testing.T) {
		key := generateTestSigner(t)
		addr, _, stop := startTestExecSSHServer(t, key, privNoSudo)
		defer stop()

		client := dialTestSSH(t, addr, "ancapi", key)
		defer client.Close()

		var log bytes.Buffer
		err := runJoinScriptOverSSH(client, "10.0.0.2", 22, "ancapi", script, token, "sshsecret", &log)
		if err == nil || !strings.Contains(err.Error(), "sudo is not installed") {
			t.Fatalf("got err=%v, want sudo not installed error", err)
		}
	})
}
