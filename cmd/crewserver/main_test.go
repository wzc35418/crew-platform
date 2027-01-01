package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/curve25519"
)

// TestKeygenSubcommand verifies `crewserver keygen` (docs/CONTRACT.md 8.6):
// one line of JSON on stdout with privateKey/publicKey as 44-character
// standard base64 of 32-byte X25519 keys, the public key derivable from the
// private key, a fresh pair on every run, nothing on stderr, and no server
// startup / database access / files created.
func TestKeygenSubcommand(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // any DB/config the server would use would land here too

	runKeygen := func() (priv, pub string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := run([]string{"keygen"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("keygen exit code = %d, stderr=%q", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Fatalf("keygen wrote to stderr: %q", errBuf.String())
		}
		text := out.String()
		if !strings.HasSuffix(text, "\n") || strings.Count(text, "\n") != 1 {
			t.Fatalf("keygen must print exactly one line, got %q", text)
		}
		line := strings.TrimSuffix(text, "\n")
		// Contract JSON shape: {"privateKey":"...","publicKey":"..."}
		if !strings.HasPrefix(line, `{"privateKey":"`) || !strings.Contains(line, `","publicKey":"`) || !strings.HasSuffix(line, `"}`) {
			t.Fatalf("unexpected keygen JSON shape: %q", line)
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatalf("keygen output is not valid JSON: %v (%q)", err, text)
		}
		if len(raw) != 2 {
			t.Fatalf("keygen JSON must have exactly two fields: %v", raw)
		}
		priv, _ = raw["privateKey"].(string)
		pub, _ = raw["publicKey"].(string)

		privRaw, err := base64.StdEncoding.DecodeString(priv)
		if err != nil || len(privRaw) != 32 {
			t.Fatalf("privateKey must be base64 of 32 bytes: %q (err=%v, len=%d)", priv, err, len(privRaw))
		}
		pubRaw, err := base64.StdEncoding.DecodeString(pub)
		if err != nil || len(pubRaw) != 32 {
			t.Fatalf("publicKey must be base64 of 32 bytes: %q (err=%v, len=%d)", pub, err, len(pubRaw))
		}
		if len(priv) != 44 || priv[43] != '=' || len(pub) != 44 || pub[43] != '=' {
			t.Fatalf("keys must be 44-char standard base64 ending in '=': priv=%q (%d) pub=%q (%d)", priv, len(priv), pub, len(pub))
		}
		// WireGuard clamp on the private key.
		if privRaw[0]&7 != 0 || privRaw[31]&0x80 != 0 || privRaw[31]&0x40 == 0 {
			t.Fatalf("privateKey is not clamped per WireGuard rules: % x", privRaw)
		}
		// The public key must be derivable from the private key.
		derived, err := curve25519.X25519(privRaw, curve25519.Basepoint)
		if err != nil {
			t.Fatalf("curve25519.X25519: %v", err)
		}
		if !bytes.Equal(derived, pubRaw) {
			t.Fatalf("publicKey is not derived from privateKey: priv=%q pub=%q derived=%q", priv, pub, base64.StdEncoding.EncodeToString(derived))
		}
		return priv, pub
	}

	priv1, pub1 := runKeygen()
	// keygen must not start the server or touch the database: the working
	// directory stays completely empty (no data/, no crew.db, no WAL files).
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			names = append(names, ent.Name())
		}
		t.Fatalf("keygen must not create files (DB/data dir), found: %v", names)
	}

	// Every invocation yields a different pair.
	priv2, pub2 := runKeygen()
	if priv1 == priv2 || pub1 == pub2 {
		t.Fatalf("keygen returned a repeated key pair")
	}
}

// TestKeygenIgnoresServerConfiguration: keygen must not read server
// configuration (an invalid CREW_* value would make serve fail) and must not
// create the data directory or database named by the environment.
func TestKeygenIgnoresServerConfiguration(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data-should-not-exist")
	dbPath := filepath.Join(t.TempDir(), "db-should-not-exist.db")
	t.Setenv("CREW_DATA_DIR", dataDir)
	t.Setenv("CREW_DB", dbPath)
	t.Setenv("CREW_ADMIN_ALLOW_CIDRS", "not-a-cidr") // LoadConfig would reject this
	t.Setenv("CREW_WG_SYNC_MODE", "nonsense")        // LoadConfig would reject this
	t.Setenv("CREW_LISTEN", "not-an-address")        // server would fail to listen

	var out, errBuf bytes.Buffer
	if code := run([]string{"keygen"}, &out, &errBuf); code != 0 {
		t.Fatalf("keygen must ignore server configuration: exit=%d stderr=%q", code, errBuf.String())
	}
	if errBuf.Len() != 0 {
		t.Fatalf("keygen wrote to stderr: %q", errBuf.String())
	}
	var raw map[string]string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &raw); err != nil {
		t.Fatalf("keygen output not JSON: %v", err)
	}
	if raw["privateKey"] == "" || raw["publicKey"] == "" {
		t.Fatalf("keygen output missing keys: %v", raw)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("keygen must not create CREW_DATA_DIR (err=%v)", err)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("keygen must not create CREW_DB (err=%v)", err)
	}
}

func TestHelpAndUnknownSubcommand(t *testing.T) {
	// help / -h / --help print usage on stdout and exit 0.
	for _, flag := range []string{"help", "-h", "--help"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{flag}, &out, &errBuf); code != 0 {
			t.Fatalf("run(%q) exit = %d, want 0", flag, code)
		}
		if errBuf.Len() != 0 {
			t.Fatalf("run(%q) wrote to stderr: %q", flag, errBuf.String())
		}
		for _, want := range []string{"crewserver keygen", "privateKey", "publicKey"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("usage for %q missing %q: %q", flag, want, out.String())
			}
		}
	}

	// Unknown subcommands fail without starting a server or printing a key.
	var out, errBuf bytes.Buffer
	code := run([]string{"serve-forever"}, &out, &errBuf)
	if code == 0 {
		t.Fatalf("unknown subcommand must exit non-zero")
	}
	if out.Len() != 0 {
		t.Fatalf("unknown subcommand must not write to stdout: %q", out.String())
	}
	for _, want := range []string{"未知子命令", "serve-forever", "keygen"} {
		if !strings.Contains(errBuf.String(), want) {
			t.Fatalf("unknown-subcommand stderr missing %q: %q", want, errBuf.String())
		}
	}

	// keygen rejects extra arguments.
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"keygen", "--verbose"}, &out, &errBuf); code != 2 {
		t.Fatalf("keygen with extra args exit = %d, want 2", code)
	}
	if out.Len() != 0 || !strings.Contains(errBuf.String(), "不接受额外参数") {
		t.Fatalf("keygen extra args output: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}
