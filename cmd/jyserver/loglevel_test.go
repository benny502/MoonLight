package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLogLevel(t *testing.T) {
	cases := []struct {
		in   string
		want LogLevel
		ok   bool
	}{
		{"debug", LevelDebug, true},
		{"DEBUG", LevelDebug, true},
		{"d", LevelDebug, true},
		{"0", LevelDebug, true},
		{"info", LevelInfo, true},
		{"", LevelInfo, true},
		{"error", LevelError, true},
		{"ERR", LevelError, true},
		{"2", LevelError, true},
		{"trace", LevelInfo, false},
	}
	for _, tc := range cases {
		got, ok := parseLogLevel(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseLogLevel(%q) = (%v,%v)，期望 (%v,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLoggerLevelFiltering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.log")
	lg, err := NewLogger(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()

	emit := func() {
		lg.Debugf("debug 行")
		lg.Infof("info 行")
		lg.Errorf("error 行")
	}

	// 默认 info：debug 被丢掉。
	emit()
	got := readLogLines(t, path)
	if strings.Contains(got, "debug 行") || !strings.Contains(got, "[INFO] info 行") || !strings.Contains(got, "[ERROR] error 行") {
		t.Fatalf("默认 info 级别输出不符：\n%s", got)
	}

	// debug：三行都有。
	lg.SetLevel(LevelDebug)
	emit()
	got = readLogLines(t, path)
	if !strings.Contains(got, "[DEBUG] debug 行") {
		t.Fatalf("debug 级别应输出 debug 行：\n%s", got)
	}

	// error：只剩 error。
	lg.SetLevel(LevelError)
	before := strings.Split(strings.TrimSpace(readLogLines(t, path)), "\n")
	emit()
	after := strings.Split(strings.TrimSpace(readLogLines(t, path)), "\n")
	if len(after) != len(before)+1 {
		t.Fatalf("error 级别应只追加 1 行，实际 %d → %d：\n%s", len(before), len(after), strings.Join(after, "\n"))
	}
	if last := after[len(after)-1]; !strings.Contains(last, "[ERROR] error 行") {
		t.Fatalf("error 级别追加的最后一行不对：%s", last)
	}
}

// TestLogLevelFromConfig 钉住级别来源：config.ini 的 [log] log_level，不是命令行开关。
func TestLogLevelFromConfig(t *testing.T) {
	old := cfg
	defer func() { cfg = old }()

	cfg = defaultServerConfig()
	applyConfig([]byte("[log]\nlog_level=debug\n"))
	if got := cfg.LogLevel; got != "DEBUG" {
		t.Errorf("log_level=debug 应解析为 DEBUG，实际 %q", got)
	}

	// 无效值不改变已生效的设置。
	applyConfig([]byte("[log]\nlog_level=nonsense\n"))
	if got := cfg.LogLevel; got != "DEBUG" {
		t.Errorf("无效 log_level 应保持原值 DEBUG，实际 %q", got)
	}

	// 仓库自带 config.ini 必须提供这个键，否则用户找不到入口。
	data, err := os.ReadFile(filepath.Join("config", "config.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("log_level=")) {
		t.Fatal("config/config.ini 缺少 log_level 配置项")
	}
	cfg = defaultServerConfig()
	applyConfig(data)
	if _, ok := parseLogLevel(cfg.LogLevel); !ok {
		t.Fatalf("config.ini 的 log_level=%q 无法解析", cfg.LogLevel)
	}
}

func readLogLines(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestProtocolFlowIsDebug 钉住用户需求：C->S / S->C 流水必须是 DEBUG，
// 否则重新分级时很容易把它们改回 INFO，把默认日志又淹没。
func TestProtocolFlowIsDebug(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		if !strings.Contains(line, "C->S cmd=") && !strings.Contains(line, "S->C cmd=") {
			continue
		}
		if !strings.Contains(line, "Debugf(") {
			t.Errorf("协议流水应是 DEBUG：%s", strings.TrimSpace(line))
		}
	}
}
