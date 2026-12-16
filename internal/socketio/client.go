package socketio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var ErrClosed = errors.New("socket closed")

type RejectedError struct {
	Message string
}

func (e *RejectedError) Error() string {
	return "rejected: " + e.Message
}

type Options struct {
	URL       string
	Namespace string
	Auth      map[string]any
	Header    http.Header
	Timeout   time.Duration
}

type Conn struct {
	ws     *websocket.Conn
	prefix string

	writeMu sync.Mutex

	mu       sync.Mutex
	nextAck  int
	acks     map[int]chan json.RawMessage
	waiters  map[string][]chan json.RawMessage
	handlers map[string]func(json.RawMessage)
	err      error

	done      chan struct{}
	closeOnce sync.Once
}

func Dial(ctx context.Context, opts Options) (*Conn, error) {
	endpoint, err := url.Parse(opts.URL)
	if err != nil {
		return nil, err
	}
	switch endpoint.Scheme {
	case "https":
		endpoint.Scheme = "wss"
	default:
		endpoint.Scheme = "ws"
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/socket.io/"
	endpoint.RawQuery = url.Values{"EIO": {"4"}, "transport": {"websocket"}}.Encode()

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	dialer := websocket.Dialer{HandshakeTimeout: timeout, Proxy: http.ProxyFromEnvironment}
	ws, _, err := dialer.DialContext(ctx, endpoint.String(), opts.Header)
	if err != nil {
		return nil, fmt.Errorf("websocket: %w", err)
	}

	conn := &Conn{
		ws:       ws,
		prefix:   namespacePrefix(opts.Namespace),
		acks:     map[int]chan json.RawMessage{},
		waiters:  map[string][]chan json.RawMessage{},
		handlers: map[string]func(json.RawMessage){},
		done:     make(chan struct{}),
	}
	if err := conn.handshake(opts.Auth, time.Now().Add(timeout)); err != nil {
		ws.Close()
		return nil, err
	}
	go conn.readLoop()
	return conn, nil
}

func namespacePrefix(namespace string) string {
	if namespace == "" || namespace == "/" {
		return ""
	}
	return namespace + ","
}

func (c *Conn) handshake(auth map[string]any, deadline time.Time) error {
	c.ws.SetReadDeadline(deadline)
	defer c.ws.SetReadDeadline(time.Time{})

	_, open, err := c.ws.ReadMessage()
	if err != nil {
		return fmt.Errorf("engine.io open: %w", err)
	}
	if len(open) == 0 || open[0] != '0' {
		return fmt.Errorf("engine.io open: unexpected %q", truncate(open))
	}

	payload, err := json.Marshal(auth)
	if err != nil {
		return err
	}
	if err := c.write("40" + c.prefix + string(payload)); err != nil {
		return err
	}
	for {
		_, message, err := c.ws.ReadMessage()
		if err != nil {
			return fmt.Errorf("namespace connect: %w", err)
		}
		text := string(message)
		switch {
		case text == "2":
			if err := c.write("3"); err != nil {
				return err
			}
		case strings.HasPrefix(text, "40"+c.prefix):
			return nil
		case strings.HasPrefix(text, "44"+c.prefix):
			var refusal struct {
				Message string `json:"message"`
			}
			json.Unmarshal([]byte(strings.TrimPrefix(text, "44"+c.prefix)), &refusal)
			return &RejectedError{Message: refusal.Message}
		}
	}
}

func (c *Conn) readLoop() {
	for {
		_, message, err := c.ws.ReadMessage()
		if err != nil {
			c.shutdown(err)
			return
		}
		text := string(message)
		switch {
		case text == "2":
			c.write("3")
		case text == "1":
			c.shutdown(ErrClosed)
			return
		case strings.HasPrefix(text, "4"):
			if !c.handlePacket(text[1:]) {
				return
			}
		}
	}
}

func (c *Conn) handlePacket(packet string) bool {
	if packet == "" {
		return true
	}
	kind, rest := packet[0], packet[1:]
	if c.prefix != "" {
		if !strings.HasPrefix(rest, c.prefix) {
			return true
		}
		rest = rest[len(c.prefix):]
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	id, _ := strconv.Atoi(rest[:digits])
	data := rest[digits:]

	switch kind {
	case '1':
		c.shutdown(errors.New("server disconnected the socket"))
		return false
	case '2':
		var args []json.RawMessage
		if json.Unmarshal([]byte(data), &args) != nil || len(args) == 0 {
			return true
		}
		var name string
		if json.Unmarshal(args[0], &name) != nil {
			return true
		}
		payload := json.RawMessage("null")
		if len(args) > 1 {
			payload = args[1]
		}
		c.dispatch(name, payload)
	case '3':
		var args []json.RawMessage
		json.Unmarshal([]byte(data), &args)
		payload := json.RawMessage("null")
		if len(args) > 0 {
			payload = args[0]
		}
		c.mu.Lock()
		ch := c.acks[id]
		delete(c.acks, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- payload
		}
	}
	return true
}

func (c *Conn) dispatch(name string, payload json.RawMessage) {
	c.mu.Lock()
	waiters := c.waiters[name]
	delete(c.waiters, name)
	handler := c.handlers[name]
	c.mu.Unlock()
	for _, waiter := range waiters {
		select {
		case waiter <- payload:
		default:
		}
	}
	if handler != nil {
		handler(payload)
	}
}

func (c *Conn) On(event string, handler func(json.RawMessage)) {
	c.mu.Lock()
	c.handlers[event] = handler
	c.mu.Unlock()
}

func (c *Conn) Emit(event string, payload any) error {
	frame, err := eventFrame(event, payload)
	if err != nil {
		return err
	}
	return c.write("42" + c.prefix + frame)
}

func (c *Conn) Command(ctx context.Context, event string, payload any, expect ...string) (json.RawMessage, error) {
	result := make(chan json.RawMessage, 1)
	c.mu.Lock()
	for _, name := range expect {
		c.waiters[name] = append(c.waiters[name], result)
	}
	c.nextAck++
	id := c.nextAck
	ack := make(chan json.RawMessage, 1)
	c.acks[id] = ack
	c.mu.Unlock()
	defer c.forget(id, expect, result)

	frame, err := eventFrame(event, payload)
	if err != nil {
		return nil, err
	}
	if err := c.write("42" + c.prefix + strconv.Itoa(id) + frame); err != nil {
		return nil, err
	}
	for {
		select {
		case data := <-result:
			return data, nil
		case response := <-ack:
			if message, rejected := rejection(response); rejected {
				return nil, &RejectedError{Message: message}
			}
			if len(expect) == 0 {
				return response, nil
			}
			ack = nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.done:
			return nil, c.Err()
		}
	}
}

func (c *Conn) forget(id int, expect []string, result chan json.RawMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.acks, id)
	for _, name := range expect {
		remaining := c.waiters[name][:0]
		for _, waiter := range c.waiters[name] {
			if waiter != result {
				remaining = append(remaining, waiter)
			}
		}
		if len(remaining) == 0 {
			delete(c.waiters, name)
		} else {
			c.waiters[name] = remaining
		}
	}
}

func rejection(response json.RawMessage) (string, bool) {
	var ack struct {
		Accepted *bool  `json:"accepted"`
		Message  string `json:"message"`
	}
	if json.Unmarshal(response, &ack) != nil || ack.Accepted == nil || *ack.Accepted {
		return "", false
	}
	return ack.Message, true
}

func eventFrame(event string, payload any) (string, error) {
	encoded, err := json.Marshal([]any{event, payload})
	return string(encoded), err
}

func (c *Conn) write(text string) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return c.Err()
	default:
	}
	c.ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.ws.WriteMessage(websocket.TextMessage, []byte(text))
}

func (c *Conn) Done() <-chan struct{} {
	return c.done
}

func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		return ErrClosed
	}
	return c.err
}

func (c *Conn) Close() {
	if c.prefix != "" {
		c.write("41" + c.prefix)
	}
	c.shutdown(ErrClosed)
}

func (c *Conn) Drop() {
	c.ws.UnderlyingConn().Close()
	c.shutdown(errors.New("connection dropped"))
}

func (c *Conn) shutdown(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.done)
		c.ws.Close()
	})
}

func truncate(message []byte) string {
	if len(message) > 80 {
		return string(message[:80])
	}
	return string(message)
}
