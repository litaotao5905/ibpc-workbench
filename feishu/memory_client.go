package feishu

import (
	"context"
	"io"
	"net/http"

	"ibpc-workbench/model"
)

// CloneForMemoryActor binds the existing personal-token flow to the memory
// operation's lifetime, including body reads and OAuth refresh requests.
func (c *Client) CloneForMemoryActor(ctx context.Context, auth *model.FeishuUserAuth) *Client {
	actor := c.CloneForActor(auth)
	client := *actor.httpClient
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client.Transport = memoryRequestTransport{ctx: ctx, next: transport}
	actor.httpClient = &client
	return actor
}

type memoryRequestTransport struct {
	ctx  context.Context
	next http.RoundTripper
}

func (t memoryRequestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(t.ctx, cancel)
	release := func() {
		stop()
		cancel()
	}
	res, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil || res == nil || res.Body == nil {
		release()
		return res, err
	}
	res.Body = memoryResponseBody{ReadCloser: res.Body, release: release}
	return res, nil
}

type memoryResponseBody struct {
	io.ReadCloser
	release func()
}

func (b memoryResponseBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}
