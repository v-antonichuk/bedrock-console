package helper

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"time"
)

// Request is one operation; one request per connection.
type Request struct {
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

// Response carries Error or Data.
type Response struct {
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Server accepts requests from the Console's user only and runs them one at a time.
type Server struct {
	Policy   *Policy
	Datasets *Datasets
	Log      *slog.Logger
	// PeerUID returns the connecting process's uid (SO_PEERCRED on Linux).
	PeerUID func(net.Conn) (int, error)
	mu      sync.Mutex
}

// Listen opens the socket with mode 0660 and group ClientGID, replacing a stale socket file.
func (s *Server) Listen() (net.Listener, error) {
	if err := os.Remove(s.Policy.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", s.Policy.Socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chown(s.Policy.Socket, -1, s.Policy.ClientGID); err != nil {
		_ = l.Close()
		return nil, err
	}
	if err := os.Chmod(s.Policy.Socket, 0o660); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// Serve handles connections until ctx ends.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	go func() { <-ctx.Done(); _ = l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go s.handle(ctx, c)
	}
}

func (s *Server) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
	uid, err := s.PeerUID(c)
	if err != nil || uid != s.Policy.ClientUID {
		s.Log.Warn("refused connection", "uid", uid, "err", err)
		return
	}
	var req Request
	if err := json.NewDecoder(bufio.NewReader(&limited{c, 64 << 10})).Decode(&req); err != nil {
		writeResp(c, Response{Error: "bad request"})
		return
	}
	s.mu.Lock()
	data, err := s.dispatch(ctx, req)
	s.mu.Unlock()
	resp := Response{Data: data}
	if err != nil {
		resp.Error = err.Error()
	}
	if req.Op != "policy" && req.Op != "dataset.usage" {
		s.Log.Info("operation", "op", req.Op, "args", string(req.Args), "ok", err == nil, "err", resp.Error)
	}
	writeResp(c, resp)
}

func writeResp(c net.Conn, r Response) { _ = json.NewEncoder(c).Encode(r) }

func (s *Server) dispatch(ctx context.Context, req Request) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	switch req.Op {
	case "policy":
		return json.Marshal(s.Policy.Public())
	case "dataset.create":
		var a CreateArgs
		if err := strictDecode(req.Args, &a); err != nil {
			return nil, err
		}
		name, err := s.Datasets.Create(ctx, a)
		if err != nil {
			return nil, err
		}
		return json.Marshal(name)
	case "dataset.update":
		var a UpdateArgs
		if err := strictDecode(req.Args, &a); err != nil {
			return nil, err
		}
		return nil, s.Datasets.Update(ctx, a)
	case "dataset.usage":
		var name string
		if err := json.Unmarshal(req.Args, &name); err != nil {
			return nil, err
		}
		u, err := s.Datasets.Usage(ctx, name)
		if err != nil {
			return nil, err
		}
		return json.Marshal(u)
	case "dataset.destroy":
		var a DestroyArgs
		if err := strictDecode(req.Args, &a); err != nil {
			return nil, err
		}
		return nil, s.Datasets.Destroy(ctx, a)
	}
	return nil, fmt.Errorf("unknown operation %q", req.Op)
}

func strictDecode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad arguments: %w", err)
	}
	return nil
}

type limited struct {
	c net.Conn
	n int
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("request too large")
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	n, err := l.c.Read(p)
	l.n -= n
	return n, err
}

func parseMode(s string) (os.FileMode, error) {
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o7777 {
		return 0, fmt.Errorf("bad mode %q", s)
	}
	m := os.FileMode(v & 0o777)
	if v&0o4000 != 0 {
		m |= os.ModeSetuid
	}
	if v&0o2000 != 0 {
		m |= os.ModeSetgid
	}
	if v&0o1000 != 0 {
		m |= os.ModeSticky
	}
	return m, nil
}
