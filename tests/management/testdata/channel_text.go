package httpapi

import (
	"log"

	"github.com/hansonyu183/oit-go/internal/firstsend"
)

func (run *channelRun) scenario() {
	cold := firstsend.Request{ClientRequestID: "one", Entry: "chat", Text: "首轮 cold-marker"}
	first := run.send(cold, "probe status wake probe deliver read")
	hot := firstsend.Request{ClientRequestID: "two", Entry: "business", Text: "续聊 hot-marker", ConversationID: first.ConversationID}
	second := run.send(hot, "probe deliver read")
	if first.State != "completed" || first.Reply != "recorded" || second.State != "completed" || second.Reply != "continued" {
		log.Fatal("unexpected initial replies")
	}
	cold.Entry = "business"
	hot.Entry = "chat"
	if run.send(cold, "probe read") != first || run.send(hot, "probe read") != second || run.host.Calls != 2 {
		log.Fatal("retry changed receipt or executed again")
	}
}
