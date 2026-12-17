package endpoint

// HistoryHit projects only the locators returned by Freehand HistoryIndex.Search.
// A hit is not a grant to read or reuse the original turn.
type HistoryHit struct {
	MessageID    string `json:"messageId"`
	Conversation string `json:"conversationId"`
	Turn         int64  `json:"turn"`
}
