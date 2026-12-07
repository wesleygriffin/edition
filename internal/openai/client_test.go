package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obra/edition/internal/model"
)

var (
	_ model.Embedder      = (*Client)(nil)
	_ model.Decider       = (*Client)(nil)
	_ model.TextGenerator = (*Client)(nil)
)

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// requestRecorder captures the most recent request body from a test server.
type requestRecorder struct {
	mu   sync.Mutex
	body []byte
}

func (r *requestRecorder) record(body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.body = body
}

func (r *requestRecorder) snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.body == nil {
		return nil
	}
	return append([]byte(nil), r.body...)
}

func newJSONServer(t *testing.T, recorder *requestRecorder, response string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if recorder != nil {
			recorder.record(body)
		}
		writeJSON(w, response)
	}))
}

func assertJSONKeys(t *testing.T, body []byte, want ...string) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("decode request body %q: %v", body, err)
	}
	got := make([]string, 0, len(fields))
	for key := range fields {
		got = append(got, key)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request keys = %v, want %v", got, want)
	}
}

func TestEmbedRequestJSONAndIndexOrdering(t *testing.T) {
	var (
		mu      sync.Mutex
		method  string
		path    string
		auth    string
		rawBody []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		mu.Lock()
		method, path, auth, rawBody = r.Method, r.URL.Path, r.Header.Get("Authorization"), body
		mu.Unlock()
		writeJSON(w, `{"data":[{"index":2,"embedding":[5,6]},{"index":0,"embedding":[1,2]},{"index":1,"embedding":[3,4]}]}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL+"/v1/", "test-key", srv.Client())
	vectors, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"alpha", "beta", "gamma"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}

	mu.Lock()
	gotMethod, gotPath, gotAuth := method, path, auth
	gotBody := append([]byte(nil), rawBody...)
	mu.Unlock()

	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want %q", gotMethod, http.MethodPost)
	}
	if gotPath != "/v1/embeddings" {
		t.Fatalf("path = %q, want %q", gotPath, "/v1/embeddings")
	}
	if gotAuth != "Bearer test-key" {
		t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer test-key")
	}

	wantBody, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{Model: "text-embedding-3-small", Input: []string{"alpha", "beta", "gamma"}})
	if err != nil {
		t.Fatalf("marshal want body: %v", err)
	}
	if string(gotBody) != string(wantBody) {
		t.Fatalf("request body = %s, want %s", gotBody, wantBody)
	}

	wantVectors := [][]float32{{1, 2}, {3, 4}, {5, 6}}
	if !reflect.DeepEqual(vectors, wantVectors) {
		t.Fatalf("vectors = %v, want %v", vectors, wantVectors)
	}

	t.Run("authorization omitted without api key", func(t *testing.T) {
		var (
			mu  sync.Mutex
			got string
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			got = r.Header.Get("Authorization")
			mu.Unlock()
			writeJSON(w, `{"data":[{"index":0,"embedding":[1]}]}`)
		}))
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "", srv.Client())
		if _, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"x"}); err != nil {
			t.Fatalf("Embed: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if got != "" {
			t.Fatalf("Authorization = %q, want empty", got)
		}
	})

	validationCases := []struct {
		name string
		body string
	}{
		{"wrong vector count", `{"data":[{"index":0,"embedding":[1,2]}]}`},
		{"duplicate index", `{"data":[{"index":1,"embedding":[1,2]},{"index":1,"embedding":[3,4]}]}`},
		{"index out of range", `{"data":[{"index":0,"embedding":[1,2]},{"index":2,"embedding":[3,4]}]}`},
		{"inconsistent dimensions", `{"data":[{"index":0,"embedding":[1,2]},{"index":1,"embedding":[3,4,5]}]}`},
		{"empty vector", `{"data":[{"index":0,"embedding":[]},{"index":1,"embedding":[3,4]}]}`},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newJSONServer(t, nil, tc.body)
			defer srv.Close()

			client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
			if _, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"a", "b"}); err == nil {
				t.Fatal("Embed succeeded, want error")
			}
		})
	}
}

func TestResponsesFencedAndPlainJSON(t *testing.T) {
	type result struct {
		Headline   string `json:"headline"`
		OverviewMD string `json:"overview_md"`
	}
	const (
		instructions = "Return JSON with headline and overview_md."
		input        = "Sources: one, two."
	)

	cases := []struct {
		name   string
		output string
		want   result
	}{
		{
			name:   "fenced json ignores non-message items",
			output: `{"output":[{"type":"reasoning","content":[{"type":"output_text","text":"IGNORED"}]},{"type":"message","content":[{"type":"output_text","text":"` + "```" + `json\n{\"headline\":\"Big "},{"type":"output_text","text":"News\",\"overview_md\":\"Body\"}\n` + "```" + `"}]}]}`,
			want:   result{Headline: "Big News", OverviewMD: "Body"},
		},
		{
			name:   "fenced without language tag",
			output: `{"output":[{"type":"message","content":[{"type":"output_text","text":"` + "```" + `\n{\"headline\":\"Plain\"}\n` + "```" + `"}]}]}`,
			want:   result{Headline: "Plain"},
		},
		{
			name:   "plain json",
			output: `{"output":[{"type":"message","content":[{"type":"output_text","text":"{\"headline\":\"Raw\",\"overview_md\":\"Text\"}"}]}]}`,
			want:   result{Headline: "Raw", OverviewMD: "Text"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &requestRecorder{}
			srv := newJSONServer(t, rec, tc.output)
			defer srv.Close()

			client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
			var got result
			if err := client.GenerateJSON(context.Background(), "gpt-6-luna", instructions, input, &got); err != nil {
				t.Fatalf("GenerateJSON: %v", err)
			}
			if got != tc.want {
				t.Fatalf("result = %+v, want %+v", got, tc.want)
			}

			body := rec.snapshot()
			assertJSONKeys(t, body, "model", "instructions", "input", "store", "text", "reasoning")
			var req struct {
				Text         struct{ Format struct{ Type string } }
				Reasoning    map[string]string
				Model        string `json:"model"`
				Instructions string `json:"instructions"`
				Input        string `json:"input"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			if req.Text.Format.Type != "json_object" || req.Reasoning["effort"] != "low" {
				t.Error("expected JSON mode and low reasoning effort")
			}
			if req.Model != "gpt-6-luna" {
				t.Fatalf("model = %q, want %q", req.Model, "gpt-6-luna")
			}
			if req.Instructions != instructions {
				t.Fatalf("instructions = %q, want %q", req.Instructions, instructions)
			}
			if req.Input != "Return a JSON object.\n\n"+input {
				t.Fatalf("JSON mode requires an explicit JSON instruction in input, got %q", req.Input)
			}
		})
	}

	t.Run("nil out verifies valid JSON", func(t *testing.T) {
		srv := newJSONServer(t, nil, `{"output":[{"type":"message","content":[{"type":"output_text","text":"{\"ok\":true}"}]}]}`)
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
		if err := client.GenerateJSON(context.Background(), "m", "i", "x", nil); err != nil {
			t.Fatalf("GenerateJSON with nil out: %v", err)
		}
	})

	t.Run("nil out rejects invalid JSON", func(t *testing.T) {
		srv := newJSONServer(t, nil, `{"output":[{"type":"message","content":[{"type":"output_text","text":"not json"}]}]}`)
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
		if err := client.GenerateJSON(context.Background(), "m", "i", "x", nil); err == nil {
			t.Fatal("GenerateJSON with nil out succeeded, want error")
		}
	})
}

func TestRetryOn429HonorsRetryAfter(t *testing.T) {
	t.Run("429 with retry-after zero then success", func(t *testing.T) {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if requests.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":"rate limited"}`)
				return
			}
			writeJSON(w, `{"data":[{"index":0,"embedding":[1,2]}]}`)
		}))
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
		vectors, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"a"})
		if err != nil {
			t.Fatalf("Embed: %v", err)
		}
		if got := requests.Load(); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
		if want := [][]float32{{1, 2}}; !reflect.DeepEqual(vectors, want) {
			t.Fatalf("vectors = %v, want %v", vectors, want)
		}
	})

	t.Run("503 then success", func(t *testing.T) {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if requests.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":"unavailable"}`)
				return
			}
			writeJSON(w, `{"data":[{"index":0,"embedding":[3,4]}]}`)
		}))
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
		vectors, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"a"})
		if err != nil {
			t.Fatalf("Embed: %v", err)
		}
		if got := requests.Load(); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
		if want := [][]float32{{3, 4}}; !reflect.DeepEqual(vectors, want) {
			t.Fatalf("vectors = %v, want %v", vectors, want)
		}
	})

	t.Run("retry-after parsing", func(t *testing.T) {
		if delay, ok := parseRetryAfter("0"); !ok || delay != 0 {
			t.Fatalf(`parseRetryAfter("0") = %v, %v; want 0, true`, delay, ok)
		}
		if delay, ok := parseRetryAfter("2"); !ok || delay != 2*time.Second {
			t.Fatalf(`parseRetryAfter("2") = %v, %v; want 2s, true`, delay, ok)
		}
		future := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
		if delay, ok := parseRetryAfter(future); !ok || delay <= 0 || delay > 4*time.Second {
			t.Fatalf("parseRetryAfter(future) = %v, %v; want a positive delay of at most 4s", delay, ok)
		}
		if _, ok := parseRetryAfter("not-a-delay"); ok {
			t.Fatal("parseRetryAfter accepted an invalid value")
		}
	})

	t.Run("400 is not retried", func(t *testing.T) {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"bad request"}`)
		}))
		defer srv.Close()

		client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
		_, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"a"})
		if err == nil {
			t.Fatal("Embed succeeded, want error")
		}
		if got := requests.Load(); got != 1 {
			t.Fatalf("requests = %d, want 1", got)
		}
		if !strings.Contains(err.Error(), "400") {
			t.Fatalf("error %q does not mention status 400", err)
		}
		if !strings.Contains(err.Error(), "bad request") {
			t.Fatalf("error %q does not include a body snippet", err)
		}
	})
}

func TestConcurrentEmbedsBoundedBySemaphore(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := inFlight.Add(1)
		for {
			observed := maxInFlight.Load()
			if current <= observed || maxInFlight.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		inFlight.Add(-1)
		writeJSON(w, `{"data":[{"index":0,"embedding":[1,2]}]}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
	client.sem = make(chan struct{}, 3)

	const calls = 10
	errs := make(chan error, calls)
	var wg sync.WaitGroup
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.Embed(context.Background(), "text-embedding-3-small", []string{"text"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("Embed: %v", err)
		}
	}
	if got := maxInFlight.Load(); got > 3 {
		t.Fatalf("max concurrent handlers = %d, want <= 3", got)
	}
}

func TestEmbedShrinksInputOnInputTooLong(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		for _, text := range req.Input {
			if len([]rune(text)) > 400 {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, `{"error":{"message":"This model has a maximum context length of 8192 tokens"}}`)
				return
			}
		}
		writeJSON(w, `{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[0,1]}]}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL+"/v1", "test-key", srv.Client())
	vecs, err := client.Embed(context.Background(), "emb-nomic-moe", []string{
		"short headline",
		strings.Repeat("x", 900),
	})
	if err != nil {
		t.Fatalf("Embed with oversized input: %v", err)
	}
	if len(vecs) != 2 {
		t.Fatalf("got %d vectors, want 2", len(vecs))
	}
	if got := attempts.Load(); got < 2 {
		t.Fatalf("attempts = %d, want >= 2 (shrink retry)", got)
	}
}

func TestDefaultClientTimeout(t *testing.T) {
	client := NewClient("https://api.openai.com/v1", "test-key", nil)
	if client.httpClient.Timeout < 5*time.Minute {
		t.Fatalf("default httpClient.Timeout = %v, want >= 5m", client.httpClient.Timeout)
	}
}
