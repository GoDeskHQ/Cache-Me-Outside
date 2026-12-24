package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/client"
	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmo/creds"
)

const sidekarUsage = "usage: cmo sidekar connect [--server URL] [--token-env ENV] [--format mcp|stdio] [--json] | bridge [--server URL]"

func cmdSidekar(ctx context.Context, args []string, e env) error {
	if len(args) == 0 {
		return errors.New(sidekarUsage)
	}
	sub, rest := args[0], args[1:]
	fs := flags("sidekar "+sub, e)
	asJSON := fs.Bool("json", false, "JSON output")
	serverFlag := fs.String("server", "", "cmod server URL (defaults to saved login or CMO_SERVER)")
	tokenEnv := fs.String("token-env", "CMO_TOKEN", "environment variable holding the API bearer token")
	format := fs.String("format", "mcp", "output format: mcp (HTTP MCP server config) or stdio (stdio-to-HTTP bridge config)")
	if _, err := parseInterspersed(fs, rest); err != nil {
		return err
	}

	resolveServer := func() (string, error) {
		srv := strings.TrimSpace(*serverFlag)
		if srv == "" && e.getenv != nil {
			srv = strings.TrimSpace(e.getenv("CMO_SERVER"))
		}
		if srv == "" {
			if st, err := creds.Load(); err == nil && st.Server != "" {
				srv = st.Server
			}
		}
		if srv == "" {
			srv = "https://cachemeoutside.co"
		}
		return client.CheckServer(srv)
	}

	switch sub {
	case "connect":
		srv, err := resolveServer()
		if err != nil {
			return err
		}
		envName := strings.TrimSpace(*tokenEnv)
		if envName == "" {
			envName = "CMO_TOKEN"
		}
		if !validEnvName(envName) {
			return fmt.Errorf("invalid --token-env %q (use letters, digits and _; must not start with a digit)", envName)
		}
		// The MCP client expands ${NAME} from its own environment, so the
		// token itself never appears in the generated config.
		tokenRef := "${" + envName + "}"
		mcpURL := srv + "/api/mcp"
		var cfg map[string]any
		switch strings.ToLower(strings.TrimSpace(*format)) {
		case "stdio":
			cfg = map[string]any{
				"mcpServers": map[string]any{
					"sidekar": map[string]any{
						"command": "cmo",
						"args":    []string{"sidekar", "bridge", "--server", srv},
						// The bridge reads CMO_TOKEN and CMO_SERVER (see authed).
						"env": map[string]string{"CMO_TOKEN": tokenRef, "CMO_SERVER": srv},
					},
				},
			}
		case "mcp", "http", "":
			cfg = map[string]any{
				"mcpServers": map[string]any{
					"sidekar": map[string]any{
						"type": "http",
						"url":  mcpURL,
						"headers": map[string]string{
							"Authorization": "Bearer " + tokenRef,
						},
					},
				},
			}
		default:
			return fmt.Errorf("unknown --format %q (use mcp or stdio)", *format)
		}
		if *asJSON {
			return printJSON(e.out, cfg)
		}
		b, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintf(e.out, "# SideKar MCP client configuration (%s)\n# Endpoint: %s\n%s\n", *format, mcpURL, string(b))
		return nil

	case "bridge":
		c, _, err := authed(e)
		if err != nil {
			return err
		}
		if *serverFlag != "" {
			srv, err := client.CheckServer(*serverFlag)
			if err != nil {
				return err
			}
			c.Server = srv
		}
		return runSidekarBridge(ctx, c, e.in, e.out)
	}
	return errors.New(sidekarUsage)
}

// validEnvName reports whether s is a portable environment variable name.
func validEnvName(s string) bool {
	for i, r := range s {
		switch {
		case r == '_', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return s != ""
}

// runSidekarBridge reads newline-delimited JSON-RPC 2.0 requests from in,
// forwards each to POST /api/mcp with bearer auth, and writes responses to out.
func runSidekarBridge(ctx context.Context, c *client.Client, in io.Reader, out io.Writer) error {
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Server+"/api/mcp", bytes.NewReader([]byte(line)))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusAccepted || len(bytes.TrimSpace(body)) == 0 {
			continue
		}
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("mcp bridge HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		if _, err := out.Write(append(bytes.TrimSpace(body), '\n')); err != nil {
			return err
		}
	}
	return scanner.Err()
}
