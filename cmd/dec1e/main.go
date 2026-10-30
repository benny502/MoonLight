// 临时验证工具：解析场景文件里的 0x1E 并打印字段。
package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"jyserver/internal/jyproto"
)

func main() {
	path := os.Args[1]
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("读取失败:", err)
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.IndexByte(line, '@'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		hexs := strings.Fields(line)
		buf := make([]byte, 0, len(hexs))
		for _, h := range hexs {
			v, err := hex.DecodeString(h)
			if err != nil || len(v) != 1 {
				buf = nil
				break
			}
			buf = append(buf, v[0])
		}
		if len(buf) < 5 {
			continue
		}
		var head int
		if buf[0] == 0xF4 {
			head = 4
		} else {
			head = 5
		}
		if buf[head-1] != 0x1E {
			continue
		}
		c, err := jyproto.ParseCharData(buf[head:])
		if err != nil {
			fmt.Println("解析失败:", err)
			return
		}
		fmt.Printf("块长度   : %d\n", len(buf[head:]))
		fmt.Printf("名称     : %q\n", c.Name)
		fmt.Printf("外号     : %q\n", c.Title)
		fmt.Printf("地图     : %d\n", c.Map)
		fmt.Printf("坐标     : (%d, %d)\n", c.X, c.Y)
		fmt.Printf("精       : %d / %d\n", c.HP[0], c.HP[1])
		fmt.Printf("气       : %d / %d\n", c.MP[0], c.MP[1])
		fmt.Printf("神       : %d / %d\n", c.SP[0], c.SP[1])
		fmt.Printf("内力     : %d / %d\n", c.Inner[0], c.Inner[1])
		return
	}
	fmt.Println("没找到 0x1E")
}
