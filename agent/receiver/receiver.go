package receiver

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxBodyBytes              = 4 << 20 // 4 MiB
	maxCumulativeEntries      = 10000
	maxOTLPRecordsPerRequest  = 2000
	maxOTLPElementsPerRequest = 10000
	maxOTLPAttrsPerEntity     = 256
	otlpTempUnspecified       = 0
	otlpTempDelta             = 1
	otlpTempCumulative        = 2
)

var errOTLPLimitExceeded = errors.New("otlp request exceeds cardinality limits")

// Receiver is an optional local passive HTTP server for OTLP metrics/traces/logs and webhook hooks.
type Receiver struct {
	listenAddr    string
	deviceID      string
	authTokenHash *[sha256.Size]byte
	onRecords     func([]protocol.UsageRecordDTO)
	seq           atomic.Uint64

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
	token = strings.TrimSpace(token)
	if token == "" {
		r.authTokenHash = nil
		return
	}
	hash := sha256.Sum256([]byte(token))
	r.authTokenHash = &hash
}

func (r *Receiver) checkRequestSecurity(w http.ResponseWriter, req *http.Request) bool {
	if req.Header.Get("Origin") != "" {
		writeJSONError(w, http.StatusForbidden, "origin header not allowed")
		return false
	}
	if sfs := req.Header.Get("Sec-Fetch-Site"); sfs != "" && !strings.EqualFold(strings.TrimSpace(sfs), "none") {
		writeJSONError(w, http.StatusForbidden, "cross-site request forbidden")
		return false
	}
	if isLoopbackListenAddr(r.listenAddr) && !isAllowedLoopbackHost(req.Host, r.listenAddr) {
		writeJSONError(w, http.StatusForbidden, "invalid host header")
		return false
	}
	return true
}

// isAllowedLoopbackHost validates the Host header of a loopback listener against DNS rebinding.
// Only localhost, 127.0.0.1, ::1 and the single loopback IP the listener is actually bound to
// are accepted; the rest of 127.0.0.0/8 stays rejected.
func isAllowedLoopbackHost(rawHost, listenAddr string) bool {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return true
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1" {
		return true
	}
	if lh, _, err := net.SplitHostPort(strings.TrimSpace(listenAddr)); err == nil {
		if listenIP := net.ParseIP(strings.TrimSpace(lh)); listenIP != nil && listenIP.IsLoopback() {
			if hostIP := net.ParseIP(host); hostIP != nil && hostIP.Equal(listenIP) {
				return true
			}
		}
	}
	return false
}

func checkContentType(w http.ResponseWriter, req *http.Request, allowed ...string) (string, bool) {
	raw := strings.TrimSpace(req.Header.Get("Content-Type"))
	if raw == "" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported content type")
		return "", false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		writeJSONError(w, http.StatusUnsupportedMediaType, "invalid content type")
		return "", false
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	for _, a := range allowed {
		if mediaType == a {
			return mediaType, true
		}
	}
	writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported content type")
	return "", false
}

func (r *Receiver) authorize(w http.ResponseWriter, req *http.Request) bool {
	if r.authTokenHash == nil {
		return true
	}
	provided := strings.TrimSpace(req.Header.Get("X-TokenPulse-Token"))
	if provided == "" {
		if auth := strings.TrimSpace(req.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			provided = strings.TrimSpace(auth[7:])
		}
	}
	providedHash := sha256.Sum256([]byte(provided))
	if subtle.ConstantTimeCompare(providedHash[:], r.authTokenHash[:]) != 1 {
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

func (r *Receiver) persistAndAck(w http.ResponseWriter, accepted int, mediaType string) {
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
	if mediaType == "application/x-protobuf" || mediaType == "application/protobuf" {
		// A successful ExportMetricsServiceResponse has no fields on the wire.
		w.Header().Set("Content-Type", mediaType)
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": accepted})
}

func (r *Receiver) accept(w http.ResponseWriter, checkpoint *store.Checkpoint, records []protocol.UsageRecordDTO) {
	r.stageRecords(checkpoint, records)
	r.persistAndAck(w, len(records), "application/json")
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
	if !isLoopbackListenAddr(r.listenAddr) && r.authTokenHash == nil {
		if !strings.EqualFold(strings.TrimSpace(os.Getenv("TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED")), "true") {
			return fmt.Errorf("refusing to start passive receiver on non-loopback address %q without receiver token; configure TOKENPULSE_RECEIVER_TOKEN or set TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED=true", r.listenAddr)
		}
		log.Printf("WARNING: passive receiver binding to non-loopback address %q without receiver token (TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED=true)", r.listenAddr)
	}

	srv := &http.Server{
		Addr:              r.listenAddr,
		Handler:           r.Handler(),
		MaxHeaderBytes:    64 << 10,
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

// limitedByteReader prevents gzip.Reader from buffering bytes past the first
// member, so the existing first-member-only behavior has an exact compressed
// byte limit.
type limitedByteReader struct {
	reader *io.LimitedReader
}

func (r *limitedByteReader) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

func (r *limitedByteReader) ReadByte() (byte, error) {
	var b [1]byte
	n, err := r.reader.Read(b[:])
	if n == 1 {
		return b[0], nil
	}
	if err == nil {
		return 0, io.ErrNoProgress
	}
	return 0, err
}

func recycleReceiverGzipReader(gr *gzip.Reader) {
	_ = gr.Close()
	// Reset with an empty reader to drop the request-scoped reader before pooling.
	_ = gr.Reset(strings.NewReader(""))
	receiverGzipReaderPool.Put(gr)
}

func readRequestBody(req *http.Request, maxBytes int64) ([]byte, bool, error) {
	if strings.EqualFold(strings.TrimSpace(req.Header.Get("Content-Encoding")), "gzip") {
		limitedCompressed := &io.LimitedReader{R: req.Body, N: maxBytes + 1}
		compressedReader := &limitedByteReader{reader: limitedCompressed}
		var gr *gzip.Reader
		if pooled := receiverGzipReaderPool.Get(); pooled != nil {
			gr = pooled.(*gzip.Reader)
			if err := gr.Reset(compressedReader); err != nil {
				recycleReceiverGzipReader(gr)
				if limitedCompressed.N == 0 {
					return nil, true, nil
				}
				return nil, false, err
			}
		} else {
			var err error
			gr, err = gzip.NewReader(compressedReader)
			if err != nil {
				if limitedCompressed.N == 0 {
					return nil, true, nil
				}
				return nil, false, err
			}
		}
		gr.Multistream(false)
		defer func() {
			recycleReceiverGzipReader(gr)
		}()
		body, tooLarge, err := readLimitedBody(gr, maxBytes)
		if err != nil {
			if limitedCompressed.N == 0 {
				return nil, true, nil
			}
			return nil, false, err
		}
		if tooLarge || limitedCompressed.N == 0 {
			return nil, true, nil
		}
		return body, false, nil
	}
	return readLimitedBody(req.Body, maxBytes)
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
