package xxl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/roundjob/roundjob/internal/job"
	"github.com/roundjob/roundjob/internal/metrics"
	"github.com/roundjob/roundjob/internal/redisstate"
)

// Callbacks receives executor completion reports.
type Callbacks interface {
	OnCallback(ctx context.Context, items []HandleCallback) error
}

// Registry is the Redis executor directory.
type Registry interface {
	Register(ctx context.Context, app, addr string, ttl time.Duration) error
	Deregister(ctx context.Context, app, addr string) error
}

// Handler serves the admin endpoints an executor calls.
type Handler struct {
	Registry Registry
	TTL      time.Duration
	Token    string
	Callback Callbacks
	Metrics  *metrics.Metrics
	// Addresses is the process dial policy. Registry rejects a value that
	// would not be dialed. The zero value still rejects link-local and metadata.
	Addresses job.AddressPolicy
}

// Mount registers /api/registry, /api/registryRemove, and /api/callback
// under the XXL prefix. The caller attaches the prefix route.
func (h *Handler) Mount(r chi.Router) {
	r.Post("/api/registry", h.registry)
	r.Post("/api/registryRemove", h.registryRemove)
	r.Post("/api/callback", h.callback)
}

// CheckToken is middleware for the XXL routes.
func (h *Handler) CheckToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Token == "" {
			next.ServeHTTP(w, r)
			return
		}
		got := r.Header.Get(HeaderAccessToken)
		if subtleMismatch(h.Token, got) {
			WriteReturn(w, CodeFail, "The access token is wrong.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) registry(w http.ResponseWriter, r *http.Request) {
	var p RegistryParam
	if err := decodeLoose(r, &p); err != nil {
		WriteReturn(w, CodeFail, "invalid registry body", nil)
		return
	}
	p.RegistryKey = strings.TrimSpace(p.RegistryKey)
	p.RegistryValue = job.NormalizeAddress(p.RegistryValue)
	if !job.ValidAppName(p.RegistryKey) {
		WriteReturn(w, CodeFail, "invalid registryKey", nil)
		return
	}
	if err := job.ValidateAddress(p.RegistryValue); err != nil {
		WriteReturn(w, CodeFail, err.Error(), nil)
		return
	}
	if err := h.Addresses.CheckURL(p.RegistryValue); err != nil {
		WriteReturn(w, CodeFail, "invalid registry address", nil)
		return
	}
	if err := h.Registry.Register(r.Context(), p.RegistryKey, p.RegistryValue, h.TTL); err != nil {
		WriteReturn(w, CodeFail, "registry failed", nil)
		return
	}
	WriteReturn(w, CodeSuccess, "", nil)
}

func (h *Handler) registryRemove(w http.ResponseWriter, r *http.Request) {
	var p RegistryParam
	if err := decodeLoose(r, &p); err != nil {
		WriteReturn(w, CodeFail, "invalid registry body", nil)
		return
	}
	p.RegistryKey = strings.TrimSpace(p.RegistryKey)
	p.RegistryValue = job.NormalizeAddress(p.RegistryValue)
	if !job.ValidAppName(p.RegistryKey) || p.RegistryValue == "" {
		WriteReturn(w, CodeFail, "invalid registry param", nil)
		return
	}
	if err := h.Registry.Deregister(r.Context(), p.RegistryKey, p.RegistryValue); err != nil {
		WriteReturn(w, CodeFail, "registryRemove failed", nil)
		return
	}
	WriteReturn(w, CodeSuccess, "", nil)
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	items, err := decodeCallbacks(r)
	if err != nil {
		WriteReturn(w, CodeFail, "invalid callback body", nil)
		return
	}
	if len(items) == 0 {
		WriteReturn(w, CodeFail, "empty callback", nil)
		return
	}
	for _, it := range items {
		if it.LogID <= 0 {
			WriteReturn(w, CodeFail, "logId is required", nil)
			return
		}
	}
	if h.Callback == nil {
		WriteReturn(w, CodeFail, "callback is not configured", nil)
		return
	}
	if err := h.Callback.OnCallback(r.Context(), items); err != nil {
		if errors.Is(err, ErrTerminalCallback) {
			// Rows in Applied were stored. A finished log was left unchanged.
			// Acknowledge so the executor does not retry the batch forever.
			if h.Metrics != nil {
				var term *TerminalCallbackError
				if errors.As(err, &term) {
					for _, it := range term.Applied {
						h.Metrics.ObserveCallback(it.HandleCode)
					}
				}
			}
			WriteReturn(w, CodeSuccess, "log already finished", nil)
			return
		}
		WriteReturn(w, CodeFail, err.Error(), nil)
		return
	}
	if h.Metrics != nil {
		for _, it := range items {
			h.Metrics.ObserveCallback(it.HandleCode)
		}
	}
	WriteReturn(w, CodeSuccess, "", nil)
}

func decodeLoose(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	return dec.Decode(dst)
}

// decodeCallbacks accepts the 2.x JSON array and the 3.5.0 callbackList object.
func decodeCallbacks(r *http.Request) ([]HandleCallback, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return parseCallbacks(raw)
}

func parseCallbacks(raw []byte) ([]HandleCallback, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if raw[0] == '[' {
		var items []HandleCallback
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
	var wrap struct {
		CallbackList []HandleCallback `json:"callbackList"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, err
	}
	if wrap.CallbackList == nil {
		return nil, io.ErrUnexpectedEOF
	}
	return wrap.CallbackList, nil
}

func subtleMismatch(want, got string) bool {
	if len(want) != len(got) {
		// Still compare something so the empty-vs-set case is not a pure length oracle
		// beyond the unavoidable length check. Constant-time compare when lengths match.
		return true
	}
	diff := 0
	for i := 0; i < len(want); i++ {
		diff |= int(want[i] ^ got[i])
	}
	return diff != 0
}

// Ensure Registry interface matches redisstate at compile time in tests via assignment.
var _ Registry = (*redisstate.State)(nil)
