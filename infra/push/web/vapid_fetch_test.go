package web

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adminv1 "github.com/webitel/im-delivery-service/gen/go/admin/v1"
)

type slowKeys struct {
	pair    *adminv1.PushWebPushClient
	calls   atomic.Int32
	release chan struct{}
}

func (s *slowKeys) WebPushKey(ctx context.Context, _ string) (*adminv1.PushWebPushClient, error) {
	s.calls.Add(1)

	select {
	case <-s.release:
		return s.pair, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestDirectSendCancelledNotCached(t *testing.T) {
	keys := newVAPID(t)
	push := newFakeProxy(t, http.StatusCreated)
	src := &slowKeys{pair: secret(keys), release: make(chan struct{})}
	direct := directDevice(newBrowser(t).token(t, push.URL+"/p"), "app", keys)
	prov := NewProvider(logger(&bytes.Buffer{})).WithKeys(src)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_ = prov.Send(ctx, request(direct))

	close(src.release)

	if err := prov.Send(context.Background(), request(direct)); err != nil {
		t.Fatalf("send: %v", err)
	}

	if len(push.requests()) != 1 {
		t.Fatalf("requests = %d, want 1", len(push.requests()))
	}
}

func TestDirectSendColdCacheOnce(t *testing.T) {
	keys := newVAPID(t)
	push := newFakeProxy(t, http.StatusCreated)
	src := &slowKeys{pair: secret(keys), release: make(chan struct{})}
	direct := directDevice(newBrowser(t).token(t, push.URL+"/p"), "app", keys)
	prov := NewProvider(logger(&bytes.Buffer{})).WithKeys(src)

	const total = 8

	var wg sync.WaitGroup

	for range total {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_ = prov.Send(context.Background(), request(direct))
		}()
	}

	time.Sleep(200 * time.Millisecond)
	close(src.release)
	wg.Wait()

	if got := src.calls.Load(); got != 1 {
		t.Fatalf("fetches = %d, want 1", got)
	}

	if len(push.requests()) != total {
		t.Fatalf("requests = %d, want %d", len(push.requests()), total)
	}
}
