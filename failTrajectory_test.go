package main

import (
	"strings"
	"testing"
)

func TestFailTrajectory(t *testing.T) {
	hist := map[string]int{}
	out1 := "--- FAIL: TestAdd\n--- FAIL: TestMerge\nok  gfproj/internal"
	got := failTrajectory(hist, out1)
	if !strings.Contains(got, "TestAdd") || !strings.Contains(got, "TestMerge") {
		t.Fatalf("第1轮应列出失败测试: %s", got)
	}
	if strings.Contains(got, "升级区") {
		t.Fatalf("第1轮不应出现升级区: %s", got)
	}
	out2 := "--- FAIL: TestAdd\nok  gfproj/internal"
	got = failTrajectory(hist, out2)
	if !strings.Contains(got, "升级区") || !strings.Contains(got, "TestAdd（已连续失败2轮）") {
		t.Fatalf("第2轮应升级 TestAdd: %s", got)
	}
	if !strings.Contains(got, "禁止重写") {
		t.Fatalf("应含修复范围约束: %s", got)
	}
	got = failTrajectory(map[string]int{}, "全部通过，没有 FAIL")
	if got != "" {
		t.Fatalf("无失败应返回空: %q", got)
	}
}

// V1.7.4 回归：购物车本地轮实测失败现场——实现把超限错误统一编成 42900（操典仅定义其为限流码），
// 5 处失败实为 2 个实现侧根因；修复机制必须点破，而不是等模型自己对着规格悟。
func TestCodeConflictSignalCartScene(t *testing.T) {
	scene := "--- FAIL: TestConcurrentAddQuantityCeiling (0.00s)\n" +
		"    Concurrency_test.go:77: unexpected code: 42900\n" +
		"    Concurrency_test.go:87: want 11 overflows, got 10\n" +
		"--- FAIL: TestContract_ContentTypeRequired (0.00s)\n" +
		"    Contract_test.go:29: want 400/40001, got 400/40002\n" +
		"--- FAIL: TestAddItem_MaxSKUReached (0.00s)\n" +
		"    ItemsHandlers_test.go:93: seed add SKU20 failed: 42900\n" +
		"--- FAIL: TestAddItem_ExistingSKUAtMaxCapacity (0.00s)\n" +
		"    ItemsHandlers_test.go:120: want 200/0, got 429/42900\n" +
		"--- FAIL: TestMerge_OverflowSKUs (0.00s)\n" +
		"    Merge_test.go:109: seed user add USKU20 failed: 42900\n" +
		"FAIL"
	s := codeConflictSignal(scene)
	if !strings.Contains(s, "42900") || !strings.Contains(s, "修实现") {
		t.Fatalf("实战现场必须检出 42900 实现缺陷信号: %s", s)
	}
	if strings.Contains(s, "40002") {
		t.Fatalf("仅出现1次的 40002 不应入信号: %s", s)
	}
}

func TestCodeConflictSignalQuiet(t *testing.T) {
	// 零星 got 码（各出现1次）不该触发，避免提示词被噪声污染
	quiet := "--- FAIL: A\n    a_test.go:1: want 200/0, got 500/50000\n" +
		"--- FAIL: B\n    b_test.go:1: want 200/0, got 404/40402\n"
	if s := codeConflictSignal(quiet); s != "" {
		t.Fatalf("零星码不应触发信号: %s", s)
	}
	if s := codeConflictSignal("全部通过\n"); s != "" {
		t.Fatalf("通过输出不应触发信号: %s", s)
	}
}

// V1.7.4 回归（本次翻车的直接根因）：failTrajectory 曾被门控在覆盖缺口非空之下——
// A 覆盖完整时升级区消失，模型永远收不到"强制修实现"指令 → 实现错却一直修测试。
func TestTestFailureFeedbackWiring(t *testing.T) {
	hist := map[string]int{"TestStuck": 2}
	// 覆盖缺口为空（A 覆盖完整）时，升级区也必须注入
	out := testFailureFeedback("--- FAIL: TestStuck\n", nil, hist)
	if !strings.Contains(out, "【升级区】") || !strings.Contains(out, "TestStuck（已连续失败3轮）") { // hist=2 先前轮 + 本轮 FAIL = 第3轮
		t.Fatalf("覆盖缺口为空时升级区必须无条件注入: %s", out)
	}
	// 缺口 + 轨迹 + 确定性信号三者可共存
	out2 := testFailureFeedback("want 200/0, got 429/42900\nwant 200/0, got 429/42900\nwant 200/0, got 429/42900\n", []string{"A99"}, hist)
	if !strings.Contains(out2, "验收标准覆盖缺口") || !strings.Contains(out2, "【升级区】") || !strings.Contains(out2, "确定性信号") {
		t.Fatalf("缺口/轨迹/信号应同时存在: %s", out2)
	}
}
