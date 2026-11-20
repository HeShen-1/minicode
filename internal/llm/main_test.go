// main_test.go — 包级测试装配。
package llm

import (
	"os"
	"testing"
)

// TestMain 注入假 Anthropic 凭据:SDK 构造 client 时即便带自定义 base URL
// 也强制查凭据,而本包测试全部打 httptest 假服务器、绝不发真实请求——
// 假 token 只为通过 SDK 的客户端侧检查。干净环境(无 secret.env)`go test ./...`
// 必须全绿(评审发现:此前 10 个测试在干净机器上必红)。
func TestMain(m *testing.M) {
	if os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		os.Setenv("ANTHROPIC_AUTH_TOKEN", "sk-test")
	}
	os.Exit(m.Run())
}
