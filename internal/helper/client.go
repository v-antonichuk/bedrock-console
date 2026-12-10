package helper

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"
)

// Client talks to the helper from the unprivileged web process.
type Client struct{ Socket string }

// Call sends one request and decodes Data into out (when out is not nil).
func (c *Client) Call(ctx context.Context, op string, args, out any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return errors.New("the privileged helper is not running; changes are unavailable")
	}
	defer conn.Close()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(2 * time.Minute)
	}
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(Request{Op: op, Args: raw}); err != nil {
		return err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return errors.New("no answer from the privileged helper")
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}

// Policy fetches the public policy.
func (c *Client) Policy(ctx context.Context) (Public, error) {
	var p Public
	return p, c.Call(ctx, "policy", nil, &p)
}
