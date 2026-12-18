package firstsend

import "testing"

func TestPrepared(t *testing.T) {
	for _, q := range []string{`{"messageId":"m","conversationId":"c","entry":"chat","text":"hi","agent":"other"}`, `{"messageId":"m","conversationId":"c","entry":"chat","text":"hi","text":"bye"}`} {
		if _, err := prepared([]byte(q)); err == nil {
			t.Fatal("invalid payload accepted")
		}
	}
	if _, err := prepared([]byte(`{"messageId":"m","conversationId":"c","entry":"chat","text":"hi"}`)); err != nil {
		t.Fatal(err)
	}
}
