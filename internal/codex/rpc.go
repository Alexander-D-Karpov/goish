package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

var errGone = &Problem{Code: Offline, Text: "Codex is not running"}

type frame struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// conn speaks newline-delimited JSON-RPC with one app-server process.
type conn struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	write  sync.Mutex
	mu     sync.Mutex
	next   int64
	wait   map[string]chan frame
	events func(method string, params json.RawMessage)
	done   chan struct{}
}

func start(ctx context.Context, bin string, env []string, dir string, events func(string, json.RawMessage)) (*conn, error) {
	cmd := exec.CommandContext(ctx, bin, "app-server")
	cmd.Env, cmd.Dir = env, dir
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 5 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &conn{cmd: cmd, in: in, wait: map[string]chan frame{}, events: events, done: make(chan struct{})}
	go c.read(out)
	return c, nil
}

func (c *conn) read(out io.Reader) {
	r := bufio.NewReaderSize(out, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		var f frame
		if json.Unmarshal(line, &f) != nil {
			continue
		}
		switch {
		case f.Method != "" && len(f.ID) > 0:
			c.refuse(f)
		case f.Method != "":
			c.events(f.Method, f.Params)
		default:
			c.mu.Lock()
			ch := c.wait[string(f.ID)]
			delete(c.wait, string(f.ID))
			c.mu.Unlock()
			if ch != nil {
				ch <- f
			}
		}
	}
	close(c.done)
	_ = c.cmd.Wait()
}

// refuse answers every request of Codex for a command, a file change or a tool.
func (c *conn) refuse(f frame) {
	_ = c.send(frame{ID: f.ID, Error: &rpcError{Code: -32601, Message: "not available"}})
}

func (c *conn) send(f frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	_, err = c.in.Write(append(b, '\n'))
	return err
}

func (c *conn) call(ctx context.Context, method string, params, out any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.next++
	id, _ := json.Marshal(c.next)
	ch := make(chan frame, 1)
	c.wait[string(id)] = ch
	c.mu.Unlock()
	if err := c.send(frame{ID: id, Method: method, Params: p}); err != nil {
		return errGone
	}
	select {
	case f := <-ch:
		if f.Error != nil {
			return f.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(f.Result, out)
	case <-c.done:
		return errGone
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.wait, string(id))
		c.mu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &Problem{Code: Timeout, Text: "Codex did not answer in time"}
		}
		return ctx.Err()
	}
}

func (c *conn) stop() {
	_ = c.in.Close()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		_ = c.cmd.Process.Signal(os.Kill)
	}
}
