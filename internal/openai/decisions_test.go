package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestDecideResponsesContract(t *testing.T) {
	prompts := map[string]string{"a": "Same event?", "b": "Related topic?"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		var req struct {
			Model, Input string
			Reasoning    map[string]string
			Store        *bool
			Text         struct {
				Format struct {
					Type   string
					Strict bool
					Schema struct {
						Required             []string
						Properties           map[string]struct{ Type string }
						AdditionalProperties *bool `json:"additionalProperties"`
					}
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var input struct {
			State     string
			Questions map[string]string
		}
		if json.Unmarshal([]byte(req.Input), &input) != nil || input.State != "article" || !reflect.DeepEqual(input.Questions, prompts) {
			t.Error("lost state or questions")
		}
		f := req.Text.Format
		if req.Model != "gpt-6-luna" || req.Store == nil || *req.Store || req.Reasoning["effort"] != "none" {
			t.Error("unexpected model, storage or reasoning settings")
		}
		if f.Type != "json_schema" || !f.Strict || f.Schema.AdditionalProperties == nil || *f.Schema.AdditionalProperties ||
			!reflect.DeepEqual(f.Schema.Required, []string{"a", "b"}) || f.Schema.Properties["a"].Type != "number" {
			t.Errorf("unexpected request: %+v", req)
		}
		writeJSON(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"b\":0.85,\"a\":0}"}]}]}`)
	}))
	defer server.Close()
	got, err := NewClient(server.URL+"/v1", "test-key", server.Client()).Decide(context.Background(), "gpt-6-luna", "article", prompts)
	if err != nil || !reflect.DeepEqual(got, map[string]float64{"a": 0, "b": 0.85}) {
		t.Fatalf("scores %v, error %v", got, err)
	}
}

func TestRejectInvalidDecisions(t *testing.T) {
	for _, body := range []string{
		`{"output":[{"type":"message","content":[{"type":"output_text","text":"{}"}]}]}`,
		`{"output":[{"type":"message","content":[{"type":"output_text","text":"{\"a\":null}"}]}]}`,
		`{"output":[{"type":"message","content":[{"type":"output_text","text":"{\"a\":1.1}"}]}]}`,
		`{"output":[{"type":"message","content":[{"type":"refusal","refusal":"declined"}]}]}`,
		`{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"{\"a\":1}"}]}]}`,
	} {
		srv := newJSONServer(t, nil, body)
		_, err := NewClient(srv.URL, "", srv.Client()).Decide(context.Background(), "classifier", "article", map[string]string{"a": "Match?"})
		srv.Close()
		if err == nil {
			t.Errorf("accepted invalid response %s", body)
		}
	}
}
