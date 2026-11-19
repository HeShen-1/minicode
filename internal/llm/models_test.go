package llm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// anthropic 形状:GET {base}/v1/models,鉴权头两送(x-api-key + Bearer),
// 响应 {"data":[{"id":…}]},保持后端返回序。
func TestFetchModelIDsAnthropic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %q, want /v1/models", r.URL.Path)
		}
		if r.Header.Get("x-api-key") == "" || r.Header.Get("Authorization") == "" {
			t.Error("鉴权头缺失(x-api-key 与 Bearer 应两送)")
		}
		if r.Header.Get("anthropic-version") == "" {
			t.Error("缺 anthropic-version 头")
		}
		w.Write([]byte(`{"data":[{"id":"glm-5.3"},{"id":"glm-5.3-flash"},{"id":""}]}`))
	}))
	defer srv.Close()
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-test")
	ids, err := FetchModelIDs("anthropic", "", "")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(ids) != 2 || ids[0] != "glm-5.3" || ids[1] != "glm-5.3-flash" {
		t.Fatalf("ids = %v(空 id 应滤掉、保序)", ids)
	}
}

// openai-compat 形状:GET {base}/models + Bearer;baseURL 原样使用(不补 /v1)。
func TestFetchModelIDsOpenAICompat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %q, want /v1/models", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k1" {
			t.Error("Bearer 鉴权头不对")
		}
		w.Write([]byte(`{"data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"}]}`))
	}))
	defer srv.Close()
	t.Setenv("MY_KEY", "k1")
	ids, err := FetchModelIDs("openai-compat", srv.URL+"/v1/", "MY_KEY")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(ids) != 2 || ids[1] != "deepseek-reasoner" {
		t.Fatalf("ids = %v", ids)
	}
}

// 非 200 / 未知协议 / openai-compat 缺 base:返回错误(调用方回落 provider 候选)。
func TestFetchModelErrorPaths(t *testing.T) {
	if _, err := FetchModelIDs("bogus", "", ""); err == nil {
		t.Fatal("未知协议应报错")
	}
	if _, err := FetchModelIDs("openai-compat", "", ""); err == nil {
		t.Fatal("openai-compat 缺 base 应报错")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	if _, err := FetchModelIDs("anthropic", srv.URL, ""); err == nil {
		t.Fatal("HTTP 401 应报错")
	}
}
