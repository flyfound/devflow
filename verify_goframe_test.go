package main

// verify_goframe_test.go —— V1.7 GoFrame 验证层端到端测试
// 夹具：testdata/gfmini（标准 gf v2 布局 + race 安全测试模式，沙箱实测全绿）
// 覆盖：gf 项目识别 → GOPROXY 自动配置 → go.sum 缺失自动 tidy → build/vet → go test -race -cover

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// copyFixture 复制夹具目录到目标（不复制 go.sum，故意触发 tidy 路径）
func copyFixture(t *testing.T, src, dst string) {
	err := filepath.Walk(src, func(p string, info os.FileInfo, werr error) error {
		if werr != nil || info.IsDir() {
			return werr
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "go.sum" {
			return nil
		}
		target := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatalf("复制夹具失败: %v", err)
	}
}

func TestGoFrameVerifyPipeline(t *testing.T) {
	if _, err := os.Stat(filepath.Join("testdata", "gfmini", "go.mod")); err != nil {
		t.Skipf("夹具缺失: %v", err)
	}
	dst := t.TempDir()
	copyFixture(t, filepath.Join("testdata", "gfmini"), dst)

	if !goFrameSniff(dst) {
		t.Fatalf("gf 项目应被识别")
	}
	if goFrameSniff(t.TempDir()) {
		t.Fatalf("stdlib 项目不应误判为 gf")
	}

	res := RunBuildVet(dst)
	if !res.Passed {
		t.Fatalf("gf 项目 build/vet 应通过（含自动 tidy）: %s", res.Output)
	}
	tr := RunTests(dst, true)
	if !tr.Passed {
		t.Fatalf("gf 项目 go test 应通过: %s", tr.Output)
	}
	if tr.RaceUsed {
		t.Logf("race 检测真实启用（gcc 可用）")
	}
	if tr.Coverage == "" {
		t.Fatalf("覆盖率缺失: %s", tr.Output)
	}
}
