package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/obra/edition/internal/api"
	"github.com/obra/edition/internal/service"
)

func TestIgnoreRuleRoutes(t *testing.T) {
	const path = "/api/settings/ignore"
	auth, err := api.NewAuthManager("password", "", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	private := newAPITestApp(t, auth)
	for method, url := range map[string]string{"GET": path, "POST": path, "DELETE": path + "/1"} {
		decodeAPIError(t, private.requestJSON(t, method, url, nil), http.StatusUnauthorized)
	}
	app := newAPITestApp(t, nil)
	var rules []service.IgnoreRule
	decodeAPIError(t, app.requestJSON(t, "POST", path, map[string]string{"phrase": " "}), http.StatusBadRequest)
	decodeAPIResponse(t, app.requestJSON(t, "POST", path, map[string]string{"phrase": "coupon"}), http.StatusOK, &rules)
	app.getJSON(t, path, http.StatusOK, &rules)
	if len(rules) != 1 || rules[0].Phrase != "coupon" {
		t.Fatalf("rules: %+v", rules)
	}
	decodeAPIResponse(t, app.requestJSON(t, "DELETE", fmt.Sprintf("%s/%d", path, rules[0].ID), nil), http.StatusOK, &rules)
	if len(rules) != 0 {
		t.Fatal("rule was not removed")
	}
}
