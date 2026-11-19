package feishu

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

type memoryTestTransport func(*http.Request) (*http.Response, error)

func (f memoryTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestMemoryCancellationReachesFeishuRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := memoryRequestTransport{ctx: ctx, next: memoryTestTransport(func(req *http.Request) (*http.Response, error) {
		cancel()
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("source request did not cancel: %v", err)
	}
}
