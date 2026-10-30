import io
p = r"cmd\jyserver\drama.go"
s = open(p, encoding="utf-8").read()

s = s.replace('''// dramaFile 是 drama_tree.json 的结构（字段名与生成脚本一致）。
type dramaFile struct {
	Groups []dramaGroup `json:"groups"`
}

''', '''// drama_tree.json 的顶层是一个数组（每组一个对象）。

''')

s = s.replace('''// loadDrama 读剧情树 JSON。
func loadDrama(path string) (*dramaFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d dramaFile
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("剧情树 JSON 解析失败: %w", err)
	}
	if len(d.Groups) == 0 {
		return nil, fmt.Errorf("剧情树里没有组")
	}
	return &d, nil
}

// pickGroup 按序号取一组，越界返回错误。
func (d *dramaFile) pickGroup(i int) (dramaGroup, error) {
	if i < 0 || i >= len(d.Groups) {
		return dramaGroup{}, fmt.Errorf("组号 %d 越界（共 %d 组）", i, len(d.Groups))
	}
	return d.Groups[i], nil
}''', '''// loadDrama 读剧情树 JSON（顶层是组数组）。
func loadDrama(path string) ([]dramaGroup, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []dramaGroup
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("剧情树 JSON 解析失败: %w", err)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("剧情树里没有组")
	}
	return list, nil
}

// pickGroup 按序号取一组，越界返回错误。
func pickGroup(list []dramaGroup, i int) (dramaGroup, error) {
	if i < 0 || i >= len(list) {
		return dramaGroup{}, fmt.Errorf("组号 %d 越界（共 %d 组）", i, len(list))
	}
	return list[i], nil
}''')

s = s.replace('''	for i, st := range steps {
		if c.isClosed() {
			return
		}
		if err := c.send(st.Cmd, st.Payload); err != nil {''', '''	for i, st := range steps {
		if err := c.send(st.Cmd, st.Payload); err != nil {''')

open(p, "w", encoding="utf-8", newline="\n").write(s)
print("drama.go 已修正")
