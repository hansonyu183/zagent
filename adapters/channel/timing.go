package channel

import "time"

// Submission belongs to one employee client request. Keep it across retries
// and serialize events on the receiving client. Never send it to management.
type Submission struct {
	start                          time.Time
	request, message, conversation string
	times                          Times
}

// Times contains only first arrivals since submission. Zero means missing.
type Times struct {
	Accepted, FirstReply, Progress, Completed time.Duration
}

// Begin runs before the first send, including any local queue or cold start.
func Begin(request string) *Submission {
	return &Submission{start: time.Now(), request: request}
}

// Receive observes a verified receipt on the client after transport. Pass
// empty state for a pending mapping. "reply" denotes a visible model text
// block, separate from Dispatch states. Content excludes status labels.
func (s *Submission) Receive(request, message, conversation, state string, hasContent bool) bool {
	if request == "" || request != s.request || message == "" || conversation == "" {
		return false
	}
	if s.message == "" {
		s.message, s.conversation = message, conversation
	}
	if s.message != message || s.conversation != conversation {
		return false
	}
	var dst *time.Duration
	switch state {
	case "accepted":
		dst = &s.times.Accepted
	case "running":
		dst = &s.times.Progress
	case "reply":
		dst = &s.times.FirstReply
	case "completed":
		dst = &s.times.Completed
	default:
		return false
	}
	if *dst != 0 || (state != "accepted" && !hasContent) {
		return false
	}
	*dst = time.Since(s.start)
	return true
}

func (s *Submission) Times() Times { return s.times }
