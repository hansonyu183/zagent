package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPurchaseLostReplyKeepsOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execution")
	host, broker := net.Pipe()
	defer broker.Close()
	const key = "aa:original"
	done := make(chan string, 1)
	go func() { done <- (&purchaseOffer{conn: host, path: path}).submit("worker", browserLogin{}) }()
	in := json.NewDecoder(broker)
	if in.Decode(new(aaOriginal)) != nil || json.NewEncoder(broker).Encode(reply{State: "execution", Result: key}) != nil {
		t.Fatal("begin")
	}
	var ack string
	if in.Decode(&ack) != nil || ack != key {
		t.Fatal("execution acknowledgement")
	}
	broker.Close()
	if <-done != "unresolved" {
		t.Fatal("lost result")
	}
	retry, peer := net.Pipe()
	defer peer.Close()
	go func() { done <- (&purchaseOffer{conn: retry, path: path}).submit("worker", browserLogin{}) }()
	if json.NewDecoder(peer).Decode(new(aaOriginal)) == nil || <-done != "unresolved" {
		t.Fatal("resubmitted original")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != key {
		t.Fatal("lost execution key")
	}
}
