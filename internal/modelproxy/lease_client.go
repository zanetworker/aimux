package modelproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// ErrEntranceDown is a lease the proxy could not be asked for: its control socket does not answer, so the
// sandbox entrance is not running.
var ErrEntranceDown = errors.New("the model proxy's sandbox entrance does not answer; start the proxy with the entrance on (aimux setup --apply)")

// LeaseClient puts, renews and ends leases on the model proxy's control socket (~/.aimux/model-proxy.sock).
type LeaseClient struct {
	Socket string
}

func (c LeaseClient) client() *http.Client {
	// One request per connection: each call makes its own client, so a kept-alive connection would never be
	// reused, only left open.
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket)
		},
	}}
}

func (c LeaseClient) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://model-proxy"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := c.client().Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) {
			return nil, ErrEntranceDown
		}
		return nil, fmt.Errorf("model proxy control socket: %w", err)
	}
	return res, nil
}

// Put stores l under token (from NewLeaseToken). Call it again after the proxy restarted.
func (c LeaseClient) Put(ctx context.Context, l Lease, token string) error {
	body, err := json.Marshal(struct {
		Lease
		Token string `json:"token"`
	}{l, token})
	if err != nil {
		return err
	}
	res, err := c.do(ctx, http.MethodPut, "/v1/leases", body)
	if err != nil {
		return err
	}
	return answer(res, "put the lease")
}

// Renew keeps token's lease alive for another LeaseTTL. ErrUnknownLease means the proxy holds no live lease for it
// (it restarted, or the lease expired or was replaced): put it again.
func (c LeaseClient) Renew(ctx context.Context, token string) error {
	res, err := c.do(ctx, http.MethodPost, "/v1/leases/renew", tokenBody(token))
	if err != nil {
		return err
	}
	if res.StatusCode == http.StatusNotFound {
		_ = res.Body.Close()
		return ErrUnknownLease
	}
	return answer(res, "renew the lease")
}

// Delete ends token's lease.
func (c LeaseClient) Delete(ctx context.Context, token string) error {
	res, err := c.do(ctx, http.MethodPost, "/v1/leases/end", tokenBody(token))
	if err != nil {
		return err
	}
	return answer(res, "end the lease")
}

func tokenBody(token string) []byte {
	body, _ := json.Marshal(map[string]string{"token": token})
	return body
}

// answer is nil for a 2xx, otherwise the proxy's error message (which never carries a token).
func answer(res *http.Response, what string) error {
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode/100 == 2 {
		return nil
	}
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
	_ = json.Unmarshal(raw, &e)
	return fmt.Errorf("%s: HTTP %d: %s", what, res.StatusCode, e.Error.Message)
}
