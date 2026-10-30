import io
p = r"cmd\jyserver\handlers.go"
s = open(p, encoding="utf-8").read()
i = s.find("func (c *Conn) handleClick6B")
j = s.find("\nfunc ", i+10)
print(s[i:j][:3000])
