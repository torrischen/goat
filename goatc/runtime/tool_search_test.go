package runtime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/message"
	"github.com/torrischen/goat/goatc/config"
	"github.com/torrischen/goat/llm"
	"github.com/torrischen/goat/llm/llmtest"
	"github.com/torrischen/goat/streaming"
)

func TestToolSearchDiscoversProviderSchemasAndExecutesMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server := startTestMCPServer(t, "mcp_lookup")
	addr, _, _ := startTestPluginServer(t, "grpc_lookup", nil)
	cfg := &config.Config{
		Agent: config.Agent{ModelMaxTokensK: 128, ToolSearch: config.ToolSearchConfig{Enabled: true}},
		Tools: []config.Tool{
			{Provider: config.ToolProviderBuiltin, Name: config.BuiltinTerminal},
			{Provider: config.ToolProviderMCP, Transport: config.MCPTransportStreamableHTTP, URL: server.URL},
			{Provider: config.ToolProviderGRPC, Address: addr},
		},
	}
	model := &llmtest.Mock{StreamFunc: func(call int, _ []*message.Message, cfg llm.Config) (llm.StreamReader, error) {
		var names []string
		for _, def := range cfg.Tools {
			names = append(names, def.Name)
		}
		want := []string{"search_tools", "shell_command"}
		if call == 1 || call == 2 {
			want = append(want, "grpc_lookup", "mcp_lookup")
		}
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Errorf("call %d: tools = %v, want %v", call, names, want)
		}
		response := message.AssistantTextMessage("done")
		switch call {
		case 0:
			response = llmtest.ToolCallMessage("search", "search_tools", `{"query":"lookup"}`)
		case 1:
			response = llmtest.ToolCallMessage("lookup", "mcp_lookup", `{}`)
		}
		return llmtest.NewStreamReader([]*message.Message{response}), nil
	}}
	_, agent, err := newAgent(ctx, model, cfg)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := loadToolProviders(ctx, agent, cfg, emptyFS{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeResources(resources)
	var uid common.ContextUID
	var executed bool
	for range 2 {
		sig, stream, err := agent.Do(ctx, &common.AgentDoArgs{ContextUID: uid, UserInput: common.AgentUserInput{Text: "look up"}})
		if err != nil {
			t.Fatal(err)
		}
		uid = sig.ContextUID
		for {
			event, err := stream.ReadWithContext(ctx)
			if errors.Is(err, streaming.ErrStreamClosed) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			switch e := event.(type) {
			case common.ToolCallCompletedEvent:
				if e.Name == "mcp_lookup" && strings.Contains(e.Result, "ok") {
					executed = true
				}
			case common.ToolCallFailedEvent, common.TurnFailedEvent:
				t.Fatalf("failed: %+v", e)
			}
		}
	}
	if !executed || len(model.StreamInputs()) != 4 {
		t.Fatalf("executed=%v, calls=%d", executed, len(model.StreamInputs()))
	}
}
