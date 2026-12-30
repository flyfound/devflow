package main

// serve_rar_test.go —— r26：工作台上传 rar 解压回归测试
// 样本来源：github.com/ssokolow/rar-test-files（CC0，WinRAR 生成，rar3/rar5 各一）

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnrarInto(t *testing.T) {
	for _, tc := range []struct {
		name string
		file string
	}{
		{"rar5", "testdata/testfile.rar5.rar"},
		{"rar3", "testdata/testfile.rar3.rar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := t.TempDir()
			f, err := os.Open(tc.file)
			if err != nil {
				t.Fatalf("打开样本失败: %v", err)
			}
			defer f.Close()
			if err := unrarInto(f, dest); err != nil {
				t.Fatalf("unrarInto(%s) 失败: %v", tc.file, err)
			}
			b, err := os.ReadFile(filepath.Join(dest, "testfile.txt"))
			if err != nil {
				t.Fatalf("解压产物缺失 testfile.txt: %v", err)
			}
			if !strings.Contains(string(b), "test") && len(b) != 12 {
				t.Logf("内容: %q", string(b))
			}
		})
	}
}

func TestUnrarIntoRejectsGarbage(t *testing.T) {
	dest := t.TempDir()
	if err := unrarInto(strings.NewReader("this is not a rar file"), dest); err == nil {
		t.Fatal("垃圾输入应当报错，实际未报错")
	}
}
