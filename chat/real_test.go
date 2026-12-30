package chat

import (
	"os"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/llm"
)

// Prints a conversation with a real model, for you to judge:
// MODEL_URL=http://127.0.0.1:8081/v1 go test -v -count=1 -timeout 20m -run RealModel ./chat
func TestRealModel(t *testing.T) {
	url := os.Getenv("MODEL_URL")
	if url == "" {
		t.Skip("MODEL_URL is not set")
	}
	c := &Chat{Core: core.Core{
		Memory: &coretest.FakeMemory{},
		About:  os.Getenv("MODEL_ABOUT"),
		Model:  llm.Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: 2 * time.Minute},
	}}
	for _, text := range []string{
		"hey",
		"how's it going?",
		"which model are you?",
		"what is the official name of the model that you are using right now?",
		"can i chat with you?",
		"My name is Ani and I have a cat called Miso.",
		"What is my cat called?",
		"Remember that the spare key is under the blue flowerpot",
		"Remember the car inspection is on 14 March",
		"where is the spare key?",
		"when is the car inspection?",
		"what is my shoe size?",
		"give me two ideas for a rainy evening",
		"make the first one shorter",
		"remind me tomorrow at 9 to call mom",
		"who won the football match yesterday?",
		"what day is it today?",
		"/new",
		"What is my cat called?",
	} {
		start := time.Now()
		got, err := c.Reply(t.Context(), Message{Text: text, At: start})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%5.1fs\n> %s\n%s\n", time.Since(start).Seconds(), text, got)
	}
}
