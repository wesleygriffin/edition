package openai

import (
	"context"
	"fmt"
	"strings"
)

const (
	maxEmbedShrinkRetries = 4
	minEmbedShrinkRunes   = 128
)

type embeddingsRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embeddingItem struct {
	Index     int       `json:"index"`
	Embedding []float32 `json:"embedding"`
}

type embeddingsResponse struct {
	Data []embeddingItem `json:"data"`
}

// Embed returns one vector per input text using the named embeddings model.
// The vectors are returned in input order even when the API responds out of
// order. If OpenAI rejects a batch for exceeding the context
// limit, Embed trims the longest
// inputs in the batch and retries up to maxEmbedShrinkRetries times.
func (c *Client) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	inputs := append([]string(nil), texts...)
	var resp embeddingsResponse
	var err error
	for attempt := 0; attempt <= maxEmbedShrinkRetries; attempt++ {
		resp = embeddingsResponse{}
		err = c.postJSON(ctx, "/embeddings", embeddingsRequest{Model: model, Input: inputs}, &resp)
		if err == nil {
			break
		}
		if attempt == maxEmbedShrinkRetries || !isInputTooLongError(err) {
			return nil, err
		}
		if !shrinkLongestInputs(inputs) {
			return nil, err
		}
	}

	if len(resp.Data) != len(texts) {
		return nil, fmt.Errorf("openai: embeddings response has %d vectors for %d inputs", len(resp.Data), len(texts))
	}

	vectors := make([][]float32, len(texts))
	seen := make([]bool, len(texts))
	dimensions := 0
	for _, item := range resp.Data {
		if item.Index < 0 || item.Index >= len(texts) {
			return nil, fmt.Errorf("openai: embeddings response index %d out of range for %d inputs", item.Index, len(texts))
		}
		if seen[item.Index] {
			return nil, fmt.Errorf("openai: embeddings response repeats index %d", item.Index)
		}
		seen[item.Index] = true
		if len(item.Embedding) == 0 {
			return nil, fmt.Errorf("openai: embeddings response index %d has an empty vector", item.Index)
		}
		if dimensions == 0 {
			dimensions = len(item.Embedding)
		} else if len(item.Embedding) != dimensions {
			return nil, fmt.Errorf("openai: embeddings response index %d has dimension %d, want %d", item.Index, len(item.Embedding), dimensions)
		}
		vectors[item.Index] = item.Embedding
	}
	return vectors, nil
}

func isInputTooLongError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "input_too_long") || strings.Contains(msg, "max_input_tokens") || strings.Contains(msg, "maximum context length") || strings.Contains(msg, "context_length_exceeded")
}

// shrinkLongestInputs trims the longest strings in inputs to half of the
// current maximum rune length (bounded below by minEmbedShrinkRunes). It
// returns false if no string could be shortened further.
func shrinkLongestInputs(inputs []string) bool {
	maxLen := 0
	for _, s := range inputs {
		if n := len([]rune(s)); n > maxLen {
			maxLen = n
		}
	}
	if maxLen <= minEmbedShrinkRunes {
		return false
	}
	limit := maxLen / 2
	if limit < minEmbedShrinkRunes {
		limit = minEmbedShrinkRunes
	}
	changed := false
	for i, s := range inputs {
		r := []rune(s)
		if len(r) > limit {
			inputs[i] = string(r[:limit])
			changed = true
		}
	}
	return changed
}
