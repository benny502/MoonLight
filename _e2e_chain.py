"""链路测试：模拟客户端 → jyrelay → jyserver，验证中继与服务端都正确。"""
import os
import socket
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
SRV = os.path.join(HERE, 'jyserver.exe')
RLY = os.path.join(HERE, 'jyrelay.exe')
LOG_S = os.path.join(HERE, '_chain_server.log')
LOG_R = os.path.join(HERE, '_chain_relay.log')
REC = os.path.join(HERE, '_chain_packets.jsonl')

SRV_PORT = 47411
RLY_PORT = 47412

# 真实抓到的登录包（1111/1111）
CIPHER = bytes.fromhex('6bdb8f9ec89b9f9f8b579a9faeaeaeae')
KEY = 0x9F


def hexs(b):
    return ' '.join('%02X' % x for x in b)


def main():
    for f in (LOG_S, LOG_R, REC):
        if os.path.exists(f):
            os.remove(f)

    srv = subprocess.Popen([SRV, '-port', str(SRV_PORT), '-bind', '127.0.0.1',
                            '-log', LOG_S, '-v'],
                           stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, cwd=HERE)
    time.sleep(1.2)
    rly = subprocess.Popen([RLY, '-listen', str(RLY_PORT), '-bind', '127.0.0.1',
                            '-target', '127.0.0.1:%d' % SRV_PORT,
                            '-log', LOG_R, '-record', REC, '-v'],
                           stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT, cwd=HERE)
    time.sleep(1.5)

    ok = False
    try:
        c = socket.create_connection(('127.0.0.1', RLY_PORT), timeout=5)
        c.sendall(CIPHER)
        c.settimeout(5)
        reply = c.recv(256)
        c.close()
        plain = bytes(b ^ KEY for b in reply)
        print('客户端发给中继 :', hexs(CIPHER))
        print('客户端收到密文 :', hexs(reply))
        print('客户端收到明文 :', hexs(plain))
        ok = plain == bytes([0xF4, 0x44, 0x06, 0x01, 0x00, 0x00])
    except Exception as e:
        print('异常: %r' % (e,))
    finally:
        time.sleep(1.0)
        for p in (rly, srv):
            try:
                p.terminate()
            except Exception:
                pass

    for name, path in (('中继日志', LOG_R), ('服务端日志', LOG_S), ('包记录', REC)):
        print('\n--- %s ---' % name)
        if os.path.exists(path):
            print(open(path, encoding='utf-8', errors='replace').read().strip() or '(空)')
        else:
            print('(没生成)')

    print('\n结果:', '通过' if ok else '失败')
    return 0 if ok else 1


if __name__ == '__main__':
    sys.exit(main())
