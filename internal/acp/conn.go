// Package acp is the client side of the Agent Client Protocol: JSON-RPC 2.0,
// one message per line, over the standard input and output of an agent CLI.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// MaxLine bounds the memory one line can take. A line may carry an image or
// the contents of a file, so the limit is far above what agents send.
const MaxLine = 64 << 20

// ErrClosed is the error of a call whose answer can no longer arrive.
var ErrClosed = errors.New("connection closed")

// Error is an answer that refuses a request.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message) }

// MethodNotFound is the answer to a request the client does not support.
func MethodNotFound(method string) *Error {
	return &Error{Code: -32601, Message: "method not supported: " + method}
}

// Handler receives what the agent sends on its own.
type Handler interface {
	// Notified gets the notifications one at a time, in the order they came.
	// An answer that came after them is delivered after they are handled.
	Notified(method string, params json.RawMessage)
	// Requested answers a request. Each runs on its own goroutine, since an
	// answer can take as long as the user does. ctx ends with the connection.
	Requested(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// Conn is a connection to one agent process.
type Conn struct {
	handler Handler
	log     func(string)
	ctx     context.Context
	cancel  context.CancelFunc

	writing chan struct{} // holds a value while a line is written
	w       io.Writer

	mu     sync.Mutex
	lastID int64
	calls  map[int64]chan message
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Connect reads the agent's lines from r until it ends or ctx does. log gets
// what is wrong with the stream itself.
func Connect(ctx context.Context, r io.Reader, w io.Writer, handler Handler, log func(string)) *Conn {
	c := &Conn{handler: handler, log: log, writing: make(chan struct{}, 1), w: w, calls: map[int64]chan message{}}
	c.ctx, c.cancel = context.WithCancel(ctx)
	go func() {
		defer c.Close()
		if err := c.read(bufio.NewReaderSize(r, 64<<10), MaxLine); err != nil {
			c.log("stdout read error: " + err.Error())
		}
	}()
	return c
}

// Close ends all calls and requests. It does not end the process.
func (c *Conn) Close() { c.cancel() }

// Done is closed when no answer can arrive any more, and Closed tells so.
func (c *Conn) Done() <-chan struct{} { return c.ctx.Done() }
func (c *Conn) Closed() bool          { return c.ctx.Err() != nil }

// Call sends a request and decodes its answer into result, unless that is nil.
// A call that is given up is not cancelled on the agent's side: ACP has a
// notification of its own for the one request where that matters.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	answer := make(chan message, 1)
	c.mu.Lock()
	c.lastID++
	id := c.lastID
	c.calls[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
	}()
	var msg message
	err := c.send(ctx, c.ctx.Done(), message{ID: fmt.Append(nil, id), Method: method}, params, nil)
	if err == nil {
		select {
		case msg = <-answer:
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
			err = ErrClosed
		}
	}
	if err != nil {
		// The last lines may hold the answer, even before the request is
		// known to be written.
		select {
		case msg = <-answer:
		default:
			return err
		}
	}
	if msg.Error != nil {
		return msg.Error
	}
	if result == nil {
		return nil
	}
	return Decode(msg.Result, result)
}

// Notify sends a notification.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	return c.send(ctx, c.ctx.Done(), message{Method: method}, params, nil)
}

func (c *Conn) send(ctx context.Context, closed <-chan struct{}, msg message, params, result any) (err error) {
	msg.Version = "2.0"
	if params != nil {
		if msg.Params, err = json.Marshal(params); err != nil {
			return err
		}
	}
	if result != nil {
		if msg.Result, err = json.Marshal(result); err != nil {
			return err
		}
	}
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	select {
	case c.writing <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-closed:
		return ErrClosed
	}
	// An agent that does not read makes a write take as long as it likes. The
	// line is then finished without the caller, as half of one would spoil all
	// that follow.
	written := make(chan error, 1)
	go func() {
		_, err := c.w.Write(append(line, '\n'))
		<-c.writing
		written <- err
	}()
	select {
	case err = <-written:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-closed:
		return ErrClosed
	}
}

func (c *Conn) read(r *bufio.Reader, limit int) error {
	var line []byte
	size := 0
	for {
		part, err := r.ReadSlice('\n')
		size += len(part)
		if size <= limit {
			line = append(line, part...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if size > limit {
			c.log(fmt.Sprintf("skipped a line of %d bytes", size))
		} else {
			c.handle(bytes.TrimSpace(line))
		}
		line, size = line[:0], 0
		if cap(line) > 1<<20 {
			line = nil
		}
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func (c *Conn) handle(line []byte) {
	var msg message
	// CLIs also print plain text to their output.
	if len(line) == 0 || Decode(line, &msg) != nil {
		return
	}
	switch {
	case msg.Method == "":
		var id int64
		if json.Unmarshal(msg.ID, &id) != nil {
			return
		}
		c.mu.Lock()
		answer := c.calls[id]
		delete(c.calls, id)
		c.mu.Unlock()
		if answer != nil {
			answer <- msg
		}
	case len(msg.ID) > 0:
		go func() {
			result, err := c.handler.Requested(c.ctx, msg.Method, msg.Params)
			answer := message{ID: msg.ID}
			if err != nil {
				var refusal *Error
				if !errors.As(err, &refusal) {
					refusal = &Error{Code: -32603, Message: err.Error()}
				}
				answer.Error, result = refusal, nil
			} else if result == nil {
				result = struct{}{}
			}
			// The agent waits for it, even one whose output has ended. When its
			// process has as well, the write fails.
			_ = c.send(context.Background(), nil, answer, nil, result)
		}()
	default:
		c.handler.Notified(msg.Method, msg.Params)
	}
}

// Decode reads a message part. A field of another type than expected is left
// empty: one odd field must not cost the rest of the message.
func Decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	err := json.Unmarshal(raw, v)
	if odd := new(json.UnmarshalTypeError); errors.As(err, &odd) {
		return nil
	}
	return err
}
