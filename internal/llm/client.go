package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// Default timeouts of HTTPClient (see Options).
const (
	DefaultDialTimeout = 3 * time.Second
	DefaultTimeout     = 2 * time.Minute
	DefaultLongTimeout = 15 * time.Minute
)

// Options configures HTTPClient.
type Options struct {
	BaseURL string // config ollama.url, e.g. http://localhost:11434
	// HTTPClient overrides the transport (tests). Its Timeout should be 0:
	// per-call timeouts below are applied through the context.
	HTTPClient *http.Client
	// DialTimeout bounds connecting to Ollama; a failed connect is
	// ErrUnavailable. Default DefaultDialTimeout.
	DialTimeout time.Duration
	// Timeout bounds Embed, Show and Unload (including model load).
	// Default DefaultTimeout.
	Timeout time.Duration
	// LongTimeout bounds Chat and model creation. Default DefaultLongTimeout.
	LongTimeout time.Duration
}

// HTTPClient is the Client implementation over net/http. It is safe for
// concurrent use.
type HTTPClient struct {
	base string
	hc   *http.Client
	opts Options
}

// New returns an HTTPClient.
func New(opts Options) *HTTPClient {
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = DefaultDialTimeout
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.LongTimeout <= 0 {
		opts.LongTimeout = DefaultLongTimeout
	}
	hc := opts.HTTPClient
	if hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: opts.DialTimeout, KeepAlive: 30 * time.Second}).DialContext
		tr.Proxy = nil // Ollama is local; ignore HTTP(S)_PROXY
		hc = &http.Client{Transport: tr}
	}
	base := strings.TrimRight(opts.BaseURL, "/")
	if base == "" {
		base = "http://localhost:11434"
	}
	return &HTTPClient{base: base, hc: hc, opts: opts}
}

var _ Client = (*HTTPClient)(nil)

// APIError is a non-2xx answer or an in-stream {"error": …} from Ollama.
// It wraps ErrModelNotFound (404) or ErrUnavailable (503 busy) when apt.
type APIError struct {
	Status  int // HTTP status; 0 for an error inside a stream
	Message string
}

func (e *APIError) Error() string {
	if e.Status == 0 {
		return "ollama: " + e.Message
	}
	return fmt.Sprintf("ollama: %d %s", e.Status, e.Message)
}

// Unwrap maps the status to the package sentinels.
func (e *APIError) Unwrap() error {
	switch {
	case e.Status == http.StatusNotFound || isNotFoundMsg(e.Message):
		return ErrModelNotFound
	case e.Status == http.StatusServiceUnavailable:
		return ErrUnavailable
	}
	return nil
}

func isNotFoundMsg(msg string) bool {
	return strings.Contains(msg, "not found") && strings.Contains(msg, "model")
}

// ---- wire types ----

type chatRequest struct {
	Model     string          `json:"model"`
	Messages  []Message       `json:"messages"`
	Stream    bool            `json:"stream"`
	Format    json.RawMessage `json:"format,omitempty"`
	Options   map[string]any  `json:"options,omitempty"`
	KeepAlive *float64        `json:"keep_alive,omitempty"` // seconds; 0 unloads
	Think     *bool           `json:"think,omitempty"`
}

type chatChunk struct {
	Message struct {
		Content string `json:"content"`
	} `json:"message"`
	Done            bool   `json:"done"`
	DoneReason      string `json:"done_reason"`
	TotalDuration   int64  `json:"total_duration"`
	PromptEvalCount int    `json:"prompt_eval_count"`
	EvalCount       int    `json:"eval_count"`
	Error           string `json:"error"`
}

type embedRequest struct {
	Model    string   `json:"model"`
	Input    []string `json:"input"`
	Truncate bool     `json:"truncate"`
}

type embedResponse struct {
	Embeddings [][]float32 `json:"embeddings"`
}

type showRequest struct {
	Model string `json:"model"`
}

type showResponse struct {
	Modelfile  string `json:"modelfile"`
	Parameters string `json:"parameters"`
	Template   string `json:"template"`
	System     string `json:"system"`
	License    string `json:"license"`
}

type createRequest struct {
	Model      string         `json:"model"`
	From       string         `json:"from"`
	System     string         `json:"system,omitempty"`
	Template   string         `json:"template,omitempty"`
	License    []string       `json:"license,omitempty"`
	Parameters map[string]any `json:"parameters,omitempty"`
	Messages   []Message      `json:"messages,omitempty"`
	Stream     bool           `json:"stream"`
}

type createStatus struct {
	Status    string `json:"status"`
	Digest    string `json:"digest"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

type generateRequest struct {
	Model     string   `json:"model"`
	KeepAlive *float64 `json:"keep_alive,omitempty"`
}

func keepAliveSeconds(d *time.Duration) *float64 {
	if d == nil {
		return nil
	}
	s := d.Seconds()
	return &s
}

// ---- Client methods ----

// Chat implements Client.
func (c *HTTPClient) Chat(ctx context.Context, req ChatRequest, onChunk func(string)) (ChatResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.LongTimeout)
	defer cancel()
	start := time.Now()
	body := chatRequest{
		Model: req.Model, Messages: req.Messages, Stream: onChunk != nil,
		Format: req.Format, Options: req.Options, KeepAlive: keepAliveSeconds(req.KeepAlive), Think: req.Think,
	}
	resp, err := c.post(ctx, "/api/chat", body)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("chat %s: %w", req.Model, err)
	}
	defer resp.Body.Close()

	var out ChatResponse
	var text strings.Builder
	handle := func(ch chatChunk) error {
		if ch.Error != "" {
			return &APIError{Message: ch.Error}
		}
		if ch.Message.Content != "" {
			text.WriteString(ch.Message.Content)
			if onChunk != nil {
				onChunk(ch.Message.Content)
			}
		}
		if ch.Done {
			out.PromptTokens, out.EvalTokens = ch.PromptEvalCount, ch.EvalCount
			out.DoneReason = ch.DoneReason
			out.Duration = time.Duration(ch.TotalDuration)
		}
		return nil
	}
	done := false
	err = decodeStream(resp.Body, func(raw []byte) error {
		var ch chatChunk
		if err := json.Unmarshal(raw, &ch); err != nil {
			return fmt.Errorf("decode chunk: %w", err)
		}
		done = done || ch.Done
		return handle(ch)
	})
	if err == nil && !done {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return ChatResponse{}, fmt.Errorf("chat %s: %w", req.Model, c.classify(ctx, err))
	}
	out.Content = text.String()
	if out.Duration == 0 {
		out.Duration = time.Since(start)
	}
	return out, nil
}

// Embed implements Client.
func (c *HTTPClient) Embed(ctx context.Context, model string, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	var out embedResponse
	if err := c.doJSON(ctx, "/api/embed", embedRequest{Model: model, Input: inputs, Truncate: true}, &out); err != nil {
		return nil, fmt.Errorf("embed %s: %w", model, err)
	}
	if len(out.Embeddings) != len(inputs) {
		return nil, fmt.Errorf("embed %s: got %d vectors for %d inputs", model, len(out.Embeddings), len(inputs))
	}
	return out.Embeddings, nil
}

// Show implements Client.
func (c *HTTPClient) Show(ctx context.Context, name string) (ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	var out showResponse
	if err := c.doJSON(ctx, "/api/show", showRequest{Model: name}, &out); err != nil {
		return ModelInfo{}, fmt.Errorf("show %s: %w", name, err)
	}
	return ModelInfo{
		Name: name, Modelfile: out.Modelfile, System: out.System, Parameters: out.Parameters,
		Hash: findHash(out.License, out.Modelfile),
	}, nil
}

// Unload implements Client. Unloading a model that does not exist is not
// an error.
func (c *HTTPClient) Unload(ctx context.Context, model string) error {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	zero := 0.0
	err := c.doJSON(ctx, "/api/generate", generateRequest{Model: model, KeepAlive: &zero}, nil)
	if err != nil && !errors.Is(err, ErrModelNotFound) {
		return fmt.Errorf("unload %s: %w", model, err)
	}
	return nil
}

// EnsureModel implements Client. The hash of modelfile is written into
// the model's LICENSE as "tarxiv-hash: <hex>"; the model is recreated when
// it is missing or that hash differs.
func (c *HTTPClient) EnsureModel(ctx context.Context, name, modelfile string, onProgress func(CreateProgress)) (bool, error) {
	want := ModelfileHash(modelfile)
	info, err := c.Show(ctx, name)
	switch {
	case err == nil && info.Hash == want:
		return false, nil
	case err != nil && !errors.Is(err, ErrModelNotFound):
		return false, fmt.Errorf("ensure %s: %w", name, err)
	}
	mf, err := ParseModelfile(modelfile)
	if err != nil {
		return false, fmt.Errorf("ensure %s: %w", name, err)
	}
	if err := c.create(ctx, name, mf, want, onProgress); err != nil {
		return false, fmt.Errorf("ensure %s: %w", name, err)
	}
	return true, nil
}

func (c *HTTPClient) create(ctx context.Context, name string, mf Modelfile, hash string, onProgress func(CreateProgress)) error {
	ctx, cancel := context.WithTimeout(ctx, c.opts.LongTimeout)
	defer cancel()
	req := createRequest{
		Model: name, From: mf.From, System: mf.System, Template: mf.Template,
		License:    append(append([]string(nil), mf.License...), hashMarker+" "+hash),
		Parameters: mf.Parameters, Messages: mf.Messages, Stream: true,
	}
	if len(req.Parameters) == 0 {
		req.Parameters = nil
	}
	resp, err := c.post(ctx, "/api/create", req)
	if err != nil {
		return fmt.Errorf("create: %w", err)
	}
	defer resp.Body.Close()
	success := false
	err = decodeStream(resp.Body, func(raw []byte) error {
		var st createStatus
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("decode status: %w", err)
		}
		if st.Error != "" {
			return &APIError{Message: st.Error}
		}
		if st.Status == "success" {
			success = true
		}
		if onProgress != nil {
			p := CreateProgress{Status: st.Status, Percent: -1}
			if st.Total > 0 {
				p.Percent = int(st.Completed * 100 / st.Total)
			}
			if success {
				p.Percent = 100
			}
			onProgress(p)
		}
		return nil
	})
	if err == nil && !success {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("create: %w", c.classify(ctx, err))
	}
	return nil
}

// ---- transport helpers ----

// post sends a JSON body and returns a 2xx response (caller closes Body).
// Non-2xx answers become *APIError, transport failures are classified.
func (c *HTTPClient) post(ctx context.Context, path string, body any) (*http.Response, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(hreq)
	if err != nil {
		return nil, c.classify(ctx, err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, readAPIError(resp)
	}
	return resp, nil
}

func (c *HTTPClient) doJSON(ctx context.Context, path string, in, out any) error {
	resp, err := c.post(ctx, path, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return c.classify(ctx, fmt.Errorf("decode %s: %w", path, err))
	}
	return nil
}

func readAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var e struct {
		Error string `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{Status: resp.StatusCode, Message: msg}
}

// decodeStream calls fn for every JSON value of r: NDJSON stream lines or
// a single (non-streamed) object.
func decodeStream(r io.Reader, fn func([]byte) error) error {
	dec := json.NewDecoder(r)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := fn(raw); err != nil {
			return err
		}
	}
}

// classify maps transport errors: a cancelled caller context is returned
// as is; a refused/reset/unreachable connection becomes ErrUnavailable.
// A stream that ends without "done" (runner crash) is io.ErrUnexpectedEOF,
// a plain error, so the pipeline spends an attempt on it.
// The client's own per-call timeout stays a plain error (a model that is
// too slow is not "offline").
func (c *HTTPClient) classify(ctx context.Context, err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if isUnavailable(err) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

func isUnavailable(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, io.EOF) { // io.EOF: connection closed before a response
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
