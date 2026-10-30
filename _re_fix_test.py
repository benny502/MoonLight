import io
p = r"internal\jyproto\s2c_layout_test.go"
s = open(p, encoding="utf-8").read()
old = '''	spec := S2CPayloadSpec(0x02)
	if !strings.Contains(spec, "6 字节/条") {
		t.Errorf("0x02 布局应说明 6 字节/条，实际 %q", spec)
	}'''
new = '''	spec := S2CPayloadSpec(0x02)
	// 实测：0x02 每条 96 字节（id 4 + 地图 2 + 90 字节状态块），不是早期的「6 字节/条」。
	if !strings.Contains(spec, "96 字节") || !strings.Contains(spec, "状态块") {
		t.Errorf("0x02 布局应说明 96 字节/条且含状态块，实际 %q", spec)
	}'''
assert old in s, "未找到待替换片段"
open(p, "w", encoding="utf-8", newline="\n").write(s.replace(old, new))
print("已更新测试期望")
