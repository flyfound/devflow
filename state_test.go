package main

import "testing"

// V1.7.6 回归：账不混轮次——build 重跑前旧账归档，报告合计只算本轮
func TestArchiveLedger(t *testing.T) {
	s := &State{}
	recordCall(s, "impl", 1, ChatResult{PromptTokens: 100, CompletionTokens: 50})
	recordCall(s, "tests", 1, ChatResult{PromptTokens: 200, CompletionTokens: 80})
	archiveLedger(s)
	if s.HistoryCalls != 2 || len(s.Calls) != 0 {
		t.Fatalf("归档后 HistoryCalls=2/Calls 空, got %d/%d", s.HistoryCalls, len(s.Calls))
	}
	recordCall(s, "impl", 1, ChatResult{PromptTokens: 10, CompletionTokens: 5})
	archiveLedger(s)
	if s.HistoryCalls != 3 {
		t.Fatalf("二次归档应累加到 3, got %d", s.HistoryCalls)
	}
}
