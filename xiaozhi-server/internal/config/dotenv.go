package config

import (
	"os"
	"strings"
)

// LoadDotEnv 读取 .env 文件并写入进程环境变量。
//
// 为什么不用批处理读：cmd 的 for /f 读不了 LF 换行的文本文件（一行都解析不出来），
// 而 .env 很容易被编辑器存成 LF，导致密钥静默丢失、服务起不来也看不出原因。
// 放在程序里读，CRLF / LF 都能处理。
//
// 规则：
//   - 跳过空行与 # 注释
//   - 只按第一个 = 切分 key/value，value 里允许出现 =
//   - 去掉 value 两端空白与成对引号
//   - 已存在的环境变量优先，不覆盖（方便命令行临时指定）
func LoadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' && val[len(val)-1] == '"' || val[0] == '\'' && val[len(val)-1] == '\'') {
			val = val[1 : len(val)-1]
		}
		if key == "" {
			continue
		}
		if os.Getenv(key) != "" {
			continue // 已有值（如命令行显式指定）优先
		}
		_ = os.Setenv(key, val)
	}
}
