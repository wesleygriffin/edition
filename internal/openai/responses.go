package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type responsesRequest struct {
	Reasoning    map[string]string `json:"reasoning,omitempty"`
	Store        bool              `json:"store"`
	Text         map[string]any    `json:"text"`
	Model        string            `json:"model"`
	Instructions string            `json:"instructions"`
	Input        string            `json:"input"`
}

type responseContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responseOutputItem struct {
	Type    string                `json:"type"`
	Content []responseContentPart `json:"content"`
}

type responsesResponse struct {
	Status string               `json:"status"`
	Output []responseOutputItem `json:"output"`
}

// GenerateJSON asks a full LLM for JSON and decodes the text content of its
// message output into out. A single surrounding Markdown code fence is
// stripped before decoding. When out is nil, GenerateJSON only checks that the
// payload is valid JSON.
func (c *Client) GenerateJSON(ctx context.Context, model, instructions, input string, out any) error {
	// Responses JSON mode checks the input messages for JSON, even when instructions specify the format.
	return c.generate(ctx, model, instructions, "Return a JSON object.\n\n"+input, map[string]any{"type": "json_object"}, out)
}

func (c *Client) generate(ctx context.Context, model, instructions, input string, format map[string]any, out any) error {
	req := responsesRequest{
		Model:        model,
		Store:        false,
		Text:         map[string]any{"format": format},
		Instructions: instructions,
		Input:        input,
	}
	// Keep interactive scoring fast. Other configurable models may not support effort.
	if model == "gpt-6-luna" {
		effort := "low"
		if format["type"] == "json_schema" {
			effort = "none"
		}
		req.Reasoning = map[string]string{"effort": effort}
	}
	body, err := c.do(ctx, "/responses", req)
	if err != nil {
		return err
	}

	var resp responsesResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("openai: decode /responses response: %w", err)
	}

	if resp.Status != "" && resp.Status != "completed" {
		return fmt.Errorf("openai: response status %q", resp.Status)
	}
	var text strings.Builder
	for _, item := range resp.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return fmt.Errorf("openai: model refused request")
			}
			if part.Type == "output_text" {
				text.WriteString(part.Text)
			}
		}
	}

	payload := []byte(stripJSONFence(strings.TrimSpace(text.String())))
	if out == nil {
		if !json.Valid(payload) {
			return fmt.Errorf("openai: model response is not valid JSON")
		}
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("openai: decode model JSON: %w", err)
	}
	return nil
}

// stripJSONFence removes one surrounding ```json or ``` fence when the whole
// value is fenced.
func stripJSONFence(value string) string {
	if !strings.HasPrefix(value, "```") || !strings.HasSuffix(value, "```") || len(value) <= 6 {
		return value
	}
	inner := value[3 : len(value)-3]
	if newline := strings.IndexByte(inner, '\n'); newline >= 0 {
		language := strings.TrimSpace(inner[:newline])
		if language == "" || language == "json" {
			inner = inner[newline+1:]
		}
	}
	return strings.TrimSpace(inner)
}
