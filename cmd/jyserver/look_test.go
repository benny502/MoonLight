package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 第 7 列 look（外观 id）必须被读进来 —— 它决定实体在客户端可不可见。
func TestLoadNPCsWithLook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "look.tsv")
	body := "199901\t4000\t4670\t1570\tB3A2B974\tAB4CA4A7A46AAACC\t0x1388\n" +
		"199902\t4000\t4750\t1570\tB6C0BB54\t\t5000\n" +
		"199903\t4000\t4670\t1640\tA950A742B371\t\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := loadNPCs(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 个，实际 %d", len(list))
	}
	if list[0].Look != 0x1388 {
		t.Errorf("第 1 个 look 应为 0x1388，实际 0x%04X", list[0].Look)
	}
	if list[1].Look != 5000 {
		t.Errorf("第 2 个 look 应为 5000（十进制），实际 %d", list[1].Look)
	}
	if list[2].Look != 0 {
		t.Errorf("第 3 个未给 look，应为 0，实际 %d", list[2].Look)
	}
}
