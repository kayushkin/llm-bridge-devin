package main

// A fake `devin` for tests: the test binary re-runs itself with
// FAKE_DEVIN_BEHAVIOR set and answers `models list` and `acp` the way devin
// 3000.17 does, closely enough to exercise the wrapper without a model call:
// the session's "model" option offers one entry per family, and the effort is
// the separate "thought_level" option, reset to the model's default when the
// model changes.
//
// Behaviors:
//   normal  — a prompt gets a thought, a tool call, its result, text, and
//             end_turn with usage
//   hang    — a prompt is never answered and session/cancel is ignored
//   die     — the process exits when a prompt arrives
// FAKE_DEVIN_LOG, when set, receives every method the fake was sent.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestMain(m *testing.M) {
	if behavior := os.Getenv("FAKE_DEVIN_BEHAVIOR"); behavior != "" {
		runFakeDevin(behavior, os.Args[1:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const fakeCatalog = `{"families":[
 {"family_uid":"claude-opus-5-5","slug":"claude-opus-5-5","variants":[{"model_uid":"claude-opus-5-5-medium"},{"model_uid":"claude-opus-5-5-high"},{"model_uid":"claude-opus-5-5-high-fast"}]},
 {"family_uid":"swe-2-flash","slug":"swe-2-flash","variants":[{"model_uid":"swe-2-flash-medium","cost_tier":"Free"}]},
 {"family_uid":"claude-opus-4.7","slug":"claude-opus-4.7","variants":[{"model_uid":"claude-opus-4-7-medium"},{"model_uid":"claude-opus-4-7-high"}]},
 {"family_uid":"claude-sonnet-5-5","slug":"claude-sonnet-5.5","variants":[{"model_uid":"claude-sonnet-5-5-medium"}]}
]}`

// fakeModelOptions is the session's "model" option: one entry per family the
// account may use (not claude-sonnet-5-5), and fakeThoughtLevels the efforts
// each runs at.
var fakeModelOptions = []string{"swe-2-flash-medium", "claude-opus-5-5-medium", "claude-opus-4-7-medium"}

var fakeThoughtLevels = map[string][]string{
	"swe-2-flash-medium":     {"medium"},
	"claude-opus-5-5-medium": {"low", "medium", "high", "max"},
	"claude-opus-4-7-medium": {"low", "medium", "high"},
}

func runFakeDevin(behavior string, args []string) {
	for i, arg := range args {
		if arg == "models" {
			fmt.Println(fakeCatalog)
			return
		}
		if arg == "acp" {
			_ = i
			fakeACP(behavior)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "fake devin: unhandled args %v\n", args)
	os.Exit(2)
}

func fakeACP(behavior string) {
	var logFile *os.File
	if path := os.Getenv("FAKE_DEVIN_LOG"); path != "" {
		logFile, _ = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	}
	var writeMutex sync.Mutex
	write := func(v any) {
		writeMutex.Lock()
		defer writeMutex.Unlock()
		line, _ := json.Marshal(v)
		os.Stdout.Write(append(line, '\n'))
	}
	update := func(sessionID string, update map[string]any) {
		write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sessionID, "update": update}})
	}
	choices := func(values []string) []map[string]any {
		out := []map[string]any{}
		for _, value := range values {
			out = append(out, map[string]any{"value": value})
		}
		return out
	}
	model, level := "swe-2-flash-medium", "medium"
	configOptions := func() []map[string]any {
		return []map[string]any{
			{"id": "model", "category": "model", "type": "select", "currentValue": model, "options": choices(fakeModelOptions)},
			{"id": "thought_level", "category": "thought_level", "type": "select", "currentValue": level, "options": choices(fakeThoughtLevels[model])},
		}
	}
	invalid := func(id json.RawMessage, why string) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32602, "message": "Invalid params", "data": why}})
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		var frame struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &frame) != nil {
			continue
		}
		if logFile != nil && frame.Method != "" {
			fmt.Fprintln(logFile, frame.Method)
		}
		reply := func(result any) {
			write(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": result})
		}
		var params struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     string `json:"value"`
		}
		_ = json.Unmarshal(frame.Params, &params)
		switch frame.Method {
		case "initialize":
			reply(map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}, "agentInfo": map[string]any{"name": "fake", "title": "Fake Devin", "version": "0"}})
		case "session/new":
			reply(map[string]any{"sessionId": "fake-session", "configOptions": configOptions()})
			update("fake-session", map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{{"name": "compact"}}})
		case "session/load":
			update(params.SessionID, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "old prompt"}})
			reply(map[string]any{"configOptions": configOptions()})
		case "session/set_mode":
			reply(map[string]any{})
		case "session/set_config_option":
			switch {
			case params.ConfigID == "model" && fakeThoughtLevels[params.Value] != nil:
				model, level = params.Value, "medium"
			case params.ConfigID == "thought_level" && slices.Contains(fakeThoughtLevels[model], params.Value):
				level = params.Value
			default:
				invalid(frame.ID, fmt.Sprintf("Invalid value '%s' for config option '%s'", params.Value, params.ConfigID))
				continue
			}
			reply(map[string]any{"configOptions": configOptions()})
		case "session/delete":
			reply(map[string]any{})
		case "session/cancel":
			// hang ignores it; normal has nothing running.
		case "session/prompt":
			switch behavior {
			case "hang":
				continue
			case "die":
				os.Exit(3)
			}
			sid := params.SessionID
			update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "thinking"}})
			update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000, "_meta": map[string]any{"cognition.ai/inputTokens": 90, "cognition.ai/outputTokens": 10}})
			update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 100, "size": 1000, "_meta": map[string]any{"cognition.ai/inputTokens": 90, "cognition.ai/outputTokens": 10, "cognition.ai/subagent_context": map[string]any{"parentAgentId": "root"}}})
			update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_1", "kind": "execute", "title": "Ran ls", "rawInput": map[string]any{"command": "ls"}, "_meta": map[string]any{"cognition.ai/inferenceToolName": "exec"}})
			update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "status": "completed", "content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "a.txt"}}}})
			update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 110, "size": 1000, "_meta": map[string]any{"cognition.ai/inputTokens": 100, "cognition.ai/outputTokens": 20}})
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "done: "}})
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "a.txt"}})
			write(map[string]any{"jsonrpc": "2.0", "method": "_cognition.ai/agent_stopped", "params": map[string]any{"cause": "complete", "sessionId": sid, "stats": map[string]any{"modelLabel": "SWE-2 Flash", "acuCost": 0.25}}})
			reply(map[string]any{"stopReason": "end_turn", "usage": map[string]any{"totalTokens": 120, "inputTokens": 100, "outputTokens": 20, "cachedReadTokens": 40, "cachedWriteTokens": 25}})
		default:
			if len(frame.ID) > 0 && frame.Method != "" {
				write(map[string]any{"jsonrpc": "2.0", "id": frame.ID, "error": map[string]any{"code": -32601, "message": "unknown"}})
			}
		}
	}
}

// fakeDevinConfig points a Config at the test binary acting as devin.
func fakeDevinConfig(t *testing.T, behavior string) (Config, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "devin")
	logPath := filepath.Join(dir, "methods.log")
	script := fmt.Sprintf("#!/bin/sh\nFAKE_DEVIN_BEHAVIOR=%s FAKE_DEVIN_LOG=%s exec %q \"$@\"\n", behavior, logPath, self)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Config{DevinPath: wrapper, UserConfigPath: filepath.Join(dir, "no-user-config.json")}, logPath
}
