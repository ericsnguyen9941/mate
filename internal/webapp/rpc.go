package webapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/coder/websocket"
)

// obj is one JSON object on the wire.
type obj = map[string]any

// frame is what the page sends: Effect RPC's JSON messages. Request opens
// a call, Interrupt drops one, Ack says a stream's chunk was read, Ping
// wants a Pong.
type frame struct {
	Tag       string          `json:"_tag"`
	ID        json.RawMessage `json:"id"` // a number or a string, sent back as it came
	RequestID json.RawMessage `json:"requestId"`
	Method    string          `json:"tag"`
	Payload   json.RawMessage `json:"payload"`
}

// conn is one page's socket.
type conn struct {
	ws    *websocket.Conn
	mu    sync.Mutex
	calls map[string]context.CancelFunc
}

// call is one request being answered.
type call struct {
	c       *conn
	id      json.RawMessage
	payload json.RawMessage
}

func (c *conn) send(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.ws.Write(ctx, websocket.MessageText, data)
}

// chunk sends one value of a stream.
func (k call) chunk(ctx context.Context, v any) error {
	return k.c.send(ctx, obj{"_tag": "Chunk", "requestId": k.id, "values": []any{v}})
}

func (k call) done(ctx context.Context, v any) error {
	return k.c.send(ctx, obj{"_tag": "Exit", "requestId": k.id, "exit": obj{"_tag": "Success", "value": v}})
}

// fail ends the call with an error the method's contract declares.
func (k call) fail(ctx context.Context, e obj) error {
	return k.c.send(ctx, obj{"_tag": "Exit", "requestId": k.id,
		"exit": obj{"_tag": "Failure", "cause": []any{obj{"_tag": "Fail", "error": e}}}})
}

// end ends the call with v, or with failed's error when err is not nil.
func (k call) end(ctx context.Context, v obj, err error, failed func() obj) {
	if err != nil {
		_ = k.fail(ctx, failed())
		return
	}
	_ = k.done(ctx, v)
}

// input is what a call was given, as T.
func input[T any](k call) T {
	var in T
	_ = json.Unmarshal(k.payload, &in)
	return in
}

// unknown ends a call to a method mate does not have, as the page's own
// server ends one.
func (k call) unknown(ctx context.Context, method string) error {
	return k.c.send(ctx, obj{"_tag": "Exit", "requestId": k.id,
		"exit": obj{"_tag": "Failure", "cause": []any{obj{"_tag": "Die", "defect": "Unknown request tag: " + method}}}})
}

func (s *Server) serveSocket(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil) // refuses another origin
	if err != nil {
		s.Log("socket: " + err.Error())
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	c := &conn{ws: ws, calls: map[string]context.CancelFunc{}}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var f frame
		if err := json.Unmarshal(data, &f); err != nil {
			s.Log(fmt.Sprintf("frame %.200s: %v", data, err))
			continue
		}
		switch f.Tag {
		case "Ping":
			_ = c.send(ctx, obj{"_tag": "Pong"})
		case "Interrupt":
			c.mu.Lock()
			if stop := c.calls[string(f.RequestID)]; stop != nil {
				stop()
			}
			c.mu.Unlock()
		case "Request":
			one, stop := context.WithCancel(ctx)
			c.mu.Lock()
			c.calls[string(f.ID)] = stop
			c.mu.Unlock()
			go func() {
				s.answer(one, f.Method, call{c, f.ID, f.Payload})
				stop()
				c.mu.Lock()
				delete(c.calls, string(f.ID))
				c.mu.Unlock()
			}()
		}
	}
}
