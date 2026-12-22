package react

import (
	"context"
	"strings"
	"testing"

	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/message"
	"github.com/torrischen/goat/llm/llmtest"
	"github.com/torrischen/goat/streaming"
)

func TestOnTurnCompleteFinalAnswer(t *testing.T) {
	for _, mode := range []string{"direct", "max-step"} {
		t.Run(mode, func(t *testing.T) {
			responses := [][]*message.Message{{message.AssistantTextMessage("final answer")}}
			if mode == "max-step" {
				call := &message.Message{Role: message.RoleAssistant, Blocks: []*message.ContentBlock{{
					Kind: message.BlockToolCall, ToolCall: &message.ToolCall{CallID: "1", Name: "missing", Arguments: "{}"},
				}}}
				responses = append([][]*message.Message{{call}}, responses...)
			}
			agent := NewAgent(&llmtest.Mock{StreamResponses: responses}, 128, nil)
			var got string
			agent.SetCallbacks(&AgentCallbacks{OnTurnComplete: func(_ context.Context, args *CallbackTurnCompleteArgs) error {
				got = args.FinalAnswer
				return nil
			}})
			_, events, err := agent.Do(t.Context(), &common.AgentDoArgs{
				UserInput: common.AgentUserInput{Text: "question"}, MaxStep: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			for {
				event, err := events.Read()
				if err == streaming.ErrStreamClosed {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if failure, ok := event.(common.TurnFailedEvent); ok {
					t.Fatal(failure.Error)
				}
			}
			if got != "final answer" {
				t.Fatalf("FinalAnswer = %q, want final answer", got)
			}
		})
	}
}

func TestGenerateFinalAnswerUsesSystemRequirementsWithoutRepeatingThem(t *testing.T) {
	model := &llmtest.Mock{
		StreamResponses: [][]*message.Message{{message.AssistantTextMessage("done")}},
	}
	agent := &Agent{llmClient: model}
	events := streaming.NewStream[common.AgentEvent](4)
	defer events.Close()

	_, _, err := agent.generateFinalAnswer(
		common.NewAgentContext(context.Background()),
		[]*message.Message{
			message.SystemMessage("## Special Requirements\n- Keep answers concise."),
			message.UserMessage("question"),
		},
		events,
	)
	if err != nil {
		t.Fatalf("generateFinalAnswer() error = %v", err)
	}

	inputs := model.StreamInputs()
	if len(inputs) != 1 {
		t.Fatalf("stream calls = %d, want 1", len(inputs))
	}
	finalMessages := inputs[0]
	if len(finalMessages) != 3 {
		t.Fatalf("final message count = %d, want 3", len(finalMessages))
	}
	if got := finalMessages[len(finalMessages)-1].Text(); got != "Please provide a final answer to the user's question based on the conversation history." {
		t.Fatalf("final prompt = %q", got)
	}
	allText := ""
	for _, msg := range finalMessages {
		allText += msg.Text() + "\n"
	}
	if got := strings.Count(allText, "Keep answers concise."); got != 1 {
		t.Fatalf("special requirement occurrences = %d, want 1", got)
	}
}
