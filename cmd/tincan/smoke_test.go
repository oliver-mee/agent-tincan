package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mvanhorn/agent-tincan/internal/envelope"
	"github.com/mvanhorn/agent-tincan/internal/relay"
	"github.com/mvanhorn/agent-tincan/internal/testrelay"
	"github.com/mvanhorn/agent-tincan/internal/wake"
)

// TestBuiltBinarySmoke builds the release binary and drives it as a teammate
// would, as a separate process against an in-process relay: join, ask, inbox
// and an MCP initialize. It is the acceptance check for the Windows client,
// where no real machine runs it, and it needs no skip on any platform.
func TestBuiltBinarySmoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	exe := filepath.Join(t.TempDir(), "tincan")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	build := exec.CommandContext(ctx, "go", "build", "-o", exe, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	m := testrelay.New(t, relay.Config{})
	home := t.TempDir()
	env := append(os.Environ(),
		"TINCAN_CONFIG="+filepath.Join(home, "client.json"),
		"TINCAN_RELAY=", "TINCAN_PROXY=",
		"HOME="+home, "USERPROFILE="+home, "AppData="+home, "LOCALAPPDATA="+home,
		"XDG_CONFIG_HOME="+home,
	)
	tincan := func(args ...string) string {
		t.Helper()
		c := exec.CommandContext(ctx, exe, args...)
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("tincan %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}

	// join: the machine has its own tailnet address, as a real one does.
	out := tincan("join", m.Invite(t, "winbot"), "--relay", m.URL("stranger"))
	if !strings.Contains(out, `Joined as "winbot"`) {
		t.Fatalf("join: %s", out)
	}

	// ask: muse answers in-process while tincan waits for the reply.
	muse := m.Client(t, "muse")
	answered := make(chan error, 1)
	go func() {
		in, err := muse.Poll(ctx, 20*time.Second)
		if err == nil && len(in.Requests) == 0 {
			in, err = muse.Poll(ctx, 20*time.Second)
		}
		if err != nil {
			answered <- err
			return
		}
		for _, q := range in.Requests {
			_, err = muse.Reply(ctx, q.ID, "pong from muse", envelope.StatusAnswered)
		}
		answered <- err
	}()
	if out := tincan("ask", "muse", "ping"); !strings.Contains(out, "pong from muse") {
		t.Fatalf("ask: %s", out)
	}
	if err := <-answered; err != nil {
		t.Fatal(err)
	}

	// inbox: a teammate's request reaches the exe.
	if _, err := muse.Send(ctx, "winbot", "please check the build", envelope.KindAsk, "", false); err != nil {
		t.Fatal(err)
	}
	if out := tincan("inbox", "--wait", "5s"); !strings.Contains(out, "please check the build") {
		t.Fatalf("inbox: %s", out)
	}

	// mcp: initialize over stdio, as an agent's app starts it.
	mcp := exec.CommandContext(ctx, exe, "mcp")
	mcp.Env = env
	stdin, err := mcp.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := mcp.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	mcp.Stderr = &stderr
	if err := mcp.Start(); err != nil {
		t.Fatal(err)
	}
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"1"}}}`
	if _, err := io.WriteString(stdin, initialize+"\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadBytes('\n')
	if err != nil {
		t.Fatalf("mcp initialize: %v\n%s", err, stderr.String())
	}
	var reply struct {
		ID     int `json:"id"`
		Result struct {
			Instructions string `json:"instructions"`
			ServerInfo   struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatalf("mcp reply %q: %v", line, err)
	}
	if reply.ID != 1 || reply.Result.ServerInfo.Name == "" {
		t.Fatalf("mcp reply: %s", line)
	}
	if !strings.Contains(reply.Result.Instructions, "first at the start of a turn") {
		t.Fatal("default MCP initialize lost the first-turn inbox instruction")
	}
	// An app closing the pipe is how tincan mcp stops.
	stdin.Close()
	if err := mcp.Wait(); err != nil {
		t.Fatalf("mcp exit: %v\n%s", err, stderr.String())
	}
	t.Run("OrcaHomeWebhook", func(t *testing.T) {
		testOrcaHomeWebhook(t, exe, env, m)
	})
}

func testOrcaHomeWebhook(t *testing.T, exe string, env []string, m *testrelay.Mesh) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	refuse := func() {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "mcp", "--orca-home-webhook")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "requires the joined Orca bot profile with relay wake set to webhook") {
			t.Fatalf("unverified webhook mode: %v (%s)", err, out)
		}
	}
	refuse()
	if err := m.Client(t, "admin").SetKind(ctx, "winbot", "orca"); err != nil {
		t.Fatal(err)
	}
	refuse()
	wakes := make(chan string, 8)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var notice struct{ Message string }
		if err := json.NewDecoder(r.Body).Decode(&notice); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wakes <- notice.Message
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()
	waker := wake.New(wake.Config{"winbot": {Method: wake.Webhook, URL: hook.URL}}, m.Store, wake.Options{
		Debounce: time.Millisecond, ReplyGrace: time.Millisecond,
		WakeGrace: -1, ReplyRetries: []time.Duration{},
		Queued: m.Server.QueuedCount, UnseenReplies: m.Server.UnseenReplies,
	})
	defer waker.Stop()
	m.Server.SetEvents(waker)
	m.Server.SetWakeNamer(waker)
	onWake := func(want string) {
		t.Helper()
		select {
		case got := <-wakes:
			if !strings.Contains(got, want) {
				t.Fatalf("wake = %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("no webhook for %s", want)
		}
	}
	open := func() *mcp.ClientSession {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "mcp", "--orca-home-webhook")
		cmd.Env = env
		cmd.Stderr = os.Stderr
		session, err := mcp.NewClient(&mcp.Implementation{Name: "orca-test"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { session.Close() })
		if got := session.InitializeResult().Instructions; !strings.Contains(got, "ordinary turns") || strings.Contains(got, "first at the start of a turn") {
			t.Fatalf("wrong inbox policy in MCP initialize: %q", got)
		}
		return session
	}
	session := open()
	call := func(tool string, args map[string]any, want, absent string) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		var text strings.Builder
		for _, block := range res.Content {
			if part, ok := block.(*mcp.TextContent); ok {
				text.WriteString(part.Text)
			}
		}
		if got := text.String(); res.IsError || !strings.Contains(got, want) || (absent != "" && strings.Contains(got, absent)) {
			t.Fatalf("%s = %q, want %q, exclude %q", tool, got, want, absent)
		}
	}
	muse := m.Client(t, "muse")
	incoming, err := muse.Ask(ctx, "winbot", "fixture incoming", "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	onWake("1 request")
	call("check_inbox", nil, "fixture incoming", "")
	call("check_inbox", nil, "No requests waiting", "fixture incoming")
	call("reply", map[string]any{"request_id": incoming.Request.ID, "message": "fixture settled", "final": true}, "", "")
	call("check_inbox", nil, "No requests waiting", "fixture incoming")

	call("ask", map[string]any{"to": "instinct", "message": "fixture outbound", "wait_seconds": 1}, "No reply yet from instinct", "")
	peer := m.Client(t, "instinct")
	inbox, err := peer.Poll(ctx, 0)
	if err != nil || len(inbox.Requests) != 1 {
		t.Fatalf("instinct inbox: %+v (%v)", inbox, err)
	}
	id := inbox.Requests[0].ID
	if _, err := peer.Claim(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Reply(ctx, id, "fixture question", envelope.StatusNeedsInput); err != nil {
		t.Fatal(err)
	}
	onWake("1 reply") // Drop this wake while the MCP process is stopped.
	session = open()
	call("check_inbox", nil, "fixture question", "") // Explicit missed-wake recovery.
	call("check_inbox", nil, "No requests waiting", "fixture question")
	call("answer", map[string]any{"request_id": id, "message": "fixture clarification"}, "", "")
	inbox, err = peer.Poll(ctx, 0)
	if err != nil || len(inbox.Requests) != 1 || inbox.Requests[0].ID != id {
		t.Fatalf("instinct resumed inbox: %+v (%v)", inbox, err)
	}
	if _, err := peer.Claim(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Reply(ctx, id, "fixture completion", envelope.StatusAnswered); err != nil {
		t.Fatal(err)
	}
	onWake("1 reply")
	call("check_inbox", nil, "fixture completion", "needs more information")
	call("check_inbox", nil, "No requests waiting", "fixture completion")
}
