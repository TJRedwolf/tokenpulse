package receiver

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxBodyBytes         = 4 << 20 // 4 MiB
	maxCumulativeEntries = 10000
	otlpTempUnspecified  = 0
	otlpTempDelta        = 1
	otlpTempCumulative   = 2
)

// Receiver is an optional local passive HTTP server for OTLP metrics/traces/logs and webhook hooks.
type Receiver struct {
	listenAddr string
	deviceID   string
	authToken  string
	onRecords  func([]protocol.UsageRecordDTO)
	seq        atomic.Uint64

	cumMu    sync.Mutex
	cumState map[string]store.TokenWatermark
	store    *store.Store
	onQueued func()
}

// New creates a new passive HTTP Receiver.
func New(listenAddr, deviceID string, onRecords func([]protocol.UsageRecordDTO)) *Receiver {
	if deviceID == "" {
		deviceID = "local"
	}
	return &Receiver{
		listenAddr: listenAddr,
		deviceID:   deviceID,
		onRecords:  onRecords,
		cumState:   make(map[string]store.TokenWatermark),
	}
}

// NewPersistent commits incoming records and cumulative watermarks together before acknowledging them.
func NewPersistent(listenAddr string, st *store.Store, onQueued func()) *Receiver {
	r := New(listenAddr, st.DeviceID(), nil)
	r.store, r.onQueued = st, onQueued
	return r
}

// SetAuthToken configures an optional shared Bearer/header token required for /hook and /v1/* endpoints.
func (r *Receiver) SetAuthToken(token string) {
	r.authToken = strings.TrimSpace(token)
}

func (r *Receiver) authorize(w http.ResponseWriter, req *http.Request) bool {
	if r.authToken == "" {
		return true
	}
	provided := strings.TrimSpace(req.Header.Get("X-TokenPulse-Token"))
	if provided == "" {
		if auth := strings.TrimSpace(req.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			provided = strings.TrimSpace(auth[7:])
		}
	}
	if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), []byte(r.authToken)) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func (r *Receiver) stageRecords(checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	if r.store != nil {
		if checkpoint != nil {
			checkpoint.Commit(records)
		} else {
			r.store.Enqueue(records)
		}
	} else if len(records) > 0 && r.onRecords != nil {
		r.onRecords(records)
	}
}

func (r *Receiver) persistAndAck(w http.ResponseWriter, accepted int) {
	if r.store != nil {
		if r.store.Dirty() {
			if err := r.store.Save(); err != nil {
				writeJSONError(w, http.StatusServiceUnavailable, "unable to save received usage")
				return
			}
		}
		if r.onQueued != nil && r.store.QueueLen() > 0 {
			r.onQueued()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": accepted})
}

func (r *Receiver) accept(w http.ResponseWriter, checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	r.stageRecords(checkpoint, records)
	r.persistAndAck(w, len(records))
}

// Handler returns the HTTP handler for /healthz, /v1/metrics, /v1/traces, /v1/logs, and /hook.
func (r *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/metrics", r.handleOTLPMetrics)
	mux.HandleFunc("/v1/traces", r.handleOTLPTraces)
	mux.HandleFunc("/v1/logs", r.handleOTLPLogs)
	mux.HandleFunc("/hook", r.handleHook)
	return mux
}

// Start runs the HTTP server until ctx is cancelled.
func (r *Receiver) Start(ctx context.Context) error {
	if !isLoopbackListenAddr(r.listenAddr) && r.authToken == "" {
		log.Printf("WARNING: passive receiver binding to non-loopback address %q without receiver token; configure TOKENPULSE_RECEIVER_TOKEN to require authentication", r.listenAddr)
	}

	srv := &http.Server{
		Addr:              r.listenAddr,
		Handler:           r.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func readLimitedBody(r io.Reader, maxBytes int64) ([]byte, bool, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > maxBytes {
		return nil, true, nil
	}
	return body, false, nil
}

var receiverGzipReaderPool sync.Pool

func readRequestBody(req *http.Request, maxBytes int64) ([]byte, bool, error) {
	var reader io.Reader = req.Body
	if strings.EqualFold(strings.TrimSpace(req.Header.Get("Content-Encoding")), "gzip") {
		var gr *gzip.Reader
		if pooled := receiverGzipReaderPool.Get(); pooled != nil {
			gr = pooled.(*gzip.Reader)
			if err := gr.Reset(req.Body); err != nil {
				receiverGzipReaderPool.Put(gr)
				return nil, false, err
			}
		} else {
			var err error
			gr, err = gzip.NewReader(req.Body)
			if err != nil {
				return nil, false, err
			}
		}
		defer func() {
			_ = gr.Close()
			receiverGzipReaderPool.Put(gr)
		}()
		reader = gr
	}
	return readLimitedBody(reader, maxBytes)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func clampUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return s[:n]
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
