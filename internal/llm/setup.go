package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// Setup calls used by `tarxiv init` and `tarxiv doctor`. They are methods
// of HTTPClient only (not of Client), so fakes of Client stay small.

// PullProgress is a status update of /api/pull.
type PullProgress struct {
	Status    string
	Completed int64 // bytes of the current layer
	Total     int64 // 0 if unknown
}

// Version returns the Ollama server version (/api/version).
func (c *HTTPClient) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/version", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("version: %w", c.classify(ctx, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("version: %w", readAPIError(resp))
	}
	var out struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("version: %w", err)
	}
	return out.Version, nil
}

// Pull downloads a model from the Ollama library (/api/pull, streamed).
func (c *HTTPClient) Pull(ctx context.Context, name string, onProgress func(PullProgress)) error {
	resp, err := c.post(ctx, "/api/pull", map[string]any{"model": name, "stream": true})
	if err != nil {
		return fmt.Errorf("pull %s: %w", name, err)
	}
	defer resp.Body.Close()
	success := false
	err = decodeStream(resp.Body, func(raw []byte) error {
		var st struct {
			Status    string `json:"status"`
			Completed int64  `json:"completed"`
			Total     int64  `json:"total"`
			Error     string `json:"error"`
		}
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
			onProgress(PullProgress{Status: st.Status, Completed: st.Completed, Total: st.Total})
		}
		return nil
	})
	if err == nil && !success {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return fmt.Errorf("pull %s: %w", name, c.classify(ctx, err))
	}
	return nil
}

// RecreateModel creates model name from modelfile even if it is up to
// date (`tarxiv init --rebuild-models`).
func (c *HTTPClient) RecreateModel(ctx context.Context, name, modelfile string, onProgress func(CreateProgress)) error {
	mf, err := ParseModelfile(modelfile)
	if err != nil {
		return fmt.Errorf("recreate %s: %w", name, err)
	}
	if err := c.create(ctx, name, mf, ModelfileHash(modelfile), onProgress); err != nil {
		return fmt.Errorf("recreate %s: %w", name, err)
	}
	return nil
}
