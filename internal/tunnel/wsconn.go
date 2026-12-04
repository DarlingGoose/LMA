package tunnel

import (
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// WSConn adapts binary WebSocket frames to the net.Conn byte stream expected
// by hashicorp/yamux.
type WSConn struct {
	c  *websocket.Conn
	mu sync.Mutex
	r  io.Reader
}

// NewWSConn wraps a gorilla/websocket connection for yamux multiplexing.
func NewWSConn(c *websocket.Conn) *WSConn { return &WSConn{c: c} }

func (c *WSConn) Read(p []byte) (int, error) {
	for {
		if c.r != nil {
			n, err := c.r.Read(p)
			if err == io.EOF {
				c.r = nil
				if n > 0 {
					return n, nil
				}
				continue
			}
			return n, err
		}
		msgType, r, err := c.c.NextReader()
		if err != nil {
			return 0, err
		}
		if msgType != websocket.BinaryMessage {
			continue
		}
		c.r = r
	}
}

func (c *WSConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.c.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *WSConn) Close() error         { return c.c.Close() }
func (c *WSConn) LocalAddr() net.Addr  { return c.c.LocalAddr() }
func (c *WSConn) RemoteAddr() net.Addr { return c.c.RemoteAddr() }

func (c *WSConn) SetDeadline(t time.Time) error {
	_ = c.c.SetReadDeadline(t)
	return c.c.SetWriteDeadline(t)
}

func (c *WSConn) SetReadDeadline(t time.Time) error  { return c.c.SetReadDeadline(t) }
func (c *WSConn) SetWriteDeadline(t time.Time) error { return c.c.SetWriteDeadline(t) }
