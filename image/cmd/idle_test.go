package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// wsFrame builds a WebSocket frame; masked, as browsers send them.
func wsFrame(opcode byte, payload []byte, masked bool) []byte {
	var b bytes.Buffer
	b.WriteByte(0x80 | opcode)
	m := byte(0)
	if masked {
		m = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		b.WriteByte(m | byte(n))
	case n < 1<<16:
		b.WriteByte(m | 126)
		binary.Write(&b, binary.BigEndian, uint16(n))
	default:
		b.WriteByte(m | 127)
		binary.Write(&b, binary.BigEndian, uint64(n))
	}
	if !masked {
		b.Write(payload)
		return b.Bytes()
	}
	key := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	b.Write(key[:])
	for i, c := range payload {
		b.WriteByte(c ^ key[i%4])
	}
	return b.Bytes()
}

func TestWSInputParser(t *testing.T) {
	big := append([]byte("0"), bytes.Repeat([]byte("x"), 300)...)
	huge := append([]byte("1"), bytes.Repeat([]byte("0"), 70000)...)
	cases := []struct {
		name  string
		frame []byte
		input bool
	}{
		{"typing (text)", wsFrame(1, []byte("0ls\r"), true), true},
		{"typing (binary)", wsFrame(2, []byte("0x"), true), true},
		{"unmasked", wsFrame(2, []byte("0x"), false), true},
		{"16-bit length", wsFrame(2, big, true), true},
		{"resize", wsFrame(1, []byte(`1{"columns":80,"rows":24}`), true), false},
		{"auth token", wsFrame(1, []byte(`{"AuthToken":""}`), true), false},
		{"pong", wsFrame(0xA, []byte("0"), true), false},
		{"ping", wsFrame(0x9, nil, true), false},
		{"64-bit length, not input", wsFrame(2, huge, true), false},
		{"empty", wsFrame(2, nil, true), false},
	}
	var stream []byte
	want := 0
	for _, c := range cases {
		n := 0
		p := wsInputParser{onInput: func() { n++ }}
		p.feed(c.frame)
		if (n == 1) != c.input || n > 1 {
			t.Errorf("%s: %d inputs", c.name, n)
		}
		stream = append(stream, c.frame...)
		if c.input {
			want++
		}
	}
	// All frames back to back, fed whole and one byte at a time: frame
	// boundaries are followed across reads.
	for _, step := range []int{len(stream), 1, 3, 7} {
		n := 0
		p := wsInputParser{onInput: func() { n++ }}
		for i := 0; i < len(stream); i += step {
			p.feed(stream[i:min(i+step, len(stream))])
		}
		if n != want {
			t.Errorf("step %d: %d inputs, want %d", step, n, want)
		}
	}
}

// waitClosed reports whether the server closes conn within d.
func waitClosed(conn net.Conn, d time.Duration) bool {
	conn.SetReadDeadline(time.Now().Add(d))
	_, err := io.Copy(io.Discard, conn)
	return err == nil // EOF: closed by the server; a timeout is an error
}

// Typing keeps a terminal open; resizes, pongs and silence don't.
func TestIdleTimeout(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"KUBE_TERM_IDLE_TIMEOUT": "400ms"})
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	conn, _ := sessionWS(t, h, ck)
	defer conn.Close()
	for i := 0; i < 10; i++ {
		conn.Write(wsFrame(1, []byte("0k"), true))
		time.Sleep(100 * time.Millisecond)
	}
	if strings.Contains(h.logs.String(), `"event":"terminal_session"`) {
		t.Fatal("closed while typing")
	}
	start := time.Now()
	go func() {
		for i := 0; i < 10; i++ {
			conn.Write(wsFrame(1, []byte(`1{"columns":80,"rows":24}`), true))
			conn.Write(wsFrame(0xA, []byte("0"), true))
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if !waitClosed(conn, 3*time.Second) {
		t.Fatal("not closed when idle")
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 1500*time.Millisecond {
		t.Errorf("closed after %v", d)
	}
	waitFor(t, "terminal_session logged", func() bool {
		return strings.Contains(h.logs.String(), `"ended":"idle"`)
	})
	// The pod goes like any other closed terminal's.
	waitFor(t, "pod deleted", func() bool { return len(h.kube.names("pods")) == 0 })
}

// Without a timeout, and for an ordinary close, the reason says so.
func TestNoIdleTimeout(t *testing.T) {
	h := newSessionHarness(t, nil)
	ck := h.loginAs("alice")
	h.openTerminal(ck)
	conn, br := sessionWS(t, h, ck)
	time.Sleep(300 * time.Millisecond)
	echo(t, conn, br, "still here")
	conn.Close()
	waitFor(t, "terminal_session logged", func() bool {
		return strings.Contains(h.logs.String(), `"ended":"closed"`)
	})
}

// Single-pod mode closes idle terminals too.
func TestIdleTimeoutSinglePod(t *testing.T) {
	h := newHarness(t, "oidc", map[string]string{"KUBE_TERM_IDLE_TIMEOUT": "300ms", "test:debuglog": "true"})
	ck := sessionFrom(h.login())
	conn, _, status := wsDial(t, h.front.URL, ck, "")
	if status != 101 {
		t.Fatalf("status %d", status)
	}
	defer conn.Close()
	if !waitClosed(conn, 3*time.Second) {
		t.Fatal("not closed when idle")
	}
	waitFor(t, "terminal_session logged", func() bool {
		return strings.Contains(h.logs.String(), `"ended":"idle"`)
	})
}

// Caps: per user, then overall; the refused page says which, and no pod is
// made.
func TestSessionCaps(t *testing.T) {
	h := newSessionHarness(t, map[string]string{"OIDC_ALLOWED_GROUPS": "kube-term-app-dev,devops",
		"KUBE_TERM_MAX_SESSION_PODS": "2", "KUBE_TERM_MAX_SESSION_PODS_PER_USER": "1"})
	alice := h.loginAs("alice", "kube-term-app-dev", "devops")
	h.openTerminalAt(alice, "/terminal/devops/")
	status, page, _ := h.get(alice, "/terminal/kube-term-app-dev/")
	if status != 429 || !strings.Contains(page, "Too many terminals") {
		t.Fatalf("second role: %d %s", status, page)
	}
	h.openTerminalAt(h.loginAs("bob"), "/terminal/kube-term-app-dev/")
	status, page, _ = h.get(h.loginAs("carol"), "/terminal/kube-term-app-dev/")
	if status != 503 || !strings.Contains(page, "kube-term is full") {
		t.Fatalf("third user: %d %s", status, page)
	}
	if n := len(h.kube.names("pods")); n != 2 {
		t.Fatalf("%d pods", n)
	}
	for _, reason := range []string{`"reason":"user_capacity"`, `"reason":"capacity"`} {
		if !strings.Contains(h.logs.String(), reason) {
			t.Errorf("no session_refused %s", reason)
		}
	}
}
