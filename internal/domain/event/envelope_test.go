package event

import (
	"bytes"
	"testing"

	"github.com/webitel/im-delivery-service/internal/domain/model"
)

func TestEnvelopeCacheVariantsAreIndependent(t *testing.T) {
	e := &Envelope[*model.Message]{}

	e.SetCached(CacheExternal, []byte("external"))

	if got := e.GetCached(CacheInternal); got != nil {
		t.Fatalf("internal variant must be empty, got %v", got)
	}

	got, ok := e.GetCached(CacheExternal).([]byte)
	if !ok || !bytes.Equal(got, []byte("external")) {
		t.Fatalf("external variant = %v, want %q", e.GetCached(CacheExternal), "external")
	}
}

// Different transports cache different concrete types on the same event; a bare
// atomic.Value would panic with "inconsistently typed value".
func TestEnvelopeCacheMixedTypesDoNotPanic(t *testing.T) {
	e := &Envelope[*model.Message]{}
	other := &struct{ n int }{n: 1}

	e.SetCached(CacheInternal, []byte("ws"))
	e.SetCached(CacheInternal, other)

	if got := e.GetCached(CacheInternal); got != other {
		t.Fatalf("last stored value must win, got %v", got)
	}
}

func TestEnvelopeCacheOutOfRangeVariant(t *testing.T) {
	e := &Envelope[*model.Message]{}

	e.SetCached(cacheVariants, []byte("x"))

	if got := e.GetCached(cacheVariants); got != nil {
		t.Fatalf("out-of-range variant must be ignored, got %v", got)
	}
}

func TestCacheVariantFor(t *testing.T) {
	if CacheVariantFor(model.IssuerWebitel) != CacheInternal {
		t.Errorf("webitel reader must use the internal variant")
	}

	if CacheVariantFor("portal") != CacheExternal {
		t.Errorf("portal reader must use the external variant")
	}
}
