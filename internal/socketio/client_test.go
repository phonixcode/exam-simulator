package socketio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fakeServer struct {
	t       *testing.T
	handle  func(conn *websocket.Conn, message string)
	refuse  bool
	gotAuth chan string
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/socket.io/" || r.URL.Query().Get("EIO") != "4" {
		http.NotFound(w, r)
		return
	}
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.WriteMessage(websocket.TextMessage, []byte(`0{"sid":"abc","pingInterval":25000,"pingTimeout":20000}`))
	conn.WriteMessage(websocket.TextMessage, []byte("2"))
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		message := string(raw)
		switch {
		case strings.HasPrefix(message, "40/exam,"):
			f.gotAuth <- strings.TrimPrefix(message, "40/exam,")
			if f.refuse {
				conn.WriteMessage(websocket.TextMessage, []byte(`44/exam,{"message":"Invalid token"}`))
				return
			}
			conn.WriteMessage(websocket.TextMessage, []byte(`40/exam,{"sid":"s1"}`))
		case f.handle != nil:
			f.handle(conn, message)
		}
	}
}

func dial(t *testing.T, server *fakeServer) *Conn {
	t.Helper()
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	conn, err := Dial(context.Background(), Options{URL: httpServer.URL, Namespace: "/exam", Auth: map[string]any{"token": "t1"}, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func TestConnectsToNamespaceWithAuth(t *testing.T) {
	server := &fakeServer{t: t, gotAuth: make(chan string, 1)}
	dial(t, server)
	if auth := <-server.gotAuth; auth != `{"token":"t1"}` {
		t.Fatalf("auth sent as %s", auth)
	}
}

func TestReportsRefusedConnection(t *testing.T) {
	httpServer := httptest.NewServer(&fakeServer{t: t, refuse: true, gotAuth: make(chan string, 1)})
	defer httpServer.Close()
	_, err := Dial(context.Background(), Options{URL: httpServer.URL, Namespace: "/exam", Timeout: 2 * time.Second})
	var rejected *RejectedError
	if !errors.As(err, &rejected) || rejected.Message != "Invalid token" {
		t.Fatalf("got %v", err)
	}
}

func TestCommandResolvesOnResultEvent(t *testing.T) {
	server := &fakeServer{t: t, gotAuth: make(chan string, 1), handle: func(conn *websocket.Conn, message string) {
		if strings.HasPrefix(message, `42/exam,1["answer.save"`) {
			conn.WriteMessage(websocket.TextMessage, []byte(`43/exam,1[{"accepted":true}]`))
			conn.WriteMessage(websocket.TextMessage, []byte(`42/exam,["answer.saved",{"questionId":"q1"}]`))
		}
	}}
	conn := dial(t, server)
	data, err := conn.Command(context.Background(), "answer.save", map[string]string{"questionId": "q1"}, "answer.saved")
	if err != nil || string(data) != `{"questionId":"q1"}` {
		t.Fatalf("got %s, %v", data, err)
	}
}

func TestCommandFailsOnRejectedAck(t *testing.T) {
	server := &fakeServer{t: t, gotAuth: make(chan string, 1), handle: func(conn *websocket.Conn, message string) {
		if strings.HasPrefix(message, `42/exam,1["attempt.submit"`) {
			conn.WriteMessage(websocket.TextMessage, []byte(`43/exam,1[{"accepted":false,"message":"Attempt is paused"}]`))
		}
	}}
	conn := dial(t, server)
	_, err := conn.Command(context.Background(), "attempt.submit", map[string]any{}, "attempt.submitted")
	var rejected *RejectedError
	if !errors.As(err, &rejected) || rejected.Message != "Attempt is paused" {
		t.Fatalf("got %v", err)
	}
}

func TestAnswersServerPingAndDeliversEvents(t *testing.T) {
	pong := make(chan bool, 1)
	server := &fakeServer{t: t, gotAuth: make(chan string, 1), handle: func(conn *websocket.Conn, message string) {
		if message == "3" {
			pong <- true
		}
		if strings.HasPrefix(message, `42/exam,["attempt.heartbeat"`) {
			conn.WriteMessage(websocket.TextMessage, []byte(`42/exam,["attempt.paused",{"reason":"HEARTBEAT_TIMEOUT"}]`))
		}
	}}
	conn := dial(t, server)
	paused := make(chan string, 1)
	conn.On("attempt.paused", func(raw json.RawMessage) { paused <- string(raw) })
	conn.Emit("attempt.heartbeat", map[string]any{})
	select {
	case got := <-paused:
		if got != `{"reason":"HEARTBEAT_TIMEOUT"}` {
			t.Fatalf("payload %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event delivered")
	}
	select {
	case <-pong:
	case <-time.After(2 * time.Second):
		t.Fatal("ping not answered")
	}
}

func TestCommandEndsWhenSocketDrops(t *testing.T) {
	server := &fakeServer{t: t, gotAuth: make(chan string, 1), handle: func(conn *websocket.Conn, message string) {
		conn.Close()
	}}
	conn := dial(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := conn.Command(ctx, "answer.save", nil, "answer.saved"); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a closed-socket error, got %v", err)
	}
}
