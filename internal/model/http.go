package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aiveos-app/aivememory/internal/config"
)

type HTTP struct {
	config    config.Endpoint
	client    *http.Client
	key       string
	gate      chan struct{}
	chatFlags atomic.Uint32
}

func New(c config.Endpoint) (*HTTP, error) {
	if !c.Enabled {
		return nil, nil
	}
	key, err := c.APIKey()
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !c.AllowRemote {
		transport.Proxy = nil
	}
	transport.DialContext = (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.MaxConnsPerHost = 4
	return &HTTP{config: c, key: key, gate: make(chan struct{}, 2), client: &http.Client{
		Transport: transport, Timeout: time.Duration(c.TimeoutMS) * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type statusError struct {
	status int
	code   string
	param  string
}

func (e statusError) Error() string { return fmt.Sprintf("model endpoint HTTP %d", e.status) }

func (h *HTTP) post(ctx context.Context, path string, value, result any) error {
	select {
	case h.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-h.gate }()
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		err = h.request(ctx, path, payload, result)
		var status statusError
		if err == nil || !errors.As(err, &status) || (status.status != 429 && status.status != 502 && status.status != 503 && status.status != 504) {
			return err
		}
		if attempt == 0 {
			timer := time.NewTimer(150 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
	}
	return err
}

func (h *HTTP) request(ctx context.Context, path string, payload []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(h.config.BaseURL, "/")+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("invalid model endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	if h.key != "" {
		req.Header.Set("Authorization", "Bearer "+h.key)
	}
	res, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("model endpoint unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		status := statusError{status: res.StatusCode}
		if path == "/chat/completions" && res.StatusCode == http.StatusBadRequest {
			var body struct {
				Error struct {
					Code  string `json:"code"`
					Param string `json:"param"`
				} `json:"error"`
			}
			if json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&body) == nil {
				status.code, status.param = body.Error.Code, body.Error.Param
			}
		}
		return status
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20+1))
	if err != nil || len(body) > 8<<20 {
		return fmt.Errorf("model response exceeds limit or could not be read")
	}
	if err := json.Unmarshal(body, result); err != nil {
		return fmt.Errorf("invalid model response")
	}
	return nil
}

func (h *HTTP) Fingerprint() string {
	c := h.config
	data, _ := json.Marshal([]any{c.Provider, c.BaseURL, c.Model, c.Revision, c.Quantization, c.Pooling, c.Dimension, "l2-fp32", c.QueryPrefix, c.DocumentPrefix, c.MaxRunes})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (h *HTTP) Dimension() int { return h.config.Dimension }
func (h *HTTP) BatchSize() int { return h.config.BatchSize }

func crop(s string, limit int) string {
	for i := range s {
		if limit == 0 {
			return s[:i]
		}
		limit--
	}
	return s
}

func (h *HTTP) Embed(ctx context.Context, input []string, query bool) ([][]float32, error) {
	if len(input) == 0 || len(input) > h.config.BatchSize {
		return nil, fmt.Errorf("invalid embedding batch size")
	}
	prefix := h.config.DocumentPrefix
	if query {
		prefix = h.config.QueryPrefix
	}
	texts := make([]string, len(input))
	for i, text := range input {
		texts[i] = crop(prefix+text, h.config.MaxRunes)
	}
	var res struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	req := map[string]any{"model": h.config.Model, "input": texts, "encoding_format": "float", "dimensions": h.config.Dimension}
	if err := h.post(ctx, "/embeddings", req, &res); err != nil {
		return nil, err
	}
	if len(res.Data) != len(input) {
		return nil, fmt.Errorf("embedding response count mismatch")
	}
	vectors := make([][]float32, len(input))
	for _, row := range res.Data {
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(vectors) || vectors[*row.Index] != nil || len(row.Embedding) != h.config.Dimension {
			return nil, fmt.Errorf("embedding response dimension or index mismatch")
		}
		var norm float64
		for _, value := range row.Embedding {
			norm += float64(value) * float64(value)
		}
		if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
			return nil, fmt.Errorf("invalid embedding norm")
		}
		scale := math.Sqrt(norm)
		for i, value := range row.Embedding {
			row.Embedding[i] = float32(float64(value) / scale)
		}
		vectors[*row.Index] = row.Embedding
	}
	return vectors, nil
}

const (
	chatCompletionTokens uint32 = 1 << iota
	chatDefaultTemperature
)

func (h *HTTP) Complete(ctx context.Context, system string, input, output any) error {
	payload, err := json.Marshal(input)
	if err != nil || len([]rune(string(payload))) > h.config.MaxRunes {
		return fmt.Errorf("model input exceeds configured limit")
	}
	req := map[string]any{
		"model":           h.config.Model,
		"response_format": map[string]string{"type": "json_object"},
		"messages":        []map[string]string{{"role": "system", "content": system + "\nReturn one JSON object."}, {"role": "user", "content": string(payload)}},
	}
	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := h.chat(ctx, req, &res); err != nil {
		return err
	}
	if len(res.Choices) != 1 || len(res.Choices[0].Message.Content) > 128<<10 {
		return fmt.Errorf("invalid structured model response")
	}
	decoder := json.NewDecoder(strings.NewReader(res.Choices[0].Message.Content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return fmt.Errorf("structured model response failed schema validation")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("structured model response must contain one JSON value")
	}
	return nil
}

func (h *HTTP) chat(ctx context.Context, req map[string]any, result any) error {
	flags := h.chatFlags.Load()
	for {
		if flags&chatCompletionTokens == 0 {
			req["max_tokens"] = 3000
		} else {
			delete(req, "max_tokens")
			req["max_completion_tokens"] = 3000
		}
		if flags&chatDefaultTemperature == 0 {
			req["temperature"] = 0
		} else {
			delete(req, "temperature")
		}
		err := h.post(ctx, "/chat/completions", req, result)
		var status statusError
		if !errors.As(err, &status) || status.status != http.StatusBadRequest ||
			(status.code != "unsupported_parameter" && status.code != "unsupported_value") {
			return err
		}
		var next uint32
		switch status.param {
		case "max_tokens":
			next = chatCompletionTokens
		case "temperature":
			next = chatDefaultTemperature
		}
		if next == 0 || flags&next != 0 {
			return err
		}
		// Reuse the compatible request fields for this model's later calls.
		h.chatFlags.Or(next)
		flags |= next
	}
}

// Probe checks that the endpoint can return a structured chat completion.
func (h *HTTP) Probe(ctx context.Context) error {
	var result struct {
		OK bool `json:"ok"`
	}
	if err := h.Complete(ctx, `Reply with the JSON object {"ok":true}.`, "AiveMemory connection test", &result); err != nil {
		return err
	}
	if !result.OK {
		return fmt.Errorf("model probe did not return ok")
	}
	return nil
}

func (h *HTTP) Rerank(ctx context.Context, query string, documents []string) ([]int, error) {
	limited := make([]string, len(documents))
	for i, document := range documents {
		limited[i] = crop(document, h.config.MaxRunes)
	}
	var res struct {
		Results []struct {
			Index *int `json:"index"`
		} `json:"results"`
	}
	req := map[string]any{"model": h.config.Model, "query": crop(query, h.config.MaxRunes), "documents": limited, "top_n": len(limited)}
	if err := h.post(ctx, "/rerank", req, &res); err != nil {
		return nil, err
	}
	if len(res.Results) == 0 || len(res.Results) > len(documents) {
		return nil, fmt.Errorf("invalid rerank response")
	}
	order := make([]int, 0, len(documents))
	seen := make([]bool, len(documents))
	for _, row := range res.Results {
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(documents) || seen[*row.Index] {
			return nil, fmt.Errorf("invalid rerank index")
		}
		seen[*row.Index] = true
		order = append(order, *row.Index)
	}
	for i, present := range seen {
		if !present {
			order = append(order, i)
		}
	}
	return order, nil
}
