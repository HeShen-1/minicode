package config

import (
	"strings"
	"testing"
)

func TestLoadMCP(t *testing.T) {
	writeToml(t, `[mcp]
allow = ["fs"]

[mcp.fs]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem"]
timeout_ms = 5000

[mcp.echo]
command = "./fake"
[mcp.echo.env]
TOKEN = "abc"
`)
	cfg, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Allow) != 1 || cfg.Allow[0] != "fs" {
		t.Fatalf("allow: %+v", cfg.Allow)
	}
	fs := cfg.Servers["fs"]
	if fs.Command != "npx" || len(fs.Args) != 2 || fs.TimeoutMS != 5000 {
		t.Fatalf("fs: %+v", fs)
	}
	if cfg.Servers["echo"].Env["TOKEN"] != "abc" || cfg.Servers["echo"].TimeoutMS != DefaultMCPTimeoutMS {
		t.Fatalf("echo: %+v", cfg.Servers["echo"])
	}
}

// #59:env_vars 间接引用解析(KEY → 环境变量名,值不落配置文件)。
func TestLoadMCPEnvVars(t *testing.T) {
	writeToml(t, `[mcp.x]
command = "npx"
[mcp.x.env_vars]
API_KEY = "MY_SERVER_KEY"
[mcp.x.env]
MODE = "local"
`)
	cfg, err := LoadMCP()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Servers["x"].EnvVars["API_KEY"] != "MY_SERVER_KEY" {
		t.Fatalf("env_vars: %+v", cfg.Servers["x"])
	}
	if cfg.Servers["x"].Env["MODE"] != "local" {
		t.Fatalf("env: %+v", cfg.Servers["x"])
	}
}

func TestLoadMCPEnvVarsClashRegardlessOfOrder(t *testing.T) {
	for _, tc := range []struct {
		name, tables string
	}{
		{"env-first", "[mcp.x.env]\nK = \"v\"\n[mcp.x.env_vars]\nK = \"VAR\"\n"},
		{"env-vars-first", "[mcp.x.env_vars]\nK = \"VAR\"\n[mcp.x.env]\nK = \"v\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeToml(t, "[mcp.x]\ncommand = \"c\"\n"+tc.tables)
			for i := 0; i < 100; i++ {
				if _, err := LoadMCP(); err == nil || !strings.Contains(err.Error(), "重复") {
					t.Fatalf("第 %d 次加载应拒绝重复键, got %v", i+1, err)
				}
			}
		})
	}
}

func TestLoadMCPZeroAndErrors(t *testing.T) {
	writeToml(t, "")
	cfg, err := LoadMCP()
	if err != nil || len(cfg.Servers) != 0 || len(cfg.Allow) != 0 {
		t.Fatalf("无配置零开销: %+v err=%v", cfg, err)
	}
	for _, tc := range []struct {
		name, toml, want string
	}{
		{"missing-command", "[mcp.x]\nargs = [\"a\"]\n", "缺 command"},
		{"unknown-field", "[mcp.x]\ncommand = \"c\"\nbogus = 1\n", "未知字段"},
		{"bad-timeout", "[mcp.x]\ncommand = \"c\"\ntimeout_ms = 5\n", "timeout_ms"},
		{"bad-allow", "[mcp]\nallow = \"fs\"\n", "allow"},
		// 评审 nit:非整浮点不静默截断成整数,点名报错。
		{"fractional-timeout", "[mcp.x]\ncommand = \"c\"\ntimeout_ms = 1500.9\n", "timeout_ms"},
		// #59:env_vars 与 env 同 KEY 重复 —— 以哪边为准无法判定,点名拒绝。
		{"env-vars-clash", "[mcp.x]\ncommand = \"c\"\n[mcp.x.env]\nK = \"v\"\n[mcp.x.env_vars]\nK = \"VAR\"\n", "重复"},
		// #59:env_vars 值是环境变量名,空串没有语义。
		{"env-vars-empty", "[mcp.x]\ncommand = \"c\"\n[mcp.x.env_vars]\nK = \"\"\n", "env_vars.K"},
		{"env-vars-not-table", "[mcp.x]\ncommand = \"c\"\nenv_vars = [\"a\"]\n", "env_vars"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeToml(t, tc.toml)
			if _, err := LoadMCP(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}
