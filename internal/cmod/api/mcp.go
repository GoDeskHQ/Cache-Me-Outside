package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

const mcpProtocolVersion = "2024-11-05"

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func sidekarMCPToolDefs() []mcpToolDef {
	return []mcpToolDef{
		{
			Name:        "memory_recall",
			Description: "Search and recall typed agent memories from a SideKar bank with optional as_of timestamp or history.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank"},
				"properties": map[string]any{
					"bank":    map[string]any{"type": "string"},
					"query":   map[string]any{"type": "string"},
					"kind":    map[string]any{"type": "string", "enum": []string{"fact", "preference", "decision", "event", "note", "status", "context"}},
					"tag":     map[string]any{"type": "string"},
					"session": map[string]any{"type": "string"},
					"key":     map[string]any{"type": "string"},
					"as_of":   map[string]any{"type": "integer"},
					"history": map[string]any{"type": "boolean"},
					"limit":   map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "memory_write",
			Description: "Write a typed memory into a SideKar bank. Providing a key supersedes the live memory under that key; if_match enforces optimistic concurrency.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank", "kind", "content"},
				"properties": map[string]any{
					"bank":        map[string]any{"type": "string"},
					"kind":        map[string]any{"type": "string", "enum": []string{"fact", "preference", "decision", "event", "note", "status", "context"}},
					"content":     map[string]any{"type": "string"},
					"key":         map[string]any{"type": "string"},
					"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"session":     map[string]any{"type": "string"},
					"ttl_seconds": map[string]any{"type": "integer"},
					"if_match":    map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "memory_supersede",
			Description: "Explicitly supersede a keyed live memory in a SideKar bank, optionally guarded by if_match.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank", "key", "kind", "content"},
				"properties": map[string]any{
					"bank":        map[string]any{"type": "string"},
					"key":         map[string]any{"type": "string"},
					"kind":        map[string]any{"type": "string", "enum": []string{"fact", "preference", "decision", "event", "note", "status", "context"}},
					"content":     map[string]any{"type": "string"},
					"if_match":    map[string]any{"type": "string"},
					"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"session":     map[string]any{"type": "string"},
					"ttl_seconds": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "memory_brief",
			Description: "Load a session brief for a SideKar bank: latest status, standing preferences, recent decisions/events, counts, and open locks.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank"},
				"properties": map[string]any{
					"bank":    map[string]any{"type": "string"},
					"session": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "memory_conflict_check",
			Description: "Check whether the live memory for a key matches an expected memory ID before writing.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank", "key"},
				"properties": map[string]any{
					"bank":        map[string]any{"type": "string"},
					"key":         map[string]any{"type": "string"},
					"expected_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "memory_checkpoint",
			Description: "Save, list, or restore named checkpoints on a SideKar memory bank.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"bank", "action"},
				"properties": map[string]any{
					"bank":          map[string]any{"type": "string"},
					"action":        map[string]any{"type": "string", "enum": []string{"save", "list", "restore"}},
					"name":          map[string]any{"type": "string"},
					"checkpoint_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "snapshot_get",
			Description: "Get the cached live status snapshot for a project, including TTL, freshness age, and stale flag.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "snapshot_set",
			Description: "Create or update a project status snapshot with open PR count, last green commit, live version, health, metadata, and TTL.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project":           map[string]any{"type": "string"},
					"open_prs":          map[string]any{"type": "integer"},
					"last_green_commit": map[string]any{"type": "string"},
					"live_version":      map[string]any{"type": "string"},
					"health":            map[string]any{"type": "string"},
					"metadata":          map[string]any{"type": "object"},
					"ttl_seconds":       map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "snapshot_list",
			Description: "List all cached project status snapshots owned by the authenticated user.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "snapshot_invalidate",
			Description: "Immediately mark a cached project status snapshot stale so the next refresh fetches fresh state.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"project"},
				"properties": map[string]any{
					"project": map[string]any{"type": "string"},
				},
			},
		},
	}
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonRPCError{Code: code, Message: msg},
	})
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

// mcpRPC serves the authenticated SideKar MCP JSON-RPC 2.0 endpoint.
func (s *Server) mcpRPC(w http.ResponseWriter, r *http.Request) {
	var req jsonRPCRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.incMCPCall("parse", "", "error")
		writeRPCError(w, nil, -32700, "parse error: invalid JSON")
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		s.incMCPCall(req.Method, "", "error")
		writeRPCError(w, req.ID, -32600, "invalid JSON-RPC 2.0 request")
		return
	}

	if len(req.ID) == 0 && strings.HasPrefix(req.Method, "notifications/") {
		s.incMCPCall(req.Method, "", "ok")
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		ver := s.Cfg.ReleaseVersion
		if ver == "" {
			ver = "dev"
		}
		s.incMCPCall("initialize", "", "ok")
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "cache-me-outside-sidekar",
				"version": ver,
			},
		})
	case "ping":
		s.incMCPCall("ping", "", "ok")
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		s.incMCPCall("tools/list", "", "ok")
		writeRPCResult(w, req.ID, map[string]any{
			"tools": sidekarMCPToolDefs(),
		})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			s.incMCPCall("tools/call", "", "error")
			writeRPCError(w, req.ID, -32602, "invalid tools/call params")
			return
		}
		if len(params.Arguments) == 0 {
			params.Arguments = json.RawMessage("{}")
		}
		res, err := s.callMCPTool(r.Context(), userFrom(r), params.Name, params.Arguments)
		if err != nil {
			s.incMCPCall("tools/call", params.Name, "error")
			writeRPCResult(w, req.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			})
			return
		}
		encoded, _ := json.Marshal(res)
		s.incMCPCall("tools/call", params.Name, "ok")
		writeRPCResult(w, req.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(encoded)}},
			"isError": false,
		})
	default:
		s.incMCPCall(req.Method, "", "error")
		writeRPCError(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

func (s *Server) callMCPTool(ctx context.Context, u *store.User, name string, rawArgs json.RawMessage) (any, error) {
	switch name {
	case "memory_recall":
		var args struct {
			Bank    string `json:"bank"`
			Query   string `json:"query"`
			Kind    string `json:"kind"`
			Tag     string `json:"tag"`
			Session string `json:"session"`
			Key     string `json:"key"`
			AsOf    int64  `json:"as_of"`
			History bool   `json:"history"`
			Limit   int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Bank == "" {
			return nil, errors.New("bank is required")
		}
		b, err := s.DB.Bank(ctx, u.ID, args.Bank)
		if err != nil {
			return nil, err
		}
		if args.Kind != "" && !store.MemoryKinds[args.Kind] {
			return nil, errors.New("invalid kind")
		}
		if args.Limit <= 0 || args.Limit > 200 {
			args.Limit = 20
		}
		ms, err := s.DB.Memories(ctx, b.ID, store.MemoryQuery{
			Kind:    args.Kind,
			Session: args.Session,
			Key:     args.Key,
			AsOf:    args.AsOf,
			History: args.History,
		})
		if err != nil {
			return nil, err
		}
		ms, err = s.openAllCtx(ctx, ms)
		if err != nil {
			return nil, err
		}
		if args.Tag != "" {
			kept := ms[:0]
			for _, m := range ms {
				if strings.Contains(","+m.Tags+",", ","+args.Tag+",") {
					kept = append(kept, m)
				}
			}
			ms = kept
		}
		return map[string]any{"bank": b.Name, "memories": rank(ms, args.Query, args.Limit)}, nil

	case "memory_write", "memory_supersede":
		var args struct {
			Bank       string   `json:"bank"`
			Kind       string   `json:"kind"`
			Content    string   `json:"content"`
			Key        string   `json:"key"`
			Tags       []string `json:"tags"`
			Session    string   `json:"session"`
			TTLSeconds int64    `json:"ttl_seconds"`
			IfMatch    string   `json:"if_match"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Bank == "" {
			return nil, errors.New("bank, kind, and content are required")
		}
		if name == "memory_supersede" && strings.TrimSpace(args.Key) == "" {
			return nil, errors.New("key is required for memory_supersede")
		}
		b, err := s.DB.Bank(ctx, u.ID, args.Bank)
		if err != nil {
			return nil, err
		}
		in := memoryIn{
			Kind:       args.Kind,
			Content:    args.Content,
			Key:        args.Key,
			Tags:       args.Tags,
			Session:    args.Session,
			TTLSeconds: args.TTLSeconds,
			IfMatch:    args.IfMatch,
		}
		m, bad := s.buildMemoryCtx(ctx, b.ID, in)
		if bad != "" {
			return nil, errors.New(bad)
		}
		res, err := s.DB.Remember(ctx, m, in.IfMatch)
		if err != nil {
			return nil, err
		}
		if c, err := s.openCtx(ctx, res.Memory.Content); err == nil {
			res.Memory.Content = c
		}
		return res, nil

	case "memory_brief":
		var args struct {
			Bank    string `json:"bank"`
			Session string `json:"session"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Bank == "" {
			return nil, errors.New("bank is required")
		}
		if args.Session != "" && !memSessRe.MatchString(args.Session) {
			return nil, errors.New("invalid session")
		}
		b, err := s.DB.Bank(ctx, u.ID, args.Bank)
		if err != nil {
			return nil, err
		}
		ms, err := s.DB.Memories(ctx, b.ID, store.MemoryQuery{})
		if err == nil {
			ms, err = s.openAllCtx(ctx, ms)
		}
		if err != nil {
			return nil, err
		}
		locks, _ := s.DB.Locks(ctx, b.ID)
		counts := map[string]int{}
		var status *store.Memory
		prefs, decs, events, ctxMems := []store.Memory{}, []store.Memory{}, []store.Memory{}, []store.Memory{}
		for i := range ms {
			m := ms[i]
			counts[m.Kind]++
			if args.Session != "" && m.Session != "" && m.Session != args.Session {
				continue
			}
			switch m.Kind {
			case "status":
				if status == nil {
					cp := m
					status = &cp
				}
			case "preference":
				prefs = append(prefs, m)
			case "decision":
				if len(decs) < 20 {
					decs = append(decs, m)
				}
			case "event":
				if len(events) < 20 {
					events = append(events, m)
				}
			case "context":
				if len(ctxMems) < 10 {
					ctxMems = append(ctxMems, m)
				}
			}
		}
		return map[string]any{
			"bank":        b.Name,
			"generated":   time.Now().Unix(),
			"counts":      counts,
			"status":      status,
			"preferences": prefs,
			"decisions":   decs,
			"events":      events,
			"context":     ctxMems,
			"locks":       locks,
		}, nil

	case "memory_conflict_check":
		var args struct {
			Bank       string `json:"bank"`
			Key        string `json:"key"`
			ExpectedID string `json:"expected_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Bank == "" || args.Key == "" {
			return nil, errors.New("bank and key are required")
		}
		b, err := s.DB.Bank(ctx, u.ID, args.Bank)
		if err != nil {
			return nil, err
		}
		ms, err := s.DB.Memories(ctx, b.ID, store.MemoryQuery{Key: args.Key, Limit: 5})
		if err != nil {
			return nil, err
		}
		ms, err = s.openAllCtx(ctx, ms)
		if err != nil {
			return nil, err
		}
		var live *store.Memory
		if len(ms) > 0 {
			live = &ms[0]
		}
		liveID := ""
		if live != nil {
			liveID = live.ID
		}
		conflict := args.ExpectedID != "" && liveID != args.ExpectedID
		return map[string]any{
			"bank":        b.Name,
			"key":         args.Key,
			"expected_id": args.ExpectedID,
			"live_id":     liveID,
			"conflict":    conflict,
			"live":        live,
		}, nil

	case "memory_checkpoint":
		var args struct {
			Bank         string `json:"bank"`
			Action       string `json:"action"`
			Name         string `json:"name"`
			CheckpointID string `json:"checkpoint_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || args.Bank == "" || args.Action == "" {
			return nil, errors.New("bank and action are required")
		}
		b, err := s.DB.Bank(ctx, u.ID, args.Bank)
		if err != nil {
			return nil, err
		}
		switch args.Action {
		case "save":
			if !memKeyRe.MatchString(args.Name) {
				return nil, errors.New("valid checkpoint name is required")
			}
			return s.DB.SaveCheckpoint(ctx, b.ID, args.Name)
		case "list":
			cs, err := s.DB.Checkpoints(ctx, b.ID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"bank": b.Name, "checkpoints": cs}, nil
		case "restore":
			if args.CheckpointID == "" {
				return nil, errors.New("checkpoint_id is required for restore")
			}
			restored, retired, err := s.DB.RestoreCheckpoint(ctx, b.ID, args.CheckpointID)
			if err != nil {
				return nil, err
			}
			return map[string]any{"bank": b.Name, "restored": restored, "retired": retired}, nil
		default:
			return nil, fmt.Errorf("unknown checkpoint action %q (use save, list, or restore)", args.Action)
		}

	case "snapshot_get":
		var args struct {
			Project string `json:"project"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || !validateSnapshotProject(args.Project) {
			return nil, errors.New("valid project is required")
		}
		snap, err := s.DB.GetProjectSnapshot(ctx, u.ID, args.Project)
		if errors.Is(err, store.ErrNotFound) {
			s.incSnapshotHit("miss")
			return nil, err
		}
		if err != nil {
			return nil, err
		}
		if snap.Stale {
			s.incSnapshotHit("stale")
		} else {
			s.incSnapshotHit("hit")
		}
		return snap, nil

	case "snapshot_set":
		var args struct {
			Project string `json:"project"`
			snapshotInput
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, errors.New("invalid snapshot arguments")
		}
		snap, bad := parseSnapshotInput(args.Project, args.snapshotInput)
		if bad != "" {
			return nil, errors.New(bad)
		}
		return s.DB.PutProjectSnapshot(ctx, u.ID, snap)

	case "snapshot_list":
		snaps, err := s.DB.ListProjectSnapshots(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		staleCount := 0
		for _, sn := range snaps {
			if sn.Stale {
				staleCount++
			}
		}
		return map[string]any{"snapshots": snaps, "count": len(snaps), "stale_count": staleCount}, nil

	case "snapshot_invalidate":
		var args struct {
			Project string `json:"project"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || !validateSnapshotProject(args.Project) {
			return nil, errors.New("valid project is required")
		}
		snap, err := s.DB.InvalidateProjectSnapshot(ctx, u.ID, args.Project)
		if err != nil {
			return nil, err
		}
		s.incSnapshotInvalidation("mcp", 1)
		return snap, nil

	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}
