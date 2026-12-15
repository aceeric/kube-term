package main

// Idle timeout (KUBE_TERM_IDLE_TIMEOUT): a terminal nobody types into for
// that long is closed, in both modes. Only keyboard input counts: ttyd's
// client sends it as WebSocket data frames whose payload starts with '0'
// (ttyd's INPUT command). Resizes, the browser's automatic pongs and the
// terminal's output don't, so a terminal left following `kubectl logs -f`
// is idle too. ttyd's page then offers to reconnect: a new shell, in the
// same pod if it's still there.

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

var errIdle = errors.New("terminal idle")

// endReason says why a terminal's WebSocket ended, from its request context.
func endReason(ctx context.Context) string {
	switch {
	case errors.Is(context.Cause(ctx), errIdle):
		return "idle"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "session_expired"
	default:
		return "closed"
	}
}

// withIdleTimeout returns a context that's cancelled (cause errIdle) after
// timeout without keyboard input, and a ResponseWriter whose hijacked
// connection reports that input. stop releases the watcher.
func withIdleTimeout(ctx context.Context, w http.ResponseWriter, timeout time.Duration, now func() time.Time) (context.Context, http.ResponseWriter, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	iw := &idleWriter{ResponseWriter: w}
	iw.last.Store(now().UnixNano())
	done := make(chan struct{})
	go func() {
		for {
			wait := time.Duration(iw.last.Load()+int64(timeout)) - time.Duration(now().UnixNano())
			if wait <= 0 {
				cancel(errIdle)
				return
			}
			select {
			case <-time.After(wait):
			case <-done:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	iw.now = now
	return ctx, iw, func() { close(done); cancel(nil) }
}

type idleWriter struct {
	http.ResponseWriter
	now  func() time.Time
	last atomic.Int64 // UnixNano of the last keyboard input
}

func (w *idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *idleWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	ic := &inputConn{Conn: conn}
	ic.parser.onInput = func() { w.last.Store(w.now().UnixNano()) }
	// Bytes the server already buffered went past the parser: none, for a
	// client waiting for the 101 response; the proxy reads conn from here on.
	return ic, brw, nil
}

// inputConn watches the browser→server half of a WebSocket.
type inputConn struct {
	net.Conn
	parser wsInputParser
}

func (c *inputConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.parser.feed(b[:n])
	return n, err
}

// wsInputParser follows client WebSocket frames (RFC 6455) as they stream
// by, calling onInput for each data frame whose unmasked first payload byte
// is '0'.
type wsInputParser struct {
	hdr       [14]byte
	n, need   int    // header bytes collected / needed
	remaining uint64 // payload bytes left in the current frame
	first     bool   // the next payload byte is the frame's first
	opcode    byte
	mask      [4]byte
	onInput   func()
}

func (p *wsInputParser) feed(b []byte) {
	for len(b) > 0 {
		if p.remaining == 0 {
			p.hdr[p.n] = b[0]
			p.n++
			b = b[1:]
			if p.n == 2 {
				p.need = 2 + 4*int(p.hdr[1]>>7)
				switch p.hdr[1] & 0x7f {
				case 126:
					p.need += 2
				case 127:
					p.need += 8
				}
			}
			if p.n < 2 || p.n < p.need {
				continue
			}
			p.opcode = p.hdr[0] & 0x0f
			off := 2
			switch l := p.hdr[1] & 0x7f; l {
			case 126:
				p.remaining = uint64(p.hdr[2])<<8 | uint64(p.hdr[3])
				off = 4
			case 127:
				p.remaining = 0
				for i := 2; i < 10; i++ {
					p.remaining = p.remaining<<8 | uint64(p.hdr[i])
				}
				off = 10
			default:
				p.remaining = uint64(l)
			}
			p.mask = [4]byte{}
			if p.hdr[1]&0x80 != 0 {
				copy(p.mask[:], p.hdr[off:off+4])
			}
			p.n, p.need, p.first = 0, 0, true
			continue
		}
		if p.first {
			if (p.opcode == 1 || p.opcode == 2) && b[0]^p.mask[0] == '0' && p.onInput != nil {
				p.onInput()
			}
			p.first = false
		}
		k := uint64(len(b))
		if k > p.remaining {
			k = p.remaining
		}
		p.remaining -= k
		b = b[k:]
	}
}
