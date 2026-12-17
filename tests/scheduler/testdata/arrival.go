// stdin is the employee terminal's bidirectional PTY master.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/adapters/channel"
)

func main() {
	var result struct {
		channel.Times
		Start                                 int64
		Request, Message, Conversation, Reply string
	}
	result.Request = os.Args[1]
	result.Start = time.Now().UnixNano()
	s := channel.Begin(result.Request)
	if _, err := os.Stdin.WriteString("发送\r"); err != nil {
		panic(err)
	}
	input := bufio.NewScanner(os.Stdin)
	var state string
	for input.Scan() {
		line := input.Text()
		if pos := strings.Index(line, "消息 "); pos >= 0 {
			if _, err := fmt.Sscanf(line[pos:], "消息 %q  会话 %q", &result.Message, &result.Conversation); err != nil {
				panic(err)
			}
		} else if strings.HasPrefix(line, "状态 ") {
			if _, err := fmt.Sscanf(line, "状态 %q", &state); err != nil {
				panic(err)
			}
		} else if strings.HasPrefix(line, "回复 ") {
			if _, err := fmt.Sscanf(line, "回复 %q", &result.Reply); err != nil {
				panic(err)
			}
			if state != "completed" || !s.Receive(result.Request, result.Message, result.Conversation, "reply", strings.TrimSpace(result.Reply) != "") {
				panic("no visible reply")
			}
			result.Times = s.Times()
			if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
				panic(err)
			}
			return
		}
	}
	panic("missing terminal receipt")
}
