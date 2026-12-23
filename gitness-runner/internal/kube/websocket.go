package kube

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// socket is the client side of a WebSocket (RFC 6455), as much of it as exec needs.
type socket struct {
	conn net.Conn
	r    *bufio.Reader
	mu   sync.Mutex // of the writes
}

const (
	opContinue = 0x0
	opBinary   = 0x2
	opClose    = 0x8
	opPing     = 0x9
	opPong     = 0xA
	maxMessage = 16 << 20
)

// upgrade sends the request on conn and switches to the protocol.
func upgrade(conn net.Conn, req *http.Request, protocol string) (*socket, error) {
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", base64.StdEncoding.EncodeToString(key))
	req.Header.Set("Sec-WebSocket-Protocol", protocol)
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		return nil, readError(res)
	}
	return &socket{conn: conn, r: r}, nil
}

// write sends a frame. A client masks what it sends.
func (s *socket) write(op byte, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	frame := []byte{0x80 | op}
	switch n := len(data); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n < 1<<16:
		frame = binary.BigEndian.AppendUint16(append(frame, 0x80|126), uint16(n))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, 0x80|127), uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	frame = append(frame, mask[:]...)
	for i, b := range data {
		frame = append(frame, b^mask[i%4])
	}
	_, err := s.conn.Write(frame)
	return err
}

// read returns the next message, io.EOF at the end.
func (s *socket) read() ([]byte, error) {
	var message []byte
	for {
		var head [2]byte
		if _, err := io.ReadFull(s.r, head[:]); err != nil {
			return nil, err
		}
		size := uint64(head[1] & 0x7f)
		switch size {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(s.r, b[:]); err != nil {
				return nil, err
			}
			size = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(s.r, b[:]); err != nil {
				return nil, err
			}
			size = binary.BigEndian.Uint64(b[:])
		}
		if head[1]&0x80 != 0 || size > maxMessage || uint64(len(message))+size > maxMessage {
			return nil, errors.New("invalid websocket frame")
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(s.r, data); err != nil {
			return nil, err
		}
		switch op := head[0] & 0x0f; op {
		case opClose:
			return nil, io.EOF
		case opPing:
			if err := s.write(opPong, data); err != nil {
				return nil, err
			}
		case opPong:
		case opContinue, 0x1, opBinary:
			message = append(message, data...)
			if head[0]&0x80 != 0 {
				return message, nil
			}
		default:
			return nil, fmt.Errorf("unknown websocket frame %d", op)
		}
	}
}

// keepAlive pings the server until done is closed: a quiet script must not be cut by a proxy.
func (s *socket) keepAlive(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-time.After(20 * time.Second):
			if s.write(opPing, nil) != nil {
				return
			}
		}
	}
}
