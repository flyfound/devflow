package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCalcNextStage(t *testing.T) {
	mk := func(js string) string {
		d := t.TempDir()
		_ = os.WriteFile(filepath.Join(d, "state.json"), []byte(js), 0o644)
		return d
	}
	cases := []struct {
		name string
		js   string
		want string
	}{
		{"全新项目", `{"stage":"init"}`, "design"},
		{"design 未完", `{"stage":"design"}`, "design"},
		{"demo02现状:基线冻结build未绿", `{"stage":"build","frozen_baseline":"01-设计/规格+冻结基线.md","build":{"green":false,"impl_rounds":3,"test_rounds":3}}`, "build"},
		{"build绿→audit", `{"stage":"verified","frozen_baseline":"x","build":{"green":true}}`, "audit"},
		{"audit过→mutate", `{"stage":"audited","frozen_baseline":"x","build":{"green":true},"audit_verdict":"pass"}`, "mutate"},
		{"mutate过→report", `{"stage":"audited","frozen_baseline":"x","build":{"green":true},"audit_verdict":"pass","mutate":{"total":8,"killed":8}}`, "report"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := calcNextStage(mk(tc.js))
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if got != tc.want {
				t.Fatalf("want %s got %s", tc.want, got)
			}
		})
	}
}
