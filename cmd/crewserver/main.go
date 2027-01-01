// Command crewserver is the Crew Platform server: REST API, WebSocket chat,
// embedded web UI, game catalog metadata and WireGuard peer metadata on
// SQLite. Configuration is environment-only (see docs/CONTRACT.md 2.1).
//
// Subcommands (docs/CONTRACT.md 8.6):
//
//	crewserver            start the HTTP/WebSocket server (default)
//	crewserver keygen     print a fresh WireGuard X25519 key pair as one line
//	                      of JSON: {"privateKey":"...","publicKey":"..."}
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/steamlike/crew-platform/internal/server"
)

const usageText = `Crew Platform server (crewserver)

用法:
  crewserver            启动服务（读取环境变量配置，见 docs/CONTRACT.md）
  crewserver keygen     生成 WireGuard X25519 密钥对，stdout 输出一行 JSON
                        {"privateKey":"<base64>","publicKey":"<base64>"}
                        （不启动服务、不读取数据库）
  crewserver help       显示本帮助
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the command line and returns the process exit code. It is
// separated from main so subcommands (keygen, help, unknown) are testable
// without spawning a process.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "keygen":
			if len(args) > 1 {
				fmt.Fprintln(stderr, "crewserver keygen: 该子命令不接受额外参数")
				return 2
			}
			return runKeygen(stdout, stderr)
		case "help", "-h", "--help":
			fmt.Fprint(stdout, usageText)
			return 0
		default:
			fmt.Fprintf(stderr, "crewserver: 未知子命令 %q\n\n%s", args[0], usageText)
			return 2
		}
	}
	if err := serve(); err != nil {
		fmt.Fprintln(stderr, "crewserver:", err)
		return 1
	}
	return 0
}

// runKeygen prints a fresh key pair as a single line of JSON on stdout. It does
// not read configuration files, environment variables or the database, and
// never starts the server.
func runKeygen(stdout, stderr io.Writer) int {
	pair, err := server.GenerateWireGuardKeyPair()
	if err != nil {
		fmt.Fprintln(stderr, "crewserver keygen:", err)
		return 1
	}
	out, err := json.Marshal(pair)
	if err != nil {
		fmt.Fprintln(stderr, "crewserver keygen:", err)
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}

// serve runs the HTTP/WebSocket server until SIGINT/SIGTERM.
func serve() error {
	cfg, err := server.LoadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("配置错误: %w", err)
	}
	srv, err := server.New(cfg)
	if err != nil {
		return fmt.Errorf("启动失败: %w", err)
	}
	defer func() {
		_ = srv.Close()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.Run(ctx)
}
