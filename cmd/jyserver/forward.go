package main

import (
	"fmt"
	"io"
	"net"
	"sync"
)

// 端口转发：客户端把端口**硬编码**在 loginp.exe 里（6732；带 -1 参数用 6731），
// 没有配置项可改。所以我们让服务端监听任意端口，同时另外监听一个
// "客户端认识的端口"，把连接原样转发过来 —— 客户端不需要任何改动。
//
// 用法： -port 6800 -forward-from 6732
func startPortForward(listenAddr string, targetPort int, logf func(string, ...any)) (net.Listener, error) {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, err
	}
	logf("  端口转发：%s → 127.0.0.1:%d（客户端无需改动）", listenAddr, targetPort)

	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return // 监听被关闭
			}
			go func(src net.Conn) {
				defer src.Close()
				dst, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", targetPort))
				if err != nil {
					logf("  转发失败（连不上目标端口 %d）: %v", targetPort, err)
					return
				}
				defer dst.Close()

				var wg sync.WaitGroup
				wg.Add(2)
				pipe := func(a, b net.Conn) {
					defer wg.Done()
					_, _ = io.Copy(a, b)
					// 半关闭：让对方知道没数据了，但别把连接直接掐掉
					if c, ok := a.(*net.TCPConn); ok {
						_ = c.CloseWrite()
					}
				}
				go pipe(dst, src)
				go pipe(src, dst)
				wg.Wait()
			}(client)
		}
	}()
	return ln, nil
}
